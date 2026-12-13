package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/httpapi"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/outbox"
	"github.com/whoAngeel/worker/internal/storage/sqlite"
	"github.com/whoAngeel/worker/internal/worker"
)

// TestIntegrationAcquireStartRenewComplete ejecuta el ciclo completo del
// contrato contra gRPC y SQLite reales.
func TestIntegrationAcquireStartRenewComplete(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	created := createPendingJob(t, env, job.TypeSimulation, time.Now())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	lease := env.acquireLease(t, created.ID, "desktop-01", "req-1")
	ref := lease.GetRef()

	env.startJob(t, created.ID, lease)

	renewed, err := env.client.RenewLease(ctx, &pb.RenewLeaseRequest{
		JobId: created.ID,
		Lease: ref,
	})
	if err != nil {
		t.Fatalf("RenewLease() error = %v", err)
	}
	if got := renewed.GetLease().GetRef().GetAttempt(); got != ref.GetAttempt() {
		t.Fatalf("attempt renovado = %d, want %d", got, ref.GetAttempt())
	}
	if renewed.GetLease().GetRemainingMs() == 0 {
		t.Fatal("RemainingMs = 0, want > 0")
	}

	if _, err := env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  created.ID,
		Lease:  ref,
		Result: "done",
	}); err != nil {
		t.Fatalf("CompleteJob() error = %v", err)
	}

	got := env.getJob(t, created.ID)
	if got.State != job.StateCompleted {
		t.Errorf("State = %q, want %q", got.State, job.StateCompleted)
	}
	if got.Result != "done" {
		t.Errorf("Result = %q, want %q", got.Result, "done")
	}
	if got.Progress != 100 {
		t.Errorf("Progress = %d, want 100", got.Progress)
	}
}

// TestIntegrationStaleAttempt verifica que un attempt anterior no puede
// renovar un lease ya reemplazado.
func TestIntegrationStaleAttempt(t *testing.T) {
	env, db := newTestEnvWithStorage(t)
	env.register(t, "desktop-01", "simulation")

	created := createPendingJob(t, env, job.TypeSimulation, time.Now())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	lease := env.acquireLease(t, created.ID, "desktop-01", "req-1")
	env.startJob(t, created.ID, lease)

	staleRef := lease.GetRef()

	// Simula un attempt posterior sin esperar a que expire el lease.
	if _, err := db.ExecContext(
		ctx,
		"UPDATE jobs SET attempt = attempt + 1 WHERE id = ?",
		created.ID,
	); err != nil {
		t.Fatalf("UPDATE attempt error = %v", err)
	}

	_, err := env.client.RenewLease(ctx, &pb.RenewLeaseRequest{
		JobId: created.ID,
		Lease: staleRef,
	})
	if err == nil {
		t.Fatal("RenewLease() error = nil, want FailedPrecondition")
	}
	if code := status.Code(err); code != codes.FailedPrecondition {
		t.Fatalf(
			"status.Code(err) = %v, want %v (err=%v)",
			code,
			codes.FailedPrecondition,
			err,
		)
	}
}

// TestIntegrationCompletionRetry verifica la idempotencia del recibo de
// finalización y el rechazo de un resultado diferente.
func TestIntegrationCompletionRetry(t *testing.T) {
	env := newTestEnv(t)
	env.register(t, "desktop-01", "simulation")

	created := createPendingJob(t, env, job.TypeSimulation, time.Now())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	lease := env.acquireLease(t, created.ID, "desktop-01", "req-1")
	env.startJob(t, created.ID, lease)
	ref := lease.GetRef()

	first, err := env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  created.ID,
		Lease:  ref,
		Result: "done",
	})
	if err != nil {
		t.Fatalf("CompleteJob() error = %v", err)
	}

	second, err := env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  created.ID,
		Lease:  ref,
		Result: "done",
	})
	if err != nil {
		t.Fatalf("CompleteJob() reintento error = %v", err)
	}
	if second.GetJobId() != first.GetJobId() {
		t.Errorf(
			"JobId reintento = %q, want %q",
			second.GetJobId(),
			first.GetJobId(),
		)
	}

	_, err = env.client.CompleteJob(ctx, &pb.CompleteJobRequest{
		JobId:  created.ID,
		Lease:  ref,
		Result: "different",
	})
	if err == nil {
		t.Fatal("CompleteJob() conflicto error = nil, want FailedPrecondition")
	}
	if code := status.Code(err); code != codes.FailedPrecondition {
		t.Fatalf(
			"status.Code(err) = %v, want %v (err=%v)",
			code,
			codes.FailedPrecondition,
			err,
		)
	}
}

// TestIntegrationCreateJob verifica que Gin persiste el job en SQLite.
func TestIntegrationCreateJob(t *testing.T) {
	repo := newTestRepository(t)
	router := httpapi.New(repo, worker.NewRegistry(), 30*time.Second)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/jobs",
		strings.NewReader(`{"type":"simulation","input":"demo"}`),
	)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf(
			"status = %d, want %d (body=%s)",
			rec.Code,
			http.StatusAccepted,
			rec.Body.String(),
		)
	}

	var created httpapi.JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if created.ID == "" {
		t.Fatal("ID vacío en la respuesta")
	}

	got, err := repo.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.State != job.StatePending {
		t.Errorf("State = %q, want %q", got.State, job.StatePending)
	}
	if got.Input != "demo" {
		t.Errorf("Input = %q, want %q", got.Input, "demo")
	}
}

// TestIntegrationListJobs verifica que Gin lee los jobs persistidos con un
// orden determinista.
func TestIntegrationListJobs(t *testing.T) {
	repo := newTestRepository(t)
	ctx := context.Background()

	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)

	for i := 0; i < 2; i++ {
		j, err := job.New(job.TypeSimulation, fmt.Sprintf("input-%d", i))
		if err != nil {
			t.Fatalf("job.New() error = %v", err)
		}
		j.CreatedAt = base.Add(time.Duration(i) * time.Second)
		j.UpdatedAt = j.CreatedAt

		if err := repo.Create(ctx, j); err != nil {
			t.Fatalf("Create() error = %v", err)
		}
	}

	router := httpapi.New(repo, worker.NewRegistry(), 30*time.Second)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/jobs", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	var listed []httpapi.JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("len(jobs) = %d, want 2", len(listed))
	}
	if listed[0].Input != "input-0" || listed[1].Input != "input-1" {
		t.Errorf(
			"orden = [%q, %q], want [input-0, input-1]",
			listed[0].Input,
			listed[1].Input,
		)
	}
}

// TestIntegrationCoordinatorRestart verifica que la autorización persiste tras
// cerrar y reabrir SQLite con un repositorio nuevo.
func TestIntegrationCoordinatorRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coordinator.db")
	ctx := context.Background()

	repo, db := openTestRepository(t, path)
	t.Cleanup(func() { _ = db.Close() })

	j, err := job.New(job.TypeSimulation, "input")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	if err := repo.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	acquired, err := repo.AcquireWithLease(
		ctx,
		j.ID,
		"desktop-01",
		"req-1",
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error = %v", err)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	reopened, reopenedDB := openTestRepository(t, path)
	t.Cleanup(func() { _ = reopenedDB.Close() })

	got, err := reopened.Get(ctx, j.ID)
	if err != nil {
		t.Fatalf("Get() tras reapertura error = %v", err)
	}
	if got.State != job.StateAssigned {
		t.Errorf("State = %q, want %q", got.State, job.StateAssigned)
	}
	if got.WorkerID != "desktop-01" {
		t.Errorf("WorkerID = %q, want %q", got.WorkerID, "desktop-01")
	}
	if got.Attempt != acquired.Attempt {
		t.Errorf("Attempt = %d, want %d", got.Attempt, acquired.Attempt)
	}
	if got.LeaseToken != acquired.LeaseToken {
		t.Error("LeaseToken no se conservó tras reabrir")
	}
	if got.LeaseExpiresAt.IsZero() {
		t.Error("LeaseExpiresAt = zero, want conservado")
	}
}

// TestIntegrationReaper verifica que un lease expirado se recupera a pending.
func TestIntegrationReaper(t *testing.T) {
	repo, db := newTestStorage(t)
	ctx := context.Background()

	j, err := job.New(job.TypeSimulation, "input")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	if err := repo.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	acquired, err := repo.AcquireWithLease(
		ctx,
		j.ID,
		"desktop-01",
		"req-1",
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error = %v", err)
	}

	// Fuerza la expiración sin esperar al TTL real.
	if _, err := db.ExecContext(
		ctx,
		"UPDATE jobs SET lease_expires_at = ? WHERE id = ?",
		time.Now().Add(-time.Second).UnixMilli(),
		j.ID,
	); err != nil {
		t.Fatalf("UPDATE lease_expires_at error = %v", err)
	}

	reaped, err := repo.ReapExpiredLeases(ctx, 3)
	if err != nil {
		t.Fatalf("ReapExpiredLeases() error = %v", err)
	}
	if len(reaped) != 1 {
		t.Fatalf("len(reaped) = %d, want 1", len(reaped))
	}
	if reaped[0].State != job.StatePending {
		t.Errorf("State = %q, want %q", reaped[0].State, job.StatePending)
	}

	got, err := repo.Get(ctx, j.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.State != job.StatePending {
		t.Errorf("State persistido = %q, want %q", got.State, job.StatePending)
	}
	if got.Attempt != acquired.Attempt {
		t.Errorf("Attempt = %d, want %d (se conserva)", got.Attempt, acquired.Attempt)
	}
	if got.LeaseToken != "" {
		t.Error("LeaseToken persistido, want vacío")
	}
}

type signalingRepository struct {
	outbox.Repository
	done chan struct{}
}

func (s *signalingRepository) MarkPublished(
	ctx context.Context,
	id string,
) error {
	if err := s.Repository.MarkPublished(ctx, id); err != nil {
		return err
	}

	select {
	case s.done <- struct{}{}:
	default:
	}

	return nil
}

type recordingPublisher struct {
	jobs chan string
}

func (p *recordingPublisher) PublishJob(
	_ context.Context,
	jobID string,
) error {
	p.jobs <- jobID
	return nil
}

// TestIntegrationOutboxRelayPublishesCreatedJob conecta el flujo completo:
// Create persiste job + evento, el relay lo publica y marca published_at.
func TestIntegrationOutboxRelayPublishesCreatedJob(t *testing.T) {
	repo, db := newTestStorage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	j, err := job.New(job.TypeSimulation, "input")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	if err := repo.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	publisher := &recordingPublisher{
		jobs: make(chan string, 1),
	}
	repository := &signalingRepository{
		Repository: sqlite.NewOutboxStore(db),
		done:       make(chan struct{}, 1),
	}

	relay, err := outbox.NewRelay(
		repository,
		publisher,
		outbox.Config{
			PollInterval:   time.Millisecond,
			PublishTimeout: time.Second,
			StorageTimeout: time.Second,
			BatchSize:      10,
			RetryBaseDelay: 2 * time.Second,
			RetryMaxDelay:  60 * time.Second,
		},
	)
	if err != nil {
		t.Fatalf("NewRelay() error = %v", err)
	}

	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)

	go func() { done <- relay.Run(runCtx) }()

	select {
	case jobID := <-publisher.jobs:
		if jobID != j.ID {
			t.Errorf("publicado = %q, want %q", jobID, j.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("el relay no publicó el job")
	}

	select {
	case <-repository.done:
	case <-time.After(2 * time.Second):
		t.Fatal("el relay no confirmó la publicación")
	}

	stop()

	if err := <-done; err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}

	var publishedAt sql.NullInt64
	if err := db.QueryRowContext(
		ctx,
		"SELECT published_at FROM outbox WHERE job_id = ?",
		j.ID,
	).Scan(&publishedAt); err != nil {
		t.Fatalf("SELECT published_at error = %v", err)
	}
	if !publishedAt.Valid {
		t.Error("published_at = NULL, want confirmado")
	}
}

// TestCreateJobWithoutBroker valida que Gin responde 202 sin depender de un
// broker: la publicación queda pendiente en el Outbox.
func TestCreateJobWithoutBroker(t *testing.T) {
	repo, db := newTestStorage(t)
	router := httpapi.New(repo, worker.NewRegistry(), 30*time.Second)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/jobs",
		strings.NewReader(`{"type":"simulation","input":"demo"}`),
	)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf(
			"status = %d, want %d (body=%s)",
			rec.Code,
			http.StatusAccepted,
			rec.Body.String(),
		)
	}

	var created httpapi.JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}

	wantLocation := "/api/v1/jobs/" + created.ID
	if location := rec.Header().Get("Location"); location != wantLocation {
		t.Errorf("Location = %q, want %q", location, wantLocation)
	}

	var publishedAt sql.NullInt64
	if err := db.QueryRowContext(
		context.Background(),
		"SELECT published_at FROM outbox WHERE job_id = ?",
		created.ID,
	).Scan(&publishedAt); err != nil {
		t.Fatalf("SELECT published_at error = %v", err)
	}
	if publishedAt.Valid {
		t.Error("published_at definido, want pendiente (sin broker)")
	}
}
