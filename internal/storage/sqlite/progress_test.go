package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/job"
)

// mustRunningJob crea, adquiere e inicia un job. Devuelve el job y el lease
// vigente con el que fue iniciado.
func mustRunningJob(
	t *testing.T,
	store *JobStore,
	ctx context.Context,
) (job.Job, job.LeaseRef) {
	t.Helper()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)
	if _, err := store.StartWithLease(ctx, j.ID, ref); err != nil {
		t.Fatalf("StartWithLease() error = %v", err)
	}

	return j, ref
}

func TestUpdateProgressWithLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	later := now.Add(2 * time.Second)
	store.now = func() time.Time { return later }

	updated, err := store.UpdateProgressWithLease(ctx, j.ID, ref, 40)
	if err != nil {
		t.Fatalf("UpdateProgressWithLease() error = %v", err)
	}
	if updated.Progress != 40 {
		t.Errorf("Progress = %d, want 40", updated.Progress)
	}
	if !updated.UpdatedAt.Equal(later) {
		t.Errorf("UpdatedAt = %v, want %v", updated.UpdatedAt, later)
	}

	persisted, err := store.Get(ctx, j.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if persisted.Progress != 40 {
		t.Errorf("Progress persistido = %d, want 40", persisted.Progress)
	}
}

func TestUpdateProgressSameValueDoesNotWrite(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	later := now.Add(2 * time.Second)
	store.now = func() time.Time { return later }

	first, err := store.UpdateProgressWithLease(ctx, j.ID, ref, 40)
	if err != nil {
		t.Fatalf("primer UpdateProgressWithLease() error = %v", err)
	}

	evenLater := later.Add(5 * time.Second)
	store.now = func() time.Time { return evenLater }

	same, err := store.UpdateProgressWithLease(ctx, j.ID, ref, 40)
	if err != nil {
		t.Fatalf("segundo UpdateProgressWithLease() error = %v", err)
	}
	if !same.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatalf(
			"UpdatedAt cambió con el mismo progreso: %v -> %v",
			first.UpdatedAt, same.UpdatedAt,
		)
	}
}

func TestUpdateProgressRejectsRegression(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	later := now.Add(2 * time.Second)
	store.now = func() time.Time { return later }

	if _, err := store.UpdateProgressWithLease(
		ctx, j.ID, ref, 50,
	); err != nil {
		t.Fatalf("UpdateProgressWithLease(50) error = %v", err)
	}

	_, err := store.UpdateProgressWithLease(ctx, j.ID, ref, 40)
	if !errors.Is(err, job.ErrInvalidProgress) {
		t.Fatalf("error = %v, want ErrInvalidProgress", err)
	}
}

func TestUpdateProgressRejectsInvalidLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	later := now.Add(2 * time.Second)
	store.now = func() time.Time { return later }

	wrongToken := ref
	wrongToken.Token = "wrong-token"

	wrongWorker := ref
	wrongWorker.WorkerID = "other-worker"

	if _, err := store.UpdateProgressWithLease(
		ctx, j.ID, wrongToken, 10,
	); !errors.Is(err, job.ErrLeaseMismatch) {
		t.Fatalf("token: error = %v, want ErrLeaseMismatch", err)
	}

	if _, err := store.UpdateProgressWithLease(
		ctx, j.ID, wrongWorker, 10,
	); !errors.Is(err, job.ErrWorkerMismatch) {
		t.Fatalf("worker: error = %v, want ErrWorkerMismatch", err)
	}

	store.now = func() time.Time { return now.Add(31 * time.Second) }

	if _, err := store.UpdateProgressWithLease(
		ctx, j.ID, ref, 10,
	); !errors.Is(err, job.ErrLeaseExpired) {
		t.Fatalf("expired: error = %v, want ErrLeaseExpired", err)
	}
}

func TestUpdateProgressRejectsNonRunning(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)

	_, err := store.UpdateProgressWithLease(ctx, j.ID, ref, 10)
	if !errors.Is(err, job.ErrInvalidTransition) {
		t.Fatalf("error = %v, want ErrInvalidTransition", err)
	}
}

func TestUpdateProgressRejectsTerminal(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, db := newLeaseTestStore(t, now)
	ctx := context.Background()

	_, err := db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, input, state, progress, result,
			created_at, updated_at, finished_at
		) VALUES ('done', 'simulation', 'in', 'completed', 100, 'ok', 0, 0, 0)`)
	if err != nil {
		t.Fatalf("insert completed: %v", err)
	}

	ref := job.LeaseRef{
		WorkerID: "desktop-01",
		Attempt:  1,
		Token:    "token",
	}

	_, err = store.UpdateProgressWithLease(ctx, "done", ref, 10)
	if !errors.Is(err, job.ErrJobTerminal) {
		t.Fatalf("error = %v, want ErrJobTerminal", err)
	}
}
