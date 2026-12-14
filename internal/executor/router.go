package executor

import (
	"context"
	"fmt"
)

const (
	TaskTypeSimulation = "simulation"
	TaskTypeMatmul     = "matmul"
	TaskTypeOCR        = "ocr"
)

// Router dispatches tasks by type: simulation runs in Go, matmul runs in the
// PyTorch runtime and ocr in the PaddleOCR runtime, each when configured.
// Every other type fails with ErrUnsupportedTask.
type Router struct {
	simulation *Executor
	python     *PythonExecutor
	ocr        Runner
}

// NewRouter builds a router. A nil python disables matmul and a nil ocr
// disables ocr, so a worker without those runtimes keeps running simulation
// jobs. The OCR runner may wrap the PaddleOCR runtime with the document
// download step; a typed nil must never be passed, because Capabilities only
// checks the interface value.
func NewRouter(python *PythonExecutor, ocr Runner) *Router {
	return &Router{simulation: New(), python: python, ocr: ocr}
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
	case TaskTypeOCR:
		if r.ocr == nil {
			// Same text the worker stored for ocr before the OCR runtime existed.
			return r.simulation.Execute(ctx, task, progress)
		}
		return r.ocr.Execute(ctx, task, progress)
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
	if r.ocr != nil {
		capabilities = append(capabilities, TaskTypeOCR)
	}
	return capabilities
}
