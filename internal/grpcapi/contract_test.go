package grpcapi

import (
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

func TestAcquireJobRegisteredWorker(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	resp, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}
	if got := resp.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
		t.Fatalf("decision = %s, want GRANTED", got)
	}
	if resp.GetAssignment().GetJobId() != j.ID {
		t.Errorf(
			"JobId = %q, want %q",
			resp.GetAssignment().GetJobId(),
			j.ID,
		)
	}
	if resp.GetLease().GetRef().GetToken() == "" {
		t.Error("Token vacío")
	}
}

func TestAcquireJobUnknownWorker(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	j := createTestJob(t, env.jobs, job.TypeSimulation)

	_, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "ghost", "req-1"),
	)
	wantStatus(t, err, codes.FailedPrecondition)
}

func TestAcquireJobPausedWorker(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StatePaused, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	resp, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}
	if got := resp.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_RETRY_LATER {
		t.Fatalf("decision = %s, want RETRY_LATER", got)
	}
}

func TestAcquireJobIncompatibleWorker(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "ocr",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	resp, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}
	if got := resp.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_RETRY_LATER {
		t.Fatalf("decision = %s, want RETRY_LATER", got)
	}
}

func TestAcquireJobDuplicateRequest(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	first, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("primer AcquireJob() error: %v", err)
	}

	second, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("segundo AcquireJob() error: %v", err)
	}

	if got := second.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
		t.Fatalf("decision = %s, want GRANTED", got)
	}

	firstLease := first.GetLease()
	secondLease := second.GetLease()

	if secondLease.GetRef().GetToken() != firstLease.GetRef().GetToken() {
		t.Errorf(
			"Token = %q, want %q",
			secondLease.GetRef().GetToken(),
			firstLease.GetRef().GetToken(),
		)
	}
	if secondLease.GetRef().GetAttempt() != firstLease.GetRef().GetAttempt() {
		t.Errorf(
			"Attempt = %d, want %d",
			secondLease.GetRef().GetAttempt(),
			firstLease.GetRef().GetAttempt(),
		)
	}
	if secondLease.GetExpiresAtUnixMs() != firstLease.GetExpiresAtUnixMs() {
		t.Errorf(
			"ExpiresAtUnixMs = %d, want %d",
			secondLease.GetExpiresAtUnixMs(),
			firstLease.GetExpiresAtUnixMs(),
		)
	}
}

// TestAcquireJobBusyWorkerRetry verifica que un worker BUSY que reintenta su
// adquisición recupera el lease existente en lugar de recibir RETRY_LATER.
func TestAcquireJobBusyWorkerRetry(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateBusy, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	first, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("primer AcquireJob() error: %v", err)
	}
	if got := first.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
		t.Fatalf("primer decision = %s, want GRANTED", got)
	}

	second, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("segundo AcquireJob() error: %v", err)
	}
	if got := second.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
		t.Fatalf("segundo decision = %s, want GRANTED", got)
	}
	if second.GetLease().GetRef().GetToken() != first.GetLease().GetRef().GetToken() {
		t.Error("el retry de un worker BUSY no recuperó el lease existente")
	}
}

func TestAcquireJobTerminal(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	acquired, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}
	lease := acquired.GetLease()

	if _, err := env.client.StartJob(ctx, &pb.StartJobRequest{
		JobId: j.ID,
		Lease: refOf(lease),
	}); err != nil {
		t.Fatalf("StartJob() error: %v", err)
	}
	if _, err := env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  j.ID,
		Lease:  refOf(lease),
		Result: "done",
	}); err != nil {
		t.Fatalf("CompleteJob() error: %v", err)
	}

	resp, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-2"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() terminal error: %v", err)
	}
	if got := resp.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_ALREADY_TERMINAL {
		t.Fatalf("decision = %s, want ALREADY_TERMINAL", got)
	}
}

// TestAcquireJobTerminalBeatsWorkerAvailability fija el orden: un job terminal
// se responde ALREADY_TERMINAL aunque el worker esté pausado u offline.
func TestAcquireJobTerminalBeatsWorkerAvailability(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StatePaused, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	acquired, err := env.jobs.AcquireWithLease(
		j.ID,
		"desktop-99",
		"req-1",
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error: %v", err)
	}

	ref := job.LeaseRef{
		WorkerID: acquired.WorkerID,
		Attempt:  acquired.Attempt,
		Token:    acquired.LeaseToken,
	}
	if _, err := env.jobs.StartWithLease(j.ID, ref); err != nil {
		t.Fatalf("StartWithLease() error: %v", err)
	}
	if _, err := env.jobs.CompleteWithLease(j.ID, ref, "done"); err != nil {
		t.Fatalf("CompleteWithLease() error: %v", err)
	}

	resp, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-2"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}
	if got := resp.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_ALREADY_TERMINAL {
		t.Fatalf("decision = %s, want ALREADY_TERMINAL", got)
	}
}

func TestAcquireJobInvalidRequest(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	_, err := env.client.AcquireJob(
		ctx,
		acquireRequest("", "desktop-01", "req-1"),
	)
	wantStatus(t, err, codes.InvalidArgument)
}

// TestRenewLeaseValid siembra un lease con TTL corto y renueva con el TTL del
// coordinador para observar un vencimiento nuevo sin esperas reales.
func TestRenewLeaseValid(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	seeded, err := env.jobs.AcquireWithLease(
		j.ID,
		"desktop-01",
		"req-1",
		5*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error: %v", err)
	}

	ref := &pb.LeaseRef{
		WorkerId: seeded.WorkerID,
		Attempt:  seeded.Attempt,
		Token:    seeded.LeaseToken,
	}

	resp, err := env.client.RenewLease(ctx, &pb.RenewLeaseRequest{
		JobId: j.ID,
		Lease: ref,
	})
	if err != nil {
		t.Fatalf("RenewLease() error: %v", err)
	}

	renewed := resp.GetLease()
	if renewed.GetExpiresAtUnixMs() <= seeded.LeaseExpiresAt.UnixMilli() {
		t.Errorf(
			"ExpiresAtUnixMs = %d, want > %d (vencimiento nuevo)",
			renewed.GetExpiresAtUnixMs(),
			seeded.LeaseExpiresAt.UnixMilli(),
		)
	}
	if renewed.GetRef().GetToken() != seeded.LeaseToken {
		t.Errorf(
			"Token = %q, want %q",
			renewed.GetRef().GetToken(),
			seeded.LeaseToken,
		)
	}
	if renewed.GetTtlSeconds() != 30 {
		t.Errorf("TtlSeconds = %d, want 30", renewed.GetTtlSeconds())
	}

	persisted, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.LeaseExpiresAt.UnixMilli() != renewed.GetExpiresAtUnixMs() {
		t.Errorf(
			"LeaseExpiresAt = %d, want %d",
			persisted.LeaseExpiresAt.UnixMilli(),
			renewed.GetExpiresAtUnixMs(),
		)
	}
}

func TestStartJobDuplicate(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	acquired, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}
	ref := refOf(acquired.GetLease())

	if _, err := env.client.StartJob(ctx, &pb.StartJobRequest{
		JobId: j.ID,
		Lease: ref,
	}); err != nil {
		t.Fatalf("primer StartJob() error: %v", err)
	}

	persisted, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	startedAt := persisted.StartedAt

	if _, err := env.client.StartJob(ctx, &pb.StartJobRequest{
		JobId: j.ID,
		Lease: refOf(acquired.GetLease()),
	}); err != nil {
		t.Fatalf("segundo StartJob() error: %v", err)
	}

	repeated, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if repeated.State != job.StateRunning {
		t.Errorf("State = %q, want %q", repeated.State, job.StateRunning)
	}
	if !repeated.StartedAt.Equal(startedAt) {
		t.Errorf(
			"StartedAt = %v, want %v (no debe cambiar)",
			repeated.StartedAt,
			startedAt,
		)
	}
}

func TestCompleteJobDuplicate(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	acquired, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}
	ref := refOf(acquired.GetLease())

	if _, err := env.client.StartJob(ctx, &pb.StartJobRequest{
		JobId: j.ID,
		Lease: ref,
	}); err != nil {
		t.Fatalf("StartJob() error: %v", err)
	}
	if _, err := env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  j.ID,
		Lease:  ref,
		Result: "done",
	}); err != nil {
		t.Fatalf("primer CompleteJob() error: %v", err)
	}

	persisted, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	finishedAt := persisted.FinishedAt

	if _, err := env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  j.ID,
		Lease:  refOf(acquired.GetLease()),
		Result: "done",
	}); err != nil {
		t.Fatalf("segundo CompleteJob() error: %v", err)
	}

	repeated, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if !repeated.FinishedAt.Equal(finishedAt) {
		t.Errorf(
			"FinishedAt = %v, want %v (no debe cambiar)",
			repeated.FinishedAt,
			finishedAt,
		)
	}
}

// TestCompleteJobStaleAttempt provoca un intento anterior sin esperas reales:
// el primer lease se emite con TTL de 1ns, se reapea, y se readquiere como
// Attempt 2. Completar con el lease del Attempt 1 debe rechazarse.
func TestCompleteJobStaleAttempt(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	first, err := env.jobs.AcquireWithLease(
		j.ID,
		"desktop-01",
		"req-1",
		time.Nanosecond,
	)
	if err != nil {
		t.Fatalf("primer AcquireWithLease() error: %v", err)
	}

	reaped := env.jobs.ReapExpiredLeases(3)
	if len(reaped) != 1 {
		t.Fatalf("len(reaped) = %d, want 1", len(reaped))
	}

	second, err := env.jobs.AcquireWithLease(
		j.ID,
		"desktop-01",
		"req-2",
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("segundo AcquireWithLease() error: %v", err)
	}
	if second.Attempt != first.Attempt+1 {
		t.Fatalf(
			"Attempt = %d, want %d",
			second.Attempt,
			first.Attempt+1,
		)
	}

	secondRef := &pb.LeaseRef{
		WorkerId: second.WorkerID,
		Attempt:  second.Attempt,
		Token:    second.LeaseToken,
	}
	if _, err := env.client.StartJob(ctx, &pb.StartJobRequest{
		JobId: j.ID,
		Lease: secondRef,
	}); err != nil {
		t.Fatalf("StartJob() segundo intento error: %v", err)
	}

	staleRef := &pb.LeaseRef{
		WorkerId: first.WorkerID,
		Attempt:  first.Attempt,
		Token:    first.LeaseToken,
	}
	_, err = env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  j.ID,
		Lease:  staleRef,
		Result: "stale-result",
	})
	wantStatus(t, err, codes.FailedPrecondition)

	persisted, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != job.StateRunning {
		t.Errorf("State = %q, want %q", persisted.State, job.StateRunning)
	}
	if persisted.Attempt != second.Attempt {
		t.Errorf(
			"Attempt = %d, want %d",
			persisted.Attempt,
			second.Attempt,
		)
	}
}

// TestHeartbeatDoesNotDispatch verifica que el heartbeat solo responde su ACK
// y no encola un JobAssignment (scheduler anterior desactivado).
func TestHeartbeatDoesNotDispatch(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	stream, err := env.client.Connect(ctx)
	if err != nil {
		t.Fatalf("Connect() error: %v", err)
	}

	sendStreamHeartbeat(
		t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE,
	)
	recvStreamAck(t, stream)

	// Si el scheduler anterior siguiera activo, el JobAssignment se habría
	// encolado tras el primer ACK y este segundo Recv lo recibiría.
	sendStreamHeartbeat(
		t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE,
	)
	recvStreamAck(t, stream)

	persisted, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != job.StatePending {
		t.Errorf("State = %q, want %q", persisted.State, job.StatePending)
	}
	if persisted.WorkerID != "" {
		t.Errorf("WorkerID = %q, want vacío (no debe asignarse)", persisted.WorkerID)
	}
}

func sendStreamHeartbeat(
	t *testing.T,
	stream pb.WorkerService_ConnectClient,
	workerID string,
	state pb.WorkerState,
) {
	t.Helper()

	err := stream.Send(&pb.WorkerMessage{
		WorkerId: workerID,
		Payload: &pb.WorkerMessage_Heartbeat{
			Heartbeat: &pb.HeartbeatRequest{
				WorkerId: workerID,
				State:    state,
			},
		},
	})
	if err != nil {
		t.Fatalf("Send() error: %v", err)
	}
}

func recvStreamAck(
	t *testing.T,
	stream pb.WorkerService_ConnectClient,
) {
	t.Helper()

	msg, err := stream.Recv()
	if err != nil {
		t.Fatalf("Recv() error: %v", err)
	}
	if msg.GetHeartbeatAck() == nil {
		t.Fatalf(
			"Recv() = %T, want HeartbeatAck (no debe llegar JobAssignment)",
			msg.GetPayload(),
		)
	}
}
