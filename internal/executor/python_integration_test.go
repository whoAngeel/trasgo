//go:build integration

package executor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	_, err := NewRouter(realExecutor(t), nil).Execute(context.Background(),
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
	output, err := NewRouter(exec, nil).Execute(context.Background(),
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

// realOCRExecutor runs runtime/paddleocr/ocr_runtime/runner.py with the
// interpreter of that runtime's own virtual environment.
//
//	cd runtime/paddleocr && uv sync   # or `uv venv && uv pip install pillow` without a GPU
func realOCRExecutor(t *testing.T) *PythonExecutor {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	dir, err := filepath.Abs(filepath.Join(filepath.Dir(file), "..", "..", "runtime", "paddleocr"))
	if err != nil {
		t.Fatalf("runtime dir: %v", err)
	}
	python := filepath.Join(dir, ".venv", "bin", "python")
	if _, err := os.Stat(python); err != nil {
		t.Skipf("OCR runtime virtual environment not found at %s", python)
	}
	exec, err := NewPythonExecutor(PythonConfig{Python: python, Dir: dir, Args: []string{"-m", "ocr_runtime.runner"}})
	if err != nil {
		t.Fatalf("NewPythonExecutor() error = %v", err)
	}
	return exec
}

// Runs without paddle: the document id is rejected before paddle is imported.
func TestIntegrationOCRRejectsPathTraversal(t *testing.T) {
	_, err := NewRouter(nil, realOCRExecutor(t)).Execute(context.Background(),
		Task{ID: "job-it", Type: TaskTypeOCR, Input: `{"document_id": "../../etc/passwd"}`}, noProgress)

	var taskErr *TaskError
	if !errors.As(err, &taskErr) || taskErr.Code != "invalid_input" {
		t.Fatalf("Execute() error = %v, want invalid_input", err)
	}
}

// Requires the full runtime (paddle, CUDA, prepared models): set WORKER_OCR_GPU=1.
func TestIntegrationOCROnGPU(t *testing.T) {
	exec := realOCRExecutor(t)
	if os.Getenv("WORKER_OCR_GPU") != "1" {
		t.Skip("set WORKER_OCR_GPU=1 to run the OCR GPU integration test")
	}
	output, err := NewRouter(nil, exec).Execute(context.Background(),
		Task{ID: "job-it", Type: TaskTypeOCR, Input: `{"document_id": "invoice_mx"}`}, noProgress)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var result struct {
		SchemaVersion int    `json:"schema_version"`
		DocumentID    string `json:"document_id"`
		Markdown      string `json:"markdown"`
		Device        struct {
			ID string `json:"id"`
		} `json:"device"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	if result.SchemaVersion != 1 || result.DocumentID != "invoice_mx" || result.Device.ID != "gpu:0" {
		t.Fatalf("result = %+v", result)
	}
	for _, want := range []string{"2026-11-28", "XAXX010101000", "$33,344.78"} {
		if !strings.Contains(result.Markdown, want) {
			t.Fatalf("markdown does not contain %q", want)
		}
	}
}
