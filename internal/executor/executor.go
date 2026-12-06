package executor

import (
	"context"
	"errors"
	"time"
)

var ErrUnsupportedTask = errors.New("unsupported task type")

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
		return simulate(ctx, task, progress, 2*time.Second)
	default:
		return "", ErrUnsupportedTask
	}
}
