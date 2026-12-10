package job

import (
	"errors"
	"testing"
	"time"
)

func TestStartWithLease(t *testing.T) {
	base := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	acquired := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)
	if acquired.State != StateAssigned {
		t.Fatalf("estado inicial = %q, want %q", acquired.State, StateAssigned)
	}

	current = base.Add(5 * time.Second)

	started, err := store.StartWithLease(
		acquired.ID,
		leaseRef(acquired),
	)
	if err != nil {
		t.Fatalf("StartWithLease() error: %v", err)
	}

	if started.State != StateRunning {
		t.Errorf("State = %q, want %q", started.State, StateRunning)
	}
	if !started.StartedAt.Equal(current) {
		t.Errorf("StartedAt = %v, want %v", started.StartedAt, current)
	}
	if !started.UpdatedAt.Equal(current) {
		t.Errorf("UpdatedAt = %v, want %v", started.UpdatedAt, current)
	}

	// Idempotencia: repetir con la misma autorización no reinicia StartedAt.
	current = base.Add(10 * time.Second)

	again, err := store.StartWithLease(
		acquired.ID,
		leaseRef(acquired),
	)
	if err != nil {
		t.Fatalf("StartWithLease() idempotente error: %v", err)
	}
	if !again.StartedAt.Equal(started.StartedAt) {
		t.Errorf(
			"StartedAt = %v, want %v (no debe cambiar)",
			again.StartedAt,
			started.StartedAt,
		)
	}
	if !again.UpdatedAt.Equal(started.UpdatedAt) {
		t.Errorf(
			"UpdatedAt = %v, want %v (no debe cambiar)",
			again.UpdatedAt,
			started.UpdatedAt,
		)
	}
	if again.Attempt != 1 {
		t.Errorf("Attempt = %d, want 1", again.Attempt)
	}
}

func TestStartWithLeaseRefValidation(t *testing.T) {
	base := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	acquired := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)
	valid := leaseRef(acquired)

	wrongWorker := valid
	wrongWorker.WorkerID = "intruder"
	if _, err := store.StartWithLease(
		acquired.ID,
		wrongWorker,
	); !errors.Is(err, ErrWorkerMismatch) {
		t.Fatalf("worker incorrecto error = %v, want %v", err, ErrWorkerMismatch)
	}

	wrongToken := valid
	wrongToken.Token = "wrong-token"
	if _, err := store.StartWithLease(
		acquired.ID,
		wrongToken,
	); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("token incorrecto error = %v, want %v", err, ErrLeaseMismatch)
	}

	wrongAttempt := valid
	wrongAttempt.Attempt++
	if _, err := store.StartWithLease(
		acquired.ID,
		wrongAttempt,
	); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("attempt incorrecto error = %v, want %v", err, ErrLeaseMismatch)
	}

	current = base.Add(31 * time.Second)
	if _, err := store.StartWithLease(
		acquired.ID,
		valid,
	); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("lease expirado error = %v, want %v", err, ErrLeaseExpired)
	}
}

func TestUpdateProgressWithLease(t *testing.T) {
	base := time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	current = base.Add(5 * time.Second)

	updated, err := store.UpdateProgressWithLease(
		running.ID,
		leaseRef(running),
		42,
	)
	if err != nil {
		t.Fatalf("UpdateProgressWithLease() error: %v", err)
	}
	if updated.Progress != 42 {
		t.Errorf("Progress = %d, want 42", updated.Progress)
	}
	if !updated.UpdatedAt.Equal(current) {
		t.Errorf("UpdatedAt = %v, want %v", updated.UpdatedAt, current)
	}

	if _, err := store.UpdateProgressWithLease(
		running.ID,
		leaseRef(running),
		30,
	); !errors.Is(err, ErrInvalidProgress) {
		t.Fatalf("retroceso error = %v, want %v", err, ErrInvalidProgress)
	}

	if _, err := store.UpdateProgressWithLease(
		running.ID,
		leaseRef(running),
		101,
	); !errors.Is(err, ErrInvalidProgress) {
		t.Fatalf("porcentaje > 100 error = %v, want %v", err, ErrInvalidProgress)
	}
}

func TestCompleteWithLease(t *testing.T) {
	base := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	current = base.Add(10 * time.Second)

	completed, err := store.CompleteWithLease(
		running.ID,
		leaseRef(running),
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
}

func TestFailWithLease(t *testing.T) {
	base := time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	current = base.Add(10 * time.Second)

	failed, err := store.FailWithLease(
		running.ID,
		leaseRef(running),
		"boom",
	)
	if err != nil {
		t.Fatalf("FailWithLease() error: %v", err)
	}

	if failed.State != StateFailed {
		t.Errorf("State = %q, want %q", failed.State, StateFailed)
	}
	if failed.Error != "boom" {
		t.Errorf("Error = %q, want %q", failed.Error, "boom")
	}
	if !failed.FinishedAt.Equal(current) {
		t.Errorf("FinishedAt = %v, want %v", failed.FinishedAt, current)
	}
	if !failed.UpdatedAt.Equal(current) {
		t.Errorf("UpdatedAt = %v, want %v", failed.UpdatedAt, current)
	}
}

func TestWithLeaseMethodsRequireValidLease(t *testing.T) {
	store := NewStore()

	acquired := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	invalid := leaseRef(acquired)
	invalid.Token = "wrong-token"

	if _, err := store.UpdateProgressWithLease(
		acquired.ID,
		invalid,
		10,
	); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("UpdateProgressWithLease() error = %v, want %v", err, ErrLeaseMismatch)
	}

	if _, err := store.CompleteWithLease(
		acquired.ID,
		invalid,
		"done",
	); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("CompleteWithLease() error = %v, want %v", err, ErrLeaseMismatch)
	}

	if _, err := store.FailWithLease(
		acquired.ID,
		invalid,
		"boom",
	); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("FailWithLease() error = %v, want %v", err, ErrLeaseMismatch)
	}
}

func TestLegacyMethodsRejectLeasedJobs(t *testing.T) {
	store := NewStore()

	assigned := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	// Esta es la ruta crítica: sin la protección, Start() iniciaría
	// el job saltándose el lease.
	if _, err := store.Start(
		assigned.ID,
		"desktop-01",
	); !errors.Is(err, ErrLeaseRequired) {
		t.Fatalf("Start() error = %v, want %v", err, ErrLeaseRequired)
	}

	running, err := store.StartWithLease(
		assigned.ID,
		leaseRef(assigned),
	)
	if err != nil {
		t.Fatalf("StartWithLease() error: %v", err)
	}

	tests := []struct {
		name string
		call func() error
	}{
		{
			name: "Start",
			call: func() error {
				_, err := store.Start(running.ID, "desktop-01")
				return err
			},
		},
		{
			name: "UpdateProgress",
			call: func() error {
				_, err := store.UpdateProgress(running.ID, "desktop-01", 10)
				return err
			},
		},
		{
			name: "Complete",
			call: func() error {
				_, err := store.Complete(running.ID, "desktop-01", "done")
				return err
			},
		},
		{
			name: "Fail",
			call: func() error {
				_, err := store.Fail(running.ID, "desktop-01", "boom")
				return err
			},
		},
		{
			name: "Release",
			call: func() error {
				_, err := store.Release(running.ID, "desktop-01")
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, ErrLeaseRequired) {
				t.Fatalf("error = %v, want %v", err, ErrLeaseRequired)
			}
		})
	}

	persisted, err := store.Get(running.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != StateRunning {
		t.Errorf("State = %q, want %q", persisted.State, StateRunning)
	}
}
