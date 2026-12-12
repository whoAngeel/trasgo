package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/job"
)

func newLeaseTestStore(
	t *testing.T,
	now time.Time,
) (*JobStore, *sql.DB) {
	t.Helper()

	store, db := newJobStoreTest(t)
	store.now = func() time.Time { return now }

	return store, db
}

func TestAcquireWithLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	got, err := store.AcquireWithLease(
		ctx, j.ID, "desktop-01", "req-1", 30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error = %v", err)
	}

	if got.State != job.StateAssigned {
		t.Errorf("State = %q, want %q", got.State, job.StateAssigned)
	}
	if got.WorkerID != "desktop-01" {
		t.Errorf("WorkerID = %q, want desktop-01", got.WorkerID)
	}
	if got.AcquireRequestID != "req-1" {
		t.Errorf("AcquireRequestID = %q, want req-1", got.AcquireRequestID)
	}
	if got.Attempt != 1 {
		t.Errorf("Attempt = %d, want 1", got.Attempt)
	}
	if got.LeaseToken == "" {
		t.Error("LeaseToken vacío")
	}
	if want := now.Add(30 * time.Second); !got.LeaseExpiresAt.Equal(want) {
		t.Errorf("LeaseExpiresAt = %v, want %v", got.LeaseExpiresAt, want)
	}
	if !got.UpdatedAt.Equal(now) {
		t.Errorf("UpdatedAt = %v, want %v", got.UpdatedAt, now)
	}

	// Persistido: un Get independiente devuelve el mismo lease.
	persisted, err := store.Get(ctx, j.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if persisted.LeaseToken != got.LeaseToken || persisted.Attempt != 1 {
		t.Fatalf("persisted = %+v, got = %+v", persisted, got)
	}
}

func TestAcquireIdempotent(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	first, err := store.AcquireWithLease(
		ctx, j.ID, "desktop-01", "req-1", 30*time.Second,
	)
	if err != nil {
		t.Fatalf("primera adquisición error = %v", err)
	}

	second, err := store.AcquireWithLease(
		ctx, j.ID, "desktop-01", "req-1", 30*time.Second,
	)
	if err != nil {
		t.Fatalf("segunda adquisición error = %v", err)
	}

	if second.LeaseToken != first.LeaseToken || second.Attempt != first.Attempt {
		t.Fatalf("lease distinto: %+v vs %+v", second, first)
	}
	if !second.LeaseExpiresAt.Equal(first.LeaseExpiresAt) {
		t.Fatalf(
			"expiración cambió: %v vs %v",
			second.LeaseExpiresAt, first.LeaseExpiresAt,
		)
	}
}

func TestAcquireWithLeaseExpiredRequest(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if _, err := store.AcquireWithLease(
		ctx, j.ID, "desktop-01", "req-1", 30*time.Second,
	); err != nil {
		t.Fatalf("AcquireWithLease() error = %v", err)
	}

	// Avanzar el reloj más allá del vencimiento.
	store.now = func() time.Time { return now.Add(31 * time.Second) }

	_, err := store.AcquireWithLease(
		ctx, j.ID, "desktop-01", "req-1", 30*time.Second,
	)
	if !errors.Is(err, job.ErrLeaseExpired) {
		t.Fatalf("error = %v, want ErrLeaseExpired", err)
	}
}

func TestAcquireDifferentRequest(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if _, err := store.AcquireWithLease(
		ctx, j.ID, "desktop-01", "req-1", 30*time.Second,
	); err != nil {
		t.Fatalf("AcquireWithLease() error = %v", err)
	}

	_, err := store.AcquireWithLease(
		ctx, j.ID, "desktop-01", "req-2", 30*time.Second,
	)
	if !errors.Is(err, job.ErrJobNotPending) {
		t.Fatalf("error = %v, want ErrJobNotPending", err)
	}
}

func TestAcquireWithLeaseTerminal(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, db := newLeaseTestStore(t, now)
	ctx := context.Background()

	_, err := db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, input, state, progress, result,
			created_at, updated_at, finished_at
		) VALUES ('done', 'simulation', 'in', 'completed', 100, 'ok', 0, 0, 0)`)
	if err != nil {
		t.Fatalf("insert completed: %v", err)
	}

	_, err = store.AcquireWithLease(
		ctx, "done", "desktop-01", "req-1", 30*time.Second,
	)
	if !errors.Is(err, job.ErrJobTerminal) {
		t.Fatalf("error = %v, want ErrJobTerminal", err)
	}
}

func TestAcquireWithLeaseWorkerBusy(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	first := newPendingJob(t, 1_000)
	second := newPendingJob(t, 2_000)
	for _, j := range []job.Job{first, second} {
		if err := store.Create(ctx, j); err != nil {
			t.Fatalf("Create() error = %v", err)
		}
	}

	if _, err := store.AcquireWithLease(
		ctx, first.ID, "desktop-01", "req-1", 30*time.Second,
	); err != nil {
		t.Fatalf("primera adquisición error = %v", err)
	}

	_, err := store.AcquireWithLease(
		ctx, second.ID, "desktop-01", "req-2", 30*time.Second,
	)
	if !errors.Is(err, job.ErrWorkerBusy) {
		t.Fatalf("error = %v, want ErrWorkerBusy", err)
	}
}

func TestAcquireWithLeaseNotFound(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)

	_, err := store.AcquireWithLease(
		context.Background(), "missing", "desktop-01", "req-1",
		30*time.Second,
	)
	if !errors.Is(err, job.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestAcquireWithLeaseValidation(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	tests := []struct {
		name      string
		workerID  string
		requestID string
		ttl       time.Duration
		want      error
	}{
		{"ttl cero", "desktop-01", "req", 0, job.ErrInvalidLeaseTTL},
		{"ttl sub-milisegundo", "desktop-01", "req", 500 * time.Microsecond, job.ErrInvalidLeaseTTL},
		{"worker vacío", " ", "req", 30 * time.Second, job.ErrInvalidWorkerID},
		{"request vacío", "desktop-01", "\t", 30 * time.Second, job.ErrInvalidRequestID},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := store.AcquireWithLease(
				ctx, j.ID, tt.workerID, tt.requestID, tt.ttl,
			)
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

// TestConcurrentAcquireSameJob valida que solo una adquisición gana y el
// resto recibe ErrJobNotPending, sin corromper el job.
func TestConcurrentAcquireSameJob(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	const goroutines = 20

	var (
		mu         sync.Mutex
		success    int
		notPending int
		unexpected error
	)

	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()

			_, err := store.AcquireWithLease(
				ctx,
				j.ID,
				"desktop-01",
				fmt.Sprintf("req-%d", i),
				30*time.Second,
			)

			mu.Lock()
			defer mu.Unlock()

			switch {
			case err == nil:
				success++
			case errors.Is(err, job.ErrJobNotPending):
				notPending++
			default:
				unexpected = err
			}
		}(i)
	}
	wg.Wait()

	if unexpected != nil {
		t.Fatalf("error inesperado = %v", unexpected)
	}
	if success != 1 {
		t.Fatalf("success = %d, want 1", success)
	}
	if notPending != goroutines-1 {
		t.Fatalf("notPending = %d, want %d", notPending, goroutines-1)
	}
}

func mustAcquireRef(
	t *testing.T,
	store *JobStore,
	ctx context.Context,
	jobID string,
	ttl time.Duration,
) job.LeaseRef {
	t.Helper()

	acquired, err := store.AcquireWithLease(
		ctx, jobID, "desktop-01", "req-1", ttl,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error = %v", err)
	}

	return job.LeaseRef{
		WorkerID: acquired.WorkerID,
		Attempt:  acquired.Attempt,
		Token:    acquired.LeaseToken,
	}
}

func TestRenewLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)

	later := now.Add(5 * time.Second)
	store.now = func() time.Time { return later }

	renewed, err := store.RenewLease(ctx, j.ID, ref, 60*time.Second)
	if err != nil {
		t.Fatalf("RenewLease() error = %v", err)
	}

	wantExpiry := later.Add(60 * time.Second)
	if !renewed.LeaseExpiresAt.Equal(wantExpiry) {
		t.Errorf(
			"LeaseExpiresAt = %v, want %v",
			renewed.LeaseExpiresAt, wantExpiry,
		)
	}
	if !renewed.UpdatedAt.Equal(later) {
		t.Errorf("UpdatedAt = %v, want %v", renewed.UpdatedAt, later)
	}

	persisted, err := store.Get(ctx, j.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if !persisted.LeaseExpiresAt.Equal(wantExpiry) {
		t.Errorf(
			"persistido LeaseExpiresAt = %v, want %v",
			persisted.LeaseExpiresAt, wantExpiry,
		)
	}
}

func TestRenewLeaseWrongToken(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)
	ref.Token = "wrong-token"

	_, err := store.RenewLease(ctx, j.ID, ref, 30*time.Second)
	if !errors.Is(err, job.ErrLeaseMismatch) {
		t.Fatalf("error = %v, want ErrLeaseMismatch", err)
	}
}

func TestRenewLeaseWrongWorker(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)
	ref.WorkerID = "other-worker"

	_, err := store.RenewLease(ctx, j.ID, ref, 30*time.Second)
	if !errors.Is(err, job.ErrWorkerMismatch) {
		t.Fatalf("error = %v, want ErrWorkerMismatch", err)
	}
}

func TestRenewStaleAttempt(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)
	ref.Attempt = 0

	_, err := store.RenewLease(ctx, j.ID, ref, 30*time.Second)
	if !errors.Is(err, job.ErrStaleAttempt) {
		t.Fatalf("error = %v, want ErrStaleAttempt", err)
	}
}

func TestRenewExpiredLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)

	store.now = func() time.Time { return now.Add(31 * time.Second) }

	_, err := store.RenewLease(ctx, j.ID, ref, 30*time.Second)
	if !errors.Is(err, job.ErrLeaseExpired) {
		t.Fatalf("error = %v, want ErrLeaseExpired", err)
	}
}

func TestRenewLeaseInvalidTTL(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)

	for _, ttl := range []time.Duration{0, 500 * time.Microsecond} {
		if _, err := store.RenewLease(
			ctx, j.ID, ref, ttl,
		); !errors.Is(err, job.ErrInvalidLeaseTTL) {
			t.Fatalf(
				"ttl %s: error = %v, want ErrInvalidLeaseTTL",
				ttl, err,
			)
		}
	}
}

func TestRenewLeaseNotFound(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)

	_, err := store.RenewLease(
		context.Background(), "missing", job.LeaseRef{}, 30*time.Second,
	)
	if !errors.Is(err, job.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
}

func TestRenewLeaseInvalidState(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	ref := job.LeaseRef{
		WorkerID: "desktop-01",
		Attempt:  1,
		Token:    "token",
	}

	_, err := store.RenewLease(ctx, j.ID, ref, 30*time.Second)
	if !errors.Is(err, job.ErrInvalidTransition) {
		t.Fatalf("error = %v, want ErrInvalidTransition", err)
	}
}

// TestConcurrentAcquireDifferentJobs valida que un worker mantiene un único
// job activo aunque intente adquirir varios en paralelo.
func TestConcurrentAcquireDifferentJobs(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	const jobs = 10

	ids := make([]string, jobs)
	for i := range ids {
		j := newPendingJob(t, int64(i+1))
		if err := store.Create(ctx, j); err != nil {
			t.Fatalf("Create() error = %v", err)
		}
		ids[i] = j.ID
	}

	var (
		mu         sync.Mutex
		success    int
		workerBusy int
		unexpected error
	)

	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()

			_, err := store.AcquireWithLease(
				ctx,
				ids[i],
				"desktop-01",
				fmt.Sprintf("req-%d", i),
				30*time.Second,
			)

			mu.Lock()
			defer mu.Unlock()

			switch {
			case err == nil:
				success++
			case errors.Is(err, job.ErrWorkerBusy):
				workerBusy++
			default:
				unexpected = err
			}
		}(i)
	}
	wg.Wait()

	if unexpected != nil {
		t.Fatalf("error inesperado = %v", unexpected)
	}
	if success != 1 {
		t.Fatalf("success = %d, want 1", success)
	}
	if workerBusy != jobs-1 {
		t.Fatalf("workerBusy = %d, want %d", workerBusy, jobs-1)
	}
}

func TestStartWithLease(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)

	later := now.Add(2 * time.Second)
	store.now = func() time.Time { return later }

	started, err := store.StartWithLease(ctx, j.ID, ref)
	if err != nil {
		t.Fatalf("StartWithLease() error = %v", err)
	}

	if started.State != job.StateRunning {
		t.Errorf("State = %q, want %q", started.State, job.StateRunning)
	}
	if !started.StartedAt.Equal(later) {
		t.Errorf("StartedAt = %v, want %v", started.StartedAt, later)
	}
	if !started.UpdatedAt.Equal(later) {
		t.Errorf("UpdatedAt = %v, want %v", started.UpdatedAt, later)
	}
}

func TestStartIdempotent(t *testing.T) {
	now := time.UnixMilli(1_000).UTC()
	store, _ := newLeaseTestStore(t, now)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	ref := mustAcquireRef(t, store, ctx, j.ID, 30*time.Second)

	later := now.Add(2 * time.Second)
	store.now = func() time.Time { return later }

	first, err := store.StartWithLease(ctx, j.ID, ref)
	if err != nil {
		t.Fatalf("primer StartWithLease() error = %v", err)
	}

	evenLater := later.Add(5 * time.Second)
	store.now = func() time.Time { return evenLater }

	second, err := store.StartWithLease(ctx, j.ID, ref)
	if err != nil {
		t.Fatalf("segundo StartWithLease() error = %v", err)
	}

	if !second.StartedAt.Equal(first.StartedAt) {
		t.Fatalf(
			"StartedAt cambió: %v -> %v",
			first.StartedAt, second.StartedAt,
		)
	}
}

// TestLeasePersistenceAfterReopen valida que la autorización sobrevive a un
// cierre normal y a la reapertura con una conexión y un JobStore nuevos.
func TestLeasePersistenceAfterReopen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	path := filepath.Join(t.TempDir(), "lease.db")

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
	acquired, err := store1.AcquireWithLease(
		ctx, j.ID, "desktop-01", "req-1", 30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error = %v", err)
	}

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
	store2.now = func() time.Time { return now }

	got, err := store2.Get(ctx, j.ID)
	if err != nil {
		t.Fatalf("Get() tras reabrir error = %v", err)
	}
	if got.State != job.StateAssigned ||
		got.WorkerID != "desktop-01" ||
		got.Attempt != 1 {
		t.Fatalf("lease no persistido: %+v", got)
	}
	if got.AcquireRequestID != "req-1" {
		t.Fatalf(
			"AcquireRequestID = %q, want req-1",
			got.AcquireRequestID,
		)
	}
	if got.LeaseToken == "" || got.LeaseToken != acquired.LeaseToken {
		t.Fatalf(
			"token = %q, want %q",
			got.LeaseToken, acquired.LeaseToken,
		)
	}
	if !got.LeaseExpiresAt.Equal(acquired.LeaseExpiresAt) {
		t.Fatalf(
			"expiry = %v, want %v",
			got.LeaseExpiresAt, acquired.LeaseExpiresAt,
		)
	}

	// Idempotencia tras reabrir: el mismo request conserva el lease.
	reacquired, err := store2.AcquireWithLease(
		ctx, j.ID, "desktop-01", "req-1", 30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() idempotente error = %v", err)
	}
	if reacquired.LeaseToken != got.LeaseToken ||
		reacquired.Attempt != got.Attempt ||
		!reacquired.LeaseExpiresAt.Equal(got.LeaseExpiresAt) {
		t.Fatalf(
			"idempotente devolvió otro lease: %+v vs %+v",
			reacquired, got,
		)
	}

	// Renovación con el LeaseRef original tras avanzar el reloj.
	later := now.Add(5 * time.Second)
	store2.now = func() time.Time { return later }

	ref := job.LeaseRef{
		WorkerID: got.WorkerID,
		Attempt:  got.Attempt,
		Token:    got.LeaseToken,
	}
	renewed, err := store2.RenewLease(ctx, j.ID, ref, 30*time.Second)
	if err != nil {
		t.Fatalf("RenewLease() tras reabrir error = %v", err)
	}
	if want := later.Add(30 * time.Second); !renewed.LeaseExpiresAt.Equal(
		want,
	) {
		t.Fatalf(
			"expiry renovada = %v, want %v",
			renewed.LeaseExpiresAt, want,
		)
	}

	// La autorización persiste: el ref recuperado sigue sirviendo.
	started, err := store2.StartWithLease(ctx, j.ID, ref)
	if err != nil {
		t.Fatalf("StartWithLease() tras reabrir error = %v", err)
	}
	if started.State != job.StateRunning {
		t.Fatalf("State = %q, want %q", started.State, job.StateRunning)
	}
}
