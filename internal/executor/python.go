package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultMaxStdoutBytes int64 = 1 << 20
	DefaultMaxStderrBytes int64 = 64 << 10
	DefaultTerminateGrace       = 5 * time.Second

	// stderrTailBytes bounds the stderr excerpt attached to process errors.
	stderrTailBytes = 2 << 10
)

// ErrOutputLimitExceeded reports a runtime that wrote more than its stdout
// or stderr limit; the process is terminated when that happens.
var ErrOutputLimitExceeded = errors.New("python runtime output limit exceeded")

// PythonConfig describes how to launch the Python runtime. The command is
// fixed by configuration; task data only travels through stdin.
type PythonConfig struct {
	// Python is the absolute path of the virtual environment interpreter,
	// e.g. /srv/worker/runtime/python/.venv/bin/python.
	Python string
	// Dir is the absolute path of the runtime directory (runtime/python).
	Dir string
	// Args are the interpreter arguments. Nil means
	// ["-m", "worker_runtime.runner"].
	Args []string
	// Env is appended to the worker environment.
	Env []string
	// MaxStdoutBytes and MaxStderrBytes bound the output a process may write.
	// Zero means the defaults (1 MiB and 64 KiB).
	MaxStdoutBytes int64
	MaxStderrBytes int64
	// TerminateGrace is how long a canceled process has to exit after the
	// termination signal before it is killed. Zero means 5s.
	TerminateGrace time.Duration
}

// PythonExecutor runs each task in a new Python process.
type PythonExecutor struct {
	config PythonConfig
}

func NewPythonExecutor(config PythonConfig) (*PythonExecutor, error) {
	if !filepath.IsAbs(config.Python) {
		return nil, fmt.Errorf("python executable must be an absolute path, got %q", config.Python)
	}
	if !filepath.IsAbs(config.Dir) {
		return nil, fmt.Errorf("python runtime dir must be an absolute path, got %q", config.Dir)
	}
	if config.MaxStdoutBytes < 0 || config.MaxStderrBytes < 0 {
		return nil, errors.New("output limits must not be negative")
	}
	if config.TerminateGrace < 0 {
		return nil, fmt.Errorf("terminate grace must not be negative, got %s", config.TerminateGrace)
	}

	if config.Args == nil {
		config.Args = []string{"-m", "worker_runtime.runner"}
	}
	if config.MaxStdoutBytes == 0 {
		config.MaxStdoutBytes = DefaultMaxStdoutBytes
	}
	if config.MaxStderrBytes == 0 {
		config.MaxStderrBytes = DefaultMaxStderrBytes
	}
	if config.TerminateGrace == 0 {
		config.TerminateGrace = DefaultTerminateGrace
	}
	config.Args = append([]string(nil), config.Args...)
	config.Env = append([]string(nil), config.Env...)
	return &PythonExecutor{config: config}, nil
}

// ProcessError reports a runtime process that failed without a valid
// protocol response: it did not start, crashed, was killed by a signal it
// did not receive from the executor, or exited with an unexpected code.
type ProcessError struct {
	// ExitCode is -1 when the process did not start or died from a signal.
	ExitCode int
	Stderr   string
	Err      error
}

func (e *ProcessError) Error() string {
	msg := fmt.Sprintf("python runtime process failed (exit code %d): %v", e.ExitCode, e.Err)
	if e.Stderr != "" {
		msg += "; stderr: " + e.Stderr
	}
	return msg
}

func (e *ProcessError) Unwrap() error { return e.Err }

// Execute runs the task in a new runtime process and returns its result.
//
// Errors are differentiated: context errors (wrapping context.Canceled or
// context.DeadlineExceeded) mean the execution was interrupted;
// ErrOutputLimitExceeded, *ProcessError and ErrProtocol mean the runtime
// misbehaved; *TaskError is a failure the runtime reported. The executor
// never retries. Progress is not reported: protocol v1 has no progress
// messages.
func (e *PythonExecutor) Execute(ctx context.Context, task Task, _ ProgressFunc) (string, error) {
	request, err := NewRequest(task)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("python runtime not started: %w", err)
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return "", fmt.Errorf("%w: encode: %v", ErrInvalidRequest, err)
	}

	// execCtx is also canceled when an output limit is exceeded, which
	// terminates the process through exec.CommandContext.
	execCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	stdout := newCappedBuffer("stdout", e.config.MaxStdoutBytes, cancel)
	stderr := newCappedBuffer("stderr", e.config.MaxStderrBytes, cancel)

	cmd := exec.CommandContext(execCtx, e.config.Python, e.config.Args...)
	cmd.Dir = e.config.Dir
	cmd.Env = append(os.Environ(), e.config.Env...)
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// WaitDelay starts when execCtx is done or when Wait sees the process
	// exit. Once it elapses, exec kills the direct child if it is still
	// running and closes the pipes, which ends exec's copy goroutines.
	// Guarantees and limits:
	//   - after cancellation, Wait returns once the direct child has exited;
	//     SIGKILL ends it unless it is stuck in uninterruptible sleep (for
	//     example inside a GPU driver call), in which case Wait blocks too;
	//   - descendants are not killed: one holding stdout/stderr is left
	//     running and Wait returns exec.ErrWaitDelay (reported as a
	//     *ProcessError). runner.py creates no child processes;
	//   - without cancellation, a child that never exits is waited for
	//     indefinitely: bounding execution time belongs to the caller's ctx.
	cmd.WaitDelay = e.config.TerminateGrace
	configureTermination(cmd)

	// The thread that starts the runtime must outlive it (Linux parent
	// death signal); Start and Wait both run while it is pinned.
	unpin := pinThreadToRuntime()
	defer unpin()
	if err := cmd.Start(); err != nil {
		// A cancellation racing with the start is an interruption, not a
		// process failure.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", fmt.Errorf("python runtime interrupted before start: %w", ctxErr)
		}
		return "", &ProcessError{ExitCode: -1, Err: fmt.Errorf("start python runtime: %w", err)}
	}
	waitErr := cmd.Wait()
	logStderr(task.ID, stderr.String())

	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("python runtime interrupted: %w", err)
	}
	if cause := context.Cause(execCtx); errors.Is(cause, ErrOutputLimitExceeded) {
		return "", cause
	}
	return interpretExit(waitErr, stdout.Bytes(), stderr.Tail(stderrTailBytes))
}

// interpretExit checks the exit status against the response: exit 0 must
// carry a successful response, exit 1 an error response. Any other status,
// or exit 1 without output, is a process failure.
func interpretExit(waitErr error, stdout []byte, stderrTail string) (string, error) {
	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) {
			return "", &ProcessError{ExitCode: -1, Stderr: stderrTail, Err: waitErr}
		}
		exitCode = exitErr.ExitCode()
	}

	if exitCode != 0 && exitCode != 1 {
		return "", &ProcessError{ExitCode: exitCode, Stderr: stderrTail, Err: waitErr}
	}
	if exitCode == 1 && len(bytes.TrimSpace(stdout)) == 0 {
		return "", &ProcessError{ExitCode: exitCode, Stderr: stderrTail, Err: waitErr}
	}

	response, err := DecodeResponse(stdout)
	if err != nil {
		return "", err
	}
	if *response.OK {
		if exitCode != 0 {
			return "", fmt.Errorf("%w: successful response with exit code %d", ErrProtocol, exitCode)
		}
		return *response.Result, nil
	}
	if exitCode != 1 {
		return "", fmt.Errorf("%w: error response with exit code %d", ErrProtocol, exitCode)
	}
	return "", &TaskError{Code: *response.Error.Code, Message: *response.Error.Message}
}

func logStderr(jobID, stderr string) {
	for line := range strings.SplitSeq(strings.TrimRight(stderr, "\n"), "\n") {
		if line != "" {
			log.Printf("python: job_id=%s %s", jobID, line)
		}
	}
}

// cappedBuffer stores at most limit bytes. The first write past the limit
// calls onExceed (which terminates the process); later writes are discarded
// but reported as written, so the pipe keeps draining and the writer never
// blocks while the process is being stopped.
type cappedBuffer struct {
	stream   string
	limit    int64
	onExceed context.CancelCauseFunc

	mu       sync.Mutex
	buf      bytes.Buffer
	exceeded bool
}

func newCappedBuffer(stream string, limit int64, onExceed context.CancelCauseFunc) *cappedBuffer {
	return &cappedBuffer{stream: stream, limit: limit, onExceed: onExceed}
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.exceeded {
		return len(p), nil
	}
	if remaining := b.limit - int64(b.buf.Len()); int64(len(p)) > remaining {
		b.buf.Write(p[:remaining])
		b.exceeded = true
		b.onExceed(fmt.Errorf("%w: %s exceeded %d bytes", ErrOutputLimitExceeded, b.stream, b.limit))
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *cappedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes())
}

func (b *cappedBuffer) String() string {
	return string(b.Bytes())
}

// Tail returns the last n bytes, trimmed of surrounding whitespace.
func (b *cappedBuffer) Tail(n int) string {
	data := b.Bytes()
	if len(data) > n {
		data = data[len(data)-n:]
	}
	return strings.TrimSpace(string(data))
}
