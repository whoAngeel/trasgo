package job

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type Store struct {
	mu   sync.RWMutex
	jobs map[string]Job
	now  func() time.Time
}

func NewStore() *Store {
	return &Store{
		jobs: make(map[string]Job),
		now:  time.Now,
	}
}

func (s *Store) Create(job Job) error {
	if err := ValidateNew(job); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.jobs[job.ID]; exists {
		return ErrAlreadyExists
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

	return s.assignLocked(id, workerID)
}

// Acquire reserva atómicamente un job pendiente para workerID.
//
// La comprobación del estado y la reserva ocurren bajo el mismo lock, por lo
// que dos workers no pueden adquirir el mismo job. El Store también garantiza
// que workerID no tenga ya otro job activo.
//
// Errores de dominio:
//   - ErrNotFound: el job no existe.
//   - ErrJobTerminal: el job ya está completed, failed o canceled.
//   - ErrJobNotPending: el job está assigned o running.
//   - ErrWorkerBusy: el worker ya tiene otro job activo.
//   - ErrInvalidWorkerID: el workerID está vacío o solo tiene espacios.
func (s *Store) Acquire(
	jobID string,
	workerID string,
) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, err := s.acquireLocked(jobID, workerID)
	if err != nil {
		return Job{}, err
	}

	j.State = StateAssigned
	j.WorkerID = workerID
	j.UpdatedAt = s.now()

	s.jobs[jobID] = j

	return j, nil
}

// AcquireWithLease reserva un job pendiente o recupera el lease vigente de
// una solicitud idempotente.
//
// El orden de comprobaciones es:
//  1. argumentos,
//  2. existencia del job,
//  3. estado terminal,
//  4. misma solicitud activa (mismo worker y requestID),
//  5. capacidad del worker y emisión de un lease nuevo.
//
// La comprobación de capacidad ocurre después del caso idempotente: el propio
// job activo no debe bloquear la recuperación de su lease existente.
//
// Errores de dominio: los mismos que Acquire, más ErrInvalidLeaseTTL y
// ErrInvalidRequestID.
func (s *Store) AcquireWithLease(
	jobID string,
	workerID string,
	requestID string,
	ttl time.Duration,
) (Job, error) {
	if ttl <= 0 {
		return Job{}, ErrInvalidLeaseTTL
	}
	if strings.TrimSpace(workerID) == "" {
		return Job{}, ErrInvalidWorkerID
	}
	if strings.TrimSpace(requestID) == "" {
		return Job{}, ErrInvalidRequestID
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[jobID]
	if !exists {
		return Job{}, ErrNotFound
	}

	if j.State.IsTerminal() {
		return Job{}, ErrJobTerminal
	}

	now := s.now()

	if j.State == StateAssigned || j.State == StateRunning {
		sameRequest := j.WorkerID == workerID &&
			j.AcquireRequestID == requestID

		if sameRequest {
			if !now.Before(j.LeaseExpiresAt) {
				return Job{}, ErrLeaseExpired
			}

			return j, nil
		}

		return Job{}, ErrJobNotPending
	}

	if j.State != StatePending {
		return Job{}, ErrInvalidState
	}

	if s.workerHasActiveJobLocked(workerID) {
		return Job{}, ErrWorkerBusy
	}

	j.State = StateAssigned
	j.WorkerID = workerID
	j.AcquireRequestID = requestID
	j.Attempt++
	j.LeaseToken = uuid.NewString()
	j.LeaseExpiresAt = now.Add(ttl)
	j.UpdatedAt = now

	s.jobs[jobID] = j

	return j, nil
}

// acquireLocked valida que el job pueda reservarse.
// Debe llamarse con s.mu ya adquirido.
func (s *Store) acquireLocked(
	jobID string,
	workerID string,
) (Job, error) {
	j, exists := s.jobs[jobID]
	if !exists {
		return Job{}, ErrNotFound
	}

	if strings.TrimSpace(workerID) == "" {
		return Job{}, ErrInvalidWorkerID
	}

	switch {
	case j.State == StatePending:
		// Reservable.
	case j.State.IsTerminal():
		return Job{}, ErrJobTerminal
	case j.State == StateAssigned || j.State == StateRunning:
		return Job{}, ErrJobNotPending
	default:
		return Job{}, ErrInvalidState
	}

	if s.workerHasActiveJobLocked(workerID) {
		return Job{}, ErrWorkerBusy
	}

	return j, nil
}

// assignLocked debe llamarse con s.mu ya adquirido.
func (s *Store) assignLocked(
	id string,
	workerID string,
) (Job, error) {
	j, exists := s.jobs[id]

	if !exists {
		return Job{}, ErrNotFound
	}

	if strings.TrimSpace(workerID) == "" {
		return Job{}, ErrInvalidWorkerID
	}

	if !j.State.CanTransitionTo(StateAssigned) {
		return Job{}, ErrInvalidTransition
	}

	if s.workerHasActiveJobLocked(workerID) {
		return Job{}, ErrWorkerBusy
	}

	j.State = StateAssigned
	j.WorkerID = workerID
	j.UpdatedAt = s.now()

	s.jobs[id] = j

	return j, nil
}

// workerHasActiveJobLocked debe llamarse con s.mu ya adquirido.
func (s *Store) workerHasActiveJobLocked(workerID string) bool {
	for _, existing := range s.jobs {
		if existing.WorkerID != workerID {
			continue
		}

		if existing.State == StateAssigned ||
			existing.State == StateRunning {
			return true
		}
	}

	return false
}

func (s *Store) Start(id, workerID string) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[id]

	if !exists {
		return Job{}, ErrNotFound
	}

	if j.LeaseToken != "" {
		return Job{}, ErrLeaseRequired
	}

	if j.WorkerID != workerID {
		return Job{}, ErrWorkerMismatch
	}

	if !j.State.CanTransitionTo(StateRunning) {
		return Job{}, ErrInvalidTransition
	}

	now := s.now()

	j.State = StateRunning
	j.StartedAt = now
	j.UpdatedAt = now
	j.Progress = 0

	s.jobs[id] = j
	return j, nil
}

func (s *Store) Complete(id, workerID, result string) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[id]

	if !exists {
		return Job{}, ErrNotFound
	}

	if j.LeaseToken != "" {
		return Job{}, ErrLeaseRequired
	}

	if strings.TrimSpace(workerID) == "" {
		return Job{}, ErrInvalidWorkerID
	}

	if !j.State.CanTransitionTo(StateCompleted) {
		return Job{}, ErrInvalidTransition
	}

	if j.WorkerID != workerID {
		return Job{}, ErrWorkerMismatch
	}

	now := s.now()

	j.State = StateCompleted
	j.Result = result
	j.UpdatedAt = now
	j.FinishedAt = now
	j.Progress = 100

	s.jobs[id] = j

	return j, nil
}

func (s *Store) Fail(id, workerID, reason string) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[id]

	if !exists {
		return Job{}, ErrNotFound
	}

	if j.LeaseToken != "" {
		return Job{}, ErrLeaseRequired
	}

	if strings.TrimSpace(workerID) == "" {
		return Job{}, ErrInvalidWorkerID
	}

	if !j.State.CanTransitionTo(StateFailed) {
		return Job{}, ErrInvalidTransition
	}

	if j.WorkerID != workerID {
		return Job{}, ErrWorkerMismatch
	}

	now := s.now()

	j.State = StateFailed
	j.Error = reason
	j.UpdatedAt = now
	j.FinishedAt = now

	s.jobs[id] = j

	return j, nil
}

func (s *Store) Release(id, workerID string) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[id]

	if !exists {
		return Job{}, ErrNotFound
	}

	if j.LeaseToken != "" {
		return Job{}, ErrLeaseRequired
	}

	if strings.TrimSpace(workerID) == "" {
		return Job{}, ErrInvalidWorkerID
	}

	if j.WorkerID != workerID {
		return Job{}, ErrWorkerMismatch
	}

	if !j.State.CanTransitionTo(StatePending) {
		return Job{}, ErrInvalidTransition
	}

	j.State = StatePending
	j.WorkerID = ""
	j.UpdatedAt = s.now()

	s.jobs[id] = j
	return j, nil
}

func (s *Store) UpdateProgress(
	id string,
	workerID string,
	percent uint32,
) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[id]

	if !exists {
		return Job{}, ErrNotFound
	}

	if j.LeaseToken != "" {
		return Job{}, ErrLeaseRequired
	}

	if j.State != StateRunning {
		return Job{}, ErrInvalidTransition
	}
	if strings.TrimSpace(workerID) == "" {
		return Job{}, ErrInvalidWorkerID
	}
	if j.WorkerID != workerID {
		return Job{}, ErrWorkerMismatch
	}

	if percent > 100 || percent < j.Progress {
		return Job{}, ErrInvalidProgress
	}

	j.UpdatedAt = s.now()
	j.Progress = percent

	s.jobs[id] = j

	return j, nil

}

func (s *Store) List() []Job {
	s.mu.RLock()

	list := make([]Job, 0, len(s.jobs))

	for _, j := range s.jobs {
		list = append(list, j)
	}

	s.mu.RUnlock()

	sortJobs(list)

	return list
}

func sortJobs(jobs []Job) {
	slices.SortFunc(jobs, func(a, b Job) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func (s *Store) ListPending() []Job {
	s.mu.RLock()

	pending := make([]Job, 0, len(s.jobs))

	for _, j := range s.jobs {
		if j.State == StatePending {
			pending = append(pending, j)
		}
	}

	s.mu.RUnlock()

	sortJobs(pending)

	return pending
}

func (s *Store) RenewLease(
	jobID string,
	ref LeaseRef,
	ttl time.Duration,
) (Job, error) {
	if ttl <= 0 {
		return Job{}, ErrInvalidLeaseTTL
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	j, exists := s.jobs[jobID]
	if !exists {
		return Job{}, ErrNotFound
	}

	if j.State != StateAssigned && j.State != StateRunning {
		return Job{}, ErrInvalidTransition
	}

	now := s.now()

	if err := ValidateLease(j, ref, now); err != nil {
		return Job{}, err
	}

	j.LeaseExpiresAt = now.Add(ttl)
	j.UpdatedAt = now

	s.jobs[jobID] = j

	return j, nil
}

// LeaseExhaustedError es el error persistido cuando el Reaper agota los
// intentos de un job.
const LeaseExhaustedError = "lease expired: maximum attempts reached"

// ReapExpiredLeases recupera los jobs activos cuyo lease expiró.
//
// Solo considera jobs en estado Assigned o Running con LeaseExpiresAt
// establecido y vencido. Los jobs que agotaron maxAttempts pasan a Failed;
// el resto vuelve a Pending. Devuelve los jobs modificados para que el
// llamador pueda registrar eventos fuera del lock.
//
// maxAttempts debe ser mayor que cero. Si es cero, no se modifica ningún job;
// la configuración del reaper es responsable de validarlo.
func (s *Store) ReapExpiredLeases(
	maxAttempts uint64,
) []Job {
	if maxAttempts == 0 {
		return nil
	}

	s.mu.Lock()

	now := s.now()
	reaped := make([]Job, 0)

	for id, j := range s.jobs {
		if j.State != StateAssigned && j.State != StateRunning {
			continue
		}

		// Compatibilidad temporal: los jobs asignados por el scheduler
		// antiguo no tienen lease. Sin token no hay autorización vigente
		// que podamos considerar expirada.
		if j.LeaseToken == "" {
			continue
		}

		// Un token con LeaseExpiresAt vacío viola la invariante del
		// lease: se trata como expirado para no dejarlo huérfano.
		if now.Before(j.LeaseExpiresAt) {
			continue
		}

		j.WorkerID = ""
		j.AcquireRequestID = ""
		j.LeaseToken = ""
		j.LeaseExpiresAt = time.Time{}
		j.UpdatedAt = now

		if j.Attempt >= maxAttempts {
			j.State = StateFailed
			j.FinishedAt = now
			j.Error = LeaseExhaustedError
		} else {
			j.State = StatePending
			j.Progress = 0
			j.StartedAt = time.Time{}
		}

		s.jobs[id] = j
		reaped = append(reaped, j)
	}

	s.mu.Unlock()

	sortJobs(reaped)

	return reaped
}
