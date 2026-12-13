package job

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeReaperRepository implementa solo ReapExpiredLeases. El resto de
// operaciones del Repository no se utilizan en estas pruebas.
type fakeReaperRepository struct {
	Repository

	calls chan struct{}
	reap  func(context.Context, uint64) ([]Job, error)
}

func newFakeReaperRepository(
	reap func(context.Context, uint64) ([]Job, error),
) *fakeReaperRepository {
	return &fakeReaperRepository{
		calls: make(chan struct{}, 16),
		reap:  reap,
	}
}

func (f *fakeReaperRepository) ReapExpiredLeases(
	ctx context.Context,
	maxAttempts uint64,
) ([]Job, error) {
	select {
	case f.calls <- struct{}{}:
	default:
	}

	return f.reap(ctx, maxAttempts)
}

func waitReaperCall(t *testing.T, calls <-chan struct{}) {
	t.Helper()

	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("el reaper no invocó ReapExpiredLeases")
	}
}

func TestRunLeaseReaperReportsRecoveredJobs(t *testing.T) {
	repo := newFakeReaperRepository(
		func(context.Context, uint64) ([]Job, error) {
			return []Job{
				{ID: "job-1", Attempt: 1, State: StatePending},
			}, nil
		},
	)

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- RunLeaseReaper(ctx, repo, time.Millisecond, 3)
	}()

	waitReaperCall(t, repo.calls)
	cancel()

	if err := <-done; err != nil {
		t.Fatalf("RunLeaseReaper() error = %v, want nil", err)
	}
}

func TestRunLeaseReaperContinuesAfterFailure(t *testing.T) {
	var mu sync.Mutex
	attempts := 0

	repo := newFakeReaperRepository(
		func(context.Context, uint64) ([]Job, error) {
			mu.Lock()
			defer mu.Unlock()

			attempts++
			if attempts < 3 {
				return nil, errors.New("storage unavailable")
			}

			return []Job{
				{ID: "job-1", Attempt: 2, State: StatePending},
			}, nil
		},
	)

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- RunLeaseReaper(ctx, repo, time.Millisecond, 3)
	}()

	for i := 0; i < 3; i++ {
		waitReaperCall(t, repo.calls)
	}
	cancel()

	if err := <-done; err != nil {
		t.Fatalf("RunLeaseReaper() error = %v, want nil", err)
	}

	mu.Lock()
	defer mu.Unlock()

	if attempts < 3 {
		t.Fatalf("intentos = %d, want >= 3", attempts)
	}
}

func TestRunLeaseReaperAppliesPerTickTimeout(t *testing.T) {
	var mu sync.Mutex
	var invalidDeadline bool

	repo := newFakeReaperRepository(
		func(ctx context.Context, _ uint64) ([]Job, error) {
			deadline, ok := ctx.Deadline()

			mu.Lock()
			invalidDeadline =
				!ok || time.Until(deadline) > reaperReapTimeout
			mu.Unlock()

			return nil, nil
		},
	)

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- RunLeaseReaper(ctx, repo, time.Millisecond, 3)
	}()

	waitReaperCall(t, repo.calls)
	cancel()

	if err := <-done; err != nil {
		t.Fatalf("RunLeaseReaper() error = %v, want nil", err)
	}

	mu.Lock()
	defer mu.Unlock()

	if invalidDeadline {
		t.Fatal("ReapExpiredLeases no recibió el deadline por tick")
	}
}

func TestRunLeaseReaperStopsOnContextCancel(t *testing.T) {
	repo := newFakeReaperRepository(
		func(context.Context, uint64) ([]Job, error) {
			return nil, nil
		},
	)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan error, 1)
	go func() {
		done <- RunLeaseReaper(ctx, repo, time.Millisecond, 3)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunLeaseReaper() error = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunLeaseReaper no terminó tras cancelar el contexto")
	}
}

func TestRunLeaseReaperAbortsReapOnShutdown(t *testing.T) {
	entered := make(chan struct{}, 1)

	repo := newFakeReaperRepository(
		func(ctx context.Context, _ uint64) ([]Job, error) {
			select {
			case entered <- struct{}{}:
			default:
			}

			<-ctx.Done()

			return nil, ctx.Err()
		},
	)

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- RunLeaseReaper(ctx, repo, time.Millisecond, 3)
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("el reaper no invocó ReapExpiredLeases")
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunLeaseReaper() error = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunLeaseReaper no terminó tras cancelar el contexto")
	}
}

func TestRunLeaseReaperRejectsInvalidConfiguration(t *testing.T) {
	repo := newFakeReaperRepository(
		func(context.Context, uint64) ([]Job, error) {
			return nil, nil
		},
	)

	if err := RunLeaseReaper(
		context.Background(), repo, 0, 3,
	); err == nil {
		t.Fatal("RunLeaseReaper(interval=0) error = nil, want error")
	}

	if err := RunLeaseReaper(
		context.Background(), repo, time.Second, 0,
	); err == nil {
		t.Fatal("RunLeaseReaper(maxAttempts=0) error = nil, want error")
	}
}
