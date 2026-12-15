package consumer

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/grpcapi"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/storage/sqlite"
	"github.com/whoAngeel/worker/internal/worker"
)

type retryInjectedClient struct {
	pb.WorkerServiceClient

	unavailable  atomic.Bool
	acquireCalls atomic.Int32
}

func (c *retryInjectedClient) AcquireJob(
	ctx context.Context,
	in *pb.AcquireJobRequest,
	opts ...grpc.CallOption,
) (*pb.AcquireJobResponse, error) {
	c.acquireCalls.Add(1)
	if c.unavailable.Load() {
		return nil, status.Error(codes.Unavailable, "coordinator unavailable")
	}
	return c.WorkerServiceClient.AcquireJob(ctx, in, opts...)
}

type retryCountingExecutor struct {
	calls atomic.Int32
}

func (e *retryCountingExecutor) Execute(
	_ context.Context,
	_ executor.Task,
	_ executor.ProgressFunc,
) (string, error) {
	e.calls.Add(1)
	return "done", nil
}

type retryMsg struct {
	*supervisorMsg

	data  []byte
	terms atomic.Int32

	delayMu    sync.Mutex
	nakDelays  []time.Duration
	onAck      func()
	ackState   string
	ackAttempt int
	ackErr     error
}

func newRetryMsg(jobID string) *retryMsg {
	return &retryMsg{
		supervisorMsg: &supervisorMsg{},
		data:          []byte(fmt.Sprintf(`{"version":1,"job_id":%q}`, jobID)),
	}
}

func (m *retryMsg) Data() []byte {
	return m.data
}

func (m *retryMsg) DoubleAck(ctx context.Context) error {
	if err := m.supervisorMsg.DoubleAck(ctx); err != nil {
		return err
	}
	if m.onAck != nil {
		m.onAck()
	}
	return nil
}

func (m *retryMsg) NakWithDelay(delay time.Duration) error {
	if err := m.supervisorMsg.NakWithDelay(delay); err != nil {
		return err
	}
	m.delayMu.Lock()
	m.nakDelays = append(m.nakDelays, delay)
	m.delayMu.Unlock()
	return nil
}

func (m *retryMsg) Term() error {
	m.terms.Add(1)
	return nil
}

func (m *retryMsg) observedDelays() []time.Duration {
	m.delayMu.Lock()
	defer m.delayMu.Unlock()
	out := make([]time.Duration, len(m.nakDelays))
	copy(out, m.nakDelays)
	return out
}

type retryEnv struct {
	ctx        context.Context
	db         *sql.DB
	jobs       *sqlite.JobStore
	client     *retryInjectedClient
	executor   *retryCountingExecutor
	consumer   *Consumer
	workerID   string
	jobID      string
	retryDelay time.Duration
}

func newRetryGRPCClient(
	t *testing.T,
	service pb.WorkerServiceServer,
) pb.WorkerServiceClient {
	t.Helper()

	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	pb.RegisterWorkerServiceServer(server, service)

	go func() {
		_ = server.Serve(listener)
	}()

	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})

	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient() error = %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return pb.NewWorkerServiceClient(conn)
}

func newRetryEnv(t *testing.T) *retryEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "retry.db"))
	if err != nil {
		t.Fatalf("sqlite.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(ctx, db); err != nil {
		t.Fatalf("sqlite.Migrate() error = %v", err)
	}

	store := sqlite.NewJobStore(db)
	const workerID = "desktop-01"
	workers := worker.NewRegistry()
	workers.Register(worker.Worker{
		ID:           workerID,
		State:        worker.StateIdle,
		Capabilities: []string{string(job.TypeSimulation)},
	})

	server := grpcapi.New(
		store,
		workers,
		grpcapi.Config{
			WorkerTTL: 30 * time.Second,
			LeaseTTL:  30 * time.Second,
		},
	)
	rawClient := newRetryGRPCClient(t, server)
	client := &retryInjectedClient{WorkerServiceClient: rawClient}
	exec := &retryCountingExecutor{}
	retryDelay := 50 * time.Millisecond
	consumer := &Consumer{
		coordinator: client,
		executor:    exec,
		config: Config{
			WorkerID:           workerID,
			RPCTimeout:         time.Second,
			RetryDelay:         retryDelay,
			LeaseRenewInterval: 10 * time.Millisecond,
			AckRenewInterval:   10 * time.Millisecond,
			MaxExecutionTime:   2 * time.Second,
		},
		busy: new(atomic.Bool),
	}

	j, err := job.New(job.TypeSimulation, "tiny input")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	return &retryEnv{
		ctx:        ctx,
		db:         db,
		jobs:       store,
		client:     client,
		executor:   exec,
		consumer:   consumer,
		workerID:   workerID,
		jobID:      j.ID,
		retryDelay: retryDelay,
	}
}

func retryJobRow(t *testing.T, db *sql.DB, id string) (int, string) {
	t.Helper()

	var (
		attempt int
		state   string
	)
	if err := db.QueryRow(
		"SELECT attempt, state FROM jobs WHERE id = ?",
		id,
	).Scan(&attempt, &state); err != nil {
		t.Fatalf("SELECT attempt, state FROM jobs error = %v", err)
	}
	return attempt, state
}

func retryProtoLeaseRef(lease *pb.JobLease) *pb.LeaseRef {
	return &pb.LeaseRef{
		WorkerId: lease.GetRef().GetWorkerId(),
		Attempt:  lease.GetRef().GetAttempt(),
		Token:    lease.GetRef().GetToken(),
	}
}

func assertRetryNakDelays(
	t *testing.T,
	msg *retryMsg,
	wantCount int,
	wantDelay time.Duration,
) {
	t.Helper()

	delays := msg.observedDelays()
	if len(delays) != wantCount {
		t.Fatalf("NakWithDelay calls = %d, want %d", len(delays), wantCount)
	}
	if wantDelay <= 0 {
		t.Fatal("test configured a non-positive retry delay")
	}
	for i, delay := range delays {
		if delay != wantDelay {
			t.Fatalf("NakWithDelay[%d] delay = %s, want %s", i, delay, wantDelay)
		}
	}
}

func TestRetryPolicyUnavailableDeliveryKeepsJobPending(t *testing.T) {
	env := newRetryEnv(t)
	env.client.unavailable.Store(true)
	msg := newRetryMsg(env.jobID)

	const deliveries = 7
	for i := 0; i < deliveries; i++ {
		if err := env.consumer.handleDelivery(env.ctx, msg); err != nil {
			t.Fatalf("delivery %d error = %v", i+1, err)
		}
	}

	if got := msg.acks.Load(); got != 0 {
		t.Fatalf("DoubleAck calls = %d, want 0", got)
	}
	if got := msg.terms.Load(); got != 0 {
		t.Fatalf("Term calls = %d, want 0", got)
	}
	if got := msg.naks.Load(); got != deliveries {
		t.Fatalf("Nak calls = %d, want %d", got, deliveries)
	}
	assertRetryNakDelays(t, msg, deliveries, env.retryDelay)

	attempt, state := retryJobRow(t, env.db, env.jobID)
	if attempt != 0 {
		t.Fatalf("SQLite attempt = %d, want 0", attempt)
	}
	if state != "pending" {
		t.Fatalf("SQLite state = %q, want pending", state)
	}
	if got := env.executor.calls.Load(); got != 0 {
		t.Fatalf("executor calls = %d, want 0", got)
	}
}

func TestRetryPolicyRecoveryCompletesBeforeAck(t *testing.T) {
	env := newRetryEnv(t)
	msg := newRetryMsg(env.jobID)

	env.client.unavailable.Store(true)
	if err := env.consumer.handleDelivery(env.ctx, msg); err != nil {
		t.Fatalf("unavailable delivery error = %v", err)
	}
	if attempt, state := retryJobRow(t, env.db, env.jobID); attempt != 0 || state != "pending" {
		t.Fatalf("after unavailable delivery: attempt=%d state=%q, want 0/pending", attempt, state)
	}

	msg.onAck = func() {
		msg.ackErr = env.db.QueryRow(
			"SELECT state, attempt FROM jobs WHERE id = ?",
			env.jobID,
		).Scan(&msg.ackState, &msg.ackAttempt)
	}
	env.client.unavailable.Store(false)

	if err := env.consumer.handleDelivery(env.ctx, msg); err != nil {
		t.Fatalf("available delivery error = %v", err)
	}

	if msg.ackErr != nil {
		t.Fatalf("SQLite query during ack error = %v", msg.ackErr)
	}
	if msg.ackState != "completed" || msg.ackAttempt != 1 {
		t.Fatalf(
			"SQLite at ack time: state=%q attempt=%d, want completed/1",
			msg.ackState,
			msg.ackAttempt,
		)
	}
	if got := msg.acks.Load(); got != 1 {
		t.Fatalf("DoubleAck calls = %d, want 1", got)
	}
	if got := msg.naks.Load(); got != 1 {
		t.Fatalf("Nak calls = %d, want 1", got)
	}
	if got := msg.terms.Load(); got != 0 {
		t.Fatalf("Term calls = %d, want 0", got)
	}
	if got := env.executor.calls.Load(); got != 1 {
		t.Fatalf("executor calls = %d, want 1", got)
	}

	attempt, state := retryJobRow(t, env.db, env.jobID)
	if attempt != 1 {
		t.Fatalf("SQLite attempt = %d, want 1", attempt)
	}
	if state != "completed" {
		t.Fatalf("SQLite state = %q, want completed", state)
	}
}

func TestRetryPolicyExpiredLeasesExhaustAttempts(t *testing.T) {
	env := newRetryEnv(t)

	for attempt := 1; attempt <= 3; attempt++ {
		resp, err := env.client.AcquireJob(env.ctx, &pb.AcquireJobRequest{
			JobId:     env.jobID,
			WorkerId:  env.workerID,
			RequestId: fmt.Sprintf("req-%d", attempt),
		})
		if err != nil {
			t.Fatalf("AcquireJob() attempt %d error = %v", attempt, err)
		}
		if resp.GetDecision() != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
			t.Fatalf(
				"AcquireJob() attempt %d decision = %s, want GRANTED",
				attempt,
				resp.GetDecision(),
			)
		}
		if got := resp.GetLease().GetRef().GetAttempt(); got != uint64(attempt) {
			t.Fatalf("lease attempt = %d, want %d", got, attempt)
		}

		if _, err := env.client.StartJob(env.ctx, &pb.StartJobRequest{
			JobId: env.jobID,
			Lease: retryProtoLeaseRef(resp.GetLease()),
		}); err != nil {
			t.Fatalf("StartJob() attempt %d error = %v", attempt, err)
		}

		result, err := env.db.ExecContext(
			env.ctx,
			"UPDATE jobs SET lease_expires_at = ? WHERE id = ?",
			time.Now().Add(-time.Minute).UnixMilli(),
			env.jobID,
		)
		if err != nil {
			t.Fatalf("expire lease attempt %d error = %v", attempt, err)
		}
		if affected, err := result.RowsAffected(); err != nil || affected != 1 {
			t.Fatalf("expire lease attempt %d affected = %d, err = %v", attempt, affected, err)
		}

		reaped, err := env.jobs.ReapExpiredLeases(env.ctx, 3)
		if err != nil {
			t.Fatalf("ReapExpiredLeases() attempt %d error = %v", attempt, err)
		}
		if len(reaped) != 1 || reaped[0].ID != env.jobID {
			t.Fatalf("ReapExpiredLeases() attempt %d = %+v, want the test job", attempt, reaped)
		}

		gotAttempt, gotState := retryJobRow(t, env.db, env.jobID)
		wantState := "pending"
		if attempt == 3 {
			wantState = "failed"
		}
		if gotAttempt != attempt {
			t.Fatalf("attempt %d: SQLite attempt = %d, want %d", attempt, gotAttempt, attempt)
		}
		if gotState != wantState {
			t.Fatalf("attempt %d: SQLite state = %q, want %q", attempt, gotState, wantState)
		}
	}

	attempt, state := retryJobRow(t, env.db, env.jobID)
	if attempt != 3 || state != "failed" {
		t.Fatalf("after three expired leases: attempt=%d state=%q, want 3/failed", attempt, state)
	}
}

func TestRetryPolicyTerminalRedeliveryAcknowledgedWithoutExecution(t *testing.T) {
	tests := []struct {
		name      string
		terminate func(context.Context, *retryEnv, *pb.LeaseRef) error
		wantState string
	}{
		{
			name: "completed",
			terminate: func(ctx context.Context, env *retryEnv, ref *pb.LeaseRef) error {
				_, err := env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
					JobId:  env.jobID,
					Lease:  ref,
					Result: "done",
				})
				return err
			},
			wantState: "completed",
		},
		{
			name: "failed",
			terminate: func(ctx context.Context, env *retryEnv, ref *pb.LeaseRef) error {
				_, err := env.client.FailJob(ctx, &pb.FailJobRequest{
					JobId: env.jobID,
					Lease: ref,
					Error: "boom",
				})
				return err
			},
			wantState: "failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newRetryEnv(t)

			resp, err := env.client.AcquireJob(env.ctx, &pb.AcquireJobRequest{
				JobId:     env.jobID,
				WorkerId:  env.workerID,
				RequestId: "req-terminal",
			})
			if err != nil {
				t.Fatalf("AcquireJob() error = %v", err)
			}
			ref := retryProtoLeaseRef(resp.GetLease())
			if _, err := env.client.StartJob(env.ctx, &pb.StartJobRequest{
				JobId: env.jobID,
				Lease: ref,
			}); err != nil {
				t.Fatalf("StartJob() error = %v", err)
			}
			if err := tt.terminate(env.ctx, env, ref); err != nil {
				t.Fatalf("terminate job error = %v", err)
			}

			attemptBefore, stateBefore := retryJobRow(t, env.db, env.jobID)
			if attemptBefore != 1 || stateBefore != tt.wantState {
				t.Fatalf(
					"before redelivery: attempt=%d state=%q, want 1/%q",
					attemptBefore,
					stateBefore,
					tt.wantState,
				)
			}

			msg := newRetryMsg(env.jobID)
			if err := env.consumer.handleDelivery(env.ctx, msg); err != nil {
				t.Fatalf("terminal redelivery error = %v", err)
			}

			if got := msg.acks.Load(); got != 1 {
				t.Fatalf("DoubleAck calls = %d, want 1", got)
			}
			if got := msg.naks.Load(); got != 0 {
				t.Fatalf("Nak calls = %d, want 0", got)
			}
			if got := msg.terms.Load(); got != 0 {
				t.Fatalf("Term calls = %d, want 0", got)
			}
			if got := env.executor.calls.Load(); got != 0 {
				t.Fatalf("executor calls = %d, want 0", got)
			}

			attemptAfter, stateAfter := retryJobRow(t, env.db, env.jobID)
			if attemptAfter != attemptBefore || stateAfter != stateBefore {
				t.Fatalf(
					"after redelivery: attempt=%d state=%q, want unchanged %d/%q",
					attemptAfter,
					stateAfter,
					attemptBefore,
					stateBefore,
				)
			}
		})
	}
}

func TestRetryPolicyNoAggressiveLoop(t *testing.T) {
	env := newRetryEnv(t)
	env.client.unavailable.Store(true)
	msg := newRetryMsg(env.jobID)

	const deliveries = 7
	totalRPCs := 0
	for i := 0; i < deliveries; i++ {
		before := env.client.acquireCalls.Load()
		if err := env.consumer.handleDelivery(env.ctx, msg); err != nil {
			t.Fatalf("delivery %d error = %v", i+1, err)
		}
		perDelivery := int(env.client.acquireCalls.Load() - before)
		if perDelivery <= 0 || perDelivery > acquireAttempts {
			t.Fatalf(
				"delivery %d AcquireJob RPCs = %d, want between 1 and %d",
				i+1,
				perDelivery,
				acquireAttempts,
			)
		}
		totalRPCs += perDelivery
		if got := msg.naks.Load(); got != int32(i+1) {
			t.Fatalf("after delivery %d Nak calls = %d, want %d", i+1, got, i+1)
		}
		if got := msg.acks.Load(); got != 0 {
			t.Fatalf("after delivery %d DoubleAck calls = %d, want 0", i+1, got)
		}
		if got := msg.terms.Load(); got != 0 {
			t.Fatalf("after delivery %d Term calls = %d, want 0", i+1, got)
		}
	}

	if totalRPCs > deliveries*acquireAttempts {
		t.Fatalf(
			"total AcquireJob RPCs = %d, want <= %d",
			totalRPCs,
			deliveries*acquireAttempts,
		)
	}
	assertRetryNakDelays(t, msg, deliveries, env.retryDelay)
}
