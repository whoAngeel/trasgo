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
	router := NewRouter(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := router.Execute(ctx, Task{ID: "job-001", Type: TaskTypeSimulation, Input: "x"}, noProgress)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute(simulation) error = %v, want simulation cancellation", err)
	}
}

func TestRouterSendsMatmulToPython(t *testing.T) {
	router := NewRouter(newHelperExecutor(t, "echo-request"))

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
	_, err := NewRouter(nil).Execute(context.Background(),
		Task{ID: "job-001", Type: TaskTypeMatmul, Input: `{"size":8}`}, noProgress)
	if !errors.Is(err, ErrUnsupportedTask) || !strings.Contains(err.Error(), "matmul") {
		t.Fatalf("Execute(matmul) error = %v, want ErrUnsupportedTask naming matmul", err)
	}
}

func TestRouterRejectsUnimplementedTypes(t *testing.T) {
	router := NewRouter(newHelperExecutor(t, "echo-request"))
	for _, taskType := range []string{"ocr", "object_detection", "echo", ""} {
		_, err := router.Execute(context.Background(), Task{ID: "job-001", Type: taskType}, noProgress)
		if !errors.Is(err, ErrUnsupportedTask) {
			t.Fatalf("Execute(%q) error = %v, want ErrUnsupportedTask", taskType, err)
		}
	}
}

func TestRouterCapabilities(t *testing.T) {
	if got := NewRouter(nil).Capabilities(); !reflect.DeepEqual(got, []string{"simulation"}) {
		t.Fatalf("Capabilities() without Python = %v", got)
	}
	got := NewRouter(newHelperExecutor(t, "echo-request")).Capabilities()
	if !reflect.DeepEqual(got, []string{"simulation", "matmul"}) {
		t.Fatalf("Capabilities() with Python = %v", got)
	}
}

// The supervisor stores err.Error() as the job error, so unimplemented types
// must keep the text the previous executor produced.
func TestRouterKeepsUnsupportedTaskText(t *testing.T) {
	for _, taskType := range []string{"ocr", "object_detection"} {
		_, err := NewRouter(nil).Execute(context.Background(), Task{ID: "job-001", Type: taskType}, noProgress)
		if err == nil || err.Error() != "unsupported task type" {
			t.Fatalf("Execute(%q) error = %v, want %q", taskType, err, "unsupported task type")
		}
	}
}
