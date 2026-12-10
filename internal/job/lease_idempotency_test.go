package job

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestAcquireIdempotent(t *testing.T) {
	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	j := mustCreate(t, store, mustNewJob(t))

	first, err := store.AcquireWithLease(
		j.ID, "desktop-01", "req-1", 30*time.Second,
	)
	if err != nil {
		t.Fatalf("primer AcquireWithLease() error: %v", err)
	}

	current = base.Add(10 * time.Second)

	second, err := store.AcquireWithLease(
		j.ID, "desktop-01", "req-1", 30*time.Second,
	)
	if err != nil {
		t.Fatalf("segundo AcquireWithLease() error: %v", err)
	}

	if second.Attempt != first.Attempt {
		t.Errorf("Attempt = %d, want %d", second.Attempt, first.Attempt)
	}
	if second.LeaseToken != first.LeaseToken {
		t.Errorf(
			"LeaseToken = %q, want %q",
			second.LeaseToken,
			first.LeaseToken,
		)
	}
	if !second.LeaseExpiresAt.Equal(first.LeaseExpiresAt) {
		t.Errorf(
			"LeaseExpiresAt = %v, want %v",
			second.LeaseExpiresAt,
			first.LeaseExpiresAt,
		)
	}
	if !second.UpdatedAt.Equal(first.UpdatedAt) {
		t.Errorf(
			"UpdatedAt = %v, want %v",
			second.UpdatedAt,
			first.UpdatedAt,
		)
	}
	if second.AcquireRequestID != "req-1" {
		t.Errorf(
			"AcquireRequestID = %q, want %q",
			second.AcquireRequestID,
			"req-1",
		)
	}
}

func TestAcquireRetryKeepsExpiration(t *testing.T) {
	base := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	j := mustCreate(t, store, mustNewJob(t))

	if _, err := store.AcquireWithLease(
		j.ID, "desktop-01", "req-1", 30*time.Second,
	); err != nil {
		t.Fatalf("primer AcquireWithLease() error: %v", err)
	}

	wantExpiry := base.Add(30 * time.Second)
	current = base.Add(10 * time.Second)

	second, err := store.AcquireWithLease(
		j.ID, "desktop-01", "req-1", 30*time.Second,
	)
	if err != nil {
		t.Fatalf("segundo AcquireWithLease() error: %v", err)
	}

	if !second.LeaseExpiresAt.Equal(wantExpiry) {
		t.Errorf(
			"LeaseExpiresAt = %v, want %v (no debe extenderse)",
			second.LeaseExpiresAt,
			wantExpiry,
		)
	}
	if second.Attempt != 1 {
		t.Errorf("Attempt = %d, want 1", second.Attempt)
	}
}

func TestAcquireDifferentRequest(t *testing.T) {
	store := NewStore()

	j := mustCreate(t, store, mustNewJob(t))

	if _, err := store.AcquireWithLease(
		j.ID, "desktop-01", "req-1", 30*time.Second,
	); err != nil {
		t.Fatalf("AcquireWithLease() error: %v", err)
	}

	if _, err := store.AcquireWithLease(
		j.ID, "desktop-01", "req-2", 30*time.Second,
	); !errors.Is(err, ErrJobNotPending) {
		t.Fatalf("error = %v, want %v", err, ErrJobNotPending)
	}
}

func TestAcquireExpiredRequest(t *testing.T) {
	base := time.Date(2026, 5, 3, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	j := mustCreate(t, store, mustNewJob(t))

	if _, err := store.AcquireWithLease(
		j.ID, "desktop-01", "req-1", 30*time.Second,
	); err != nil {
		t.Fatalf("AcquireWithLease() error: %v", err)
	}

	current = base.Add(31 * time.Second)

	if _, err := store.AcquireWithLease(
		j.ID, "desktop-01", "req-1", 30*time.Second,
	); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("error = %v, want %v", err, ErrLeaseExpired)
	}
}

func TestConcurrentIdempotentAcquire(t *testing.T) {
	const goroutines = 100

	base := time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC)

	store := NewStore()
	store.now = func() time.Time {
		return base
	}

	j := mustCreate(t, store, mustNewJob(t))

	type result struct {
		job Job
		err error
	}

	results := make(chan result, goroutines)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			<-start

			job, err := store.AcquireWithLease(
				j.ID,
				"desktop-01",
				"req-shared",
				30*time.Second,
			)
			results <- result{job: job, err: err}
		}()
	}

	close(start)
	wg.Wait()
	close(results)

	var token string
	count := 0

	for res := range results {
		if res.err != nil {
			t.Fatalf("AcquireWithLease() error: %v", res.err)
		}

		count++

		if res.job.Attempt != 1 {
			t.Errorf("Attempt = %d, want 1", res.job.Attempt)
		}
		if res.job.LeaseToken == "" {
			t.Error("LeaseToken vacío")
		}

		if token == "" {
			token = res.job.LeaseToken
		} else if res.job.LeaseToken != token {
			t.Errorf(
				"LeaseToken = %q, want %q",
				res.job.LeaseToken,
				token,
			)
		}

		wantExpiry := base.Add(30 * time.Second)
		if !res.job.LeaseExpiresAt.Equal(wantExpiry) {
			t.Errorf(
				"LeaseExpiresAt = %v, want %v",
				res.job.LeaseExpiresAt,
				wantExpiry,
			)
		}
	}

	if count != goroutines {
		t.Fatalf("resultados = %d, want %d", count, goroutines)
	}
}

func TestStartIdempotent(t *testing.T) {
	base := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	acquired := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	current = base.Add(5 * time.Second)

	first, err := store.StartWithLease(acquired.ID, leaseRef(acquired))
	if err != nil {
		t.Fatalf("primer StartWithLease() error: %v", err)
	}

	current = base.Add(10 * time.Second)

	second, err := store.StartWithLease(acquired.ID, leaseRef(acquired))
	if err != nil {
		t.Fatalf("segundo StartWithLease() error: %v", err)
	}

	if !second.StartedAt.Equal(first.StartedAt) {
		t.Errorf(
			"StartedAt = %v, want %v",
			second.StartedAt,
			first.StartedAt,
		)
	}
	if !second.UpdatedAt.Equal(first.UpdatedAt) {
		t.Errorf(
			"UpdatedAt = %v, want %v",
			second.UpdatedAt,
			first.UpdatedAt,
		)
	}
}

func TestStartWithStaleAttempt(t *testing.T) {
	store := NewStore()

	acquired := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	stale := leaseRef(acquired)
	stale.Attempt = 0

	if _, err := store.StartWithLease(
		acquired.ID,
		stale,
	); !errors.Is(err, ErrStaleAttempt) {
		t.Fatalf("error = %v, want %v", err, ErrStaleAttempt)
	}

	persisted, err := store.Get(acquired.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != StateAssigned {
		t.Errorf("State = %q, want %q", persisted.State, StateAssigned)
	}
}

func TestProgressWithStaleAttempt(t *testing.T) {
	store := NewStore()

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	stale := leaseRef(running)
	stale.Attempt = 0

	if _, err := store.UpdateProgressWithLease(
		running.ID,
		stale,
		10,
	); !errors.Is(err, ErrStaleAttempt) {
		t.Fatalf("error = %v, want %v", err, ErrStaleAttempt)
	}

	persisted, err := store.Get(running.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.Progress != 0 {
		t.Errorf("Progress = %d, want 0", persisted.Progress)
	}
}

func TestCompleteWithStaleAttempt(t *testing.T) {
	store := NewStore()

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

	stale := leaseRef(running)
	stale.Attempt = 0

	if _, err := store.CompleteWithLease(
		running.ID,
		stale,
		"done",
	); !errors.Is(err, ErrStaleAttempt) {
		t.Fatalf("error = %v, want %v", err, ErrStaleAttempt)
	}

	persisted, err := store.Get(running.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != StateRunning {
		t.Errorf("State = %q, want %q", persisted.State, StateRunning)
	}
	if persisted.Result != "" {
		t.Errorf("Result = %q, want vacío", persisted.Result)
	}
}

func TestCompleteWithExpiredLease(t *testing.T) {
	base := time.Date(2026, 5, 6, 0, 0, 0, 0, time.UTC)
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

	persisted, err := store.Get(running.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != StateRunning {
		t.Errorf("State = %q, want %q", persisted.State, StateRunning)
	}
}

func TestCompleteIdempotent(t *testing.T) {
	base := time.Date(2026, 5, 7, 0, 0, 0, 0, time.UTC)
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

	current = base.Add(60 * time.Second)

	second, err := store.CompleteWithLease(running.ID, ref, "done")
	if err != nil {
		t.Fatalf("segundo CompleteWithLease() error: %v", err)
	}

	if second.Result != first.Result {
		t.Errorf("Result = %q, want %q", second.Result, first.Result)
	}
	if !second.FinishedAt.Equal(first.FinishedAt) {
		t.Errorf(
			"FinishedAt = %v, want %v",
			second.FinishedAt,
			first.FinishedAt,
		)
	}
	if !second.UpdatedAt.Equal(first.UpdatedAt) {
		t.Errorf(
			"UpdatedAt = %v, want %v",
			second.UpdatedAt,
			first.UpdatedAt,
		)
	}
}

func TestCompleteConflictingResult(t *testing.T) {
	base := time.Date(2026, 5, 8, 0, 0, 0, 0, time.UTC)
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
		t.Fatalf("CompleteWithLease() error: %v", err)
	}

	if _, err := store.CompleteWithLease(
		running.ID,
		ref,
		"other",
	); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("error = %v, want %v", err, ErrCompletionConflict)
	}

	persisted, err := store.Get(running.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.Result != "done" {
		t.Errorf("Result = %q, want %q", persisted.Result, "done")
	}
	if !persisted.FinishedAt.Equal(first.FinishedAt) {
		t.Errorf(
			"FinishedAt = %v, want %v",
			persisted.FinishedAt,
			first.FinishedAt,
		)
	}
}

func TestFailIdempotent(t *testing.T) {
	base := time.Date(2026, 5, 9, 0, 0, 0, 0, time.UTC)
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
		t.Fatalf("primer FailWithLease() error: %v", err)
	}

	current = base.Add(60 * time.Second)

	second, err := store.FailWithLease(running.ID, ref, "boom")
	if err != nil {
		t.Fatalf("segundo FailWithLease() error: %v", err)
	}

	if second.Error != first.Error {
		t.Errorf("Error = %q, want %q", second.Error, first.Error)
	}
	if !second.FinishedAt.Equal(first.FinishedAt) {
		t.Errorf(
			"FinishedAt = %v, want %v",
			second.FinishedAt,
			first.FinishedAt,
		)
	}
	if second.Completion != first.Completion {
		t.Errorf(
			"Completion = %+v, want %+v",
			second.Completion,
			first.Completion,
		)
	}
}

func TestLegacyMethodsRejectLeasedJob(t *testing.T) {
	store := NewStore()

	assigned := mustAcquireLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)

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
}

func TestConcurrentCompletion(t *testing.T) {
	const goroutines = 100

	base := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)

	store := NewStore()
	store.now = func() time.Time {
		return base
	}

	running := mustStartLeasedJob(
		t, store, "desktop-01", 30*time.Second,
	)
	ref := leaseRef(running)

	type result struct {
		body string
		err  error
	}

	results := make(chan result, goroutines)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		body := fmt.Sprintf("result-%03d", i)

		go func(body string) {
			defer wg.Done()
			<-start

			_, err := store.CompleteWithLease(running.ID, ref, body)
			results <- result{body: body, err: err}
		}(body)
	}

	close(start)
	wg.Wait()
	close(results)

	successes := 0
	conflicts := 0
	winner := ""

	for res := range results {
		switch {
		case res.err == nil:
			successes++
			winner = res.body
		case errors.Is(res.err, ErrCompletionConflict):
			conflicts++
		default:
			t.Errorf("error inesperado: %v", res.err)
		}
	}

	if successes != 1 {
		t.Fatalf("finalizaciones exitosas = %d, want 1", successes)
	}
	if conflicts != goroutines-1 {
		t.Fatalf(
			"ErrCompletionConflict = %d, want %d",
			conflicts,
			goroutines-1,
		)
	}

	persisted, err := store.Get(running.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.Result != winner {
		t.Errorf("Result = %q, want %q", persisted.Result, winner)
	}
	if persisted.Completion.Digest != payloadDigest(winner) {
		t.Errorf(
			"Digest = %q, want %q",
			persisted.Completion.Digest,
			payloadDigest(winner),
		)
	}
}

func TestStaleWorkerCannotCompleteReacquiredJob(t *testing.T) {
	const (
		workerID    = "desktop-01"
		maxAttempts = 5
		leaseTTL    = 30 * time.Second
	)

	base := time.Date(2026, 5, 11, 0, 0, 0, 0, time.UTC)
	current := base

	store := NewStore()
	store.now = func() time.Time {
		return current
	}

	j := mustCreate(t, store, mustNewJob(t))

	// 1. Adquirir con Attempt 1.
	first, err := store.AcquireWithLease(
		j.ID,
		workerID,
		"req-1",
		leaseTTL,
	)
	if err != nil {
		t.Fatalf("primer AcquireWithLease() error: %v", err)
	}
	if first.Attempt != 1 {
		t.Fatalf("Attempt = %d, want 1", first.Attempt)
	}
	firstRef := leaseRef(first)

	// 2. Iniciar el primer intento.
	if _, err := store.StartWithLease(j.ID, firstRef); err != nil {
		t.Fatalf("primer StartWithLease() error: %v", err)
	}

	// 3. Avanzar el reloj hasta expirar el lease.
	current = base.Add(leaseTTL + time.Second)

	// 4. Reaper.
	reaped := store.ReapExpiredLeases(maxAttempts)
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

	// 5. Readquirir con Attempt 2 y el mismo worker.
	second, err := store.AcquireWithLease(
		j.ID,
		workerID,
		"req-2",
		leaseTTL,
	)
	if err != nil {
		t.Fatalf("segundo AcquireWithLease() error: %v", err)
	}
	if second.Attempt != 2 {
		t.Fatalf("Attempt = %d, want 2", second.Attempt)
	}
	secondRef := leaseRef(second)

	// 6. Iniciar el segundo intento.
	if _, err := store.StartWithLease(j.ID, secondRef); err != nil {
		t.Fatalf("segundo StartWithLease() error: %v", err)
	}

	// 7. Intentar completar con el lease del primer intento.
	if _, err := store.CompleteWithLease(
		j.ID,
		firstRef,
		"stale-result",
	); !errors.Is(err, ErrStaleAttempt) {
		t.Fatalf("error = %v, want %v", err, ErrStaleAttempt)
	}

	// 8. El job debe seguir Running con Attempt 2.
	persisted, err := store.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != StateRunning {
		t.Errorf("State = %q, want %q", persisted.State, StateRunning)
	}
	if persisted.Attempt != 2 {
		t.Errorf("Attempt = %d, want 2", persisted.Attempt)
	}
	if persisted.LeaseToken != secondRef.Token {
		t.Errorf(
			"LeaseToken = %q, want %q",
			persisted.LeaseToken,
			secondRef.Token,
		)
	}
	if persisted.Result != "" {
		t.Errorf("Result = %q, want vacío", persisted.Result)
	}
	if !persisted.FinishedAt.IsZero() {
		t.Errorf("FinishedAt = %v, want zero", persisted.FinishedAt)
	}

	// 9. Completar con el lease actual.
	completed, err := store.CompleteWithLease(
		j.ID,
		secondRef,
		"attempt-2-result",
	)
	if err != nil {
		t.Fatalf("CompleteWithLease() actual error: %v", err)
	}
	if completed.State != StateCompleted {
		t.Errorf("State = %q, want %q", completed.State, StateCompleted)
	}
	if completed.Result != "attempt-2-result" {
		t.Errorf(
			"Result = %q, want %q",
			completed.Result,
			"attempt-2-result",
		)
	}
	if completed.Attempt != 2 {
		t.Errorf("Attempt = %d, want 2", completed.Attempt)
	}
	if !completed.FinishedAt.Equal(current) {
		t.Errorf(
			"FinishedAt = %v, want %v",
			completed.FinishedAt,
			current,
		)
	}

	wantReceipt := CompletionReceipt{
		WorkerID: workerID,
		Attempt:  2,
		Token:    secondRef.Token,
		Outcome:  StateCompleted,
		Digest:   payloadDigest("attempt-2-result"),
	}
	if completed.Completion != wantReceipt {
		t.Errorf(
			"Completion = %+v, want %+v",
			completed.Completion,
			wantReceipt,
		)
	}

	// 10. Repetir la finalización actual.
	finishedAt := completed.FinishedAt
	updatedAt := completed.UpdatedAt
	result := completed.Result

	current = base.Add(5 * time.Minute)

	repeated, err := store.CompleteWithLease(
		j.ID,
		secondRef,
		"attempt-2-result",
	)
	if err != nil {
		t.Fatalf("CompleteWithLease() repetido error: %v", err)
	}
	if repeated.Result != result {
		t.Errorf("Result = %q, want %q", repeated.Result, result)
	}
	if !repeated.FinishedAt.Equal(finishedAt) {
		t.Errorf(
			"FinishedAt = %v, want %v (no debe cambiar)",
			repeated.FinishedAt,
			finishedAt,
		)
	}
	if !repeated.UpdatedAt.Equal(updatedAt) {
		t.Errorf(
			"UpdatedAt = %v, want %v (no debe cambiar)",
			repeated.UpdatedAt,
			updatedAt,
		)
	}
	if repeated.Completion != wantReceipt {
		t.Errorf(
			"Completion = %+v, want %+v",
			repeated.Completion,
			wantReceipt,
		)
	}
}
