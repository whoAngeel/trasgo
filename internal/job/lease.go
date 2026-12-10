package job

import "time"

type LeaseRef struct {
	WorkerID string
	Attempt  uint64
	Token    string
}

// validateLease comprueba que ref identifica la autorización vigente del job.
func validateLease(
	j Job,
	ref LeaseRef,
	now time.Time,
) error {
	if j.WorkerID != ref.WorkerID {
		return ErrWorkerMismatch
	}

	if ref.Token == "" || j.LeaseToken != ref.Token {
		return ErrLeaseMismatch
	}

	if ref.Attempt == 0 || j.Attempt != ref.Attempt {
		return ErrLeaseMismatch
	}

	if !now.Before(j.LeaseExpiresAt) {
		return ErrLeaseExpired
	}

	return nil
}

// validateLeaseToken valida una renovación basada solo en worker y token.
func validateLeaseToken(
	j Job,
	workerID string,
	token string,
	now time.Time,
) error {
	if j.WorkerID != workerID {
		return ErrWorkerMismatch
	}

	if token == "" || j.LeaseToken != token {
		return ErrLeaseMismatch
	}

	if !now.Before(j.LeaseExpiresAt) {
		return ErrLeaseExpired
	}

	return nil
}

func (s *Store) StartWithLease(
	jobID string,
	ref LeaseRef,
) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[jobID]
	if !exists {
		return Job{}, ErrNotFound
	}

	now := s.now()

	if err := validateLease(j, ref, now); err != nil {
		return Job{}, err
	}

	if j.State == StateRunning {
		return j, nil
	}

	if j.State != StateAssigned {
		return Job{}, ErrInvalidTransition
	}

	j.State = StateRunning
	j.StartedAt = now
	j.UpdatedAt = now

	s.jobs[jobID] = j

	return j, nil
}

func (s *Store) UpdateProgressWithLease(
	jobID string,
	ref LeaseRef,
	percent uint32,
) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[jobID]
	if !exists {
		return Job{}, ErrNotFound
	}

	now := s.now()

	if err := validateLease(j, ref, now); err != nil {
		return Job{}, err
	}

	if j.State != StateRunning {
		return Job{}, ErrInvalidTransition
	}

	if percent > 100 || percent < j.Progress {
		return Job{}, ErrInvalidProgress
	}

	j.UpdatedAt = now
	j.Progress = percent

	s.jobs[jobID] = j

	return j, nil
}

func (s *Store) CompleteWithLease(
	jobID string,
	ref LeaseRef,
	result string,
) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[jobID]
	if !exists {
		return Job{}, ErrNotFound
	}

	now := s.now()

	if err := validateLease(j, ref, now); err != nil {
		return Job{}, err
	}

	if j.State != StateRunning {
		return Job{}, ErrInvalidTransition
	}

	j.State = StateCompleted
	j.Result = result
	j.UpdatedAt = now
	j.FinishedAt = now
	j.Progress = 100

	s.jobs[jobID] = j

	return j, nil
}

func (s *Store) FailWithLease(
	jobID string,
	ref LeaseRef,
	reason string,
) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[jobID]
	if !exists {
		return Job{}, ErrNotFound
	}

	now := s.now()

	if err := validateLease(j, ref, now); err != nil {
		return Job{}, err
	}

	if j.State != StateRunning {
		return Job{}, ErrInvalidTransition
	}

	j.State = StateFailed
	j.Error = reason
	j.UpdatedAt = now
	j.FinishedAt = now

	s.jobs[jobID] = j

	return j, nil
}
