package job

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

type State string

const (
	StatePending   State = "pending"
	StateAssigned  State = "assigned"
	StateRunning   State = "running"
	StateCompleted State = "completed"
	StateFailed    State = "failed"
	StateCanceled  State = "canceled"
)

type Type string

const (
	TypeSimulation Type = "simulation"
	TypeOCR        Type = "ocr"
	TypeDetection  Type = "object_detection"
	TypeMatmul     Type = "matmul"
)

type CompletionReceipt struct {
	WorkerID string
	Attempt  uint64
	Token    string
	Outcome  State
	Digest   string
}

type Job struct {
	ID       string
	Type     Type
	State    State
	WorkerID string

	Input    string
	Result   string
	Error    string
	Progress uint32

	CreatedAt  time.Time
	UpdatedAt  time.Time
	StartedAt  time.Time
	FinishedAt time.Time

	Attempt          uint64
	LeaseToken       string
	LeaseExpiresAt   time.Time
	AcquireRequestID string

	Completion CompletionReceipt
}

var (
	ErrNotFound = errors.New("job not found")

	ErrAlreadyExists = errors.New("job already exists")

	ErrInvalidTransition = errors.New("invalid job state transition")

	ErrInvalidJob = errors.New("invalid job")

	// ErrInvalidWorkerID indica que el identificador del worker está vacío
	// o contiene solo espacios.
	ErrInvalidWorkerID = errors.New("invalid worker ID")

	// ErrInvalidRequestID indica que el identificador de solicitud está
	// vacío o contiene solo espacios.
	ErrInvalidRequestID = errors.New("invalid request ID")

	ErrWorkerMismatch = errors.New("worker mismatch")

	ErrWorkerBusy = errors.New("worker already has an active job")

	// ErrJobNotPending indica que el job ya está reservado o en ejecución;
	// el coordinador puede reintentar más tarde.
	ErrJobNotPending = errors.New("job is not pending")

	// ErrJobTerminal indica que el job ya terminó y no puede adquirirse.
	ErrJobTerminal = errors.New("job is already terminal")

	ErrInvalidProgress = errors.New("invalid job progress")

	ErrInvalidState = errors.New("invalid job state")

	ErrLeaseExpired = errors.New("job lease expired")

	ErrLeaseMismatch = errors.New("job lease does not match")

	ErrStaleAttempt = errors.New("stale completion attempt")

	ErrCompletionConflict = errors.New(
		"completion payload conflicts with recorded outcome",
	)

	// ErrLeaseRequired indica que la operación debe realizarse con la
	// variante protegida por lease.
	ErrLeaseRequired = errors.New("lease required for this operation")

	ErrInvalidLeaseTTL = errors.New("invalid lease TTL")

	// ErrStorageUnavailable indica contención temporal del almacenamiento.
	// La capa de transporte puede traducirlo a Unavailable sin conocer el
	// motor de base de datos.
	ErrStorageUnavailable = errors.New("storage unavailable")
)

func (s State) IsTerminal() bool {
	switch s {
	case StateCompleted, StateFailed, StateCanceled:
		return true
	default:
		return false
	}
}

func (s State) CanTransitionTo(next State) bool {
	switch s {
	case StatePending:
		return next == StateAssigned || next == StateCanceled
	case StateAssigned:
		return next == StateRunning || next == StateCanceled || next == StatePending
	case StateRunning:
		return next == StateCompleted || next == StateFailed || next == StateCanceled
	default:
		return false
	}
}

func ParseState(value string) (State, error) {
	switch State(value) {
	case StatePending, StateAssigned, StateRunning,
		StateCompleted, StateFailed, StateCanceled:
		return State(value), nil
	default:
		return "", ErrInvalidState
	}
}

func New(jobType Type, input string) (Job, error) {
	switch jobType {
	case TypeSimulation, TypeOCR, TypeDetection, TypeMatmul:
	default:
		return Job{}, ErrInvalidJob
	}

	if strings.TrimSpace(input) == "" {
		return Job{}, ErrInvalidJob
	}

	now := time.Now()

	return Job{
		ID:        uuid.NewString(),
		Type:      jobType,
		State:     StatePending,
		Input:     input,
		CreatedAt: now,
		UpdatedAt: now,
	}, nil
}
