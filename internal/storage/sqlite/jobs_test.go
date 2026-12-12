package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/whoAngeel/worker/internal/job"
)

func newJobStoreTest(t *testing.T) (*JobStore, *sql.DB) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	db, err := Open(ctx, filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}

	return NewJobStore(db), db
}

func newPendingJob(t *testing.T, createdAtMs int64) job.Job {
	t.Helper()

	j, err := job.New(job.TypeSimulation, "input.pdf")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}

	ts := time.UnixMilli(createdAtMs).UTC()
	j.CreatedAt = ts
	j.UpdatedAt = ts

	return j
}

func TestCreateJob(t *testing.T) {
	store, _ := newJobStoreTest(t)
	ctx := context.Background()

	want := newPendingJob(t, 1_000)

	if err := store.Create(ctx, want); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	got, err := store.Get(ctx, want.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	if got.ID != want.ID || got.Type != want.Type || got.Input != want.Input {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
	if got.State != job.StatePending {
		t.Errorf("State = %q, want %q", got.State, job.StatePending)
	}
	if got.Progress != 0 || got.Attempt != 0 {
		t.Errorf("Progress/Attempt = %d/%d, want 0/0", got.Progress, got.Attempt)
	}
	if !got.CreatedAt.Equal(want.CreatedAt) ||
		!got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Errorf(
			"timestamps = %v/%v, want %v/%v",
			got.CreatedAt, got.UpdatedAt, want.CreatedAt, want.UpdatedAt,
		)
	}
	if !got.LeaseExpiresAt.IsZero() ||
		!got.StartedAt.IsZero() ||
		!got.FinishedAt.IsZero() {
		t.Errorf("campos opcionales deberían ser cero: %+v", got)
	}
	if got.Completion != (job.CompletionReceipt{}) {
		t.Errorf("Completion = %+v, want vacío", got.Completion)
	}
}

func TestCreateDuplicateJob(t *testing.T) {
	store, _ := newJobStoreTest(t)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)

	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("primer Create() error = %v", err)
	}
	if err := store.Create(ctx, j); !errors.Is(err, job.ErrAlreadyExists) {
		t.Fatalf("segundo Create() error = %v, want ErrAlreadyExists", err)
	}
}

func TestCreateInvalidJob(t *testing.T) {
	store, _ := newJobStoreTest(t)
	ctx := context.Background()

	base := job.Job{
		ID:        "job-x",
		Type:      job.TypeSimulation,
		State:     job.StatePending,
		Input:     "in",
		CreatedAt: time.UnixMilli(1_000).UTC(),
		UpdatedAt: time.UnixMilli(1_000).UTC(),
	}

	tests := []struct {
		name   string
		mutate func(*job.Job)
	}{
		{"ID vacío", func(j *job.Job) { j.ID = "" }},
		{"sin input", func(j *job.Job) { j.Input = "  " }},
		{"tipo inválido", func(j *job.Job) { j.Type = job.Type("unknown") }},
		{"estado no pending", func(j *job.Job) { j.State = job.StateRunning }},
		{"progress no cero", func(j *job.Job) { j.Progress = 10 }},
		{"attempt no cero", func(j *job.Job) { j.Attempt = 1 }},
		{"worker asignado", func(j *job.Job) { j.WorkerID = "desktop-01" }},
		{"lease token presente", func(j *job.Job) { j.LeaseToken = "token" }},
		{"request id presente", func(j *job.Job) { j.AcquireRequestID = "req" }},
		{"lease expiry presente", func(j *job.Job) {
			j.LeaseExpiresAt = time.UnixMilli(2_000).UTC()
		}},
		{"result presente", func(j *job.Job) { j.Result = "done" }},
		{"error presente", func(j *job.Job) { j.Error = "boom" }},
		{"recibo presente", func(j *job.Job) {
			j.Completion = job.CompletionReceipt{WorkerID: "w"}
		}},
		{"started presente", func(j *job.Job) {
			j.StartedAt = time.UnixMilli(2_000).UTC()
		}},
		{"finished presente", func(j *job.Job) {
			j.FinishedAt = time.UnixMilli(2_000).UTC()
		}},
		{"created zero", func(j *job.Job) { j.CreatedAt = time.Time{} }},
		{"updated zero", func(j *job.Job) { j.UpdatedAt = time.Time{} }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := base
			tt.mutate(&j)

			if err := store.Create(ctx, j); !errors.Is(err, job.ErrInvalidJob) {
				t.Fatalf("Create() error = %v, want ErrInvalidJob", err)
			}
		})
	}
}

// TestTranslateWriteError valida que el mismo código de SQLite se traduzca
// según la operación en curso.
func TestTranslateWriteError(t *testing.T) {
	store, db := newJobStoreTest(t)
	ctx := context.Background()

	// PK: duplicado.
	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO jobs (id, type, input, created_at, updated_at)
		VALUES (?, 'simulation', 'in', 0, 0)`, j.ID)
	if err == nil {
		t.Fatal("se esperaba violación de PK")
	}
	if got := translateWriteError(writeOpCreate, err); !errors.Is(
		got, job.ErrAlreadyExists,
	) {
		t.Fatalf("PK: got %v, want ErrAlreadyExists", got)
	}

	// UNIQUE parcial: dos jobs activos del mismo worker.
	_, err = db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, input, state, worker_id, attempt,
			lease_token, lease_expires_at, acquire_request_id,
			created_at, updated_at
		) VALUES ('active-1', 'simulation', 'in', 'running', 'desktop-01', 1,
			'token', 1000, 'req', 0, 0)`)
	if err != nil {
		t.Fatalf("insert active-1: %v", err)
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, input, state, worker_id, attempt,
			lease_token, lease_expires_at, acquire_request_id,
			created_at, updated_at
		) VALUES ('active-2', 'simulation', 'in', 'assigned', 'desktop-01', 1,
			'token', 1000, 'req', 0, 0)`)
	if err == nil {
		t.Fatal("se esperaba violación del índice único parcial")
	}
	if got := translateWriteError(writeOpAcquire, err); !errors.Is(
		got, job.ErrWorkerBusy,
	) {
		t.Fatalf("UNIQUE/acquire: got %v, want ErrWorkerBusy", got)
	}

	// CHECK: tipo inválido.
	_, err = db.ExecContext(ctx, `
		INSERT INTO jobs (id, type, input, created_at, updated_at)
		VALUES ('bad', 'unknown', 'in', 0, 0)`)
	if err == nil {
		t.Fatal("se esperaba violación de CHECK")
	}
	if got := translateWriteError(writeOpCreate, err); !errors.Is(
		got, job.ErrInvalidJob,
	) {
		t.Fatalf("CHECK: got %v, want ErrInvalidJob", got)
	}
}

func TestGetMissingJob(t *testing.T) {
	store, _ := newJobStoreTest(t)

	_, err := store.Get(context.Background(), "missing")
	if !errors.Is(err, job.ErrNotFound) {
		t.Fatalf("Get() error = %v, want ErrNotFound", err)
	}
}

func TestListJobs(t *testing.T) {
	store, _ := newJobStoreTest(t)
	ctx := context.Background()

	for _, ms := range []int64{3_000, 1_000, 2_000} {
		if err := store.Create(ctx, newPendingJob(t, ms)); err != nil {
			t.Fatalf("Create() error = %v", err)
		}
	}

	jobs, err := store.List(ctx)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(jobs) != 3 {
		t.Fatalf("len(jobs) = %d, want 3", len(jobs))
	}

	for i, wantMs := range []int64{1_000, 2_000, 3_000} {
		if got := jobs[i].CreatedAt.UnixMilli(); got != wantMs {
			t.Fatalf("jobs[%d].CreatedAt = %d, want %d", i, got, wantMs)
		}
	}
}

func TestListPending(t *testing.T) {
	store, db := newJobStoreTest(t)
	ctx := context.Background()

	first := newPendingJob(t, 1_000)
	second := newPendingJob(t, 2_000)
	for _, j := range []job.Job{first, second} {
		if err := store.Create(ctx, j); err != nil {
			t.Fatalf("Create() error = %v", err)
		}
	}

	// Job terminal insertado directamente: no debe aparecer en ListPending.
	_, err := db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, input, state, progress, result,
			created_at, updated_at, finished_at
		) VALUES ('job-done', 'simulation', 'in', 'completed', 100, 'ok',
			500, 500, 500)`)
	if err != nil {
		t.Fatalf("insert completed: %v", err)
	}

	pending, err := store.ListPending(ctx)
	if err != nil {
		t.Fatalf("ListPending() error = %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("len(pending) = %d, want 2", len(pending))
	}
	if pending[0].ID != first.ID || pending[1].ID != second.ID {
		t.Fatalf("orden = %s,%s, want %s,%s",
			pending[0].ID, pending[1].ID, first.ID, second.ID)
	}
}

// TestScanNullableFields valida el mapeo completo de columnas: lease, recibo de
// finalización y timestamps opcionales.
func TestScanNullableFields(t *testing.T) {
	store, db := newJobStoreTest(t)
	ctx := context.Background()

	_, err := db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, input, state, worker_id, progress, result, error,
			attempt, lease_token, lease_expires_at, acquire_request_id,
			receipt_worker_id, receipt_attempt, receipt_token,
			receipt_outcome, receipt_digest,
			created_at, updated_at, started_at, finished_at
		) VALUES (
			'job-full', 'simulation', 'in', 'running', 'desktop-01', 40,
			'partial', 'warn',
			2, 'lease-token', 5000, 'req-1',
			'desktop-01', 2, 'lease-token', 'completed', 'digest',
			1000, 2000, 1500, 2500
		)`)
	if err != nil {
		t.Fatalf("insert running job: %v", err)
	}

	got, err := store.Get(ctx, "job-full")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	if got.State != job.StateRunning || got.WorkerID != "desktop-01" {
		t.Errorf("State/WorkerID = %q/%q", got.State, got.WorkerID)
	}
	if got.Progress != 40 || got.Result != "partial" || got.Error != "warn" {
		t.Errorf("Progress/Result/Error = %d/%q/%q",
			got.Progress, got.Result, got.Error)
	}
	if got.Attempt != 2 || got.LeaseToken != "lease-token" ||
		got.AcquireRequestID != "req-1" {
		t.Errorf("lease = attempt %d token %q req %q",
			got.Attempt, got.LeaseToken, got.AcquireRequestID)
	}
	if !got.LeaseExpiresAt.Equal(time.UnixMilli(5000).UTC()) {
		t.Errorf("LeaseExpiresAt = %v, want 5000ms", got.LeaseExpiresAt)
	}

	wantReceipt := job.CompletionReceipt{
		WorkerID: "desktop-01",
		Attempt:  2,
		Token:    "lease-token",
		Outcome:  job.StateCompleted,
		Digest:   "digest",
	}
	if got.Completion != wantReceipt {
		t.Errorf("Completion = %+v, want %+v", got.Completion, wantReceipt)
	}

	if !got.CreatedAt.Equal(time.UnixMilli(1000).UTC()) ||
		!got.UpdatedAt.Equal(time.UnixMilli(2000).UTC()) ||
		!got.StartedAt.Equal(time.UnixMilli(1500).UTC()) ||
		!got.FinishedAt.Equal(time.UnixMilli(2500).UTC()) {
		t.Errorf("timestamps = %v/%v/%v/%v",
			got.CreatedAt, got.UpdatedAt, got.StartedAt, got.FinishedAt)
	}
}

// TestJobPersistenceAfterReopen valida que los datos sobreviven a un cierre
// normal y a la reapertura con una conexión y un JobStore nuevos.
func TestJobPersistenceAfterReopen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	path := filepath.Join(t.TempDir(), "persist.db")

	db1, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("primer Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db1.Close() })
	if err := Migrate(ctx, db1); err != nil {
		t.Fatalf("primer Migrate() error = %v", err)
	}

	want := newPendingJob(t, 1_000)
	if err := NewJobStore(db1).Create(ctx, want); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if err := db1.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	db2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("segundo Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db2.Close() })

	if err := Migrate(ctx, db2); err != nil {
		t.Fatalf("segundo Migrate() error = %v", err)
	}

	got, err := NewJobStore(db2).Get(ctx, want.ID)
	if err != nil {
		t.Fatalf("Get() tras reapertura error = %v", err)
	}
	if got.ID != want.ID ||
		got.Type != want.Type ||
		got.Input != want.Input ||
		got.State != job.StatePending {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
	if !got.CreatedAt.Equal(want.CreatedAt) {
		t.Fatalf("CreatedAt = %v, want %v", got.CreatedAt, want.CreatedAt)
	}
}

// TestConcurrentCreateJobs valida que cien escrituras concurrentes se
// serializan correctamente sobre la única conexión.
func TestConcurrentCreateJobs(t *testing.T) {
	store, _ := newJobStoreTest(t)
	ctx := context.Background()

	const total = 100

	jobs := make([]job.Job, total)
	for i := range jobs {
		jobs[i] = newPendingJob(t, int64(i+1))
	}

	g, gctx := errgroup.WithContext(ctx)
	for i := range jobs {
		j := jobs[i]
		g.Go(func() error {
			return store.Create(gctx, j)
		})
	}
	if err := g.Wait(); err != nil {
		t.Fatalf("Create() concurrente error = %v", err)
	}

	got, err := store.List(ctx)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(got) != total {
		t.Fatalf("len(jobs) = %d, want %d", len(got), total)
	}

	seen := make(map[string]struct{}, total)
	for _, j := range got {
		seen[j.ID] = struct{}{}
	}
	for _, j := range jobs {
		if _, ok := seen[j.ID]; !ok {
			t.Fatalf("job %s no persistido", j.ID)
		}
	}
}
