package job

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

type LeaseRef struct {
	WorkerID string
	Attempt  uint64
	Token    string
}

// ValidateLease comprueba que ref identifica la autorización vigente del job.
//
// Es una función pura del dominio: no conoce SQLite, mutexes ni transacciones.
// La comparten el Store en memoria y el repositorio SQLite.
func ValidateLease(
	j Job,
	ref LeaseRef,
	now time.Time,
) error {
	if j.WorkerID != ref.WorkerID {
		return ErrWorkerMismatch
	}

	if ref.Attempt < j.Attempt {
		return ErrStaleAttempt
	}

	if ref.Attempt != j.Attempt {
		return ErrLeaseMismatch
	}

	if ref.Token == "" || j.LeaseToken != ref.Token {
		return ErrLeaseMismatch
	}

	if !now.Before(j.LeaseExpiresAt) {
		return ErrLeaseExpired
	}

	return nil
}

// PayloadDigest calcula el digest que se guarda en el recibo de finalización.
func PayloadDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// ValidateCompletionReceipt comprueba una repetición contra el recibo
// aceptado. Debe ejecutarse antes de validar el lease activo.
func ValidateCompletionReceipt(
	j Job,
	ref LeaseRef,
	outcome State,
	digest string,
) error {
	receipt := j.Completion

	if receipt.Outcome == "" {
		return ErrCompletionConflict
	}

	if ref.Attempt < receipt.Attempt {
		return ErrStaleAttempt
	}

	if ref.WorkerID != receipt.WorkerID {
		return ErrWorkerMismatch
	}

	if ref.Attempt > receipt.Attempt {
		return ErrCompletionConflict
	}

	if ref.Token == "" || ref.Token != receipt.Token {
		return ErrLeaseMismatch
	}

	if j.State != receipt.Outcome || receipt.Outcome != outcome {
		return ErrCompletionConflict
	}

	if receipt.Digest != digest {
		return ErrCompletionConflict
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

	if err := ValidateLease(j, ref, now); err != nil {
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

	// El progreso sobre un job terminal es irrelevante: se distingue de un
	// token incorrecto para que el llamador pueda ignorarlo sin confundirlo
	// con un problema de identidad.
	if j.State.IsTerminal() {
		return Job{}, ErrJobTerminal
	}

	now := s.now()

	if err := ValidateLease(j, ref, now); err != nil {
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
	digest := PayloadDigest(result)

	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[jobID]
	if !exists {
		return Job{}, ErrNotFound
	}

	if j.State.IsTerminal() {
		if err := ValidateCompletionReceipt(
			j, ref, StateCompleted, digest,
		); err != nil {
			return Job{}, err
		}

		return j, nil
	}

	now := s.now()

	if err := ValidateLease(j, ref, now); err != nil {
		return Job{}, err
	}

	if j.State != StateRunning {
		return Job{}, ErrInvalidTransition
	}

	j.State = StateCompleted
	j.Result = result
	j.Progress = 100
	j.FinishedAt = now
	j.UpdatedAt = now
	j.Completion = CompletionReceipt{
		WorkerID: ref.WorkerID,
		Attempt:  ref.Attempt,
		Token:    ref.Token,
		Outcome:  StateCompleted,
		Digest:   digest,
	}

	j.AcquireRequestID = ""
	j.LeaseToken = ""
	j.LeaseExpiresAt = time.Time{}

	s.jobs[jobID] = j

	return j, nil
}

func (s *Store) FailWithLease(
	jobID string,
	ref LeaseRef,
	reason string,
) (Job, error) {
	digest := PayloadDigest(reason)

	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[jobID]
	if !exists {
		return Job{}, ErrNotFound
	}

	if j.State.IsTerminal() {
		if err := ValidateCompletionReceipt(
			j, ref, StateFailed, digest,
		); err != nil {
			return Job{}, err
		}

		return j, nil
	}

	now := s.now()

	if err := ValidateLease(j, ref, now); err != nil {
		return Job{}, err
	}

	if j.State != StateRunning {
		return Job{}, ErrInvalidTransition
	}

	j.State = StateFailed
	j.Error = reason
	j.FinishedAt = now
	j.UpdatedAt = now
	j.Completion = CompletionReceipt{
		WorkerID: ref.WorkerID,
		Attempt:  ref.Attempt,
		Token:    ref.Token,
		Outcome:  StateFailed,
		Digest:   digest,
	}

	j.AcquireRequestID = ""
	j.LeaseToken = ""
	j.LeaseExpiresAt = time.Time{}

	s.jobs[jobID] = j

	return j, nil
}
