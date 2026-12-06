package scheduler

import (
	"errors"
	"slices"
	"time"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

type Scheduler struct {
	jobs    *job.Store
	workers *worker.Registry
	ttl     time.Duration
}

func New(
	jobs *job.Store,
	workers *worker.Registry,
	ttl time.Duration,
) *Scheduler {
	return &Scheduler{
		jobs:    jobs,
		workers: workers,
		ttl:     ttl,
	}
}

func (s *Scheduler) TryAssign(workerID string) (job.Job, bool, error) {
	w, exists := s.workers.Get(workerID)

	if !exists {
		return job.Job{}, false, nil
	}

	if w.EffectiveState(time.Now(), s.ttl) != worker.StateIdle {
		return job.Job{}, false, nil
	}

	pending := s.jobs.ListPending()

	for _, candidate := range pending {
		if !slices.Contains(w.Capabilities, string(candidate.Type)) {
			continue
		}

		assigned, err := s.jobs.Assign(
			candidate.ID, workerID,
		)

		switch {
		case err == nil:
			return assigned, true, nil
		case errors.Is(err, job.ErrWorkerBusy):
			return job.Job{}, false, nil
		case errors.Is(err, job.ErrInvalidTransition):
			continue
		default:
			return job.Job{}, false, err
		}
	}
	return job.Job{}, false, nil
}
