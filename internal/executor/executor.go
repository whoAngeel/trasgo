package executor

import (
	"context"
	"errors"
	"time"
)

var ErrUnsupportedTask = errors.New("unsupported task type")

// Restricción temporal del laboratorio mientras no haya renovación
// concurrente de lease: 10 pasos de 500ms ≈ 5s.
const simulationStep = 500 * time.Millisecond

type Task struct {
	ID    string
	Type  string
	Input string
}

type ProgressFunc func(percent uint32) error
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
