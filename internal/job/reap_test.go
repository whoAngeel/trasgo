package job

import (
	"testing"
	"time"
)

func attachLease(
	t *testing.T,
	store *Store,
	jobID string,
	attempt uint64,
	expiresAt time.Time,
) Job {
	t.Helper()

	store.mu.Lock()
	defer store.mu.Unlock()

	j := store.jobs[jobID]
	j.Attempt = attempt
	j.AcquireRequestID = "request-" + j.ID
	j.LeaseToken = "lease-token"
	j.LeaseExpiresAt = expiresAt
	j.Progress = 50

	store.jobs[jobID] = j

	return j
}

func mustRunningLeasedJob(
	t *testing.T,
	store *Store,
	workerID string,
	attempt uint64,
	expiresAt time.Time,
) Job {
	t.Helper()

	j := mustCreate(t, store, mustNewJob(t))
	mustAcquire(t, store, j.ID, workerID)
	mustStart(t, store, j.ID, workerID)

	return attachLease(t, store, j.ID, attempt, expiresAt)
}

func TestReapExpiredRunningJob(t *testing.T) {
	base := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	leased := mustRunningLeasedJob(
		t, store, "desktop-01", 1, base.Add(30*time.Second),
	)

	current = base.Add(31 * time.Second)

	reaped := store.ReapExpiredLeases(3)
	if len(reaped) != 1 {
		t.Fatalf("len(reaped) = %d, want 1", len(reaped))
	}

	got := reaped[0]
	if got.ID != leased.ID {
		t.Errorf("ID = %q, want %q", got.ID, leased.ID)
	}
	if got.State != StatePending {
		t.Errorf("State = %q, want %q", got.State, StatePending)
	}
	if got.WorkerID != "" {
		t.Errorf("WorkerID = %q, want vacío", got.WorkerID)
	}
	if got.LeaseToken != "" {
		t.Errorf("LeaseToken = %q, want vacío", got.LeaseToken)
	}
	if !got.LeaseExpiresAt.IsZero() {
		t.Errorf("LeaseExpiresAt = %v, want zero", got.LeaseExpiresAt)
	}
	if got.Progress != 0 {
		t.Errorf("Progress = %d, want 0", got.Progress)
	}
	if !got.StartedAt.IsZero() {
		t.Errorf("StartedAt = %v, want zero", got.StartedAt)
	}
	if !got.UpdatedAt.Equal(current) {
		t.Errorf("UpdatedAt = %v, want %v", got.UpdatedAt, current)
	}
	if got.Attempt != 1 {
		t.Errorf("Attempt = %d, want 1", got.Attempt)
	}
	if got.AcquireRequestID != "" {
		t.Errorf(
			"AcquireRequestID = %q, want vacío",
			got.AcquireRequestID,
		)
	}

	persisted, err := store.Get(leased.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != StatePending {
		t.Errorf("estado persistido = %q, want %q", persisted.State, StatePending)
	}
	if persisted.WorkerID != "" {
		t.Errorf("WorkerID persistido = %q, want vacío", persisted.WorkerID)
	}
	if persisted.LeaseToken != "" {
		t.Errorf("LeaseToken persistido = %q, want vacío", persisted.LeaseToken)
	}
	if !persisted.LeaseExpiresAt.IsZero() {
		t.Errorf(
			"LeaseExpiresAt persistido = %v, want zero",
			persisted.LeaseExpiresAt,
		)
	}
	if persisted.AcquireRequestID != "" {
		t.Errorf(
			"AcquireRequestID persistido = %q, want vacío",
			persisted.AcquireRequestID,
		)
	}
}

func TestReapExpiredAssignedJob(t *testing.T) {
	base := time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	j := mustCreate(t, store, mustNewJob(t))
	mustAcquire(t, store, j.ID, "desktop-01")
	attachLease(t, store, j.ID, 1, base.Add(30*time.Second))

	current = base.Add(31 * time.Second)

	reaped := store.ReapExpiredLeases(3)
	if len(reaped) != 1 {
		t.Fatalf("len(reaped) = %d, want 1", len(reaped))
	}
	if reaped[0].State != StatePending {
		t.Errorf("State = %q, want %q", reaped[0].State, StatePending)
	}
}

func TestReapMaxAttempts(t *testing.T) {
	base := time.Date(2026, 4, 3, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	leased := mustRunningLeasedJob(
		t, store, "desktop-01", 3, base.Add(30*time.Second),
	)
	startedAt := leased.StartedAt

	current = base.Add(31 * time.Second)

	reaped := store.ReapExpiredLeases(3)
	if len(reaped) != 1 {
		t.Fatalf("len(reaped) = %d, want 1", len(reaped))
	}

	got := reaped[0]
	if got.State != StateFailed {
		t.Errorf("State = %q, want %q", got.State, StateFailed)
	}
	if got.WorkerID != "" {
		t.Errorf("WorkerID = %q, want vacío", got.WorkerID)
	}
	if got.LeaseToken != "" {
		t.Errorf("LeaseToken = %q, want vacío", got.LeaseToken)
	}
	if !got.LeaseExpiresAt.IsZero() {
		t.Errorf("LeaseExpiresAt = %v, want zero", got.LeaseExpiresAt)
	}
	if !got.FinishedAt.Equal(current) {
		t.Errorf("FinishedAt = %v, want %v", got.FinishedAt, current)
	}
	if got.Error != leaseExhaustedError {
		t.Errorf("Error = %q, want %q", got.Error, leaseExhaustedError)
	}
	if got.Attempt != 3 {
		t.Errorf("Attempt = %d, want 3", got.Attempt)
	}
	if got.AcquireRequestID != "" {
		t.Errorf(
			"AcquireRequestID = %q, want vacío",
			got.AcquireRequestID,
		)
	}
	if got.Progress != 50 {
		t.Errorf("Progress = %d, want 50 (se conserva)", got.Progress)
	}
	if !got.StartedAt.Equal(startedAt) {
		t.Errorf("StartedAt = %v, want %v (se conserva)", got.StartedAt, startedAt)
	}
	if !got.UpdatedAt.Equal(current) {
		t.Errorf("UpdatedAt = %v, want %v", got.UpdatedAt, current)
	}

	persisted, err := store.Get(leased.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != StateFailed {
		t.Errorf("estado persistido = %q, want %q", persisted.State, StateFailed)
	}
	if persisted.Error != leaseExhaustedError {
		t.Errorf("Error persistido = %q, want %q", persisted.Error, leaseExhaustedError)
	}
}

func TestReapExpiredLeasesSkipsUnleasedActiveAndTerminal(t *testing.T) {
	base := time.Date(2026, 4, 4, 0, 0, 0, 0, time.UTC)
	current := base.Add(29 * time.Second)

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	// Lease todavía vigente.
	active := mustRunningLeasedJob(
		t, store, "desktop-01", 1, base.Add(30*time.Second),
	)

	// Running sin lease.
	unleased := mustRunningJob(t, store, "desktop-02")

	// Pending sin lease.
	pending := mustCreate(t, store, mustNewJob(t))

	// Job terminal con lease viejo colgado.
	terminal := mustCreate(t, store, mustNewJob(t))
	mustAcquire(t, store, terminal.ID, "desktop-03")
	mustStart(t, store, terminal.ID, "desktop-03")
	if _, err := store.Complete(terminal.ID, "desktop-03", "done"); err != nil {
		t.Fatalf("Complete() error: %v", err)
	}
	attachLease(t, store, terminal.ID, 1, base.Add(10*time.Second))

	reaped := store.ReapExpiredLeases(3)
	if len(reaped) != 0 {
		t.Fatalf("len(reaped) = %d, want 0", len(reaped))
	}

	assertUnchanged := func(id string, wantState State, wantWorkerID string) {
		t.Helper()

		j, err := store.Get(id)
		if err != nil {
			t.Fatalf("Get(%s) error: %v", id, err)
		}
		if j.State != wantState {
			t.Errorf(
				"job %s: State = %q, want %q",
				id,
				j.State,
				wantState,
			)
		}
		if j.WorkerID != wantWorkerID {
			t.Errorf(
				"job %s: WorkerID = %q, want %q",
				id,
				j.WorkerID,
				wantWorkerID,
			)
		}
	}

	assertUnchanged(active.ID, StateRunning, "desktop-01")
	assertUnchanged(unleased.ID, StateRunning, "desktop-02")
	assertUnchanged(pending.ID, StatePending, "")
	assertUnchanged(terminal.ID, StateCompleted, "desktop-03")
}

func TestReapLegacyJob(t *testing.T) {
	base := time.Date(2026, 4, 7, 0, 0, 0, 0, time.UTC)
	current := base.Add(31 * time.Second)

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	// Job asignado por el scheduler antiguo: no tiene lease.
	legacy := mustRunningJob(t, store, "desktop-01")

	// Caso defensivo: expiry vencida pero sin token. No es una
	// autorización válida y no debe reapearse.
	emptyToken := mustCreate(t, store, mustNewJob(t))
	mustAcquire(t, store, emptyToken.ID, "desktop-02")
	mustStart(t, store, emptyToken.ID, "desktop-02")

	store.mu.Lock()
	j := store.jobs[emptyToken.ID]
	j.LeaseExpiresAt = base.Add(10 * time.Second)
	store.jobs[emptyToken.ID] = j
	store.mu.Unlock()

	reaped := store.ReapExpiredLeases(3)
	if len(reaped) != 0 {
		t.Fatalf("len(reaped) = %d, want 0", len(reaped))
	}

	for _, id := range []string{legacy.ID, emptyToken.ID} {
		stored, err := store.Get(id)
		if err != nil {
			t.Fatalf("Get(%s) error: %v", id, err)
		}
		if stored.State != StateRunning {
			t.Errorf(
				"job %s: State = %q, want %q",
				id,
				stored.State,
				StateRunning,
			)
		}
		if stored.WorkerID == "" {
			t.Errorf("job %s: WorkerID vacío, want conservado", id)
		}
	}

	stored, err := store.Get(emptyToken.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if stored.LeaseExpiresAt.IsZero() {
		t.Error("LeaseExpiresAt se limpió, want conservado")
	}
}

func TestReapLeaseWithTokenButNoExpiration(t *testing.T) {
	base := time.Date(2026, 4, 8, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	j := mustCreate(t, store, mustNewJob(t))
	mustAcquire(t, store, j.ID, "desktop-01")
	attachLease(t, store, j.ID, 1, time.Time{})

	reaped := store.ReapExpiredLeases(3)
	if len(reaped) != 1 {
		t.Fatalf("len(reaped) = %d, want 1", len(reaped))
	}

	got := reaped[0]
	if got.State != StatePending {
		t.Errorf("State = %q, want %q", got.State, StatePending)
	}
	if got.Attempt != 1 {
		t.Errorf("Attempt = %d, want 1", got.Attempt)
	}
	if got.AcquireRequestID != "" {
		t.Errorf(
			"AcquireRequestID = %q, want vacío",
			got.AcquireRequestID,
		)
	}
	if got.LeaseToken != "" {
		t.Errorf("LeaseToken = %q, want vacío", got.LeaseToken)
	}
	if !got.LeaseExpiresAt.IsZero() {
		t.Errorf("LeaseExpiresAt = %v, want zero", got.LeaseExpiresAt)
	}
}

func TestReapExpiredLeasesZeroMaxAttempts(t *testing.T) {
	base := time.Date(2026, 4, 5, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	leased := mustRunningLeasedJob(
		t, store, "desktop-01", 1, base.Add(30*time.Second),
	)

	current = base.Add(31 * time.Second)

	if reaped := store.ReapExpiredLeases(0); reaped != nil {
		t.Fatalf("ReapExpiredLeases(0) = %v, want nil", reaped)
	}

	persisted, err := store.Get(leased.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != StateRunning {
		t.Errorf("State = %q, want %q", persisted.State, StateRunning)
	}
	if persisted.WorkerID != "desktop-01" {
		t.Errorf("WorkerID = %q, want %q", persisted.WorkerID, "desktop-01")
	}
	if persisted.LeaseToken != "lease-token" {
		t.Errorf("LeaseToken = %q, want %q", persisted.LeaseToken, "lease-token")
	}
}

func TestReapExpiredLeaseAfterRenewal(t *testing.T) {
	base := time.Date(2026, 4, 6, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	leased := mustRunningLeasedJob(
		t, store, "desktop-01", 1, base.Add(30*time.Second),
	)

	current = base.Add(20 * time.Second)

	renewed, err := store.RenewLease(
		leased.ID,
		"desktop-01",
		leased.LeaseToken,
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("RenewLease() error: %v", err)
	}

	wantExpiry := base.Add(50 * time.Second)
	if !renewed.LeaseExpiresAt.Equal(wantExpiry) {
		t.Errorf(
			"LeaseExpiresAt = %v, want %v",
			renewed.LeaseExpiresAt,
			wantExpiry,
		)
	}

	current = base.Add(31 * time.Second)

	if reaped := store.ReapExpiredLeases(3); len(reaped) != 0 {
		t.Fatalf("len(reaped) = %d, want 0 tras renovar", len(reaped))
	}
}
