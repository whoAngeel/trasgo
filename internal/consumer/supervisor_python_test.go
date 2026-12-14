//go:build unix

package consumer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
)

// These tests run the supervisor with a real PythonExecutor subprocess. The
// "runtime" is a short script for the system python3, so neither torch nor a
// GPU is needed; it only has to speak protocol v1 like runner.py.

func pythonRuntime(t *testing.T, script string) *executor.PythonExecutor {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found in PATH")
	}
	exec, err := executor.NewPythonExecutor(executor.PythonConfig{
		Python:         python,
		Dir:            t.TempDir(),
		Args:           []string{"-c", script},
		TerminateGrace: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewPythonExecutor() error = %v", err)
	}
	return exec
}

func matmulGrantedResponse(jobID string) *pb.AcquireJobResponse {
	response := validGrantedResponse(jobID)
	response.Assignment.JobType = executor.TaskTypeMatmul
	response.Assignment.Input = `{"size": 8}`
	return response
}

const respondAfterDelay = `
import json, sys, time
sys.stdin.read()
time.sleep(0.3)
print(json.dumps({"version": 1, "ok": True, "result": "{\"valid\": true}"}))
`

func TestSupervisorRenewsWhilePythonRuns(t *testing.T) {
	client := &supervisorClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)
	c.executor = executor.NewRouter(pythonRuntime(t, respondAfterDelay), nil)

	if err := c.executeGranted(context.Background(), msg, matmulGrantedResponse("job-1")); err != nil {
		t.Fatalf("executeGranted() error = %v", err)
	}
	if client.completeCalls.Load() != 1 || msg.acks.Load() != 1 {
		t.Fatalf("CompleteJob/DoubleAck = %d/%d, want 1/1", client.completeCalls.Load(), msg.acks.Load())
	}
	if client.renewCalls.Load() < 2 || msg.inProgress.Load() < 2 {
		t.Fatalf("RenewLease/InProgress = %d/%d, want >= 2 each while Python runs",
			client.renewCalls.Load(), msg.inProgress.Load())
	}
}

// Losing the lease while Python runs is an interruption: the process is
// stopped, the job is neither completed nor failed and the delivery is not
// acknowledged, so the job can be recovered.
func TestSupervisorLeaseLossStopsPythonWithoutFailingJob(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "runtime.pid")
	script := `
import os, sys, time
open(sys.argv[1], "w").write(str(os.getpid()))
sys.stdin.read()
time.sleep(30)
`
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found in PATH")
	}
	runtime, err := executor.NewPythonExecutor(executor.PythonConfig{
		Python:         python,
		Dir:            t.TempDir(),
		Args:           []string{"-c", script, pidFile},
		TerminateGrace: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewPythonExecutor() error = %v", err)
	}

	client := &supervisorClient{renewErr: errors.New("lease renewal failed")}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)
	c.config.LeaseRenewInterval = 100 * time.Millisecond
	c.executor = executor.NewRouter(runtime, nil)

	started := time.Now()
	err = c.executeGranted(context.Background(), msg, matmulGrantedResponse("job-1"))
	if !errors.Is(err, errExecutionInterrupted) {
		t.Fatalf("executeGranted() error = %v, want errExecutionInterrupted", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("executeGranted() took %s", elapsed)
	}
	if client.completeCalls.Load() != 0 || client.failCalls.Load() != 0 || msg.acks.Load() != 0 {
		t.Fatalf("Complete/Fail/Ack = %d/%d/%d, want 0/0/0",
			client.completeCalls.Load(), client.failCalls.Load(), msg.acks.Load())
	}

	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("runtime did not start: %v", err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("python process %d still alive after the interruption", pid)
	}
}

// Under the current policy every non-context executor error is terminal:
// the supervisor calls FailJob and acknowledges the delivery.
func TestSupervisorPythonFailuresAreTerminal(t *testing.T) {
	cases := map[string]string{
		"task error": `import json, sys; sys.stdin.read(); ` +
			`print(json.dumps({"version": 1, "ok": False, "error": {"code": "invalid_input", "message": "bad size"}})); sys.exit(1)`,
		"process error":  `import sys; sys.stdin.read(); sys.exit(3)`,
		"protocol error": `import sys; sys.stdin.read(); print("not json")`,
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			client := &supervisorClient{}
			msg := &supervisorMsg{}
			c := newSupervisorTestConsumer(client)
			c.executor = executor.NewRouter(pythonRuntime(t, script), nil)

			if err := c.executeGranted(context.Background(), msg, matmulGrantedResponse("job-1")); err != nil {
				t.Fatalf("executeGranted() error = %v", err)
			}
			if client.failCalls.Load() != 1 || client.completeCalls.Load() != 0 || msg.acks.Load() != 1 {
				t.Fatalf("Fail/Complete/Ack = %d/%d/%d, want 1/0/1",
					client.failCalls.Load(), client.completeCalls.Load(), msg.acks.Load())
			}
		})
	}
}
