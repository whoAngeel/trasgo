package job

import (
	"sync"
	"time"
)

type Store struct {
	mu   sync.RWMutex
	jobs map[string]Job
}

func NewStore() *Store {
	return &Store{
		jobs: make(map[string]Job),
	}
}

func (s *Store) Create(job Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.jobs[job.ID]; exists {
		return ErrAlreadyExists
	}

	if job.ID == "" || job.State != StatePending {
		return ErrInvalidJob
	}

	s.jobs[job.ID] = job

	return nil
}

func (s *Store) Get(id string) (Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	j, exists := s.jobs[id]

	if !exists {
		return Job{}, ErrNotFound
	}
	return j, nil
}

func (s *Store) Assign(
	id string,
	workerID string,
) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[id]

	if !exists {
		return Job{}, ErrNotFound
	}

	if workerID == "" {
		return Job{}, ErrInvalidJob
	}

	if !j.State.CanTransitionTo(StateAssigned) {
		return Job{}, ErrInvalidTransition
	}

	j.State = StateAssigned
	j.WorkerID = workerID
	j.UpdatedAt = time.Now()

	s.jobs[id] = j

	return j, nil
}
