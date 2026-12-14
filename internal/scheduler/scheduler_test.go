package scheduler

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

func TestTryAssign(t *testing.T) {
	jobs := job.NewStore()
	workers := worker.NewRegistry()

	s := New(jobs, workers, 30*time.Second)

	workers.Register(worker.Worker{
		ID:           "desktop-01",
		State:        worker.StateIdle,
		Capabilities: []string{"simulation"},
	})

	j, err := job.New(job.TypeSimulation, "test input")
	if err != nil {
		t.Fatal(err)
	}

	if err := jobs.Create(j); err != nil {
		t.Fatal(err)
	}

	assigned, ok, err := s.TryAssign("desktop-01")
	if err != nil {
		t.Fatal(err)
	}

	if !ok {
		t.Fatal("expected job assignment")
	}

	if assigned.ID != j.ID {
		t.Fatalf("expected job %s, got %s", j.ID, assigned.ID)
	}

	if assigned.State != job.StateAssigned {
		t.Fatalf(
			"expected assigned, got %s",
			assigned.State,
		)
	}
}

func mustNewPendingJob(t *testing.T, typ job.Type, createdAt time.Time) job.Job {
	t.Helper()

	input := "input"
	if typ == job.TypeOCR {
		input = `{"document_id":"8b0f3c1e-1111-4222-8333-944444444444"}`
	}

	j, err := job.New(typ, input)
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	j.CreatedAt = createdAt

	return j
}

func mustCreateJob(t *testing.T, jobs *job.Store, j job.Job) job.Job {
	t.Helper()

	if err := jobs.Create(j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	return j
}

func mustRegisterWorker(
	t *testing.T,
	workers *worker.Registry,
	id string,
	state worker.State,
	caps ...string,
) {
	t.Helper()

	workers.Register(worker.Worker{
		ID:           id,
		State:        state,
		Capabilities: caps,
	})
}

func assertJobState(t *testing.T, jobs *job.Store, id string, want job.State) {
	t.Helper()

	got, err := jobs.Get(id)
	if err != nil {
		t.Fatalf("Get(%q) error = %v", id, err)
	}
	if got.State != want {
		t.Errorf("job %q State = %q, want %q", id, got.State, want)
	}
}

func TestUnknownWorker(t *testing.T) {
	jobs := job.NewStore()
	workers := worker.NewRegistry()
	s := New(jobs, workers, 30*time.Second)

	j := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeSimulation, time.Now()))

	assigned, ok, err := s.TryAssign("ghost")
	if err != nil {
		t.Fatalf("TryAssign() error = %v", err)
	}
	if ok {
		t.Fatalf("TryAssign() ok = true (job %s), want false", assigned.ID)
	}

	assertJobState(t, jobs, j.ID, job.StatePending)
}

func TestPausedWorker(t *testing.T) {
	jobs := job.NewStore()
	workers := worker.NewRegistry()
	s := New(jobs, workers, 30*time.Second)

	mustRegisterWorker(t, workers, "w1", worker.StatePaused, "simulation")
	j := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeSimulation, time.Now()))

	assigned, ok, err := s.TryAssign("w1")
	if err != nil {
		t.Fatalf("TryAssign() error = %v", err)
	}
	if ok {
		t.Fatalf("TryAssign() ok = true (job %s), want false", assigned.ID)
	}

	assertJobState(t, jobs, j.ID, job.StatePending)
}

func TestBusyWorker(t *testing.T) {
	jobs := job.NewStore()
	workers := worker.NewRegistry()
	s := New(jobs, workers, 30*time.Second)

	mustRegisterWorker(t, workers, "w1", worker.StateBusy, "simulation")
	j := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeSimulation, time.Now()))

	assigned, ok, err := s.TryAssign("w1")
	if err != nil {
		t.Fatalf("TryAssign() error = %v", err)
	}
	if ok {
		t.Fatalf("TryAssign() ok = true (job %s), want false", assigned.ID)
	}

	assertJobState(t, jobs, j.ID, job.StatePending)
}

func TestOfflineWorker(t *testing.T) {
	jobs := job.NewStore()
	workers := worker.NewRegistry()

	// TTL cero: cualquier worker registrado se considera OFFLINE sin esperar.
	s := New(jobs, workers, 0)

	mustRegisterWorker(t, workers, "w1", worker.StateIdle, "simulation")
	j := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeSimulation, time.Now()))

	assigned, ok, err := s.TryAssign("w1")
	if err != nil {
		t.Fatalf("TryAssign() error = %v", err)
	}
	if ok {
		t.Fatalf("TryAssign() ok = true (job %s), want false", assigned.ID)
	}

	assertJobState(t, jobs, j.ID, job.StatePending)
}

func TestNoPendingJobs(t *testing.T) {
	jobs := job.NewStore()
	workers := worker.NewRegistry()
	s := New(jobs, workers, 30*time.Second)

	mustRegisterWorker(t, workers, "w1", worker.StateIdle, "simulation")

	assigned, ok, err := s.TryAssign("w1")
	if err != nil {
		t.Fatalf("TryAssign() error = %v, want nil", err)
	}
	if ok {
		t.Fatalf("TryAssign() ok = true (job %s), want false", assigned.ID)
	}
}

func TestIncompatibleJob(t *testing.T) {
	jobs := job.NewStore()
	workers := worker.NewRegistry()
	s := New(jobs, workers, 30*time.Second)

	mustRegisterWorker(t, workers, "w1", worker.StateIdle, "simulation")
	j := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeOCR, time.Now()))

	assigned, ok, err := s.TryAssign("w1")
	if err != nil {
		t.Fatalf("TryAssign() error = %v", err)
	}
	if ok {
		t.Fatalf("TryAssign() ok = true (job %s), want false", assigned.ID)
	}

	assertJobState(t, jobs, j.ID, job.StatePending)
}

func TestOldestCompatibleJob(t *testing.T) {
	jobs := job.NewStore()
	workers := worker.NewRegistry()
	s := New(jobs, workers, 30*time.Second)

	mustRegisterWorker(t, workers, "w1", worker.StateIdle, "ocr")

	base := time.Now()

	oldIncompatible := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeSimulation, base.Add(0)))
	oldCompatible := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeOCR, base.Add(1*time.Second)))
	newCompatible := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeOCR, base.Add(2*time.Second)))

	assigned, ok, err := s.TryAssign("w1")
	if err != nil {
		t.Fatalf("TryAssign() error = %v", err)
	}
	if !ok {
		t.Fatal("TryAssign() ok = false, want true")
	}
	if assigned.ID != oldCompatible.ID {
		t.Fatalf("asignado %q, want %q (pendiente compatible más antiguo)", assigned.ID, oldCompatible.ID)
	}

	assertJobState(t, jobs, oldIncompatible.ID, job.StatePending)
	assertJobState(t, jobs, oldCompatible.ID, job.StateAssigned)
	assertJobState(t, jobs, newCompatible.ID, job.StatePending)
}

func TestWorkerCapacity(t *testing.T) {
	jobs := job.NewStore()
	workers := worker.NewRegistry()
	s := New(jobs, workers, 30*time.Second)

	mustRegisterWorker(t, workers, "w1", worker.StateIdle, "simulation")

	base := time.Now()
	first := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeSimulation, base.Add(0)))
	second := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeSimulation, base.Add(1*time.Second)))

	assigned, ok, err := s.TryAssign("w1")
	if err != nil {
		t.Fatalf("TryAssign() error = %v", err)
	}
	if !ok {
		t.Fatal("TryAssign() ok = false, want true")
	}
	if assigned.ID != first.ID {
		t.Fatalf("asignado %q, want %q", assigned.ID, first.ID)
	}

	assigned, ok, err = s.TryAssign("w1")
	if err != nil {
		t.Fatalf("segunda TryAssign() error = %v", err)
	}
	if ok {
		t.Fatalf("segunda TryAssign() ok = true (job %s), want false", assigned.ID)
	}

	assertJobState(t, jobs, first.ID, job.StateAssigned)
	assertJobState(t, jobs, second.ID, job.StatePending)
}

func TestCapacityAfterCompletion(t *testing.T) {
	jobs := job.NewStore()
	workers := worker.NewRegistry()
	s := New(jobs, workers, 30*time.Second)

	mustRegisterWorker(t, workers, "w1", worker.StateIdle, "simulation")

	base := time.Now()
	first := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeSimulation, base.Add(0)))
	second := mustCreateJob(t, jobs, mustNewPendingJob(t, job.TypeSimulation, base.Add(1*time.Second)))

	assigned, ok, err := s.TryAssign("w1")
	if err != nil {
		t.Fatalf("TryAssign() error = %v", err)
	}
	if !ok || assigned.ID != first.ID {
		t.Fatalf("primera asignación = (%q, %v), want (%q, true)", assigned.ID, ok, first.ID)
	}

	if _, err := jobs.Start(first.ID, "w1"); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if _, err := jobs.Complete(first.ID, "w1", "done"); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	next, ok, err := s.TryAssign("w1")
	if err != nil {
		t.Fatalf("TryAssign() tras completar error = %v", err)
	}
	if !ok {
		t.Fatal("TryAssign() tras completar ok = false, want true")
	}
	if next.ID != second.ID {
		t.Fatalf("asignado %q, want %q", next.ID, second.ID)
	}

	assertJobState(t, jobs, second.ID, job.StateAssigned)
}

func TestConcurrentScheduling(t *testing.T) {
	const goroutines = 50

	jobs := job.NewStore()
	workers := worker.NewRegistry()
	s := New(jobs, workers, 30*time.Second)

	mustRegisterWorker(t, workers, "w1", worker.StateIdle, "simulation")

	base := time.Now()
	created := make([]job.Job, 0, 5)
	for i := 0; i < 5; i++ {
		j := mustNewPendingJob(t, job.TypeSimulation, base.Add(time.Duration(i)*time.Second))
		created = append(created, mustCreateJob(t, jobs, j))
	}

	var (
		successes  atomic.Int32
		unexpected atomic.Int32
	)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			<-start

			_, ok, err := s.TryAssign("w1")
			switch {
			case err != nil:
				unexpected.Add(1)
			case ok:
				successes.Add(1)
			}
		}()
	}

	close(start)
	wg.Wait()

	if got := unexpected.Load(); got != 0 {
		t.Fatalf("errores inesperados = %d, want 0", got)
	}
	if got := successes.Load(); got != 1 {
		t.Fatalf("asignaciones exitosas = %d, want 1", got)
	}

	active := 0
	for _, j := range created {
		got, err := jobs.Get(j.ID)
		if err != nil {
			t.Fatalf("Get(%q) error = %v", j.ID, err)
		}
		if got.State == job.StateAssigned || got.State == job.StateRunning {
			active++
			if got.WorkerID != "w1" {
				t.Errorf("job activo %q asignado a %q, want w1", got.ID, got.WorkerID)
			}
		}
	}
	if active != 1 {
		t.Fatalf("jobs activos = %d, want 1", active)
	}
}

func TestConcurrentSchedulingWithManyJobs(t *testing.T) {
	const (
		jobsCount  = 100
		goroutines = 100
	)

	jobs := job.NewStore()
	workers := worker.NewRegistry()
	s := New(jobs, workers, 30*time.Second)

	mustRegisterWorker(t, workers, "desktop-01", worker.StateIdle, "simulation")

	base := time.Now()
	created := make([]job.Job, 0, jobsCount)
	for i := 0; i < jobsCount; i++ {
		j := mustNewPendingJob(t, job.TypeSimulation, base.Add(time.Duration(i)*time.Millisecond))
		created = append(created, mustCreateJob(t, jobs, j))
	}

	var (
		successes   atomic.Int32
		notAssigned atomic.Int32
		unexpected  atomic.Int32
		winner      atomic.Value // string
	)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			<-start

			assigned, ok, err := s.TryAssign("desktop-01")
			switch {
			case err != nil:
				unexpected.Add(1)
			case ok:
				successes.Add(1)
				winner.Store(assigned.ID)
			default:
				notAssigned.Add(1)
			}
		}()
	}

	close(start)
	wg.Wait()

	if got := unexpected.Load(); got != 0 {
		t.Fatalf("errores inesperados = %d, want 0", got)
	}
	if got := successes.Load(); got != 1 {
		t.Fatalf("asignaciones exitosas = %d, want 1", got)
	}
	if got := notAssigned.Load(); got != goroutines-1 {
		t.Fatalf("llamadas sin asignación = %d, want %d", got, goroutines-1)
	}

	if got := len(jobs.ListPending()); got != jobsCount-1 {
		t.Fatalf("pendientes = %d, want %d", got, jobsCount-1)
	}

	winnerID, _ := winner.Load().(string)
	if winnerID == "" {
		t.Fatal("no se registró job ganador")
	}

	winnerJob, err := jobs.Get(winnerID)
	if err != nil {
		t.Fatalf("Get(%q) error = %v", winnerID, err)
	}
	if winnerJob.State != job.StateAssigned {
		t.Errorf("job ganador State = %q, want %q", winnerJob.State, job.StateAssigned)
	}
	if winnerJob.WorkerID != "desktop-01" {
		t.Errorf("job ganador WorkerID = %q, want %q", winnerJob.WorkerID, "desktop-01")
	}

	assignedCount := 0
	for _, j := range created {
		got, err := jobs.Get(j.ID)
		if err != nil {
			t.Fatalf("Get(%q) error = %v", j.ID, err)
		}
		if got.State == job.StateAssigned {
			assignedCount++
		}
	}
	if assignedCount != 1 {
		t.Fatalf("jobs asignados = %d, want 1", assignedCount)
	}

	if _, err := jobs.Start(winnerID, "desktop-01"); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if _, err := jobs.Complete(winnerID, "desktop-01", "done"); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	next, ok, err := s.TryAssign("desktop-01")
	if err != nil {
		t.Fatalf("TryAssign() tras completar error = %v", err)
	}
	if !ok {
		t.Fatal("TryAssign() tras completar ok = false, want true")
	}
	if next.ID == winnerID {
		t.Fatalf("se reasignó el job ganador %q, want otro job", winnerID)
	}
	if next.WorkerID != "desktop-01" {
		t.Errorf("nuevo job WorkerID = %q, want %q", next.WorkerID, "desktop-01")
	}

	if got := len(jobs.ListPending()); got != jobsCount-2 {
		t.Fatalf("pendientes tras nueva asignación = %d, want %d", got, jobsCount-2)
	}
}
