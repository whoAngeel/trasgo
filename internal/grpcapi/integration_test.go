package grpcapi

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
	"github.com/whoAngeel/worker/internal/worker"
)

// newTestClient arranca un servidor gRPC real sobre bufconn (sin abrir un
// puerto TCP) y devuelve un cliente conectado a él.
//
// A diferencia de los tests que llaman a los handlers directamente, este
// helper ejercita el contrato completo: serialización Protobuf, códigos de
// estado gRPC y handlers reales.
func newTestClient(
	t *testing.T,
	service pb.WorkerServiceServer,
) pb.WorkerServiceClient {
	t.Helper()

	listener := bufconn.Listen(1024 * 1024)

	server := grpc.NewServer()

	pb.RegisterWorkerServiceServer(
		server,
		service,
	)

	go func() {
		_ = server.Serve(listener)
	}()

	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})

	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(
			func(
				ctx context.Context,
				_ string,
			) (net.Conn, error) {
				return listener.DialContext(ctx)
			},
		),
		grpc.WithTransportCredentials(
			insecure.NewCredentials(),
		),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient() error: %v", err)
	}

	t.Cleanup(func() {
		_ = conn.Close()
	})

	return pb.NewWorkerServiceClient(conn)
}

// testContext devuelve un contexto con timeout para las llamadas de una prueba.
func testContext(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		5*time.Second,
	)
	t.Cleanup(cancel)

	return ctx
}

// refOf construye una copia de solo lectura de un LeaseRef para enviarla.
func refOf(lease *pb.JobLease) *pb.LeaseRef {
	return &pb.LeaseRef{
		WorkerId: lease.GetRef().GetWorkerId(),
		Attempt:  lease.GetRef().GetAttempt(),
		Token:    lease.GetRef().GetToken(),
	}
}

func wantStatus(t *testing.T, err error, want codes.Code) {
	t.Helper()

	if got := status.Code(err); got != want {
		t.Fatalf(
			"status.Code(err) = %s, want %s (err=%v)",
			got,
			want,
			err,
		)
	}
}

type integrationEnv struct {
	client  pb.WorkerServiceClient
	jobs    *job.Store
	workers *worker.Registry
}

func newIntegrationEnv(t *testing.T) *integrationEnv {
	t.Helper()

	server, jobs, workers := newTestServer(t)

	return &integrationEnv{
		client:  newTestClient(t, server),
		jobs:    jobs,
		workers: workers,
	}
}

// TestIntegrationAcquireStartRenewComplete ejercita el ciclo completo por la
// red en memoria: AcquireJob -> StartJob -> RenewLease -> CompleteJob.
func TestIntegrationAcquireStartRenewComplete(t *testing.T) {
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
	if got := acquired.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
		t.Fatalf("decision = %s, want GRANTED", got)
	}

	lease := acquired.GetLease()
	if lease.GetTtlSeconds() != 30 {
		t.Errorf("TtlSeconds = %d, want 30", lease.GetTtlSeconds())
	}
	if lease.GetRemainingMs() == 0 {
		t.Error("RemainingMs = 0, want > 0")
	}

	started, err := env.client.StartJob(ctx, &pb.StartJobRequest{
		JobId: j.ID,
		Lease: refOf(lease),
	})
	if err != nil {
		t.Fatalf("StartJob() error: %v", err)
	}
	if started.GetJobId() != j.ID {
		t.Errorf("StartJob.JobId = %q, want %q", started.GetJobId(), j.ID)
	}

	renewed, err := env.client.RenewLease(ctx, &pb.RenewLeaseRequest{
		JobId: j.ID,
		Lease: refOf(lease),
	})
	if err != nil {
		t.Fatalf("RenewLease() error: %v", err)
	}
	if renewed.GetLease().GetRef().GetToken() != lease.GetRef().GetToken() {
		t.Error("RenewLease() cambió el token del lease")
	}

	completed, err := env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  j.ID,
		Lease:  refOf(lease),
		Result: "done",
	})
	if err != nil {
		t.Fatalf("CompleteJob() error: %v", err)
	}
	if completed.GetJobId() != j.ID {
		t.Errorf("CompleteJob.JobId = %q, want %q", completed.GetJobId(), j.ID)
	}

	persisted, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != job.StateCompleted {
		t.Errorf("State = %q, want %q", persisted.State, job.StateCompleted)
	}
	if persisted.Progress != 100 {
		t.Errorf("Progress = %d, want 100", persisted.Progress)
	}
	if persisted.Result != "done" {
		t.Errorf("Result = %q, want %q", persisted.Result, "done")
	}
}

func TestIntegrationAcquireIdempotentOverWire(t *testing.T) {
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
			"ExpiresAtUnixMs = %d, want %d (no debe extenderse)",
			secondLease.GetExpiresAtUnixMs(),
			firstLease.GetExpiresAtUnixMs(),
		)
	}
}

func TestIntegrationAcquireRetryLater(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	if _, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-1"),
	); err != nil {
		t.Fatalf("primer AcquireJob() error: %v", err)
	}

	resp, err := env.client.AcquireJob(
		ctx,
		acquireRequest(j.ID, "desktop-01", "req-2"),
	)
	if err != nil {
		t.Fatalf("segundo AcquireJob() error: %v", err)
	}
	if got := resp.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_RETRY_LATER {
		t.Fatalf("decision = %s, want RETRY_LATER", got)
	}
}

func TestIntegrationAcquireAlreadyTerminal(t *testing.T) {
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

func TestIntegrationCompleteIdempotentAndConflicting(t *testing.T) {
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

	first, err := env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  j.ID,
		Lease:  refOf(lease),
		Result: "done",
	})
	if err != nil {
		t.Fatalf("primer CompleteJob() error: %v", err)
	}

	persisted, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	finishedAt := persisted.FinishedAt

	// Repetición exacta: éxito idempotente, sin mover FinishedAt.
	if _, err := env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  j.ID,
		Lease:  refOf(lease),
		Result: "done",
	}); err != nil {
		t.Fatalf("CompleteJob() repetido error: %v", err)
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

	// Resultado distinto para el mismo intento: conflicto.
	_, err = env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  j.ID,
		Lease:  refOf(lease),
		Result: "different",
	})
	wantStatus(t, err, codes.FailedPrecondition)

	if first.GetJobId() != j.ID {
		t.Errorf("CompleteJob.JobId = %q, want %q", first.GetJobId(), j.ID)
	}
}

func TestIntegrationFailJobIdempotent(t *testing.T) {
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

	if _, err := env.client.FailJob(ctx, &pb.FailJobRequest{
		JobId: j.ID,
		Lease: refOf(lease),
		Error: "boom",
	}); err != nil {
		t.Fatalf("FailJob() error: %v", err)
	}

	persisted, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != job.StateFailed {
		t.Errorf("State = %q, want %q", persisted.State, job.StateFailed)
	}
	finishedAt := persisted.FinishedAt

	if _, err := env.client.FailJob(ctx, &pb.FailJobRequest{
		JobId: j.ID,
		Lease: refOf(lease),
		Error: "boom",
	}); err != nil {
		t.Fatalf("FailJob() repetido error: %v", err)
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

	_, err = env.client.FailJob(ctx, &pb.FailJobRequest{
		JobId: j.ID,
		Lease: refOf(lease),
		Error: "different",
	})
	wantStatus(t, err, codes.FailedPrecondition)
}

func TestIntegrationLeaseErrorsOverWire(t *testing.T) {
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

	wrongToken := &pb.LeaseRef{
		WorkerId: lease.GetRef().GetWorkerId(),
		Attempt:  lease.GetRef().GetAttempt(),
		Token:    "wrong-token",
	}

	_, err = env.client.StartJob(ctx, &pb.StartJobRequest{
		JobId: j.ID,
		Lease: wrongToken,
	})
	wantStatus(t, err, codes.PermissionDenied)

	// Un lease mal formado se rechaza como argumento inválido.
	_, err = env.client.StartJob(ctx, &pb.StartJobRequest{
		JobId: j.ID,
	})
	wantStatus(t, err, codes.InvalidArgument)

	_, err = env.client.RenewLease(ctx, &pb.RenewLeaseRequest{
		JobId: j.ID,
		Lease: wrongToken,
	})
	wantStatus(t, err, codes.PermissionDenied)
}

func TestIntegrationNotFoundOverWire(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	lease := &pb.LeaseRef{
		WorkerId: "desktop-01",
		Attempt:  1,
		Token:    "token",
	}

	_, err := env.client.StartJob(ctx, &pb.StartJobRequest{
		JobId: "missing",
		Lease: lease,
	})
	wantStatus(t, err, codes.NotFound)

	_, err = env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  "missing",
		Lease:  lease,
		Result: "done",
	})
	wantStatus(t, err, codes.NotFound)

	_, err = env.client.RenewLease(ctx, &pb.RenewLeaseRequest{
		JobId: "missing",
		Lease: lease,
	})
	wantStatus(t, err, codes.NotFound)
}

func TestIntegrationAcquireRejectsUnregisteredAndIncompatible(t *testing.T) {
	t.Run("worker no registrado", func(t *testing.T) {
		env := newIntegrationEnv(t)
		ctx := testContext(t)

		j := createTestJob(t, env.jobs, job.TypeSimulation)

		_, err := env.client.AcquireJob(
			ctx,
			acquireRequest(j.ID, "ghost", "req-1"),
		)
		wantStatus(t, err, codes.FailedPrecondition)
	})

	t.Run("tipo de job incompatible", func(t *testing.T) {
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
	})
}

func TestIntegrationAcquireInvalidArguments(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	_, err := env.client.AcquireJob(
		ctx,
		acquireRequest("", "desktop-01", "req-1"),
	)
	wantStatus(t, err, codes.InvalidArgument)
}
