package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/availability"
	"github.com/whoAngeel/worker/internal/consumer"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/grpcapi"
	"github.com/whoAngeel/worker/internal/httpapi"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/storage/sqlite"
	"github.com/whoAngeel/worker/internal/worker"
	"github.com/whoAngeel/worker/internal/workercontrol"
)

const (
	syncTestWorkerID = "desktop-01"
	// The stream watchdog drops the connection after 3 heartbeat periods
	// without an ack. A period of 20ms made that a 60ms deadline, which a
	// loaded CI runner misses: the stream is cancelled before an acquired job
	// starts. Keep the period well above scheduling jitter.
	syncTestHeartbeatPeriod = 500 * time.Millisecond
	// syncTestSettle is how long a test waits to observe that nothing
	// happens. It is independent of the heartbeat period and must stay below
	// the watchdog deadline of tests that hold acks back.
	syncTestSettle = 60 * time.Millisecond
)

type syncCoordinator struct {
	path     string
	db       *sql.DB
	jobs     *sqlite.JobStore
	control  *sqlite.WorkerControlStore
	registry *worker.Registry
	listener *bufconn.Listener
	server   *grpc.Server
	conn     *grpc.ClientConn
	client   pb.WorkerServiceClient
}

func openSyncCoordinator(
	t *testing.T,
	path string,
	control workercontrol.Repository,
) *syncCoordinator {
	t.Helper()

	ctx := context.Background()
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatalf("sqlite.Open() error = %v", err)
	}
	if err := sqlite.Migrate(ctx, db); err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.Migrate() error = %v", err)
	}

	jobs := sqlite.NewJobStore(db)
	controlStore := sqlite.NewWorkerControlStore(db)
	repo := workercontrol.Repository(controlStore)
	if control != nil {
		repo = control
	}
	registry := worker.NewRegistry()

	api := grpcapi.New(jobs, registry, grpcapi.Config{
		WorkerTTL:     30 * time.Second,
		LeaseTTL:      30 * time.Second,
		WorkerControl: repo,
	})

	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	pb.RegisterWorkerServiceServer(server, api)
	go func() { _ = server.Serve(listener) }()

	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		server.Stop()
		_ = listener.Close()
		_ = db.Close()
		t.Fatalf("grpc.NewClient() error = %v", err)
	}

	c := &syncCoordinator{
		path:     path,
		db:       db,
		jobs:     jobs,
		control:  controlStore,
		registry: registry,
		listener: listener,
		server:   server,
		conn:     conn,
		client:   pb.NewWorkerServiceClient(conn),
	}
	t.Cleanup(c.close)
	return c
}

func (c *syncCoordinator) close() {
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
	if c.server != nil {
		c.server.Stop()
		c.server = nil
	}
	if c.listener != nil {
		_ = c.listener.Close()
		c.listener = nil
	}
	if c.db != nil {
		_ = c.db.Close()
		c.db = nil
	}
}

func (c *syncCoordinator) register(id string) {
	c.registry.Register(worker.Worker{
		ID:           id,
		Hostname:     "desktop",
		Capabilities: []string{string(job.TypeSimulation)},
		State:        worker.StateIdle,
	})
}

type errorWorkerControl struct {
	err error
}

func (e errorWorkerControl) Get(
	context.Context,
	string,
) (workercontrol.Desired, error) {
	return workercontrol.Desired{}, e.err
}

func (e errorWorkerControl) Set(
	context.Context,
	string,
	workercontrol.Mode,
	time.Time,
) (workercontrol.Desired, bool, error) {
	return workercontrol.Desired{}, false, e.err
}

type countingClient struct {
	pb.WorkerServiceClient
	acquireCalls atomic.Int32
}

func (c *countingClient) AcquireJob(
	ctx context.Context,
	in *pb.AcquireJobRequest,
	opts ...grpc.CallOption,
) (*pb.AcquireJobResponse, error) {
	c.acquireCalls.Add(1)
	return c.WorkerServiceClient.AcquireJob(ctx, in, opts...)
}

type blockingAckClient struct {
	pb.WorkerServiceClient
	release chan struct{}
}

func (c *blockingAckClient) Connect(
	ctx context.Context,
	opts ...grpc.CallOption,
) (pb.WorkerService_ConnectClient, error) {
	stream, err := c.WorkerServiceClient.Connect(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return &blockingAckStream{
		WorkerService_ConnectClient: stream,
		release:                     c.release,
	}, nil
}

type blockingAckStream struct {
	pb.WorkerService_ConnectClient
	release chan struct{}
	blocked bool
}

func (s *blockingAckStream) Recv() (*pb.CoordinatorMessage, error) {
	if !s.blocked {
		s.blocked = true
		select {
		case <-s.release:
		case <-s.Context().Done():
			return nil, s.Context().Err()
		}
	}
	return s.WorkerService_ConnectClient.Recv()
}

type heartbeatObservation struct {
	valid           bool
	state           pb.WorkerState
	appliedMode     pb.DesiredMode
	appliedRevision uint64
}

type observingClient struct {
	pb.WorkerServiceClient
	mu       sync.Mutex
	observed heartbeatObservation
}

func (c *observingClient) Connect(
	ctx context.Context,
	opts ...grpc.CallOption,
) (pb.WorkerService_ConnectClient, error) {
	stream, err := c.WorkerServiceClient.Connect(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return &observingStream{
		WorkerService_ConnectClient: stream,
		client:                      c,
	}, nil
}

func (c *observingClient) heartbeat() heartbeatObservation {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.observed
}

type observingStream struct {
	pb.WorkerService_ConnectClient
	client *observingClient
}

func (s *observingStream) Send(msg *pb.WorkerMessage) error {
	if hb := msg.GetHeartbeat(); hb != nil {
		s.client.mu.Lock()
		s.client.observed = heartbeatObservation{
			valid:           true,
			state:           hb.GetState(),
			appliedMode:     hb.GetAppliedMode(),
			appliedRevision: hb.GetAppliedRevision(),
		}
		s.client.mu.Unlock()
	}
	return s.WorkerService_ConnectClient.Send(msg)
}

type syncBroker struct {
	jetstream.Consumer
	fetches atomic.Int32
	fetch   func(call int32) (jetstream.MessageBatch, error)
}

func (b *syncBroker) Fetch(
	int,
	...jetstream.FetchOpt,
) (jetstream.MessageBatch, error) {
	n := b.fetches.Add(1)
	if b.fetch == nil {
		return &syncBatch{}, nil
	}
	return b.fetch(n)
}

type syncBatch struct {
	jetstream.MessageBatch
	messages []jetstream.Msg
}

func (b *syncBatch) Messages() <-chan jetstream.Msg {
	ch := make(chan jetstream.Msg, len(b.messages))
	for _, msg := range b.messages {
		ch <- msg
	}
	close(ch)
	return ch
}

func (b *syncBatch) Error() error {
	return nil
}

type syncMsg struct {
	jetstream.Msg
	data []byte
	acks atomic.Int32
	naks atomic.Int32
}

func newSyncMsg(jobID string) *syncMsg {
	return &syncMsg{
		data: []byte(fmt.Sprintf(`{"version":1,"job_id":%q}`, jobID)),
	}
}

func (m *syncMsg) Data() []byte {
	return m.data
}

func (m *syncMsg) InProgress() error {
	return nil
}

func (m *syncMsg) DoubleAck(context.Context) error {
	m.acks.Add(1)
	return nil
}

func (m *syncMsg) Nak() error {
	m.naks.Add(1)
	return nil
}

func (m *syncMsg) NakWithDelay(time.Duration) error {
	m.naks.Add(1)
	return nil
}

func (m *syncMsg) Term() error {
	return nil
}

func (m *syncMsg) Metadata() (*jetstream.MsgMetadata, error) {
	return &jetstream.MsgMetadata{}, nil
}

type syncExecutor struct {
	run func(context.Context) (string, error)
}

func (e *syncExecutor) Execute(
	ctx context.Context,
	_ executor.Task,
	_ executor.ProgressFunc,
) (string, error) {
	if e.run == nil {
		return "done", nil
	}
	return e.run(ctx)
}

func newSyncConsumer(
	t *testing.T,
	coordinator pb.WorkerServiceClient,
	broker jetstream.Consumer,
	ctrl *availability.Controller,
	run func(context.Context) (string, error),
) *consumer.Consumer {
	t.Helper()

	c, err := consumer.New(
		broker,
		coordinator,
		&syncExecutor{run: run},
		consumer.Config{
			WorkerID:           syncTestWorkerID,
			Availability:       ctrl,
			FetchWait:          time.Millisecond,
			RPCTimeout:         500 * time.Millisecond,
			RetryDelay:         5 * time.Millisecond,
			LeaseRenewInterval: 20 * time.Millisecond,
			AckRenewInterval:   20 * time.Millisecond,
			MaxExecutionTime:   2 * time.Second,
		},
	)
	if err != nil {
		t.Fatalf("consumer.New() error = %v", err)
	}
	return c
}

func startSyncStream(
	ctx context.Context,
	client pb.WorkerServiceClient,
	ctrl *availability.Controller,
	sync *availability.Sync,
	startMode availability.Mode,
	jobConsumer *consumer.Consumer,
) <-chan error {
	return startSyncStreamWithInterval(
		ctx, client, ctrl, sync, startMode, jobConsumer,
		syncTestHeartbeatPeriod,
	)
}

func startSyncStreamWithInterval(
	ctx context.Context,
	client pb.WorkerServiceClient,
	ctrl *availability.Controller,
	sync *availability.Sync,
	startMode availability.Mode,
	jobConsumer *consumer.Consumer,
	interval time.Duration,
) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- runStream(
			ctx,
			client,
			&pb.RegisterWorkerRequest{WorkerId: syncTestWorkerID},
			interval,
			jobConsumer,
			ctrl,
			sync,
			startMode,
		)
	}()
	return done
}

func stopSyncStream(
	t *testing.T,
	cancel context.CancelFunc,
	stop chan struct{},
	done <-chan error,
) error {
	t.Helper()
	cancel()
	if stop != nil {
		close(stop)
	}
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("runStream did not return")
		return nil
	}
}

// syncWaitTimeout bounds every wait in these tests. Waits return as soon as
// their condition holds, so the generous value only matters on slow, loaded
// runners (CI with -race), where 3s was not enough.
const syncWaitTimeout = 15 * time.Second

func waitForSync(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(syncWaitTimeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func createSyncJob(t *testing.T, coord *syncCoordinator) job.Job {
	t.Helper()
	j, err := job.New(job.TypeSimulation, "input")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	if err := coord.jobs.Create(context.Background(), j); err != nil {
		t.Fatalf("jobs.Create() error = %v", err)
	}
	return j
}

func TestPersistedPausedStartsPausedWithoutConsumption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coordinator.db")
	coord := openSyncCoordinator(t, path, nil)
	coord.register(syncTestWorkerID)

	if _, _, err := coord.control.Set(
		context.Background(),
		syncTestWorkerID,
		workercontrol.ModePaused,
		time.Now(),
	); err != nil {
		t.Fatalf("control.Set() error = %v", err)
	}

	stop := make(chan struct{})
	broker := &syncBroker{}
	broker.fetch = func(int32) (jetstream.MessageBatch, error) {
		<-stop
		return &syncBatch{}, nil
	}
	counting := &countingClient{WorkerServiceClient: coord.client}

	ctrl := availability.New(availability.Enabled)
	sync := availability.NewSync(ctrl)
	jobConsumer := newSyncConsumer(t, counting, broker, ctrl, nil)
	runCtx, cancel := context.WithCancel(context.Background())
	done := startSyncStream(
		runCtx, counting, ctrl, sync, availability.Enabled, jobConsumer,
	)

	waitForSync(t, "applied paused revision 1", func() bool {
		w, ok := coord.registry.Get(syncTestWorkerID)
		return ok && w.AppliedMode == "paused" && w.AppliedRevision == 1
	})

	time.Sleep(syncTestSettle)
	if got := broker.fetches.Load(); got != 0 {
		t.Fatalf("Fetch calls = %d, want 0", got)
	}
	if got := counting.acquireCalls.Load(); got != 0 {
		t.Fatalf("AcquireJob calls = %d, want 0", got)
	}

	_ = stopSyncStream(t, cancel, stop, done)
}

func TestNoConsumptionBeforeInitialSyncCompletes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coordinator.db")
	coord := openSyncCoordinator(t, path, nil)
	coord.register(syncTestWorkerID)

	if _, _, err := coord.control.Set(
		context.Background(),
		syncTestWorkerID,
		workercontrol.ModeEnabled,
		time.Now(),
	); err != nil {
		t.Fatalf("control.Set() error = %v", err)
	}

	stop := make(chan struct{})
	broker := &syncBroker{}
	broker.fetch = func(call int32) (jetstream.MessageBatch, error) {
		if call == 1 {
			return &syncBatch{}, nil
		}
		<-stop
		return &syncBatch{}, nil
	}
	counting := &countingClient{WorkerServiceClient: coord.client}
	release := make(chan struct{})
	blocking := &blockingAckClient{
		WorkerServiceClient: counting,
		release:             release,
	}

	ctrl := availability.New(availability.Paused)
	sync := availability.NewSync(ctrl)
	jobConsumer := newSyncConsumer(t, counting, broker, ctrl, nil)
	runCtx, cancel := context.WithCancel(context.Background())
	done := startSyncStreamWithInterval(
		runCtx, blocking, ctrl, sync, availability.Paused, jobConsumer,
		200*time.Millisecond,
	)

	waitForSync(t, "initial heartbeat processed", func() bool {
		w, ok := coord.registry.Get(syncTestWorkerID)
		return ok && w.AppliedMode == "paused" && w.AppliedRevision == 0
	})

	time.Sleep(syncTestSettle)
	if got := broker.fetches.Load(); got != 0 {
		t.Fatalf("Fetch calls before initial sync = %d, want 0", got)
	}
	if got := counting.acquireCalls.Load(); got != 0 {
		t.Fatalf("AcquireJob calls before initial sync = %d, want 0", got)
	}
	if got := ctrl.Mode(); got != availability.Paused {
		t.Fatalf("Mode() before initial sync = %s, want paused", got)
	}

	close(release)

	waitForSync(t, "consumer fetch after initial sync", func() bool {
		return broker.fetches.Load() > 0
	})
	if got := ctrl.Mode(); got != availability.Enabled {
		t.Fatalf("Mode() after initial sync = %s, want enabled", got)
	}

	_ = stopSyncStream(t, cancel, stop, done)
}

func TestNotSetAppliesStartMode(t *testing.T) {
	tests := []struct {
		name      string
		startMode availability.Mode
		wantFetch bool
	}{
		{name: "WORKER_START_PAUSED true", startMode: availability.Paused},
		{name: "WORKER_START_PAUSED false", startMode: availability.Enabled, wantFetch: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "coordinator.db")
			coord := openSyncCoordinator(t, path, nil)
			coord.register(syncTestWorkerID)

			stop := make(chan struct{})
			broker := &syncBroker{}
			broker.fetch = func(call int32) (jetstream.MessageBatch, error) {
				if call == 1 {
					return &syncBatch{}, nil
				}
				<-stop
				return &syncBatch{}, nil
			}
			counting := &countingClient{WorkerServiceClient: coord.client}

			ctrl := availability.New(tt.startMode)
			sync := availability.NewSync(ctrl)
			jobConsumer := newSyncConsumer(t, counting, broker, ctrl, nil)
			runCtx, cancel := context.WithCancel(context.Background())
			done := startSyncStream(
				runCtx, counting, ctrl, sync, tt.startMode, jobConsumer,
			)

			if tt.wantFetch {
				waitForSync(t, "fetch after NOT_SET sync", func() bool {
					return broker.fetches.Load() > 0
				})
			} else {
				time.Sleep(syncTestSettle)
				select {
				case err := <-done:
					t.Fatalf("runStream returned early: %v", err)
				default:
				}
				if got := broker.fetches.Load(); got != 0 {
					t.Fatalf("Fetch calls = %d, want 0", got)
				}
			}
			if got := ctrl.Mode(); got != tt.startMode {
				t.Fatalf("Mode() = %s, want %s", got, tt.startMode)
			}
			mode, revision := sync.Applied()
			if mode != tt.startMode || revision != 0 {
				t.Fatalf("Applied() = (%s, %d), want (%s, 0)", mode, revision, tt.startMode)
			}
			if got := counting.acquireCalls.Load(); got != 0 {
				t.Fatalf("AcquireJob calls = %d, want 0", got)
			}

			_ = stopSyncStream(t, cancel, stop, done)
		})
	}
}

func TestWorkerControlErrorReturnsUnavailableWithoutConsumption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coordinator.db")
	coord := openSyncCoordinator(
		t,
		path,
		errorWorkerControl{err: errors.New("sqlite lookup failed")},
	)
	coord.register(syncTestWorkerID)

	broker := &syncBroker{}
	counting := &countingClient{WorkerServiceClient: coord.client}
	ctrl := availability.New(availability.Enabled)
	sync := availability.NewSync(ctrl)
	jobConsumer := newSyncConsumer(t, counting, broker, ctrl, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err := runStream(
		ctx,
		counting,
		&pb.RegisterWorkerRequest{WorkerId: syncTestWorkerID},
		syncTestHeartbeatPeriod,
		jobConsumer,
		ctrl,
		sync,
		availability.Enabled,
	)
	if err == nil {
		t.Fatal("runStream() error = nil, want unavailable error")
	}
	if got := broker.fetches.Load(); got != 0 {
		t.Fatalf("Fetch calls = %d, want 0", got)
	}
	if got := counting.acquireCalls.Load(); got != 0 {
		t.Fatalf("AcquireJob calls = %d, want 0", got)
	}
}

func TestPauseDuringRunningJobThenResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coordinator.db")
	coord := openSyncCoordinator(t, path, nil)
	coord.register(syncTestWorkerID)

	job1 := createSyncJob(t, coord)
	job2 := createSyncJob(t, coord)
	msg1 := newSyncMsg(job1.ID)
	msg2 := newSyncMsg(job2.ID)

	stop := make(chan struct{})
	broker := &syncBroker{}
	broker.fetch = func(call int32) (jetstream.MessageBatch, error) {
		switch call {
		case 1:
			return &syncBatch{messages: []jetstream.Msg{msg1}}, nil
		case 2:
			// El coordinador acepta adquisiciones cuando el heartbeat ya
			// informó IDLE tras reanudar; esperamos ese estado antes de
			// entregar el siguiente mensaje.
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				w, ok := coord.registry.Get(syncTestWorkerID)
				if ok && w.EffectiveState(time.Now(), 30*time.Second) != worker.StatePaused {
					return &syncBatch{messages: []jetstream.Msg{msg2}}, nil
				}
				time.Sleep(time.Millisecond)
			}
			return &syncBatch{}, nil
		default:
			<-stop
			return &syncBatch{}, nil
		}
	}
	counting := &countingClient{WorkerServiceClient: coord.client}

	started := make(chan struct{})
	release := make(chan struct{})
	var execCalls atomic.Int32
	run := func(ctx context.Context) (string, error) {
		if execCalls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
				return "done", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "done", nil
	}

	ctrl := availability.New(availability.Enabled)
	sync := availability.NewSync(ctrl)
	jobConsumer := newSyncConsumer(t, counting, broker, ctrl, run)
	runCtx, cancel := context.WithCancel(context.Background())
	done := startSyncStream(
		runCtx, counting, ctrl, sync, availability.Enabled, jobConsumer,
	)

	select {
	case <-started:
	case <-time.After(syncWaitTimeout):
		t.Fatal("job1 did not start")
	}

	if _, _, err := coord.control.Set(
		context.Background(),
		syncTestWorkerID,
		workercontrol.ModePaused,
		time.Now(),
	); err != nil {
		t.Fatalf("control.Set(paused) error = %v", err)
	}
	waitForSync(t, "worker paused while busy", func() bool {
		return ctrl.Mode() == availability.Paused
	})

	close(release)
	waitForSync(t, "job1 double ack", func() bool {
		return msg1.acks.Load() >= 1
	})
	waitForSync(t, "job1 completed", func() bool {
		j, err := coord.jobs.Get(context.Background(), job1.ID)
		return err == nil && j.State == job.StateCompleted
	})

	time.Sleep(syncTestSettle)
	if got := broker.fetches.Load(); got != 1 {
		t.Fatalf("Fetch calls after pause = %d, want 1", got)
	}
	if got := counting.acquireCalls.Load(); got != 1 {
		t.Fatalf("AcquireJob calls after pause = %d, want 1", got)
	}
	if msg2.acks.Load() != 0 || msg2.naks.Load() != 0 {
		t.Fatal("second delivery was resolved while paused")
	}
	if j, err := coord.jobs.Get(context.Background(), job2.ID); err != nil || j.State != job.StatePending {
		t.Fatalf("job2 state = %v err=%v, want pending", j.State, err)
	}

	if _, _, err := coord.control.Set(
		context.Background(),
		syncTestWorkerID,
		workercontrol.ModeEnabled,
		time.Now(),
	); err != nil {
		t.Fatalf("control.Set(enabled) error = %v", err)
	}
	waitForSync(t, "job2 processed after resume", func() bool {
		return msg2.acks.Load() >= 1
	})
	waitForSync(t, "job2 completed", func() bool {
		j, err := coord.jobs.Get(context.Background(), job2.ID)
		return err == nil && j.State == job.StateCompleted
	})
	if got := counting.acquireCalls.Load(); got != 2 {
		t.Fatalf("AcquireJob calls after resume = %d, want 2", got)
	}

	_ = stopSyncStream(t, cancel, stop, done)
}

func TestReconnectAppliesChangedModeBeforeConsuming(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coordinator.db")
	coord := openSyncCoordinator(t, path, nil)
	coord.register(syncTestWorkerID)

	if _, _, err := coord.control.Set(
		context.Background(),
		syncTestWorkerID,
		workercontrol.ModeEnabled,
		time.Now(),
	); err != nil {
		t.Fatalf("control.Set(enabled) error = %v", err)
	}

	broker := &syncBroker{}
	stop1 := make(chan struct{})
	broker.fetch = func(int32) (jetstream.MessageBatch, error) {
		<-stop1
		return &syncBatch{}, nil
	}
	counting := &countingClient{WorkerServiceClient: coord.client}

	ctrl := availability.New(availability.Enabled)
	sync := availability.NewSync(ctrl)
	jobConsumer := newSyncConsumer(t, counting, broker, ctrl, nil)

	ctx1, cancel1 := context.WithCancel(context.Background())
	done1 := startSyncStream(
		ctx1, counting, ctrl, sync, availability.Enabled, jobConsumer,
	)
	waitForSync(t, "first session applied revision 1", func() bool {
		w, ok := coord.registry.Get(syncTestWorkerID)
		return ok && w.AppliedMode == "enabled" && w.AppliedRevision == 1 &&
			broker.fetches.Load() > 0
	})
	cancel1()
	close(stop1)
	select {
	case <-done1:
	case <-time.After(2 * time.Second):
		t.Fatal("first stream session did not stop")
	}

	if _, _, err := coord.control.Set(
		context.Background(),
		syncTestWorkerID,
		workercontrol.ModePaused,
		time.Now(),
	); err != nil {
		t.Fatalf("control.Set(paused) error = %v", err)
	}
	if got := ctrl.Mode(); got != availability.Enabled {
		t.Fatalf("Mode() while disconnected = %s, want enabled", got)
	}

	fetchesBeforeReconnect := broker.fetches.Load()
	stop2 := make(chan struct{})
	broker.fetch = func(int32) (jetstream.MessageBatch, error) {
		<-stop2
		return &syncBatch{}, nil
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := startSyncStream(
		ctx2, counting, ctrl, sync, availability.Enabled, jobConsumer,
	)

	waitForSync(t, "reconnected session applied revision 2", func() bool {
		w, ok := coord.registry.Get(syncTestWorkerID)
		return ok && w.AppliedMode == "paused" && w.AppliedRevision == 2
	})
	if got := ctrl.Mode(); got != availability.Paused {
		t.Fatalf("Mode() after reconnect = %s, want paused", got)
	}
	mode, revision := sync.Applied()
	if mode != availability.Paused || revision != 2 {
		t.Fatalf("Applied() after reconnect = (%s, %d), want (paused, 2)", mode, revision)
	}

	time.Sleep(syncTestSettle)
	if got := broker.fetches.Load(); got != fetchesBeforeReconnect {
		t.Fatalf("Fetch calls after reconnect = %d, want %d", got, fetchesBeforeReconnect)
	}
	if got := counting.acquireCalls.Load(); got != 0 {
		t.Fatalf("AcquireJob calls after reconnect = %d, want 0", got)
	}

	_ = stopSyncStream(t, cancel2, stop2, done2)
}

func TestCoordinatorRestartKeepsDesiredModeInSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coordinator.db")

	first := openSyncCoordinator(t, path, nil)
	first.register(syncTestWorkerID)
	if _, _, err := first.control.Set(
		context.Background(),
		syncTestWorkerID,
		workercontrol.ModePaused,
		time.Now(),
	); err != nil {
		t.Fatalf("control.Set(paused) error = %v", err)
	}
	first.close()

	second := openSyncCoordinator(t, path, nil)
	second.register(syncTestWorkerID)

	stop := make(chan struct{})
	broker := &syncBroker{}
	broker.fetch = func(int32) (jetstream.MessageBatch, error) {
		<-stop
		return &syncBatch{}, nil
	}
	counting := &countingClient{WorkerServiceClient: second.client}
	ctrl := availability.New(availability.Enabled)
	sync := availability.NewSync(ctrl)
	jobConsumer := newSyncConsumer(t, counting, broker, ctrl, nil)
	runCtx, cancel := context.WithCancel(context.Background())
	done := startSyncStream(
		runCtx, counting, ctrl, sync, availability.Enabled, jobConsumer,
	)

	waitForSync(t, "paused mode after coordinator restart", func() bool {
		w, ok := second.registry.Get(syncTestWorkerID)
		return ok && w.AppliedMode == "paused" && w.AppliedRevision == 1
	})
	if got := ctrl.Mode(); got != availability.Paused {
		t.Fatalf("Mode() = %s, want paused", got)
	}
	time.Sleep(syncTestSettle)
	if got := broker.fetches.Load(); got != 0 {
		t.Fatalf("Fetch calls = %d, want 0", got)
	}
	if got := counting.acquireCalls.Load(); got != 0 {
		t.Fatalf("AcquireJob calls = %d, want 0", got)
	}

	_ = stopSyncStream(t, cancel, stop, done)
}

func TestBusyWorkerReportsAppliedPausedInHeartbeatAndREST(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coordinator.db")
	coord := openSyncCoordinator(t, path, nil)
	coord.register(syncTestWorkerID)
	j := createSyncJob(t, coord)

	msg := newSyncMsg(j.ID)
	stop := make(chan struct{})
	broker := &syncBroker{}
	broker.fetch = func(call int32) (jetstream.MessageBatch, error) {
		if call == 1 {
			return &syncBatch{messages: []jetstream.Msg{msg}}, nil
		}
		<-stop
		return &syncBatch{}, nil
	}
	observing := &observingClient{WorkerServiceClient: coord.client}

	started := make(chan struct{})
	release := make(chan struct{})
	run := func(ctx context.Context) (string, error) {
		close(started)
		select {
		case <-release:
			return "done", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	ctrl := availability.New(availability.Enabled)
	sync := availability.NewSync(ctrl)
	jobConsumer := newSyncConsumer(t, observing, broker, ctrl, run)
	runCtx, cancel := context.WithCancel(context.Background())
	done := startSyncStream(
		runCtx, observing, ctrl, sync, availability.Enabled, jobConsumer,
	)

	select {
	case <-started:
	case <-time.After(syncWaitTimeout):
		t.Fatal("job did not start")
	}

	if _, _, err := coord.control.Set(
		context.Background(),
		syncTestWorkerID,
		workercontrol.ModePaused,
		time.Now(),
	); err != nil {
		t.Fatalf("control.Set(paused) error = %v", err)
	}

	waitForSync(t, "heartbeat with paused applied mode while busy", func() bool {
		hb := observing.heartbeat()
		return hb.valid &&
			hb.state == pb.WorkerState_WORKER_STATE_BUSY &&
			hb.appliedMode == pb.DesiredMode_DESIRED_MODE_PAUSED &&
			hb.appliedRevision == 1
	})
	waitForSync(t, "registry with paused applied mode while busy", func() bool {
		w, ok := coord.registry.Get(syncTestWorkerID)
		return ok &&
			w.State == worker.StateBusy &&
			w.AppliedMode == "paused" &&
			w.AppliedRevision == 1
	})

	router := httpapi.New(coord.jobs, coord.registry, 30*time.Second)
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/workers/"+syncTestWorkerID,
		nil,
	)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET worker status = %d, want %d", rec.Code, http.StatusOK)
	}

	var got struct {
		State        string `json:"state"`
		Availability struct {
			AppliedMode     *string `json:"applied_mode"`
			AppliedRevision uint64  `json:"applied_revision"`
			ReportedAt      *string `json:"reported_at"`
			Current         bool    `json:"current"`
		} `json:"availability"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
	}
	if got.State != string(worker.StateBusy) {
		t.Errorf("state = %q, want busy", got.State)
	}
	if got.Availability.AppliedMode == nil || *got.Availability.AppliedMode != "paused" {
		t.Errorf("availability.applied_mode = %v, want paused", got.Availability.AppliedMode)
	}
	if got.Availability.AppliedRevision != 1 {
		t.Errorf("availability.applied_revision = %d, want 1", got.Availability.AppliedRevision)
	}
	if got.Availability.ReportedAt == nil {
		t.Error("availability.reported_at = null, want timestamp")
	}
	if !got.Availability.Current {
		t.Error("availability.current = false, want true")
	}

	close(release)
	_ = stopSyncStream(t, cancel, stop, done)
}

func TestCancelWaitingForFirstAckReturnsPromptly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coordinator.db")
	coord := openSyncCoordinator(t, path, nil)
	coord.register(syncTestWorkerID)

	stop := make(chan struct{})
	broker := &syncBroker{}
	broker.fetch = func(int32) (jetstream.MessageBatch, error) {
		<-stop
		return &syncBatch{}, nil
	}
	counting := &countingClient{WorkerServiceClient: coord.client}
	release := make(chan struct{})
	blocking := &blockingAckClient{
		WorkerServiceClient: counting,
		release:             release,
	}

	ctrl := availability.New(availability.Enabled)
	sync := availability.NewSync(ctrl)
	jobConsumer := newSyncConsumer(t, counting, broker, ctrl, nil)
	runCtx, cancel := context.WithCancel(context.Background())
	done := startSyncStreamWithInterval(
		runCtx, blocking, ctrl, sync, availability.Enabled, jobConsumer,
		200*time.Millisecond,
	)

	waitForSync(t, "initial heartbeat processed", func() bool {
		w, ok := coord.registry.Get(syncTestWorkerID)
		return ok && w.AppliedMode == "enabled"
	})

	canceledAt := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("runStream() error = %v, want context.Canceled", err)
		}
		if elapsed := time.Since(canceledAt); elapsed > 500*time.Millisecond {
			t.Fatalf("runStream() took %s to return after cancellation", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("runStream did not return after cancellation")
	}
	close(stop)
	close(release)

	if got := broker.fetches.Load(); got != 0 {
		t.Fatalf("Fetch calls = %d, want 0", got)
	}
	if got := counting.acquireCalls.Load(); got != 0 {
		t.Fatalf("AcquireJob calls = %d, want 0", got)
	}
}
