//go:build integration

package executor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Real Go-Python integration: runs runtime/python/worker_runtime/runner.py
// with the interpreter of the runtime's virtual environment.
//
//	cd runtime/python && uv sync   # or `uv venv` when torch is not needed
//	go test -tags integration ./internal/executor/
func realExecutor(t *testing.T) *PythonExecutor {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	dir, err := filepath.Abs(filepath.Join(filepath.Dir(file), "..", "..", "runtime", "python"))
	if err != nil {
		t.Fatalf("runtime dir: %v", err)
	}
	python := filepath.Join(dir, ".venv", "bin", "python")
	if _, err := os.Stat(python); err != nil {
		t.Skipf("runtime virtual environment not found at %s: run `uv sync` or `uv venv` in runtime/python", python)
	}
	exec, err := NewPythonExecutor(PythonConfig{Python: python, Dir: dir})
	if err != nil {
		t.Fatalf("NewPythonExecutor() error = %v", err)
	}
	return exec
}

func TestIntegrationEcho(t *testing.T) {
	output, err := realExecutor(t).Execute(context.Background(),
		Task{ID: "job-it", Type: "echo", Input: "scan.png"}, noProgress)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if output != "scan.png" {
		t.Fatalf("Execute() = %q, want %q", output, "scan.png")
	}
}

func TestIntegrationUnsupportedOperation(t *testing.T) {
	_, err := realExecutor(t).Execute(context.Background(),
		Task{ID: "job-it", Type: "ocr", Input: "scan.png"}, noProgress)

	var taskErr *TaskError
	if !errors.As(err, &taskErr) || taskErr.Code != "unsupported_operation" {
		t.Fatalf("Execute() error = %v, want unsupported_operation", err)
	}
	if !errors.Is(err, ErrUnsupportedTask) {
		t.Fatalf("Execute() error = %v, want ErrUnsupportedTask", err)
	}
}
