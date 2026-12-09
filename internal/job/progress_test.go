package job

import (
	"errors"
	"testing"
	"time"
)

func mustRunningJob(t *testing.T, store *Store, workerID string) Job {
	t.Helper()

	j := mustCreate(t, store, mustNewJob(t))
	mustAssign(t, store, j.ID, workerID)
	mustStart(t, store, j.ID, workerID)

	return j
}

func TestUpdateProgress(t *testing.T) {
	const workerID = "desktop-01"

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	j := mustRunningJob(t, store, workerID)

	current = current.Add(31 * time.Second)

	updated, err := store.UpdateProgress(j.ID, workerID, 42)
	if err != nil {
		t.Fatalf("UpdateProgress() error = %v", err)
	}
	if updated.Progress != 42 {
		t.Errorf("Progress = %d, want 42", updated.Progress)
	}
	if !updated.UpdatedAt.Equal(current) {
		t.Errorf(
			"UpdatedAt = %v, want %v",
			updated.UpdatedAt,
			current,
		)
	}

	stored, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if stored.Progress != 42 {
		t.Errorf("Progress persistido = %d, want 42", stored.Progress)
	}
}

func TestProgressRegression(t *testing.T) {
	const workerID = "desktop-01"

	store := NewStore()
	j := mustRunningJob(t, store, workerID)

	if _, err := store.UpdateProgress(j.ID, workerID, 50); err != nil {
		t.Fatalf("UpdateProgress(50) error = %v", err)
	}

	if _, err := store.UpdateProgress(j.ID, workerID, 30); !errors.Is(err, ErrInvalidProgress) {
		t.Fatalf("UpdateProgress(30) error = %v, want %v", err, ErrInvalidProgress)
	}

	stored, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if stored.Progress != 50 {
		t.Errorf("Progress = %d, want 50 (retroceso no debe aplicarse)", stored.Progress)
	}
}

func TestInvalidProgress(t *testing.T) {
	const workerID = "desktop-01"

	store := NewStore()
	j := mustRunningJob(t, store, workerID)

	if _, err := store.UpdateProgress(j.ID, workerID, 101); !errors.Is(err, ErrInvalidProgress) {
		t.Fatalf("UpdateProgress(101) error = %v, want %v", err, ErrInvalidProgress)
	}

	stored, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if stored.Progress != 0 {
		t.Errorf("Progress = %d, want 0 (evento rechazado no debe aplicarse)", stored.Progress)
	}
}

func TestProgressBeforeStart(t *testing.T) {
	const workerID = "desktop-01"

	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))
	mustAssign(t, store, j.ID, workerID) // ASSIGNED, aún no RUNNING

	if _, err := store.UpdateProgress(j.ID, workerID, 10); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("UpdateProgress() en ASSIGNED error = %v, want %v", err, ErrInvalidTransition)
	}
}

func TestProgressWorkerMismatch(t *testing.T) {
	store := NewStore()
	j := mustRunningJob(t, store, "desktop-01")

	if _, err := store.UpdateProgress(j.ID, "intruso", 10); !errors.Is(err, ErrWorkerMismatch) {
		t.Fatalf("UpdateProgress() error = %v, want %v", err, ErrWorkerMismatch)
	}
}

func TestProgressAfterCompletion(t *testing.T) {
	const workerID = "desktop-01"

	t.Run("completed", func(t *testing.T) {
		store := NewStore()
		j := mustRunningJob(t, store, workerID)

		if _, err := store.UpdateProgress(j.ID, workerID, 40); err != nil {
			t.Fatalf("UpdateProgress(40) error = %v", err)
		}
		if _, err := store.Complete(j.ID, workerID, "done"); err != nil {
			t.Fatalf("Complete() error = %v", err)
		}

		if _, err := store.UpdateProgress(j.ID, workerID, 50); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("UpdateProgress() tras COMPLETED error = %v, want %v", err, ErrInvalidTransition)
		}

		stored, err := store.Get(j.ID)
		if err != nil {
			t.Fatalf("Get() error = %v", err)
		}
		if stored.State != StateCompleted {
			t.Errorf("State = %q, want %q", stored.State, StateCompleted)
		}
		if stored.Progress != 100 {
			t.Errorf("Progress = %d, want 100 (estado terminal no se modifica)", stored.Progress)
		}
	})

	t.Run("failed", func(t *testing.T) {
		store := NewStore()
		j := mustRunningJob(t, store, workerID)

		if _, err := store.UpdateProgress(j.ID, workerID, 40); err != nil {
			t.Fatalf("UpdateProgress(40) error = %v", err)
		}
		if _, err := store.Fail(j.ID, workerID, "boom"); err != nil {
			t.Fatalf("Fail() error = %v", err)
		}

		if _, err := store.UpdateProgress(j.ID, workerID, 50); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("UpdateProgress() tras FAILED error = %v, want %v", err, ErrInvalidTransition)
		}

		stored, err := store.Get(j.ID)
		if err != nil {
			t.Fatalf("Get() error = %v", err)
		}
		if stored.State != StateFailed {
			t.Errorf("State = %q, want %q", stored.State, StateFailed)
		}
		if stored.Progress != 40 {
			t.Errorf("Progress = %d, want 40 (conserva último progreso conocido)", stored.Progress)
		}
	})
}
