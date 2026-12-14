package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as a controlled stand-in for the Python runtime:
// when helperModeEnv is set, TestMain runs the helper instead of the tests.
// The executor tests therefore need neither Python, PyTorch nor a GPU.
const (
	helperModeEnv     = "EXECUTOR_TEST_HELPER_MODE"
	helperResponseEnv = "EXECUTOR_TEST_RESPONSE"
	helperExitEnv     = "EXECUTOR_TEST_EXIT"
	helperStderrEnv   = "EXECUTOR_TEST_STDERR"
	helperPIDFileEnv  = "EXECUTOR_TEST_PID_FILE"
	// helperChildPIDFileEnv tells a "go-parent" helper where its own runtime
	// child must write its PID.
	helperChildPIDFileEnv = "EXECUTOR_TEST_CHILD_PID_FILE"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperModeEnv); mode != "" {
		os.Exit(runHelper(mode))
	}
	os.Exit(m.Run())
}

func runHelper(mode string) int {
	if path := os.Getenv(helperPIDFileEnv); path != "" {
		_ = os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o600)
	}

	switch mode {
	case "echo-request":
		// Answers with the raw request so tests can inspect what Go sent.
		request, _ := io.ReadAll(os.Stdin)
		result, _ := json.Marshal(string(request))
		fmt.Printf(`{"version":1,"ok":true,"result":%s}`+"\n", result)
		return 0
	case "respond":
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Fprint(os.Stderr, os.Getenv(helperStderrEnv))
		fmt.Print(os.Getenv(helperResponseEnv))
		code, _ := strconv.Atoi(os.Getenv(helperExitEnv))
		return code
	case "sleep":
		time.Sleep(time.Minute)
		return 0
	case "slow-respond":
		// Answers like "respond" after a delay, so the task is still running
		// while the test disturbs the worker process.
		_, _ = io.Copy(io.Discard, os.Stdin)
		time.Sleep(time.Second)
		fmt.Print(`{"version":1,"ok":true,"result":"done"}` + "\n")
		return 0
	case "go-parent":
		return runGoParent()
	case "print-pgid":
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Printf(`{"version":1,"ok":true,"result":"%d"}`+"\n", helperProcessGroup())
		return 0
	case "ignore-sigterm":
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(time.Minute)
		return 0
	case "flood-stdout":
		return flood(os.Stdout)
	case "flood-stderr":
		return flood(os.Stderr)
	case "flood-stdout-ignore-sigterm":
		signal.Ignore(syscall.SIGTERM)
		return flood(os.Stdout)
	case "flood-stderr-ignore-sigterm":
		signal.Ignore(syscall.SIGTERM)
		return flood(os.Stderr)
	default:
		return 99
	}
}

// runGoParent plays the Go worker: it runs a "sleep" runtime through a
// PythonExecutor (the test binary again) and blocks until it is killed.
func runGoParent() int {
	binary, err := os.Executable()
	if err != nil {
		return 98
	}
	exec, err := NewPythonExecutor(PythonConfig{
		Python: binary,
		Dir:    os.TempDir(),
		Args:   []string{"-test.run=^$"},
		Env: []string{
			helperModeEnv + "=sleep",
			helperPIDFileEnv + "=" + os.Getenv(helperChildPIDFileEnv),
		},
	})
	if err != nil {
		return 98
	}
	_, _ = exec.Execute(context.Background(), echoTask, noProgress)
	return 0
}

// flood keeps writing even after write errors, like a runtime that ignores
// a closed pipe.
func flood(w io.Writer) int {
	chunk := []byte(strings.Repeat("x", 4096))
	for {
		_, _ = w.Write(chunk)
	}
}

type helperOption func(*PythonConfig)

func withEnv(kv ...string) helperOption {
	return func(c *PythonConfig) { c.Env = append(c.Env, kv...) }
}

func newHelperExecutor(t *testing.T, mode string, opts ...helperOption) *PythonExecutor {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable() error = %v", err)
	}
	config := PythonConfig{
		Python:         binary,
		Dir:            t.TempDir(),
		Args:           []string{"-test.run=^$"},
		Env:            []string{helperModeEnv + "=" + mode},
		TerminateGrace: 2 * time.Second,
	}
	for _, opt := range opts {
		opt(&config)
	}
	exec, err := NewPythonExecutor(config)
	if err != nil {
		t.Fatalf("NewPythonExecutor() error = %v", err)
	}
	return exec
}

func respond(t *testing.T, response string, exitCode int, opts ...helperOption) *PythonExecutor {
	t.Helper()
	opts = append(opts, withEnv(helperResponseEnv+"="+response, helperExitEnv+"="+strconv.Itoa(exitCode)))
	return newHelperExecutor(t, "respond", opts...)
}

var echoTask = Task{ID: "job-001", Type: "echo", Input: "document.pdf"}

func noProgress(uint32) error { return nil }

// The consumer depends on this method set; the Python executor must keep it.
var _ interface {
	Execute(context.Context, Task, ProgressFunc) (string, error)
} = (*PythonExecutor)(nil)

func TestNewPythonExecutorValidatesConfig(t *testing.T) {
	abs := t.TempDir()
	cases := map[string]PythonConfig{
		"missing python":  {Dir: abs},
		"relative python": {Python: ".venv/bin/python", Dir: abs},
		"missing dir":     {Python: "/usr/bin/python3"},
		"relative dir":    {Python: "/usr/bin/python3", Dir: "runtime/python"},
		"negative stdout": {Python: "/usr/bin/python3", Dir: abs, MaxStdoutBytes: -1},
		"negative stderr": {Python: "/usr/bin/python3", Dir: abs, MaxStderrBytes: -1},
		"negative grace":  {Python: "/usr/bin/python3", Dir: abs, TerminateGrace: -time.Second},
	}
	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := NewPythonExecutor(config); err == nil {
				t.Fatal("NewPythonExecutor() error = nil, want error")
			}
		})
	}
}

func TestNewPythonExecutorDefaults(t *testing.T) {
	exec, err := NewPythonExecutor(PythonConfig{Python: "/usr/bin/python3", Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewPythonExecutor() error = %v", err)
	}
	if !reflect.DeepEqual(exec.config.Args, []string{"-m", "worker_runtime.runner"}) {
		t.Errorf("Args = %v", exec.config.Args)
	}
	if exec.config.MaxStdoutBytes != DefaultMaxStdoutBytes || exec.config.MaxStderrBytes != DefaultMaxStderrBytes {
		t.Errorf("limits = %d/%d", exec.config.MaxStdoutBytes, exec.config.MaxStderrBytes)
	}
	if exec.config.TerminateGrace != DefaultTerminateGrace {
		t.Errorf("TerminateGrace = %s", exec.config.TerminateGrace)
	}
}

func TestPythonExecutorSuccessAndSerializedRequest(t *testing.T) {
	output, err := newHelperExecutor(t, "echo-request").Execute(context.Background(), echoTask, noProgress)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var request map[string]any
	if err := json.Unmarshal([]byte(output), &request); err != nil {
		t.Fatalf("request is not JSON: %v (%q)", err, output)
	}
	want := map[string]any{"version": 1.0, "job_id": "job-001", "operation": "echo", "input": "document.pdf"}
	if !reflect.DeepEqual(request, want) {
		t.Fatalf("request = %v, want %v", request, want)
	}
}

func TestPythonExecutorRejectsInvalidTask(t *testing.T) {
	for name, task := range map[string]Task{
		"missing job id":    {Type: "echo"},
		"missing operation": {ID: "job-001"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := newHelperExecutor(t, "echo-request").Execute(context.Background(), task, noProgress)
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("Execute() error = %v, want ErrInvalidRequest", err)
			}
		})
	}
}

func TestPythonExecutorErrorResponse(t *testing.T) {
	exec := respond(t, `{"version":1,"ok":false,"error":{"code":"operation_failed","message":"model exploded"}}`, 1)
	_, err := exec.Execute(context.Background(), echoTask, noProgress)

	var taskErr *TaskError
	if !errors.As(err, &taskErr) {
		t.Fatalf("Execute() error = %v, want *TaskError", err)
	}
	if taskErr.Code != "operation_failed" || taskErr.Message != "model exploded" {
		t.Fatalf("TaskError = %+v", taskErr)
	}
	if errors.Is(err, ErrUnsupportedTask) || errors.Is(err, ErrProtocol) {
		t.Fatalf("Execute() error = %v, must only be a task failure", err)
	}
}

func TestPythonExecutorUnsupportedOperation(t *testing.T) {
	exec := respond(t, `{"version":1,"ok":false,"error":{"code":"unsupported_operation","message":"unsupported operation 'ocr'"}}`, 1)
	_, err := exec.Execute(context.Background(), echoTask, noProgress)
	if !errors.Is(err, ErrUnsupportedTask) {
		t.Fatalf("Execute() error = %v, want ErrUnsupportedTask", err)
	}
}

func TestPythonExecutorProtocolViolations(t *testing.T) {
	cases := []struct {
		name     string
		response string
		exitCode int
	}{
		{"invalid json", `hello from print()`, 0},
		{"empty stdout with exit 0", ``, 0},
		{"incompatible version", `{"version":2,"ok":true,"result":"x"}`, 0},
		{"missing version", `{"ok":true,"result":"x"}`, 0},
		{"missing ok", `{"version":1,"result":"x"}`, 0},
		{"ok without result", `{"version":1,"ok":true}`, 0},
		{"ok with error", `{"version":1,"ok":true,"result":"x","error":{"code":"c","message":"m"}}`, 0},
		{"failure without error", `{"version":1,"ok":false}`, 1},
		{"failure with result", `{"version":1,"ok":false,"result":"x","error":{"code":"c","message":"m"}}`, 1},
		{"error without code", `{"version":1,"ok":false,"error":{"message":"m"}}`, 1},
		{"error with empty code", `{"version":1,"ok":false,"error":{"code":"","message":"m"}}`, 1},
		{"error without message", `{"version":1,"ok":false,"error":{"code":"c"}}`, 1},
		{"unknown field", `{"version":1,"ok":true,"result":"x","extra":1}`, 0},
		{"second object", `{"version":1,"ok":true,"result":"x"}{"version":1,"ok":true,"result":"y"}`, 0},
		{"trailing data", `{"version":1,"ok":true,"result":"x"} garbage`, 0},
		{"success with exit 1", `{"version":1,"ok":true,"result":"x"}`, 1},
		{"failure with exit 0", `{"version":1,"ok":false,"error":{"code":"c","message":"m"}}`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := respond(t, tc.response, tc.exitCode).Execute(context.Background(), echoTask, noProgress)
			if !errors.Is(err, ErrProtocol) {
				t.Fatalf("Execute() error = %v, want ErrProtocol", err)
			}
		})
	}
}

func TestPythonExecutorAcceptsTrailingNewline(t *testing.T) {
	output, err := respond(t, "{\"version\":1,\"ok\":true,\"result\":\"x\"}\n", 0).
		Execute(context.Background(), echoTask, noProgress)
	if err != nil || output != "x" {
		t.Fatalf("Execute() = %q, %v", output, err)
	}
}

func TestPythonExecutorNonZeroExit(t *testing.T) {
	cases := []struct {
		name     string
		response string
		exitCode int
	}{
		{"crash before responding", ``, 1},
		{"unexpected exit code", `{"version":1,"ok":true,"result":"x"}`, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exec := respond(t, tc.response, tc.exitCode, withEnv(helperStderrEnv+"=Traceback: boom"))
			_, err := exec.Execute(context.Background(), echoTask, noProgress)

			var procErr *ProcessError
			if !errors.As(err, &procErr) {
				t.Fatalf("Execute() error = %v, want *ProcessError", err)
			}
			if procErr.ExitCode != tc.exitCode {
				t.Errorf("ExitCode = %d, want %d", procErr.ExitCode, tc.exitCode)
			}
			if !strings.Contains(err.Error(), "Traceback: boom") {
				t.Errorf("error %q does not include stderr", err)
			}
			if errors.Is(err, ErrProtocol) {
				t.Errorf("process failure must not be a protocol error")
			}
		})
	}
}

func TestPythonExecutorMissingExecutable(t *testing.T) {
	exec, err := NewPythonExecutor(PythonConfig{Python: "/nonexistent/bin/python", Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewPythonExecutor() error = %v", err)
	}
	_, err = exec.Execute(context.Background(), echoTask, noProgress)

	var procErr *ProcessError
	if !errors.As(err, &procErr) || procErr.ExitCode != -1 {
		t.Fatalf("Execute() error = %v, want start *ProcessError", err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Execute() error = %v, want os.ErrNotExist", err)
	}
}

func TestPythonExecutorAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newHelperExecutor(t, "echo-request").Execute(ctx, echoTask, noProgress)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute() error = %v, want context.Canceled", err)
	}
}

func TestPythonExecutorCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	started := time.Now()
	_, err := newHelperExecutor(t, "sleep").Execute(ctx, echoTask, noProgress)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute() error = %v, want context.Canceled", err)
	}
	var procErr *ProcessError
	if errors.As(err, &procErr) || errors.Is(err, ErrProtocol) {
		t.Fatalf("cancellation must not look like a processing failure: %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("Execute() took %s after cancel", elapsed)
	}
}

func TestPythonExecutorDeadlineExceeded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := newHelperExecutor(t, "sleep").Execute(ctx, echoTask, noProgress)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Execute() error = %v, want context.DeadlineExceeded", err)
	}
}

func TestPythonExecutorStdoutLimit(t *testing.T) {
	exec := newHelperExecutor(t, "flood-stdout", func(c *PythonConfig) { c.MaxStdoutBytes = 64 << 10 })
	_, err := exec.Execute(context.Background(), echoTask, noProgress)
	if !errors.Is(err, ErrOutputLimitExceeded) || !strings.Contains(err.Error(), "stdout") {
		t.Fatalf("Execute() error = %v, want stdout ErrOutputLimitExceeded", err)
	}
}

func TestPythonExecutorStderrLimit(t *testing.T) {
	exec := newHelperExecutor(t, "flood-stderr", func(c *PythonConfig) { c.MaxStderrBytes = 16 << 10 })
	_, err := exec.Execute(context.Background(), echoTask, noProgress)
	if !errors.Is(err, ErrOutputLimitExceeded) || !strings.Contains(err.Error(), "stderr") {
		t.Fatalf("Execute() error = %v, want stderr ErrOutputLimitExceeded", err)
	}
}

func TestCappedBufferKeepsAtMostLimit(t *testing.T) {
	var cause error
	buf := newCappedBuffer("stdout", 10, func(err error) { cause = err })

	for _, chunk := range []string{"12345", "67890ABC", "DEF"} {
		if n, err := buf.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatalf("Write(%q) = %d, %v", chunk, n, err)
		}
	}
	if got := string(buf.Bytes()); got != "1234567890" {
		t.Fatalf("buffer = %q, want first 10 bytes", got)
	}
	if !errors.Is(cause, ErrOutputLimitExceeded) {
		t.Fatalf("cause = %v, want ErrOutputLimitExceeded", cause)
	}
}

func TestPythonExecutorLeavesNoGoroutines(t *testing.T) {
	before := runtime.NumGoroutine()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _ = newHelperExecutor(t, "sleep").Execute(ctx, echoTask, noProgress)
	_, _ = newHelperExecutor(t, "flood-stdout", func(c *PythonConfig) { c.MaxStdoutBytes = 4096 }).
		Execute(context.Background(), echoTask, noProgress)
	_, _ = newHelperExecutor(t, "echo-request").Execute(context.Background(), echoTask, noProgress)

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines = %d, want <= %d", runtime.NumGoroutine(), before)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPythonExecutorCancellationRacingStart(t *testing.T) {
	exec := newHelperExecutor(t, "echo-request")
	for range 50 {
		ctx, cancel := context.WithCancel(context.Background())
		go cancel()
		_, err := exec.Execute(ctx, echoTask, noProgress)
		if err == nil {
			continue
		}
		var procErr *ProcessError
		if errors.As(err, &procErr) || !errors.Is(err, context.Canceled) {
			t.Fatalf("Execute() error = %v, want nil or context.Canceled", err)
		}
	}
}
