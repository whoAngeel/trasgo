package monitor

import (
	"context"
	"time"

	"github.com/whoAngeel/worker/internal/job"
)

type eventedJobRepository interface {
	monitorEventHub() *EventHub
}

type observedJobRepository struct {
	inner job.Repository
	hub   *EventHub
}

var _ job.Repository = (*observedJobRepository)(nil)
var _ eventedJobRepository = (*observedJobRepository)(nil)

func (r *observedJobRepository) monitorEventHub() *EventHub {
	return r.hub
}

// WithJobEvents wraps a job repository so every successful mutation publishes
// a job.updated event with the safe monitor projection. Read operations are
// delegated unchanged. Wrapping an already observed repository with the same
// hub is a no-op, which keeps HTTP, gRPC and reaper wiring from emitting
// duplicate events.
func WithJobEvents(repo job.Repository, hub *EventHub) job.Repository {
	if repo == nil || hub == nil {
		return repo
	}
	if existing, ok := repo.(eventedJobRepository); ok && existing.monitorEventHub() == hub {
		return repo
	}
	return &observedJobRepository{inner: repo, hub: hub}
}

func (r *observedJobRepository) Create(ctx context.Context, j job.Job) error {
	if err := r.inner.Create(ctx, j); err != nil {
		return err
	}
	r.hub.PublishJob(j)
	return nil
}

func (r *observedJobRepository) Get(ctx context.Context, id string) (job.Job, error) {
	return r.inner.Get(ctx, id)
}

func (r *observedJobRepository) List(ctx context.Context) ([]job.Job, error) {
	return r.inner.List(ctx)
}

func (r *observedJobRepository) ListPending(ctx context.Context) ([]job.Job, error) {
	return r.inner.ListPending(ctx)
}

func (r *observedJobRepository) AcquireWithLease(
	ctx context.Context,
	jobID string,
	workerID string,
	requestID string,
	ttl time.Duration,
) (job.Job, error) {
	updated, err := r.inner.AcquireWithLease(ctx, jobID, workerID, requestID, ttl)
	if err != nil {
		return job.Job{}, err
	}
	r.hub.PublishJob(updated)
	return updated, nil
}

func (r *observedJobRepository) RenewLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
	ttl time.Duration,
) (job.Job, error) {
	updated, err := r.inner.RenewLease(ctx, jobID, ref, ttl)
	if err != nil {
		return job.Job{}, err
	}
	r.hub.PublishJob(updated)
	return updated, nil
}

func (r *observedJobRepository) StartWithLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
) (job.Job, error) {
	updated, err := r.inner.StartWithLease(ctx, jobID, ref)
	if err != nil {
		return job.Job{}, err
	}
	r.hub.PublishJob(updated)
	return updated, nil
}

func (r *observedJobRepository) UpdateProgressWithLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
	progress uint32,
) (job.Job, error) {
	updated, err := r.inner.UpdateProgressWithLease(ctx, jobID, ref, progress)
	if err != nil {
		return job.Job{}, err
	}
	r.hub.PublishJob(updated)
	return updated, nil
}

func (r *observedJobRepository) CompleteWithLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
	result string,
) (job.Job, error) {
	updated, err := r.inner.CompleteWithLease(ctx, jobID, ref, result)
	if err != nil {
		return job.Job{}, err
	}
	r.hub.PublishJob(updated)
	return updated, nil
}

func (r *observedJobRepository) FailWithLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
	reason string,
) (job.Job, error) {
	updated, err := r.inner.FailWithLease(ctx, jobID, ref, reason)
	if err != nil {
		return job.Job{}, err
	}
	r.hub.PublishJob(updated)
	return updated, nil
}

func (r *observedJobRepository) ReapExpiredLeases(
	ctx context.Context,
	maxAttempts uint64,
) ([]job.Job, error) {
	reaped, err := r.inner.ReapExpiredLeases(ctx, maxAttempts)
	if err != nil {
		return nil, err
	}
	for _, j := range reaped {
		r.hub.PublishJob(j)
	}
	return reaped, nil
}
