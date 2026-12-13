//go:build unix

package executor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func helperProcessGroup() int {
	return syscall.Getpgrp()
}

// Terminal signals (Ctrl+C) go to the foreground process group. The runtime
// must not share the worker's group, or it could die before the worker
// cancels its context and the interruption would look like a process
// failure.
func TestPythonExecutorRunsRuntimeInOwnProcessGroup(t *testing.T) {
	output, err := newHelperExecutor(t, "print-pgid").Execute(context.Background(), echoTask, noProgress)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if output == strconv.Itoa(syscall.Getpgrp()) {
		t.Fatalf("runtime process group = %s, same as the worker's", output)
	}
}

func processAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse pid: %v", err)
	}
	return pid
}

type terminationCase struct {
	mode       string
	grace      time.Duration
	timeout    time.Duration // zero: no deadline
	stdoutMax  int64
	stderrMax  int64
	wantErr    error
	minElapsed time.Duration
	maxElapsed time.Duration
}

// runTerminationCase checks that Execute returns the expected error within
// the expected time and that the runtime process no longer exists when it
// returns (Wait reaps it, so signal 0 reports ESRCH).
func runTerminationCase(t *testing.T, tc terminationCase) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "runtime.pid")
	exec := newHelperExecutor(t, tc.mode,
		withEnv(helperPIDFileEnv+"="+pidFile),
		func(c *PythonConfig) {
			c.TerminateGrace = tc.grace
			c.MaxStdoutBytes = tc.stdoutMax
			c.MaxStderrBytes = tc.stderrMax
		},
	)

	ctx := context.Background()
	if tc.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, tc.timeout)
		defer cancel()
	}

	started := time.Now()
	_, err := exec.Execute(ctx, echoTask, noProgress)
	elapsed := time.Since(started)

	if !errors.Is(err, tc.wantErr) {
		t.Fatalf("Execute() error = %v, want %v", err, tc.wantErr)
	}
	if elapsed < tc.minElapsed || elapsed > tc.maxElapsed {
		t.Fatalf("Execute() took %s, want between %s and %s", elapsed, tc.minElapsed, tc.maxElapsed)
	}
	if pid := readPID(t, pidFile); processAlive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("runtime process %d still alive after Execute returned", pid)
	}
}

// A process that honours SIGTERM stops well before the grace period ends.
func TestPythonExecutorProcessRespondsToSIGTERM(t *testing.T) {
	runTerminationCase(t, terminationCase{
		mode: "sleep", grace: 5 * time.Second, timeout: 100 * time.Millisecond,
		wantErr: context.DeadlineExceeded, maxElapsed: 2 * time.Second,
	})
}

// A process that ignores SIGTERM is killed once the grace period expires.
func TestPythonExecutorKillsProcessIgnoringSIGTERM(t *testing.T) {
	runTerminationCase(t, terminationCase{
		mode: "ignore-sigterm", grace: 300 * time.Millisecond, timeout: 100 * time.Millisecond,
		wantErr: context.DeadlineExceeded, minElapsed: 400 * time.Millisecond, maxElapsed: 2 * time.Second,
	})
}

func TestPythonExecutorStdoutLimitTerminatesProcess(t *testing.T) {
	runTerminationCase(t, terminationCase{
		mode: "flood-stdout", grace: 5 * time.Second, stdoutMax: 64 << 10,
		wantErr: ErrOutputLimitExceeded, maxElapsed: 2 * time.Second,
	})
}

// The runtime keeps writing after SIGTERM: the pipe must keep draining and
// the process must be killed after the grace period.
func TestPythonExecutorStdoutLimitKillsProcessIgnoringSIGTERM(t *testing.T) {
	runTerminationCase(t, terminationCase{
		mode: "flood-stdout-ignore-sigterm", grace: 300 * time.Millisecond, stdoutMax: 64 << 10,
		wantErr: ErrOutputLimitExceeded, minElapsed: 300 * time.Millisecond, maxElapsed: 3 * time.Second,
	})
}

func TestPythonExecutorStderrLimitKillsProcessIgnoringSIGTERM(t *testing.T) {
	runTerminationCase(t, terminationCase{
		mode: "flood-stderr-ignore-sigterm", grace: 300 * time.Millisecond, stderrMax: 16 << 10,
		wantErr: ErrOutputLimitExceeded, minElapsed: 300 * time.Millisecond, maxElapsed: 3 * time.Second,
	})
}
