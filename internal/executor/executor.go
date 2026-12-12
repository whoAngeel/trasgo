package executor

import (
	"context"
	"errors"
	"time"
)

var ErrUnsupportedTask = errors.New("unsupported task type")

// Ejecución prolongada de laboratorio: 10 pasos de 9s ≈ 90s. Permite
// verificar que el supervisor mantiene lease y AckWait durante toda la
// ejecución (Attempt=1, sin interrupciones).
const simulationStep = 9 * time.Second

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
