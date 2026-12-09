package job

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func mustAcquireLeasedJob(
	t *testing.T,
	store *Store,
	workerID string,
	ttl time.Duration,
) Job {
	t.Helper()

	j := mustCreate(t, store, mustNewJob(t))

	acquired, err := store.AcquireWithLease(j.ID, workerID, ttl)
	if err != nil {
		t.Fatalf("AcquireWithLease() error: %v", err)
	}

	return acquired
}

func mustStartLeasedJob(
	t *testing.T,
	store *Store,
	workerID string,
	ttl time.Duration,
) Job {
	t.Helper()

	acquired := mustAcquireLeasedJob(t, store, workerID, ttl)

	started, err := store.Start(acquired.ID, workerID)
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}

	return started
}

func TestAcquireInvalidTTL(t *testing.T) {
	store := NewStore()
	j := mustCreate(t, store, mustNewJob(t))

	for _, ttl := range []time.Duration{0, -time.Second} {
		if _, err := store.AcquireWithLease(
			j.ID,
			"desktop-01",
			ttl,
		); !errors.Is(err, ErrInvalidLeaseTTL) {
			t.Fatalf(
				"AcquireWithLease(ttl=%s) error = %v, want %v",
				ttl,
				err,
				ErrInvalidLeaseTTL,
			)
		}
	}

	persisted, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != StatePending {
		t.Errorf("State = %q, want %q", persisted.State, StatePending)
	}
	if persisted.Attempt != 0 {
		t.Errorf("Attempt = %d, want 0", persisted.Attempt)
	}
	if persisted.LeaseToken != "" {
		t.Errorf("LeaseToken = %q, want vacío", persisted.LeaseToken)
	}
	if !persisted.LeaseExpiresAt.IsZero() {
		t.Errorf(
			"LeaseExpiresAt = %v, want zero",
			persisted.LeaseExpiresAt,
		)
	}
}

func TestRenewValidLease(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	acquired := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	firstExpiry := base.Add(30 * time.Second)
	if !acquired.LeaseExpiresAt.Equal(firstExpiry) {
		t.Errorf(
			"LeaseExpiresAt inicial = %v, want %v",
			acquired.LeaseExpiresAt,
			firstExpiry,
		)
	}

	current = base.Add(10 * time.Second)

	renewed, err := store.RenewLease(
		acquired.ID,
		"desktop-01",
		acquired.LeaseToken,
		60*time.Second,
	)
	if err != nil {
		t.Fatalf("RenewLease() error: %v", err)
	}

	wantExpiry := current.Add(60 * time.Second)
	if !renewed.LeaseExpiresAt.Equal(wantExpiry) {
		t.Errorf(
			"LeaseExpiresAt renovado = %v, want %v",
			renewed.LeaseExpiresAt,
			wantExpiry,
		)
	}
	if !renewed.UpdatedAt.Equal(current) {
		t.Errorf("UpdatedAt = %v, want %v", renewed.UpdatedAt, current)
	}
}

func TestRenewKeepsAttempt(t *testing.T) {
	base := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	acquired := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)
	if acquired.Attempt != 1 {
		t.Fatalf("Attempt inicial = %d, want 1", acquired.Attempt)
	}

	current = base.Add(10 * time.Second)

	renewed, err := store.RenewLease(
		acquired.ID,
		"desktop-01",
		acquired.LeaseToken,
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("RenewLease() error: %v", err)
	}

	if renewed.Attempt != 1 {
		t.Errorf("Attempt renovado = %d, want 1", renewed.Attempt)
	}

	persisted, err := store.Get(acquired.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.Attempt != 1 {
		t.Errorf("Attempt persistido = %d, want 1", persisted.Attempt)
	}
}

func TestRenewWrongToken(t *testing.T) {
	base := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	acquired := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	for _, token := range []string{"wrong-token", ""} {
		if _, err := store.RenewLease(
			acquired.ID,
			"desktop-01",
			token,
			30*time.Second,
		); !errors.Is(err, ErrLeaseMismatch) {
			t.Fatalf(
				"RenewLease(token=%q) error = %v, want %v",
				token,
				err,
				ErrLeaseMismatch,
			)
		}
	}
}

func TestRenewWrongWorker(t *testing.T) {
	base := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	acquired := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	if _, err := store.RenewLease(
		acquired.ID,
		"intruder",
		acquired.LeaseToken,
		30*time.Second,
	); !errors.Is(err, ErrWorkerMismatch) {
		t.Fatalf(
			"RenewLease() error = %v, want %v",
			err,
			ErrWorkerMismatch,
		)
	}
}

func TestRenewExpiredLease(t *testing.T) {
	base := time.Date(2026, 1, 6, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	acquired := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	current = base.Add(31 * time.Second)

	if _, err := store.RenewLease(
		acquired.ID,
		"desktop-01",
		acquired.LeaseToken,
		30*time.Second,
	); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf(
			"RenewLease() error = %v, want %v",
			err,
			ErrLeaseExpired,
		)
	}
}

func TestRenewAtExactExpiration(t *testing.T) {
	base := time.Date(2026, 1, 7, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	acquired := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	current = base.Add(30 * time.Second)

	if _, err := store.RenewLease(
		acquired.ID,
		"desktop-01",
		acquired.LeaseToken,
		30*time.Second,
	); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf(
			"RenewLease() en expiración exacta error = %v, want %v",
			err,
			ErrLeaseExpired,
		)
	}
}

func TestReapValidLease(t *testing.T) {
	base := time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	acquired := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	current = base.Add(29 * time.Second)

	reaped := store.ReapExpiredLeases(3)
	if len(reaped) != 0 {
		t.Fatalf("len(reaped) = %d, want 0", len(reaped))
	}

	persisted, err := store.Get(acquired.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != StateRunning {
		t.Errorf("State = %q, want %q", persisted.State, StateRunning)
	}
	if persisted.WorkerID != "desktop-01" {
		t.Errorf("WorkerID = %q, want %q", persisted.WorkerID, "desktop-01")
	}
	if persisted.LeaseToken != acquired.LeaseToken {
		t.Errorf(
			"LeaseToken = %q, want %q",
			persisted.LeaseToken,
			acquired.LeaseToken,
		)
	}
	if !persisted.LeaseExpiresAt.Equal(acquired.LeaseExpiresAt) {
		t.Errorf(
			"LeaseExpiresAt = %v, want %v",
			persisted.LeaseExpiresAt,
			acquired.LeaseExpiresAt,
		)
	}
	if persisted.Attempt != 1 {
		t.Errorf("Attempt = %d, want 1", persisted.Attempt)
	}
}

func TestReacquireExpiredJob(t *testing.T) {
	base := time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	first := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)
	if first.Attempt != 1 {
		t.Fatalf("Attempt inicial = %d, want 1", first.Attempt)
	}

	firstToken := first.LeaseToken
	if firstToken == "" {
		t.Fatal("LeaseToken inicial vacío")
	}

	current = base.Add(31 * time.Second)

	reaped := store.ReapExpiredLeases(3)
	if len(reaped) != 1 {
		t.Fatalf("len(reaped) = %d, want 1", len(reaped))
	}
	if reaped[0].State != StatePending {
		t.Fatalf(
			"estado reapeado = %q, want %q",
			reaped[0].State,
			StatePending,
		)
	}
	if reaped[0].Attempt != 1 {
		t.Fatalf("Attempt reapeado = %d, want 1", reaped[0].Attempt)
	}

	second, err := store.AcquireWithLease(
		first.ID,
		"desktop-01",
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() segunda vez error: %v", err)
	}

	if second.Attempt != 2 {
		t.Errorf("Attempt = %d, want 2", second.Attempt)
	}
	if second.LeaseToken == firstToken {
		t.Error("LeaseToken no cambió tras la re-adquisición")
	}
	if second.LeaseToken == "" {
		t.Error("LeaseToken vacío tras la re-adquisición")
	}

	wantExpiry := current.Add(30 * time.Second)
	if !second.LeaseExpiresAt.Equal(wantExpiry) {
		t.Errorf(
			"LeaseExpiresAt = %v, want %v",
			second.LeaseExpiresAt,
			wantExpiry,
		)
	}

	_, err = store.RenewLease(
		first.ID,
		"desktop-01",
		firstToken,
		30*time.Second,
	)
	if !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("expected ErrLeaseMismatch, got %v", err)
	}
}

func TestConcurrentAcquireWithLease(t *testing.T) {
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

			_, err := store.AcquireWithLease(
				j.ID,
				workerID,
				30*time.Second,
			)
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
		t.Fatalf(
			"ErrJobNotPending = %d, want %d",
			got,
			goroutines-1,
		)
	}
	if got := unexpected.Load(); got != 0 {
		t.Fatalf("errores inesperados = %d, want 0", got)
	}

	final, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if final.State != StateAssigned {
		t.Errorf("State = %q, want %q", final.State, StateAssigned)
	}
	if final.Attempt != 1 {
		t.Errorf("Attempt = %d, want 1", final.Attempt)
	}
	if final.LeaseToken == "" {
		t.Error("LeaseToken vacío")
	}
}
