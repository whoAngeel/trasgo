package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/job"
)

func TestCompleteWithLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	later := now.Add(3 * time.Second)
	store.now = func() time.Time { return later }

	completed, err := store.CompleteWithLease(ctx, j.ID, ref, "result")
	if err != nil {
		t.Fatalf("CompleteWithLease() error = %v", err)
	}

	if completed.State != job.StateCompleted {
		t.Errorf("State = %q, want %q", completed.State, job.StateCompleted)
	}
	if completed.Progress != 100 {
		t.Errorf("Progress = %d, want 100", completed.Progress)
	}
	if completed.Result != "result" {
		t.Errorf("Result = %q, want result", completed.Result)
	}
	if !completed.FinishedAt.Equal(later) {
		t.Errorf("FinishedAt = %v, want %v", completed.FinishedAt, later)
	}
	if completed.LeaseToken != "" ||
		completed.AcquireRequestID != "" ||
		!completed.LeaseExpiresAt.IsZero() {
		t.Errorf("lease activo no limpiado: %+v", completed)
	}

	wantReceipt := job.CompletionReceipt{
		WorkerID: "desktop-01",
		Attempt:  ref.Attempt,
		Token:    ref.Token,
		Outcome:  job.StateCompleted,
		Digest:   job.PayloadDigest("result"),
	}
	if completed.Completion != wantReceipt {
		t.Errorf(
			"Completion = %+v, want %+v",
			completed.Completion, wantReceipt,
		)
	}
}

func TestCompleteIdempotent(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	first, err := store.CompleteWithLease(ctx, j.ID, ref, "result")
	if err != nil {
		t.Fatalf("primer CompleteWithLease() error = %v", err)
	}

	second, err := store.CompleteWithLease(ctx, j.ID, ref, "result")
	if err != nil {
		t.Fatalf("segundo CompleteWithLease() error = %v", err)
	}
	if second.State != first.State || second.Result != first.Result {
		t.Fatalf("idempotente devolvió otro job: %+v vs %+v", second, first)
	}
	if second.Completion != first.Completion {
		t.Fatalf(
			"recibo cambió: %+v vs %+v",
			second.Completion, first.Completion,
		)
	}
}

func TestCompleteConflict(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	if _, err := store.CompleteWithLease(
		ctx, j.ID, ref, "result",
	); err != nil {
		t.Fatalf("CompleteWithLease() error = %v", err)
	}

	_, err := store.CompleteWithLease(ctx, j.ID, ref, "different")
	if !errors.Is(err, job.ErrCompletionConflict) {
		t.Fatalf("error = %v, want ErrCompletionConflict", err)
	}
}

func TestCompleteRejectsInvalidLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	wrongToken := ref
	wrongToken.Token = "wrong-token"

	if _, err := store.CompleteWithLease(
		ctx, j.ID, wrongToken, "result",
	); !errors.Is(err, job.ErrLeaseMismatch) {
		t.Fatalf("token: error = %v, want ErrLeaseMismatch", err)
	}

	wrongWorker := ref
	wrongWorker.WorkerID = "other-worker"

	if _, err := store.CompleteWithLease(
		ctx, j.ID, wrongWorker, "result",
	); !errors.Is(err, job.ErrWorkerMismatch) {
		t.Fatalf("worker: error = %v, want ErrWorkerMismatch", err)
	}

	store.now = func() time.Time { return now.Add(31 * time.Second) }

	if _, err := store.CompleteWithLease(
		ctx, j.ID, ref, "result",
	); !errors.Is(err, job.ErrLeaseExpired) {
		t.Fatalf("expired: error = %v, want ErrLeaseExpired", err)
	}
}

func TestCompleteRejectsNonRunning(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)

	_, err := store.CompleteWithLease(ctx, j.ID, ref, "result")
	if !errors.Is(err, job.ErrInvalidTransition) {
		t.Fatalf("error = %v, want ErrInvalidTransition", err)
	}
}

func TestCompleteRejectsStaleAttempt(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	stale := ref
	stale.Attempt = ref.Attempt - 1

	_, err := store.CompleteWithLease(ctx, j.ID, stale, "result")
	if !errors.Is(err, job.ErrStaleAttempt) {
		t.Fatalf("error = %v, want ErrStaleAttempt", err)
	}
}

func TestFailWithLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	later := now.Add(3 * time.Second)
	store.now = func() time.Time { return later }

	failed, err := store.FailWithLease(ctx, j.ID, ref, "boom")
	if err != nil {
		t.Fatalf("FailWithLease() error = %v", err)
	}

	if failed.State != job.StateFailed {
		t.Errorf("State = %q, want %q", failed.State, job.StateFailed)
	}
	if failed.Error != "boom" {
		t.Errorf("Error = %q, want boom", failed.Error)
	}
	if !failed.FinishedAt.Equal(later) {
		t.Errorf("FinishedAt = %v, want %v", failed.FinishedAt, later)
	}
	if failed.LeaseToken != "" ||
		failed.AcquireRequestID != "" ||
		!failed.LeaseExpiresAt.IsZero() {
		t.Errorf("lease activo no limpiado: %+v", failed)
	}

	wantReceipt := job.CompletionReceipt{
		WorkerID: "desktop-01",
		Attempt:  ref.Attempt,
		Token:    ref.Token,
		Outcome:  job.StateFailed,
		Digest:   job.PayloadDigest("boom"),
	}
	if failed.Completion != wantReceipt {
		t.Errorf("Completion = %+v, want %+v", failed.Completion, wantReceipt)
	}
}

func TestFailIdempotent(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	first, err := store.FailWithLease(ctx, j.ID, ref, "boom")
	if err != nil {
		t.Fatalf("primer FailWithLease() error = %v", err)
	}

	second, err := store.FailWithLease(ctx, j.ID, ref, "boom")
	if err != nil {
		t.Fatalf("segundo FailWithLease() error = %v", err)
	}
	if second.State != first.State || second.Error != first.Error {
		t.Fatalf("idempotente devolvió otro job: %+v vs %+v", second, first)
	}
}
