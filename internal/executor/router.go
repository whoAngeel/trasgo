package executor

import (
	"context"
	"fmt"
)

const (
	TaskTypeSimulation = "simulation"
	TaskTypeMatmul     = "matmul"
)

// Router dispatches tasks by type: simulation runs in Go, matmul runs in the
// Python runtime when one is configured. Every other type fails with
// ErrUnsupportedTask.
type Router struct {
	simulation *Executor
	python     *PythonExecutor
}

// NewRouter builds a router. A nil python disables matmul, so a worker
// without the Python runtime keeps running simulation jobs.
func NewRouter(python *PythonExecutor) *Router {
	return &Router{simulation: New(), python: python}
}

func (r *Router) Execute(ctx context.Context, task Task, progress ProgressFunc) (string, error) {
	switch task.Type {
	case TaskTypeSimulation:
		return r.simulation.Execute(ctx, task, progress)
	case TaskTypeMatmul:
		if r.python == nil {
			return "", fmt.Errorf("%w: %s requires the Python runtime, which is not configured", ErrUnsupportedTask, task.Type)
		}
		return r.python.Execute(ctx, task, progress)
	default:
		// The Go executor rejects unknown types with ErrUnsupportedTask,
		// keeping the error text the worker stored before the router.
		return r.simulation.Execute(ctx, task, progress)
	}
}

// Capabilities lists the task types this router can execute.
func (r *Router) Capabilities() []string {
	capabilities := []string{TaskTypeSimulation}
	if r.python != nil {
		capabilities = append(capabilities, TaskTypeMatmul)
	}
	return capabilities
}
