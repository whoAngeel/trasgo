package executor

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// The consumer depends on this method set; the router must keep it.
var _ interface {
	Execute(context.Context, Task, ProgressFunc) (string, error)
} = (*Router)(nil)

func TestRouterRunsSimulationInGo(t *testing.T) {
	router := NewRouter(nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := router.Execute(ctx, Task{ID: "job-001", Type: TaskTypeSimulation, Input: "x"}, noProgress)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute(simulation) error = %v, want simulation cancellation", err)
	}
}

func TestRouterSendsMatmulToPython(t *testing.T) {
	router := NewRouter(newHelperExecutor(t, "echo-request"), nil)

	output, err := router.Execute(context.Background(),
		Task{ID: "job-001", Type: TaskTypeMatmul, Input: `{"size":8}`}, noProgress)
	if err != nil {
		t.Fatalf("Execute(matmul) error = %v", err)
	}
	if !strings.Contains(output, `"operation":"matmul"`) {
		t.Fatalf("Execute(matmul) output = %q, want the Python request", output)
	}
}

func TestRouterRejectsMatmulWithoutPython(t *testing.T) {
	_, err := NewRouter(nil, nil).Execute(context.Background(),
		Task{ID: "job-001", Type: TaskTypeMatmul, Input: `{"size":8}`}, noProgress)
	if !errors.Is(err, ErrUnsupportedTask) || !strings.Contains(err.Error(), "matmul") {
		t.Fatalf("Execute(matmul) error = %v, want ErrUnsupportedTask naming matmul", err)
	}
}

func TestRouterRejectsUnimplementedTypes(t *testing.T) {
	router := NewRouter(newHelperExecutor(t, "echo-request"), nil)
	for _, taskType := range []string{"ocr", "object_detection", "echo", ""} { // ocr: no OCR runtime
		_, err := router.Execute(context.Background(), Task{ID: "job-001", Type: taskType}, noProgress)
		if !errors.Is(err, ErrUnsupportedTask) {
			t.Fatalf("Execute(%q) error = %v, want ErrUnsupportedTask", taskType, err)
		}
	}
}

func TestRouterCapabilities(t *testing.T) {
	if got := NewRouter(nil, nil).Capabilities(); !reflect.DeepEqual(got, []string{"simulation"}) {
		t.Fatalf("Capabilities() without Python = %v", got)
	}
	got := NewRouter(newHelperExecutor(t, "echo-request"), nil).Capabilities()
	if !reflect.DeepEqual(got, []string{"simulation", "matmul"}) {
		t.Fatalf("Capabilities() with Python = %v", got)
	}
}

// The supervisor stores err.Error() as the job error, so unimplemented types
// must keep the text the previous executor produced.
func TestRouterKeepsUnsupportedTaskText(t *testing.T) {
	for _, taskType := range []string{"ocr", "object_detection"} {
		_, err := NewRouter(nil, nil).Execute(context.Background(), Task{ID: "job-001", Type: taskType}, noProgress)
		if err == nil || err.Error() != "unsupported task type" {
			t.Fatalf("Execute(%q) error = %v, want %q", taskType, err, "unsupported task type")
		}
	}
}

func TestRouterSendsOCRToPaddleRuntime(t *testing.T) {
	router := NewRouter(nil, newHelperExecutor(t, "echo-request"))

	output, err := router.Execute(context.Background(),
		Task{ID: "job-001", Type: TaskTypeOCR, Input: `{"document_id":"invoice_mx"}`}, noProgress)
	if err != nil {
		t.Fatalf("Execute(ocr) error = %v", err)
	}
	if !strings.Contains(output, `"operation":"ocr"`) {
		t.Fatalf("Execute(ocr) output = %q, want the Python request", output)
	}
}

func TestRouterKeepsRuntimesApart(t *testing.T) {
	router := NewRouter(newHelperExecutor(t, "echo-request"), nil)
	if _, err := router.Execute(context.Background(), Task{ID: "job-001", Type: TaskTypeOCR}, noProgress); !errors.Is(err, ErrUnsupportedTask) {
		t.Fatalf("Execute(ocr) with only the PyTorch runtime: error = %v, want ErrUnsupportedTask", err)
	}
	router = NewRouter(nil, newHelperExecutor(t, "echo-request"))
	if _, err := router.Execute(context.Background(), Task{ID: "job-001", Type: TaskTypeMatmul}, noProgress); !errors.Is(err, ErrUnsupportedTask) {
		t.Fatalf("Execute(matmul) with only the OCR runtime: error = %v, want ErrUnsupportedTask", err)
	}
}

func TestRouterCapabilitiesByRuntime(t *testing.T) {
	helper := newHelperExecutor(t, "echo-request")
	cases := []struct {
		python *PythonExecutor
		ocr    Runner
		want   []string
	}{
		{nil, nil, []string{"simulation"}},
		{helper, nil, []string{"simulation", "matmul"}},
		{nil, helper, []string{"simulation", "ocr"}},
		{helper, helper, []string{"simulation", "matmul", "ocr"}},
	}
	for _, c := range cases {
		if got := NewRouter(c.python, c.ocr).Capabilities(); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("Capabilities() = %v, want %v", got, c.want)
		}
	}
}
