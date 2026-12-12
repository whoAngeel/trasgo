package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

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

func TestJobStoreCreateAndGet(t *testing.T) {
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

func TestJobStoreCreateDuplicate(t *testing.T) {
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

func TestJobStoreCreateInvalid(t *testing.T) {
	store, _ := newJobStoreTest(t)
	ctx := context.Background()

	tests := []struct {
		name string
		j    job.Job
	}{
		{
			name: "ID vacío",
			j: job.Job{
				Type:  job.TypeSimulation,
				State: job.StatePending,
				Input: "in",
			},
		},
		{
			name: "estado no pending",
			j: job.Job{
				ID:    "job-x",
				Type:  job.TypeSimulation,
				State: job.StateRunning,
				Input: "in",
			},
		},
		{
			name: "tipo inválido (CHECK)",
			j: job.Job{
				ID:    "job-y",
				Type:  job.Type("unknown"),
				State: job.StatePending,
				Input: "in",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := store.Create(ctx, tt.j)
			if !errors.Is(err, job.ErrInvalidJob) {
				t.Fatalf("Create() error = %v, want ErrInvalidJob", err)
			}
		})
	}
}

func TestJobStoreGetNotFound(t *testing.T) {
	store, _ := newJobStoreTest(t)

	_, err := store.Get(context.Background(), "missing")
	if !errors.Is(err, job.ErrNotFound) {
		t.Fatalf("Get() error = %v, want ErrNotFound", err)
	}
}

func TestJobStoreListOrdering(t *testing.T) {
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

func TestJobStoreListPending(t *testing.T) {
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

// TestJobStoreScanNullableFields valida el mapeo completo de columnas:
// lease, recibo de finalización y timestamps opcionales.
func TestJobStoreScanNullableFields(t *testing.T) {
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
