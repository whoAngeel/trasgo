package job

import (
	"errors"
	"testing"
	"time"
)

func TestCompleteWithLeaseRecordsReceipt(t *testing.T) {
	base := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)
	ref := leaseRef(running)

	current = base.Add(10 * time.Second)

	completed, err := store.CompleteWithLease(
		running.ID,
		ref,
		"done",
	)
	if err != nil {
		t.Fatalf("CompleteWithLease() error: %v", err)
	}

	if completed.State != StateCompleted {
		t.Errorf("State = %q, want %q", completed.State, StateCompleted)
	}
	if completed.Result != "done" {
		t.Errorf("Result = %q, want %q", completed.Result, "done")
	}
	if completed.Progress != 100 {
		t.Errorf("Progress = %d, want 100", completed.Progress)
	}
	if !completed.FinishedAt.Equal(current) {
		t.Errorf("FinishedAt = %v, want %v", completed.FinishedAt, current)
	}
	if !completed.UpdatedAt.Equal(current) {
		t.Errorf("UpdatedAt = %v, want %v", completed.UpdatedAt, current)
	}

	wantReceipt := CompletionReceipt{
		WorkerID: ref.WorkerID,
		Attempt:  ref.Attempt,
		Token:    ref.Token,
		Outcome:  StateCompleted,
		Digest:   payloadDigest("done"),
	}
	if completed.Completion != wantReceipt {
		t.Errorf(
			"Completion = %+v, want %+v",
			completed.Completion,
			wantReceipt,
		)
	}

	if completed.LeaseToken != "" {
		t.Errorf("LeaseToken = %q, want vacío", completed.LeaseToken)
	}
	if !completed.LeaseExpiresAt.IsZero() {
		t.Errorf(
			"LeaseExpiresAt = %v, want zero",
			completed.LeaseExpiresAt,
		)
	}
	if completed.AcquireRequestID != "" {
		t.Errorf(
			"AcquireRequestID = %q, want vacío",
			completed.AcquireRequestID,
		)
	}
}

func TestCompleteWithLeaseIsIdempotent(t *testing.T) {
	base := time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)
	ref := leaseRef(running)

	current = base.Add(10 * time.Second)

	first, err := store.CompleteWithLease(running.ID, ref, "done")
	if err != nil {
		t.Fatalf("primer CompleteWithLease() error: %v", err)
	}

	finishedAt := first.FinishedAt
	updatedAt := first.UpdatedAt
	receipt := first.Completion

	// Más allá del vencimiento original y con el lease ya invalidado:
	// el recibo debe permitir la repetición sin tocar FinishedAt.
	current = base.Add(60 * time.Second)

	second, err := store.CompleteWithLease(running.ID, ref, "done")
	if err != nil {
		t.Fatalf("repetición CompleteWithLease() error: %v", err)
	}

	if second.State != StateCompleted {
		t.Errorf("State = %q, want %q", second.State, StateCompleted)
	}
	if !second.FinishedAt.Equal(finishedAt) {
		t.Errorf(
			"FinishedAt = %v, want %v (no debe cambiar)",
			second.FinishedAt,
			finishedAt,
		)
	}
	if !second.UpdatedAt.Equal(updatedAt) {
		t.Errorf(
			"UpdatedAt = %v, want %v (no debe cambiar)",
			second.UpdatedAt,
			updatedAt,
		)
	}
	if second.Completion != receipt {
		t.Errorf(
			"Completion = %+v, want %+v",
			second.Completion,
			receipt,
		)
	}
}

func TestCompleteWithLeaseConflicts(t *testing.T) {
	base := time.Date(2026, 4, 3, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)
	ref := leaseRef(running)

	current = base.Add(10 * time.Second)

	completed, err := store.CompleteWithLease(running.ID, ref, "done")
	if err != nil {
		t.Fatalf("CompleteWithLease() error: %v", err)
	}

	tests := []struct {
		name string
		ref  LeaseRef
		body string
		want error
	}{
		{
			name: "resultado diferente",
			ref:  ref,
			body: "other",
			want: ErrCompletionConflict,
		},
		{
			name: "intento anterior",
			ref: LeaseRef{
				WorkerID: ref.WorkerID,
				Attempt:  ref.Attempt - 1,
				Token:    ref.Token,
			},
			body: "done",
			want: ErrStaleAttempt,
		},
		{
			name: "token incorrecto",
			ref: LeaseRef{
				WorkerID: ref.WorkerID,
				Attempt:  ref.Attempt,
				Token:    "wrong-token",
			},
			body: "done",
			want: ErrLeaseMismatch,
		},
		{
			name: "worker incorrecto",
			ref: LeaseRef{
				WorkerID: "intruder",
				Attempt:  ref.Attempt,
				Token:    ref.Token,
			},
			body: "done",
			want: ErrWorkerMismatch,
		},
		{
			name: "intento posterior",
			ref: LeaseRef{
				WorkerID: ref.WorkerID,
				Attempt:  ref.Attempt + 1,
				Token:    ref.Token,
			},
			body: "done",
			want: ErrCompletionConflict,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := store.CompleteWithLease(
				running.ID,
				tt.ref,
				tt.body,
			); !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}

	persisted, err := store.Get(running.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if !persisted.FinishedAt.Equal(completed.FinishedAt) {
		t.Errorf(
			"FinishedAt = %v, want %v",
			persisted.FinishedAt,
			completed.FinishedAt,
		)
	}
}

func TestCompleteWithLeaseExpiredWithoutCompletion(t *testing.T) {
	base := time.Date(2026, 4, 4, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	current = base.Add(31 * time.Second)

	if _, err := store.CompleteWithLease(
		running.ID,
		leaseRef(running),
		"done",
	); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("error = %v, want %v", err, ErrLeaseExpired)
	}
}

func TestFailWithLeaseRecordsReceiptAndIsIdempotent(t *testing.T) {
	base := time.Date(2026, 4, 5, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)
	ref := leaseRef(running)

	current = base.Add(10 * time.Second)

	first, err := store.FailWithLease(running.ID, ref, "boom")
	if err != nil {
		t.Fatalf("FailWithLease() error: %v", err)
	}

	if first.State != StateFailed {
		t.Errorf("State = %q, want %q", first.State, StateFailed)
	}
	if first.Error != "boom" {
		t.Errorf("Error = %q, want %q", first.Error, "boom")
	}

	wantReceipt := CompletionReceipt{
		WorkerID: ref.WorkerID,
		Attempt:  ref.Attempt,
		Token:    ref.Token,
		Outcome:  StateFailed,
		Digest:   payloadDigest("boom"),
	}
	if first.Completion != wantReceipt {
		t.Errorf(
			"Completion = %+v, want %+v",
			first.Completion,
			wantReceipt,
		)
	}
	if first.LeaseToken != "" {
		t.Errorf("LeaseToken = %q, want vacío", first.LeaseToken)
	}
	if !first.LeaseExpiresAt.IsZero() {
		t.Errorf(
			"LeaseExpiresAt = %v, want zero",
			first.LeaseExpiresAt,
		)
	}

	finishedAt := first.FinishedAt

	current = base.Add(60 * time.Second)

	second, err := store.FailWithLease(running.ID, ref, "boom")
	if err != nil {
		t.Fatalf("repetición FailWithLease() error: %v", err)
	}
	if !second.FinishedAt.Equal(finishedAt) {
		t.Errorf(
			"FinishedAt = %v, want %v (no debe cambiar)",
			second.FinishedAt,
			finishedAt,
		)
	}

	if _, err := store.FailWithLease(
		running.ID,
		ref,
		"other",
	); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf(
			"reason diferente error = %v, want %v",
			err,
			ErrCompletionConflict,
		)
	}
}

func TestCompletionOutcomeMismatch(t *testing.T) {
	base := time.Date(2026, 4, 6, 0, 0, 0, 0, time.UTC)
	current := base

	t.Run("complete then fail", func(t *testing.T) {
		store := NewStore()
		store.now = func() time.Time {
			return current
		}

		running := mustStartLeasedJob(
			t, store, "desktop-01", 30*time.Second,
		)
		ref := leaseRef(running)

		if _, err := store.CompleteWithLease(
			running.ID,
			ref,
			"done",
		); err != nil {
			t.Fatalf("CompleteWithLease() error: %v", err)
		}

		if _, err := store.FailWithLease(
			running.ID,
			ref,
			"boom",
		); !errors.Is(err, ErrCompletionConflict) {
			t.Fatalf("error = %v, want %v", err, ErrCompletionConflict)
		}
	})

	t.Run("fail then complete", func(t *testing.T) {
		store := NewStore()
		store.now = func() time.Time {
			return current
		}

		running := mustStartLeasedJob(
			t, store, "desktop-02", 30*time.Second,
		)
		ref := leaseRef(running)

		if _, err := store.FailWithLease(
			running.ID,
			ref,
			"boom",
		); err != nil {
			t.Fatalf("FailWithLease() error: %v", err)
		}

		if _, err := store.CompleteWithLease(
			running.ID,
			ref,
			"done",
		); !errors.Is(err, ErrCompletionConflict) {
			t.Fatalf("error = %v, want %v", err, ErrCompletionConflict)
		}
	})
}

func TestCompleteWithLeaseTerminalWithoutReceipt(t *testing.T) {
	store := NewStore()

	j := mustRunningJob(t, store, "desktop-01")
	if _, err := store.Complete(j.ID, "desktop-01", "done"); err != nil {
		t.Fatalf("Complete() legacy error: %v", err)
	}

	ref := LeaseRef{
		WorkerID: "desktop-01",
		Attempt:  1,
		Token:    "any-token",
	}

	if _, err := store.CompleteWithLease(
		j.ID,
		ref,
		"done",
	); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("error = %v, want %v", err, ErrCompletionConflict)
	}
}
