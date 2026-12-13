//go:build integration

package executor

import (
	"context"
	"encoding/json"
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

// Input validation happens before torch is imported, so this runs without a
// GPU or torch in the virtual environment.
func TestIntegrationMatmulRejectsInvalidInput(t *testing.T) {
	_, err := NewRouter(realExecutor(t)).Execute(context.Background(),
		Task{ID: "job-it", Type: TaskTypeMatmul, Input: `{"size": 8193}`}, noProgress)

	var taskErr *TaskError
	if !errors.As(err, &taskErr) || taskErr.Code != "invalid_input" {
		t.Fatalf("Execute() error = %v, want invalid_input", err)
	}
	if taskErr.Message != "size must be between 1 and 8192, got 8193" {
		t.Fatalf("message = %q", taskErr.Message)
	}
}

// Requires torch with CUDA in the runtime's virtual environment (desktop).
func TestIntegrationMatmulOnCUDA(t *testing.T) {
	exec := realExecutor(t)
	if os.Getenv("WORKER_DEVICE") != "cuda" {
		t.Skip("set WORKER_DEVICE=cuda to run the GPU integration test")
	}
	output, err := NewRouter(exec).Execute(context.Background(),
		Task{ID: "job-it", Type: TaskTypeMatmul, Input: `{"size": 1024}`}, noProgress)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var result struct {
		Device       string `json:"device"`
		Backend      string `json:"backend"`
		ResultDevice string `json:"result_device"`
		Valid        bool   `json:"valid"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("result is not JSON: %v (%q)", err, output)
	}
	if result.Device != "cuda" || result.Backend != "cuda" || result.ResultDevice != "cuda" || !result.Valid {
		t.Fatalf("result = %+v", result)
	}
}
