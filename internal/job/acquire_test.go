package job

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func mustAcquire(
	t *testing.T,
	store *Store,
	jobID string,
	workerID string,
) Job {
	t.Helper()

	j, err := store.Acquire(jobID, workerID)
	if err != nil {
		t.Fatalf("Acquire() error: %v", err)
	}
	return j
}

func TestStoreAcquirePendingJob(t *testing.T) {
	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))

	acquired := mustAcquire(t, store, j.ID, "desktop-01")

	if acquired.State != StateAssigned {
		t.Errorf("State = %q, want %q", acquired.State, StateAssigned)
	}
	if acquired.WorkerID != "desktop-01" {
		t.Errorf("WorkerID = %q, want %q", acquired.WorkerID, "desktop-01")
	}
	if acquired.UpdatedAt.IsZero() {
		t.Error("UpdatedAt no se estableció")
	}

	stored, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if stored.State != StateAssigned {
		t.Errorf("estado final = %q, want %q", stored.State, StateAssigned)
	}
	if stored.WorkerID != "desktop-01" {
		t.Errorf("worker final = %q, want %q", stored.WorkerID, "desktop-01")
	}
}

func TestStoreAcquireStateRules(t *testing.T) {
	const owner = "desktop-01"

	setupPending := func(t *testing.T) (*Store, Job) {
		t.Helper()

		store := NewStore()
		j := mustCreate(t, store, mustNewJob(t))
		return store, j
	}

	setupAssigned := func(t *testing.T) (*Store, Job) {
		t.Helper()

		store, j := setupPending(t)
		mustAssign(t, store, j.ID, owner)
		return store, j
	}

	setupRunning := func(t *testing.T) (*Store, Job) {
		t.Helper()

		store, j := setupAssigned(t)
		mustStart(t, store, j.ID, owner)
		return store, j
	}

	setupCompleted := func(t *testing.T) (*Store, Job) {
		t.Helper()

		store, j := setupRunning(t)
		if _, err := store.Complete(j.ID, owner, "done"); err != nil {
			t.Fatalf("Complete() error: %v", err)
		}
		return store, j
	}

	setupFailed := func(t *testing.T) (*Store, Job) {
		t.Helper()

		store, j := setupRunning(t)
		if _, err := store.Fail(j.ID, owner, "boom"); err != nil {
			t.Fatalf("Fail() error: %v", err)
		}
		return store, j
	}

	setupCanceled := func(t *testing.T) (*Store, Job) {
		t.Helper()

		store, j := setupPending(t)

		store.mu.Lock()
		j.State = StateCanceled
		store.jobs[j.ID] = j
		store.mu.Unlock()

		return store, j
	}

	tests := []struct {
		name      string
		setup     func(*testing.T) (*Store, Job)
		wantErr   error
		wantState State
	}{
		{"assigned", setupAssigned, ErrJobNotPending, StateAssigned},
		{"running", setupRunning, ErrJobNotPending, StateRunning},
		{"completed", setupCompleted, ErrJobTerminal, StateCompleted},
		{"failed", setupFailed, ErrJobTerminal, StateFailed},
		{"canceled", setupCanceled, ErrJobTerminal, StateCanceled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, j := tt.setup(t)

			if _, err := store.Acquire(j.ID, owner); !errors.Is(err, tt.wantErr) {
				t.Fatalf(
					"Acquire() error = %v, want %v",
					err,
					tt.wantErr,
				)
			}

			final, err := store.Get(j.ID)
			if err != nil {
				t.Fatalf("Get() error: %v", err)
			}
			if final.State != tt.wantState {
				t.Errorf(
					"estado final = %q, want %q",
					final.State,
					tt.wantState,
				)
			}
		})
	}
}

func TestStoreAcquireValidation(t *testing.T) {
	store := NewStore()

	if _, err := store.Acquire("no-existe", "desktop-01"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Acquire() job inexistente error = %v, want %v", err, ErrNotFound)
	}

	j := mustCreate(t, store, mustNewJob(t))

	for _, workerID := range []string{"", " ", "\t\n"} {
		if _, err := store.Acquire(j.ID, workerID); !errors.Is(err, ErrInvalidWorkerID) {
			t.Fatalf(
				"Acquire() worker %q error = %v, want %v",
				workerID,
				err,
				ErrInvalidWorkerID,
			)
		}
	}

	final, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if final.State != StatePending {
		t.Errorf("estado final = %q, want %q", final.State, StatePending)
	}
}

func TestStoreAcquireWorkerBusy(t *testing.T) {
	store := NewStore()
	first := mustCreate(t, store, mustNewJob(t))
	second := mustCreate(t, store, mustNewJob(t))

	mustAcquire(t, store, first.ID, "desktop-01")

	if _, err := store.Acquire(second.ID, "desktop-01"); !errors.Is(err, ErrWorkerBusy) {
		t.Fatalf("Acquire() con worker ocupado error = %v, want %v", err, ErrWorkerBusy)
	}

	final, err := store.Get(second.ID)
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

func TestStoreAcquireAfterTerminalJob(t *testing.T) {
	const owner = "desktop-01"

	store := NewStore()

	done := mustCreate(t, store, mustNewJob(t))
	mustAssign(t, store, done.ID, owner)
	mustStart(t, store, done.ID, owner)
	if _, err := store.Complete(done.ID, owner, "done"); err != nil {
		t.Fatalf("Complete() error: %v", err)
	}

	next := mustCreate(t, store, mustNewJob(t))
	acquired := mustAcquire(t, store, next.ID, owner)

	if acquired.State != StateAssigned {
		t.Errorf("State = %q, want %q", acquired.State, StateAssigned)
	}
	if acquired.WorkerID != owner {
		t.Errorf("WorkerID = %q, want %q", acquired.WorkerID, owner)
	}
}

func TestStoreAcquireConcurrent(t *testing.T) {
	const goroutines = 100

	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))

	var (
		successes  atomic.Int32
		notPending atomic.Int32
		unexpected atomic.Int32
	)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		workerID := fmt.Sprintf("worker-%03d", i)

		go func(workerID string) {
			defer wg.Done()
			<-start

			_, err := store.Acquire(j.ID, workerID)
			switch {
			case err == nil:
				successes.Add(1)
			case errors.Is(err, ErrJobNotPending):
				notPending.Add(1)
			default:
				unexpected.Add(1)
				t.Errorf("error inesperado de %s: %v", workerID, err)
			}
		}(workerID)
	}

	close(start)
	wg.Wait()

	if got := successes.Load(); got != 1 {
		t.Fatalf("adquisiciones exitosas = %d, want 1", got)
	}
	if got := notPending.Load(); got != goroutines-1 {
		t.Fatalf("ErrJobNotPending = %d, want %d", got, goroutines-1)
	}
	if got := unexpected.Load(); got != 0 {
		t.Fatalf("errores inesperados = %d, want 0", got)
	}

	final, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if final.State != StateAssigned {
		t.Errorf("estado final = %q, want %q", final.State, StateAssigned)
	}
}

func TestStoreAcquireManyJobsSameWorker(t *testing.T) {
	const (
		jobs     = 100
		workerID = "desktop-01"
	)

	store := NewStore()
	ids := make([]string, 0, jobs)

	for i := 0; i < jobs; i++ {
		j := mustCreate(t, store, mustNewJob(t))
		ids = append(ids, j.ID)
	}

	var (
		successes  atomic.Int32
		busy       atomic.Int32
		unexpected atomic.Int32
	)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(jobs)

	for _, id := range ids {
		go func(id string) {
			defer wg.Done()
			<-start

			_, err := store.Acquire(id, workerID)
			switch {
			case err == nil:
				successes.Add(1)
			case errors.Is(err, ErrWorkerBusy):
				busy.Add(1)
			default:
				unexpected.Add(1)
				t.Errorf("error inesperado: %v", err)
			}
		}(id)
	}

	close(start)
	wg.Wait()

	if got := successes.Load(); got != 1 {
		t.Fatalf("adquisiciones exitosas = %d, want 1", got)
	}
	if got := busy.Load(); got != jobs-1 {
		t.Fatalf("ErrWorkerBusy = %d, want %d", got, jobs-1)
	}
	if got := unexpected.Load(); got != 0 {
		t.Fatalf("errores inesperados = %d, want 0", got)
	}

	assigned := 0
	pending := 0

	for _, id := range ids {
		j, err := store.Get(id)
		if err != nil {
			t.Fatalf("Get(%s) error: %v", id, err)
		}

		switch j.State {
		case StateAssigned:
			assigned++
			if j.WorkerID != workerID {
				t.Errorf(
					"WorkerID = %q, want %q",
					j.WorkerID,
					workerID,
				)
			}
		case StatePending:
			pending++
		default:
			t.Errorf("estado inesperado: %q", j.State)
		}
	}

	if assigned != 1 {
		t.Errorf("jobs asignados = %d, want 1", assigned)
	}
	if pending != jobs-1 {
		t.Errorf("jobs pendientes = %d, want %d", pending, jobs-1)
	}
}
