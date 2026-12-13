package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/job"
)

func TestReapExpiredLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	running, _ := mustRunningJob(t, store, ctx)

	assigned := newPendingJob(t, 2_000)
	if err := store.Create(ctx, assigned); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := store.AcquireWithLease(
		ctx, assigned.ID, "desktop-02", "req-2", 30*time.Second,
	); err != nil {
		t.Fatalf("AcquireWithLease() error = %v", err)
	}

	reapAt := now.Add(31 * time.Second)
	store.now = func() time.Time { return reapAt }

	reaped, err := store.ReapExpiredLeases(ctx, 3)
	if err != nil {
		t.Fatalf("ReapExpiredLeases() error = %v", err)
	}
	if len(reaped) != 2 {
		t.Fatalf("len(reaped) = %d, want 2", len(reaped))
	}
	// Orden determinista: running (created 1000) primero.
	if reaped[0].ID != running.ID || reaped[1].ID != assigned.ID {
		t.Fatalf(
			"orden = %s,%s, want %s,%s",
			reaped[0].ID, reaped[1].ID, running.ID, assigned.ID,
		)
	}

	persisted, err := store.Get(ctx, running.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if persisted.State != job.StatePending {
		t.Errorf("State = %q, want pending", persisted.State)
	}
	if persisted.Attempt != 1 {
		t.Errorf("Attempt = %d, want 1 (se conserva)", persisted.Attempt)
	}
	if persisted.Progress != 0 {
		t.Errorf("Progress = %d, want 0", persisted.Progress)
	}
	if !persisted.StartedAt.IsZero() {
		t.Errorf("StartedAt = %v, want cero", persisted.StartedAt)
	}
	if persisted.LeaseToken != "" ||
		persisted.AcquireRequestID != "" ||
		!persisted.LeaseExpiresAt.IsZero() {
		t.Errorf("lease no limpiado: %+v", persisted)
	}
	if !persisted.UpdatedAt.Equal(reapAt) {
		t.Errorf("UpdatedAt = %v, want %v", persisted.UpdatedAt, reapAt)
	}
}

func TestReapMaxAttempts(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	running, _ := mustRunningJob(t, store, ctx)

	reapAt := now.Add(31 * time.Second)
	store.now = func() time.Time { return reapAt }

	reaped, err := store.ReapExpiredLeases(ctx, 1)
	if err != nil {
		t.Fatalf("ReapExpiredLeases() error = %v", err)
	}
	if len(reaped) != 1 {
		t.Fatalf("len(reaped) = %d, want 1", len(reaped))
	}

	got := reaped[0]
	if got.ID != running.ID {
		t.Errorf("ID = %q, want %q", got.ID, running.ID)
	}
	if got.State != job.StateFailed {
		t.Errorf("State = %q, want failed", got.State)
	}
	if got.Error != job.LeaseExhaustedError {
		t.Errorf("Error = %q, want %q", got.Error, job.LeaseExhaustedError)
	}
	if !got.FinishedAt.Equal(reapAt) {
		t.Errorf("FinishedAt = %v, want %v", got.FinishedAt, reapAt)
	}
	if got.LeaseToken != "" || !got.LeaseExpiresAt.IsZero() {
		t.Errorf("lease no limpiado: %+v", got)
	}
	if got.Completion != (job.CompletionReceipt{}) {
		t.Errorf(
			"Completion = %+v, want vacío (el reaper no genera recibo)",
			got.Completion,
		)
	}
}

// TestReapDoesNotCreateReceipt valida que un job marcado failed por el reaper
// no tiene recibo y que un worker obsoleto recibe un conflicto, no una
// confirmación idempotente.
func TestReapDoesNotCreateReceipt(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, ref := mustRunningJob(t, store, ctx)

	reapAt := now.Add(31 * time.Second)
	store.now = func() time.Time { return reapAt }

	if _, err := store.ReapExpiredLeases(ctx, 1); err != nil {
		t.Fatalf("ReapExpiredLeases() error = %v", err)
	}

	// Intentar completar el trabajo no es una repetición válida.
	_, err := store.CompleteWithLease(ctx, j.ID, ref, "result")
	if !errors.Is(err, job.ErrCompletionConflict) {
		t.Fatalf("error = %v, want ErrCompletionConflict", err)
	}
}

func TestReapIgnoresValidLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, _ := mustRunningJob(t, store, ctx)

	// Lease vigente (expira en now+30s): no debe reapearse.
	reaped, err := store.ReapExpiredLeases(ctx, 3)
	if err != nil {
		t.Fatalf("ReapExpiredLeases() error = %v", err)
	}
	if len(reaped) != 0 {
		t.Fatalf("len(reaped) = %d, want 0", len(reaped))
	}

	persisted, err := store.Get(ctx, j.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if persisted.State != job.StateRunning {
		t.Errorf("State = %q, want running", persisted.State)
	}
}

func TestReapZeroMaxAttempts(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)

	reaped, err := store.ReapExpiredLeases(context.Background(), 0)
	if err != nil {
		t.Fatalf("ReapExpiredLeases() error = %v", err)
	}
	if reaped != nil {
		t.Fatalf("reaped = %v, want nil", reaped)
	}
}

// TestStaleWorkerCannotCompleteReacquiredJob valida el fencing: el attempt
// anterior no puede modificar el resultado del attempt vigente.
func TestStaleWorkerCannotCompleteReacquiredJob(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j, staleRef := mustRunningJob(t, store, ctx) // attempt 1

	// Expirar y reapear: vuelve a pending conservando attempt=1.
	store.now = func() time.Time { return now.Add(31 * time.Second) }
	if _, err := store.ReapExpiredLeases(ctx, 3); err != nil {
		t.Fatalf("ReapExpiredLeases() error = %v", err)
	}

	// Nueva adquisición: attempt 2.
	currentRef := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)
	if currentRef.Attempt != 2 {
		t.Fatalf("Attempt = %d, want 2", currentRef.Attempt)
	}
	if _, err := store.StartWithLease(
		ctx, j.ID, currentRef,
	); err != nil {
		t.Fatalf("StartWithLease() error = %v", err)
	}

	// El attempt obsoleto no puede finalizar.
	_, err := store.CompleteWithLease(ctx, j.ID, staleRef, "stale-result")
	if !errors.Is(err, job.ErrStaleAttempt) {
		t.Fatalf("error = %v, want ErrStaleAttempt", err)
	}

	// El attempt vigente sí puede.
	completed, err := store.CompleteWithLease(
		ctx, j.ID, currentRef, "fresh-result",
	)
	if err != nil {
		t.Fatalf("CompleteWithLease() vigente error = %v", err)
	}
	if completed.Result != "fresh-result" {
		t.Fatalf("Result = %q, want fresh-result", completed.Result)
	}
	if completed.Completion.Attempt != 2 {
		t.Fatalf("recibo attempt = %d, want 2", completed.Completion.Attempt)
	}
}
