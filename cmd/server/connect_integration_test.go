package main

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/scheduler"
	"github.com/whoAngeel/worker/internal/worker"
)

type testEnv struct {
	client   pb.WorkerServiceClient
	jobs     *job.Store
	registry *worker.Registry
	conn     *grpc.ClientConn
	server   *grpc.Server
	lis      *bufconn.Listener
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	registry := worker.NewRegistry()
	jobs := job.NewStore()
	sched := scheduler.New(jobs, registry, 30*time.Second)

	lis := bufconn.Listen(1024 * 1024)
	srv := grpc.NewServer()
	pb.RegisterWorkerServiceServer(srv, &workerServer{
		registry:  registry,
		scheduler: sched,
		jobs:      jobs,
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

func createPendingJob(t *testing.T, e *testEnv, typ job.Type, createdAt time.Time) job.Job {
	t.Helper()

	j, err := job.New(typ, "input")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	j.CreatedAt = createdAt

	if err := e.jobs.Create(j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	return j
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

func recvAssignment(t *testing.T, stream pb.WorkerService_ConnectClient) *pb.JobAssignment {
	t.Helper()

	msg, err := stream.Recv()
	if err != nil {
		t.Fatalf("Recv() error = %v", err)
	}

	assignment := msg.GetJobAssignment()
	if assignment == nil {
		t.Fatalf("Recv() = %T, want JobAssignment", msg.GetPayload())
	}
	return assignment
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
) {
	t.Helper()

	sendMsg(t, stream, &pb.WorkerMessage{
		WorkerId: workerID,
		Payload: &pb.WorkerMessage_JobProgress{
			JobProgress: &pb.JobProgress{
				JobId:   jobID,
				Percent: percent,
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

func sendJobResultError(
	t *testing.T,
	stream pb.WorkerService_ConnectClient,
	workerID, jobID, reason string,
) {
	t.Helper()

	sendMsg(t, stream, &pb.WorkerMessage{
		WorkerId: workerID,
		Payload: &pb.WorkerMessage_JobResult{
			JobResult: &pb.JobResult{
				JobId:   jobID,
				Outcome: &pb.JobResult_Error{Error: reason},
			},
		},
	})
}

func TestConnectExecutesPendingJobsSequentially(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	base := time.Now()
	created := []job.Job{
		createPendingJob(t, env, job.TypeSimulation, base.Add(0)),
		createPendingJob(t, env, job.TypeSimulation, base.Add(time.Second)),
		createPendingJob(t, env, job.TypeSimulation, base.Add(2*time.Second)),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stream := env.connect(t, ctx)

	for i, want := range created {
		sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
		recvAck(t, stream)
		assignment := recvAssignment(t, stream)

		if assignment.GetJobId() != want.ID {
			t.Fatalf("job %d asignado = %q, want %q", i, assignment.GetJobId(), want.ID)
		}

		sendJobStarted(t, stream, "desktop-01", want.ID)
		sendJobProgress(t, stream, "desktop-01", want.ID, 50)

		// Barrera: el ack garantiza que Start/UpdateProgress ya se procesaron.
		sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_BUSY)
		recvAck(t, stream)

		running, err := env.jobs.Get(want.ID)
		if err != nil {
			t.Fatalf("Get() error = %v", err)
		}
		if running.State != job.StateRunning {
			t.Fatalf("job %d State = %q, want %q", i, running.State, job.StateRunning)
		}
		if running.Progress != 50 {
			t.Errorf("job %d Progress = %d, want 50", i, running.Progress)
		}

		sendJobResultSuccess(t, stream, "desktop-01", want.ID, "done")

		sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_BUSY)
		recvAck(t, stream)

		completed, err := env.jobs.Get(want.ID)
		if err != nil {
			t.Fatalf("Get() error = %v", err)
		}
		if completed.State != job.StateCompleted {
			t.Fatalf("job %d State = %q, want %q", i, completed.State, job.StateCompleted)
		}
		if completed.Progress != 100 {
			t.Errorf("job %d Progress = %d, want 100", i, completed.Progress)
		}
	}

	if got := len(env.jobs.ListPending()); got != 0 {
		t.Errorf("pendientes = %d, want 0", got)
	}
}

func TestConnectResultErrorMarksFailedAndAllowsNext(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	base := time.Now()
	first := createPendingJob(t, env, job.TypeSimulation, base.Add(0))
	second := createPendingJob(t, env, job.TypeSimulation, base.Add(time.Second))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stream := env.connect(t, ctx)

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream)
	assignment := recvAssignment(t, stream)
	if assignment.GetJobId() != first.ID {
		t.Fatalf("asignado = %q, want %q", assignment.GetJobId(), first.ID)
	}

	sendJobStarted(t, stream, "desktop-01", first.ID)
	sendJobResultError(t, stream, "desktop-01", first.ID, "boom")

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_BUSY)
	recvAck(t, stream)

	failed, err := env.jobs.Get(first.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if failed.State != job.StateFailed {
		t.Fatalf("State = %q, want %q", failed.State, job.StateFailed)
	}
	if failed.Error != "boom" {
		t.Errorf("Error = %q, want %q", failed.Error, "boom")
	}
	if failed.FinishedAt.IsZero() {
		t.Error("FinishedAt no se estableció")
	}

	// El fallo libera capacidad: el siguiente job debe poder asignarse.
	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream)
	next := recvAssignment(t, stream)
	if next.GetJobId() != second.ID {
		t.Fatalf("siguiente asignado = %q, want %q", next.GetJobId(), second.ID)
	}
}

func TestConnectRejectsProgressAbove100(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	created := createPendingJob(t, env, job.TypeSimulation, time.Now())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream := env.connect(t, ctx)

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream)
	assignment := recvAssignment(t, stream)
	if assignment.GetJobId() != created.ID {
		t.Fatalf("asignado = %q, want %q", assignment.GetJobId(), created.ID)
	}

	sendJobStarted(t, stream, "desktop-01", created.ID)
	sendJobProgress(t, stream, "desktop-01", created.ID, 101)

	_, err := stream.Recv()
	if err == nil {
		t.Fatal("Recv() error = nil, want error de validación")
	}
	if code := status.Code(err); code != codes.InvalidArgument {
		t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.InvalidArgument, err)
	}

	got, err := env.jobs.Get(created.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.State != job.StateRunning {
		t.Errorf("State = %q, want %q", got.State, job.StateRunning)
	}
	if got.Progress != 0 {
		t.Errorf("Progress = %d, want 0 (evento rechazado no debe aplicarse)", got.Progress)
	}
}

func TestConnectServerStopCancelsSession(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	created := createPendingJob(t, env, job.TypeSimulation, time.Now())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream := env.connect(t, ctx)

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream)
	recvAssignment(t, stream)
	sendJobStarted(t, stream, "desktop-01", created.ID)

	sendHeartbeat(t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_BUSY)
	recvAck(t, stream)

	if running, err := env.jobs.Get(created.ID); err != nil || running.State != job.StateRunning {
		t.Fatalf("job no quedó RUNNING antes de parar el server: state=%v err=%v", running.State, err)
	}

	env.server.Stop()

	if _, err := stream.Recv(); err == nil {
		t.Fatal("Recv() error = nil, want error al cerrarse el servidor")
	}
}

func TestReconnectLeavesRunningJobRunning(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	created := createPendingJob(t, env, job.TypeSimulation, time.Now())

	ctx1, cancel1 := context.WithCancel(context.Background())
	stream1 := env.connect(t, ctx1)

	sendHeartbeat(t, stream1, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream1)
	recvAssignment(t, stream1)
	sendJobStarted(t, stream1, "desktop-01", created.ID)

	sendHeartbeat(t, stream1, "desktop-01", pb.WorkerState_WORKER_STATE_BUSY)
	recvAck(t, stream1)

	if running, err := env.jobs.Get(created.ID); err != nil || running.State != job.StateRunning {
		t.Fatalf("job no quedó RUNNING: state=%v err=%v", running.State, err)
	}

	// Interrumpimos la sesión del cliente.
	cancel1()

	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	stream2 := env.connect(t, ctx2)

	sendHeartbeat(t, stream2, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE)
	recvAck(t, stream2)

	// No hay pendientes: el coordinador no reasigna el job en ejecución.
	if got := len(env.jobs.ListPending()); got != 0 {
		t.Errorf("pendientes = %d, want 0", got)
	}

	after, err := env.jobs.Get(created.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if after.State != job.StateRunning {
		t.Errorf("State tras reconectar = %q, want %q", after.State, job.StateRunning)
	}
	if after.WorkerID != "desktop-01" {
		t.Errorf("WorkerID = %q, want desktop-01", after.WorkerID)
	}
}
