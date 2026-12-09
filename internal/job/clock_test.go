package job

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestStoreControlledClock(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	j := mustNewJob(t)
	j.CreatedAt = base
	j.UpdatedAt = base
	mustCreate(t, store, j)

	current = current.Add(10 * time.Second)
	assigned := mustAcquire(t, store, j.ID, "desktop-01")
	if !assigned.UpdatedAt.Equal(current) {
		t.Errorf(
			"Acquire() UpdatedAt = %v, want %v",
			assigned.UpdatedAt,
			current,
		)
	}

	current = current.Add(20 * time.Second)
	running := mustStart(t, store, j.ID, "desktop-01")
	if !running.StartedAt.Equal(current) {
		t.Errorf(
			"Start() StartedAt = %v, want %v",
			running.StartedAt,
			current,
		)
	}
	if !running.UpdatedAt.Equal(current) {
		t.Errorf(
			"Start() UpdatedAt = %v, want %v",
			running.UpdatedAt,
			current,
		)
	}

	current = current.Add(15 * time.Second)
	progressed, err := store.UpdateProgress(j.ID, "desktop-01", 42)
	if err != nil {
		t.Fatalf("UpdateProgress() error: %v", err)
	}
	if !progressed.UpdatedAt.Equal(current) {
		t.Errorf(
			"UpdateProgress() UpdatedAt = %v, want %v",
			progressed.UpdatedAt,
			current,
		)
	}

	current = current.Add(5 * time.Second)
	completed, err := store.Complete(j.ID, "desktop-01", "done")
	if err != nil {
		t.Fatalf("Complete() error: %v", err)
	}
	if !completed.UpdatedAt.Equal(current) {
		t.Errorf(
			"Complete() UpdatedAt = %v, want %v",
			completed.UpdatedAt,
			current,
		)
	}
	if !completed.FinishedAt.Equal(current) {
		t.Errorf(
			"Complete() FinishedAt = %v, want %v",
			completed.FinishedAt,
			current,
		)
	}
}

func TestStoreControlledClockFailAndRelease(t *testing.T) {
	base := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	t.Run("fail", func(t *testing.T) {
		current := base

		store := NewStore()
		store.now = func() time.Time {
			return current
		}

		j := mustCreate(t, store, mustNewJob(t))
		current = current.Add(5 * time.Second)
		mustAcquire(t, store, j.ID, "desktop-01")
		current = current.Add(5 * time.Second)
		mustStart(t, store, j.ID, "desktop-01")

		current = current.Add(10 * time.Second)
		failed, err := store.Fail(j.ID, "desktop-01", "boom")
		if err != nil {
			t.Fatalf("Fail() error: %v", err)
		}
		if !failed.UpdatedAt.Equal(current) {
			t.Errorf(
				"Fail() UpdatedAt = %v, want %v",
				failed.UpdatedAt,
				current,
			)
		}
		if !failed.FinishedAt.Equal(current) {
			t.Errorf(
				"Fail() FinishedAt = %v, want %v",
				failed.FinishedAt,
				current,
			)
		}
	})

	t.Run("release", func(t *testing.T) {
		current := base

		store := NewStore()
		store.now = func() time.Time {
			return current
		}

		j := mustCreate(t, store, mustNewJob(t))
		current = current.Add(5 * time.Second)
		mustAcquire(t, store, j.ID, "desktop-01")

		current = current.Add(7 * time.Second)
		released, err := store.Release(j.ID, "desktop-01")
		if err != nil {
			t.Fatalf("Release() error: %v", err)
		}
		if !released.UpdatedAt.Equal(current) {
			t.Errorf(
				"Release() UpdatedAt = %v, want %v",
				released.UpdatedAt,
				current,
			)
		}
	})
}

// safeTestClock permite avanzar el reloj desde otra goroutine sin carreras.
type safeTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *safeTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *safeTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(d)
}

func TestStoreControlledClockConcurrent(t *testing.T) {
	const (
		jobs = 100
		step = time.Second
	)

	base := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	clock := &safeTestClock{now: base}

	store := NewStore()
	store.now = clock.Now

	ids := make([]string, 0, jobs)

	for i := 0; i < jobs; i++ {
		j := mustCreate(t, store, mustNewJob(t))
		ids = append(ids, j.ID)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(jobs + 1)

	go func() {
		defer wg.Done()
		<-start

		for i := 0; i < jobs; i++ {
			clock.Advance(step)
		}
	}()

	for i, id := range ids {
		workerID := fmt.Sprintf("worker-%03d", i)

		go func(id, workerID string) {
			defer wg.Done()
			<-start

			if _, err := store.Acquire(id, workerID); err != nil {
				t.Errorf("Acquire(%s) error: %v", id, err)
			}
		}(id, workerID)
	}

	close(start)
	wg.Wait()

	end := base.Add(jobs * step)

	for _, id := range ids {
		j, err := store.Get(id)
		if err != nil {
			t.Fatalf("Get(%s) error: %v", id, err)
		}

		if j.State != StateAssigned {
			t.Errorf(
				"job %s: State = %q, want %q",
				id,
				j.State,
				StateAssigned,
			)
		}
		if j.UpdatedAt.Before(base) || j.UpdatedAt.After(end) {
			t.Errorf(
				"job %s: UpdatedAt = %v, want between %v and %v",
				id,
				j.UpdatedAt,
				base,
				end,
			)
		}
	}
}
