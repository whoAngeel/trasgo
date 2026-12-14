package executor

import (
	"context"
	"errors"
	"time"
)

var (
	ErrUnsupportedTask = errors.New("unsupported task type")
	// ErrRetryable reports a temporary infrastructure failure: the job is
	// neither failed nor acknowledged, and lease expiry plus redelivery will
	// retry it.
	ErrRetryable = errors.New("retryable execution error")
	// ErrLeaseLost reports that the worker no longer holds the authorization
	// for the job. It is handled like ErrRetryable: no FailJob and no ACK.
	ErrLeaseLost = errors.New("job authorization lost")
)

// Ejecución prolongada de laboratorio: 10 pasos de 9s ≈ 90s. Permite
// verificar que el supervisor mantiene lease y AckWait durante toda la
// ejecución (Attempt=1, sin interrupciones).
const simulationStep = 9 * time.Second

// Lease carries the coordinator authorization for one execution. It travels
// explicitly on the task, never through context values or globals.
type Lease struct {
	WorkerID string
	Attempt  uint64
	Token    string
}

type Task struct {
	ID    string
	Type  string
	Input string
	Lease Lease
}

type ProgressFunc func(percent uint32) error

// Runner executes one task. Router and the document OCR executor both
// implement it.
type Runner interface {
	Execute(ctx context.Context, task Task, progress ProgressFunc) (string, error)
}

type Executor struct{}

func New() *Executor {
	return &Executor{}
}

func (e *Executor) Execute(ctx context.Context,
	task Task, progress ProgressFunc) (string, error) {
	switch task.Type {
	case "simulation":
		return simulate(ctx, task, progress, simulationStep)
	default:
		return "", ErrUnsupportedTask
	}
}
