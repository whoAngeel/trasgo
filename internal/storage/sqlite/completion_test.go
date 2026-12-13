package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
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

func TestCompleteConflictingResult(t *testing.T) {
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

// TestCompletionReceiptAfterReopen valida que el recibo permite repetir la
// finalización de forma idempotente tras reiniciar y con el lease ya expirado.
func TestCompletionReceiptAfterReopen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	path := filepath.Join(t.TempDir(), "receipt.db")

	db1, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("primer Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db1.Close() })
	if err := Migrate(ctx, db1); err != nil {
		t.Fatalf("primer Migrate() error = %v", err)
	}

	now := time.UnixMilli(1_000).UTC()

	store1 := NewJobStore(db1)
	store1.now = func() time.Time { return now }

	j := newPendingJob(t, 1_000)
	if err := store1.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	ref := mustAcquireRef(t, store1, ctx, j.ID, 30*time.Second)
	if _, err := store1.StartWithLease(ctx, j.ID, ref); err != nil {
		t.Fatalf("StartWithLease() error = %v", err)
	}

	completeAt := now.Add(3 * time.Second)
	store1.now = func() time.Time { return completeAt }

	first, err := store1.CompleteWithLease(ctx, j.ID, ref, "result")
	if err != nil {
		t.Fatalf("CompleteWithLease() error = %v", err)
	}

	want := first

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

	store2 := NewJobStore(db2)
	// Muy por encima del TTL original: el recibo debe seguir resolviendo.
	store2.now = func() time.Time { return now.Add(time.Hour) }

	again, err := store2.CompleteWithLease(ctx, j.ID, ref, "result")
	if err != nil {
		t.Fatalf("repetición CompleteWithLease() error = %v", err)
	}
	if again.State != want.State || again.Result != want.Result {
		t.Fatalf("repetición devolvió otro estado/resultado: %+v", again)
	}
	if !again.FinishedAt.Equal(want.FinishedAt) ||
		!again.UpdatedAt.Equal(want.UpdatedAt) {
		t.Fatalf(
			"timestamps cambiaron: %v/%v vs %v/%v",
			again.FinishedAt, again.UpdatedAt,
			want.FinishedAt, want.UpdatedAt,
		)
	}
	if again.Completion != want.Completion {
		t.Fatalf(
			"recibo cambió: %+v vs %+v",
			again.Completion, want.Completion,
		)
	}

	persisted, err := store2.Get(ctx, j.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if persisted.State != want.State ||
		persisted.Result != want.Result ||
		persisted.Completion != want.Completion ||
		!persisted.FinishedAt.Equal(want.FinishedAt) ||
		!persisted.UpdatedAt.Equal(want.UpdatedAt) {
		t.Fatalf("persistido cambió: %+v vs %+v", persisted, want)
	}

	// Un resultado distinto no es una repetición válida.
	_, err = store2.CompleteWithLease(ctx, j.ID, ref, "different")
	if !errors.Is(err, job.ErrCompletionConflict) {
		t.Fatalf("error = %v, want ErrCompletionConflict", err)
	}
}

// TestConcurrentCompleteAndReap valida que Complete y Reap dejan el job en un
// estado consistente bajo ambos posibles órdenes de ejecución.
func TestConcurrentCompleteAndReap(t *testing.T) {
	tests := []struct {
		name       string
		offset     time.Duration
		wantState  job.State
		wantReaped int
		wantErr    bool
	}{
		{"lease vigente", 29 * time.Second, job.StateCompleted, 0, false},
		{"lease expirado", 30 * time.Second, job.StatePending, 1, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.UnixMilli(1_000).UTC()
			store, _ := newLeaseTestStore(t, now)
			ctx := context.Background()

			j, ref := mustRunningJob(t, store, ctx)

			store.now = func() time.Time {
				return now.Add(tt.offset)
			}

			var (
				wg          sync.WaitGroup
				completeErr error
				reaped      []job.Job
			)

			wg.Add(2)
			go func() {
				defer wg.Done()
				_, completeErr = store.CompleteWithLease(
					ctx, j.ID, ref, "result",
				)
			}()
			go func() {
				defer wg.Done()
				reaped, _ = store.ReapExpiredLeases(ctx, 3)
			}()
			wg.Wait()

			persisted, err := store.Get(ctx, j.ID)
			if err != nil {
				t.Fatalf("Get() error = %v", err)
			}

			if persisted.State != tt.wantState {
				t.Fatalf(
					"State = %q, want %q",
					persisted.State, tt.wantState,
				)
			}
			if len(reaped) != tt.wantReaped {
				t.Fatalf(
					"len(reaped) = %d, want %d",
					len(reaped), tt.wantReaped,
				)
			}
			if (completeErr != nil) != tt.wantErr {
				t.Fatalf(
					"completeErr = %v, wantErr %t",
					completeErr, tt.wantErr,
				)
			}
			if tt.wantState == job.StatePending && persisted.Attempt != 1 {
				t.Fatalf(
					"Attempt = %d, want 1 (se conserva)",
					persisted.Attempt,
				)
			}
		})
	}
}
