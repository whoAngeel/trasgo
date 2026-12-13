package main

import (
	"context"
	"database/sql"
	"net"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/grpcapi"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/storage/sqlite"
	"github.com/whoAngeel/worker/internal/worker"
)

const testStorageTimeout = 10 * time.Second

type testEnv struct {
	client   pb.WorkerServiceClient
	jobs     job.Repository
	db       *sql.DB
	registry *worker.Registry
	conn     *grpc.ClientConn
	server   *grpc.Server
	lis      *bufconn.Listener
}

// openTestRepository abre SQLite en path, aplica migraciones y devuelve el
// repositorio junto con la conexión (necesaria para cerrar o reabrir).
func openTestRepository(
	t *testing.T,
	path string,
) (job.Repository, *sql.DB) {
	t.Helper()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		testStorageTimeout,
	)
	defer cancel()

	db, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatalf("sqlite.Open() error = %v", err)
	}

	if err := sqlite.Migrate(ctx, db); err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.Migrate() error = %v", err)
	}

	return sqlite.NewJobStore(db), db
}

func newTestStorage(t *testing.T) (job.Repository, *sql.DB) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "coordinator.db")
	repo, db := openTestRepository(t, path)
	t.Cleanup(func() { _ = db.Close() })

	return repo, db
}

func newTestRepository(t *testing.T) job.Repository {
	t.Helper()

	repo, _ := newTestStorage(t)
	return repo
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	env, _ := newTestEnvWithStorage(t)
	return env
}

func newTestEnvWithStorage(t *testing.T) (*testEnv, *sql.DB) {
	t.Helper()

	repo, db := newTestStorage(t)
	env := newTestEnvWithRepository(t, repo)
	env.db = db

	return env, db
}

func newTestEnvWithRepository(
	t *testing.T,
	jobs job.Repository,
) *testEnv {
	t.Helper()

	registry := worker.NewRegistry()

	api := grpcapi.New(jobs, registry, grpcapi.Config{
		WorkerTTL: 30 * time.Second,
		LeaseTTL:  30 * time.Second,
	})

	lis := bufconn.Listen(1024 * 1024)
	srv := grpc.NewServer()
	pb.RegisterWorkerServiceServer(srv, &workerServer{
		Server:   api,
		registry: registry,
	})

	go func() { _ = srv.Serve(lis) }()

	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return lis.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient() error = %v", err)
	}

	env := &testEnv{
		client:   pb.NewWorkerServiceClient(conn),
		jobs:     jobs,
		registry: registry,
		conn:     conn,
		server:   srv,
		lis:      lis,
	}

	t.Cleanup(func() {
		_ = conn.Close()
		srv.Stop()
		_ = lis.Close()
	})

	return env
}

func (e *testEnv) register(t *testing.T, id string, caps ...string) {
	t.Helper()

	_, err := e.client.RegisterWorker(context.Background(), &pb.RegisterWorkerRequest{
		WorkerId:     id,
		State:        pb.WorkerState_WORKER_STATE_IDLE,
		Capabilities: caps,
	})
	if err != nil {
		t.Fatalf("RegisterWorker() error = %v", err)
	}
}

func (e *testEnv) connect(t *testing.T, ctx context.Context) pb.WorkerService_ConnectClient {
	t.Helper()

	stream, err := e.client.Connect(ctx)
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	return stream
}

func (e *testEnv) getJob(t *testing.T, id string) job.Job {
	t.Helper()

	j, err := e.jobs.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("Get(%s) error = %v", id, err)
	}
	return j
}

func createPendingJob(t *testing.T, e *testEnv, typ job.Type, createdAt time.Time) job.Job {
	t.Helper()

	j, err := job.New(typ, "input")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	j.CreatedAt = createdAt
	j.UpdatedAt = createdAt

	if err := e.jobs.Create(context.Background(), j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	return j
}

// acquireLease reserva el job mediante el RPC unary y devuelve el lease
// concedido.
func (e *testEnv) acquireLease(
	t *testing.T,
	jobID, workerID, requestID string,
) *pb.JobLease {
	t.Helper()

	resp, err := e.client.AcquireJob(context.Background(), &pb.AcquireJobRequest{
		JobId:     jobID,
		WorkerId:  workerID,
		RequestId: requestID,
	})
	if err != nil {
		t.Fatalf("AcquireJob() error = %v", err)
	}
	if resp.GetDecision() != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
		t.Fatalf("AcquireJob() decision = %v, want GRANTED", resp.GetDecision())
	}
	return resp.GetLease()
}

func (e *testEnv) startJob(t *testing.T, jobID string, lease *pb.JobLease) {
	t.Helper()

	ref := lease.GetRef()
	_, err := e.client.StartJob(context.Background(), &pb.StartJobRequest{
		JobId: jobID,
		Lease: &pb.LeaseRef{
			WorkerId: ref.GetWorkerId(),
			Attempt:  ref.GetAttempt(),
			Token:    ref.GetToken(),
		},
	})
	if err != nil {
		t.Fatalf("StartJob() error = %v", err)
	}
}

func sendMsg(t *testing.T, stream pb.WorkerService_ConnectClient, msg *pb.WorkerMessage) {
	t.Helper()

	if err := stream.Send(msg); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
}

func sendHeartbeat(
	t *testing.T,
	stream pb.WorkerService_ConnectClient,
	workerID string,
	state pb.WorkerState,
) {
	t.Helper()

	sendMsg(t, stream, &pb.WorkerMessage{
		WorkerId: workerID,
		Payload: &pb.WorkerMessage_Heartbeat{
			Heartbeat: &pb.HeartbeatRequest{
				WorkerId: workerID,
				State:    state,
			},
		},
	})
}

func recvAck(t *testing.T, stream pb.WorkerService_ConnectClient) {
	t.Helper()

	msg, err := stream.Recv()
	if err != nil {
		t.Fatalf("Recv() error = %v", err)
	}
	if msg.GetHeartbeatAck() == nil {
		t.Fatalf("Recv() = %T, want HeartbeatAck", msg.GetPayload())
	}
}

func sendJobStarted(t *testing.T, stream pb.WorkerService_ConnectClient, workerID, jobID string) {
	t.Helper()

	sendMsg(t, stream, &pb.WorkerMessage{
		WorkerId: workerID,
		Payload: &pb.WorkerMessage_JobStarted{
			JobStarted: &pb.JobStarted{JobId: jobID},
		},
	})
}

func sendJobProgress(
	t *testing.T,
	stream pb.WorkerService_ConnectClient,
	workerID, jobID string,
	percent uint32,
	lease *pb.LeaseRef,
) {
	t.Helper()

	sendMsg(t, stream, &pb.WorkerMessage{
		WorkerId: workerID,
		Payload: &pb.WorkerMessage_JobProgress{
			JobProgress: &pb.JobProgress{
				JobId:   jobID,
				Percent: percent,
				Lease:   lease,
			},
		},
	})
}

func sendJobResultSuccess(
	t *testing.T,
	stream pb.WorkerService_ConnectClient,
	workerID, jobID, result string,
) {
	t.Helper()

	sendMsg(t, stream, &pb.WorkerMessage{
		WorkerId: workerID,
		Payload: &pb.WorkerMessage_JobResult{
			JobResult: &pb.JobResult{
				JobId:   jobID,
				Outcome: &pb.JobResult_Result{Result: result},
			},
		},
	})
}

// TestConnectHeartbeatAckDoesNotDistributeJobs verifica que el stream ya no
// entrega trabajos: el heartbeat solo actualiza el Registry y responde su ACK.
func TestConnectHeartbeatAckDoesNotDistributeJobs(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	pending := createPendingJob(t, env, job.TypeSimulation, time.Now())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream := env.connect(t, ctx)

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream)

	got := env.getJob(t, pending.ID)
	if got.State != job.StatePending {
		t.Errorf("State = %q, want %q (el stream no debe asignar)", got.State, job.StatePending)
	}
	if got.WorkerID != "" {
		t.Errorf("WorkerID = %q, want vacío (el stream no debe asignar)", got.WorkerID)
	}
}

func TestConnectRejectsLegacyJobStarted(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream := env.connect(t, ctx)

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream)

	sendJobStarted(t, stream, "desktop-01", "any-job")

	_, err := stream.Recv()
	if err == nil {
		t.Fatal("Recv() error = nil, want FailedPrecondition")
	}
	if code := status.Code(err); code != codes.FailedPrecondition {
		t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.FailedPrecondition, err)
	}
}

func TestConnectRejectsLegacyJobResult(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream := env.connect(t, ctx)

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream)

	sendJobResultSuccess(t, stream, "desktop-01", "any-job", "done")

	_, err := stream.Recv()
	if err == nil {
		t.Fatal("Recv() error = nil, want FailedPrecondition")
	}
	if code := status.Code(err); code != codes.FailedPrecondition {
		t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.FailedPrecondition, err)
	}
}

// TestConnectProgressWithoutLeaseRejected verifica que el progreso exige un
// lease: no queda una ruta alternativa usando solo worker_id.
func TestConnectProgressWithoutLeaseRejected(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	created := createPendingJob(t, env, job.TypeSimulation, time.Now())
	lease := env.acquireLease(t, created.ID, "desktop-01", "req-1")
	env.startJob(t, created.ID, lease)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream := env.connect(t, ctx)

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_BUSY)
	recvAck(t, stream)

	sendJobProgress(t, stream, "desktop-01", created.ID, 50, nil)

	_, err := stream.Recv()
	if err == nil {
		t.Fatal("Recv() error = nil, want InvalidArgument")
	}
	if code := status.Code(err); code != codes.InvalidArgument {
		t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.InvalidArgument, err)
	}

	got := env.getJob(t, created.ID)
	if got.Progress != 0 {
		t.Errorf("Progress = %d, want 0 (evento sin lease no debe aplicarse)", got.Progress)
	}
}

// TestConnectProgressWithLeaseUpdates verifica que el progreso válido se aplica
// a través de UpdateProgressWithLease.
func TestConnectProgressWithLeaseUpdates(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	created := createPendingJob(t, env, job.TypeSimulation, time.Now())
	lease := env.acquireLease(t, created.ID, "desktop-01", "req-1")
	env.startJob(t, created.ID, lease)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream := env.connect(t, ctx)

	ref := &pb.LeaseRef{
		WorkerId: lease.GetRef().GetWorkerId(),
		Attempt:  lease.GetRef().GetAttempt(),
		Token:    lease.GetRef().GetToken(),
	}

	sendJobProgress(t, stream, "desktop-01", created.ID, 40, ref)

	// Barrera: el ACK garantiza que UpdateProgressWithLease ya se procesó.
	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_BUSY)
	recvAck(t, stream)

	got := env.getJob(t, created.ID)
	if got.State != job.StateRunning {
		t.Errorf("State = %q, want %q", got.State, job.StateRunning)
	}
	if got.Progress != 40 {
		t.Errorf("Progress = %d, want 40", got.Progress)
	}
}

func TestConnectServerStopCancelsSession(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream := env.connect(t, ctx)

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream)

	env.server.Stop()

	if _, err := stream.Recv(); err == nil {
		t.Fatal("Recv() error = nil, want error al cerrarse el servidor")
	}
}

// TestStopGRPCForcesStopWithOpenStream verifica que el apagado no espera
// indefinidamente a un stream bidireccional abierto: agotado el plazo se
// fuerza Stop y la sesión se cancela.
func TestStopGRPCForcesStopWithOpenStream(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	stream, err := env.client.Connect(context.Background())
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream)

	ctx, cancel := context.WithTimeout(
		context.Background(),
		100*time.Millisecond,
	)
	defer cancel()

	done := make(chan struct{})

	go func() {
		stopGRPC(ctx, env.server)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stopGRPC no terminó dentro del plazo")
	}

	if _, err := stream.Recv(); err == nil {
		t.Fatal("Recv() error = nil, want stream cancelado por Stop")
	}
}
