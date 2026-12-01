package job

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func mustNewJob(t *testing.T) Job {
	t.Helper()

	j, err := New(TypeSimulation, "payload")
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	return j
}

func mustCreate(t *testing.T, store *Store, j Job) Job {
	t.Helper()

	if err := store.Create(j); err != nil {
		t.Fatalf("Create() error: %v", err)
	}
	return j
}

func mustAssign(t *testing.T, store *Store, id, workerID string) Job {
	t.Helper()

	j, err := store.Assign(id, workerID)
	if err != nil {
		t.Fatalf("Assign() error: %v", err)
	}
	return j
}

func mustStart(t *testing.T, store *Store, id, workerID string) Job {
	t.Helper()

	j, err := store.Start(id, workerID)
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}
	return j
}

func TestJobLifecycle(t *testing.T) {
	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))

	assigned := mustAssign(t, store, j.ID, "desktop-01")
	if assigned.State != StateAssigned {
		t.Fatalf("expected assigned, got %s", assigned.State)
	}

	running := mustStart(t, store, j.ID, "desktop-01")
	if running.State != StateRunning {
		t.Fatalf("expected running, got %s", running.State)
	}

	completed, err := store.Complete(j.ID, "desktop-01", "processing completed")
	if err != nil {
		t.Fatalf("Complete() error: %v", err)
	}
	if completed.State != StateCompleted {
		t.Fatalf("expected completed, got %s", completed.State)
	}
	if completed.FinishedAt.IsZero() {
		t.Fatal("expected finished timestamp")
	}
}

func TestCreateDuplicate(t *testing.T) {
	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))

	if err := store.Create(j); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("Create() duplicado error = %v, want %v", err, ErrAlreadyExists)
	}
}

func TestGetUnknownJob(t *testing.T) {
	store := NewStore()

	if _, err := store.Get("no-existe"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get() error = %v, want %v", err, ErrNotFound)
	}
}

func TestInvalidTransition(t *testing.T) {
	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))

	if _, err := store.Complete(j.ID, "desktop-01", "done"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("Complete() sobre PENDING error = %v, want %v", err, ErrInvalidTransition)
	}
	if _, err := store.Fail(j.ID, "desktop-01", "boom"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("Fail() sobre PENDING error = %v, want %v", err, ErrInvalidTransition)
	}
}

func TestWorkerMismatch(t *testing.T) {
	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))
	mustAssign(t, store, j.ID, "desktop-01")
	mustStart(t, store, j.ID, "desktop-01")

	if _, err := store.Complete(j.ID, "intruder", "done"); !errors.Is(err, ErrWorkerMismatch) {
		t.Fatalf("Complete() con otro worker error = %v, want %v", err, ErrWorkerMismatch)
	}
	if _, err := store.Fail(j.ID, "intruder", "boom"); !errors.Is(err, ErrWorkerMismatch) {
		t.Fatalf("Fail() con otro worker error = %v, want %v", err, ErrWorkerMismatch)
	}
}

func TestConcurrentAssignment(t *testing.T) {
	const goroutines = 100

	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))

	var (
		successes atomic.Int32
		failures  atomic.Int32
		winner    atomic.Value // string
	)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		workerID := fmt.Sprintf("worker-%03d", i)

		go func(workerID string) {
			defer wg.Done()
			<-start

			assigned, err := store.Assign(j.ID, workerID)
			switch {
			case err == nil:
				successes.Add(1)
				winner.Store(workerID)
				if assigned.WorkerID != workerID {
					t.Errorf("job ganador tiene WorkerID %q, want %q", assigned.WorkerID, workerID)
				}
			case errors.Is(err, ErrInvalidTransition):
				failures.Add(1)
			default:
				t.Errorf("error inesperado de %s: %v", workerID, err)
			}
		}(workerID)
	}

	close(start)
	wg.Wait()

	if got := successes.Load(); got != 1 {
		t.Fatalf("asignaciones exitosas = %d, want 1", got)
	}
	if got := failures.Load(); got != goroutines-1 {
		t.Fatalf("ErrInvalidTransition = %d, want %d", got, goroutines-1)
	}

	final, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if final.State != StateAssigned {
		t.Errorf("estado final = %q, want %q", final.State, StateAssigned)
	}

	winnerID, _ := winner.Load().(string)
	if winnerID == "" {
		t.Fatal("no se registró worker ganador")
	}
	if final.WorkerID != winnerID {
		t.Errorf("WorkerID final = %q, want ganador %q", final.WorkerID, winnerID)
	}
}

func TestRelease(t *testing.T) {
	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))
	mustAssign(t, store, j.ID, "desktop-01")

	released, err := store.Release(j.ID, "desktop-01")
	if err != nil {
		t.Fatalf("Release() error: %v", err)
	}
	if released.State != StatePending {
		t.Errorf("State = %q, want %q", released.State, StatePending)
	}
	if released.WorkerID != "" {
		t.Errorf("WorkerID = %q, want vacío", released.WorkerID)
	}

	final, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if final.State != StatePending {
		t.Errorf("estado final = %q, want %q", final.State, StatePending)
	}
	if final.WorkerID != "" {
		t.Errorf("WorkerID final = %q, want vacío", final.WorkerID)
	}
}

func TestReleaseTransitions(t *testing.T) {
	const workerID = "desktop-01"

	setupAssigned := func(t *testing.T) (*Store, Job) {
		t.Helper()
		store := NewStore()
		j := mustCreate(t, store, mustNewJob(t))
		mustAssign(t, store, j.ID, workerID)
		return store, j
	}

	setupRunning := func(t *testing.T) (*Store, Job) {
		t.Helper()
		store, j := setupAssigned(t)
		mustStart(t, store, j.ID, workerID)
		return store, j
	}

	setupCompleted := func(t *testing.T) (*Store, Job) {
		t.Helper()
		store, j := setupRunning(t)
		if _, err := store.Complete(j.ID, workerID, "done"); err != nil {
			t.Fatalf("Complete() error: %v", err)
		}
		return store, j
	}

	setupFailed := func(t *testing.T) (*Store, Job) {
		t.Helper()
		store, j := setupRunning(t)
		if _, err := store.Fail(j.ID, workerID, "boom"); err != nil {
			t.Fatalf("Fail() error: %v", err)
		}
		return store, j
	}

	tests := []struct {
		name       string
		setup      func(*testing.T) (*Store, Job)
		wantErr    error
		wantState  State
		wantWorker string
	}{
		{"assigned se libera a pending", setupAssigned, nil, StatePending, ""},
		{"running no se puede liberar", setupRunning, ErrInvalidTransition, StateRunning, workerID},
		{"completed no se puede liberar", setupCompleted, ErrInvalidTransition, StateCompleted, workerID},
		{"failed no se puede liberar", setupFailed, ErrInvalidTransition, StateFailed, workerID},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, j := tt.setup(t)

			got, err := store.Release(j.ID, workerID)

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Release() error = %v, want %v", err, tt.wantErr)
				}
			} else if err != nil {
				t.Fatalf("Release() error = %v, want nil", err)
			}

			final, err := store.Get(j.ID)
			if err != nil {
				t.Fatalf("Get() error: %v", err)
			}
			if final.State != tt.wantState {
				t.Errorf("estado = %q, want %q", final.State, tt.wantState)
			}
			if final.WorkerID != tt.wantWorker {
				t.Errorf("workerID = %q, want %q", final.WorkerID, tt.wantWorker)
			}

			if tt.wantErr == nil && got.State != tt.wantState {
				t.Errorf("job devuelto por Release() tiene estado %q, want %q", got.State, tt.wantState)
			}
		})
	}
}

func TestListPending(t *testing.T) {
	base := time.Now()

	newPinned := func(store *Store, createdAt time.Time) Job {
		t.Helper()
		j := mustNewJob(t)
		j.CreatedAt = createdAt
		return mustCreate(t, store, j)
	}

	t.Run("solo pendientes y ordenados por creación", func(t *testing.T) {
		store := NewStore()

		third := newPinned(store, base.Add(3*time.Second))
		first := newPinned(store, base.Add(1*time.Second))
		second := newPinned(store, base.Add(2*time.Second))

		assigned := newPinned(store, base.Add(4*time.Second))
		mustAssign(t, store, assigned.ID, "desktop-01")

		got := store.ListPending()

		if len(got) != 3 {
			t.Fatalf("len(ListPending()) = %d, want 3", len(got))
		}

		want := []string{first.ID, second.ID, third.ID}
		for i, id := range want {
			if got[i].ID != id {
				t.Errorf("pos %d: ID = %q, want %q", i, got[i].ID, id)
			}
			if got[i].State != StatePending {
				t.Errorf("pos %d: State = %q, want %q", i, got[i].State, StatePending)
			}
		}
	})

	t.Run("desempate por ID cuando CreatedAt coincide", func(t *testing.T) {
		store := NewStore()
		sameTime := base.Add(10 * time.Second)

		a := newPinned(store, sameTime)
		b := newPinned(store, sameTime)

		wantFirst, wantSecond := a.ID, b.ID
		if wantSecond < wantFirst {
			wantFirst, wantSecond = wantSecond, wantFirst
		}

		got := store.ListPending()
		if len(got) != 2 {
			t.Fatalf("len(ListPending()) = %d, want 2", len(got))
		}
		if got[0].ID != wantFirst || got[1].ID != wantSecond {
			t.Errorf("orden = [%q, %q], want [%q, %q]", got[0].ID, got[1].ID, wantFirst, wantSecond)
		}
	})
}

func TestFail(t *testing.T) {
	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))
	mustAssign(t, store, j.ID, "desktop-01")
	mustStart(t, store, j.ID, "desktop-01")

	failed, err := store.Fail(j.ID, "desktop-01", "boom")
	if err != nil {
		t.Fatalf("Fail() error: %v", err)
	}
	if failed.State != StateFailed {
		t.Errorf("State = %q, want %q", failed.State, StateFailed)
	}
	if failed.Error != "boom" {
		t.Errorf("Error = %q, want %q", failed.Error, "boom")
	}
	if failed.FinishedAt.IsZero() {
		t.Error("FinishedAt no se estableció")
	}
	if failed.UpdatedAt.IsZero() {
		t.Error("UpdatedAt no se estableció")
	}
}
