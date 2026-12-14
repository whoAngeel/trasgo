//go:build linux

package executor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The main thread never exits (the Go runtime wedges it instead), so a
// runtime started from it would hide the thread-exit hazard tested below.
// Keeping the main goroutine on it keeps every other goroutine, Execute
// included, on threads that can exit.
func init() { runtime.LockOSThread() }

// processGone reports whether pid no longer runs: it does not exist or it is
// a zombie waiting for its new parent to reap it.
func processGone(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return true
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	// The state follows the command name, which is enclosed in parentheses.
	end := strings.LastIndexByte(string(stat), ')')
	return end >= 0 && end+2 < len(stat) && stat[end+2] == 'Z'
}

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not written within %s", path, timeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// If the worker is killed with SIGKILL it cannot stop the runtime itself.
// The kernel must then kill the runtime (parent death signal), or it would
// keep running, possibly holding the GPU, with nobody to read its result.
func TestPythonExecutorOrphanedRuntimeDiesWithWorker(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable() error = %v", err)
	}
	childPIDFile := filepath.Join(t.TempDir(), "runtime.pid")

	// The intermediate process plays the Go worker.
	worker := exec.Command(binary, "-test.run=^$")
	worker.Env = append(os.Environ(),
		helperModeEnv+"=go-parent",
		helperChildPIDFileEnv+"="+childPIDFile,
	)
	if err := worker.Start(); err != nil {
		t.Fatalf("start worker: %v", err)
	}
	t.Cleanup(func() {
		_ = worker.Process.Kill()
		_ = worker.Wait()
	})

	waitForFile(t, childPIDFile, 10*time.Second)
	childPID := readPID(t, childPIDFile)
	t.Cleanup(func() {
		if !processGone(childPID) {
			_ = syscall.Kill(childPID, syscall.SIGKILL)
		}
	})

	if err := worker.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("kill worker: %v", err)
	}
	_ = worker.Wait()

	deadline := time.Now().Add(5 * time.Second)
	for !processGone(childPID) {
		if time.Now().After(deadline) {
			t.Fatalf("runtime process %d still running 5s after the worker was killed", childPID)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The parent death signal fires when the thread that started the runtime
// exits, not only when the worker process dies. Go terminates the OS thread
// of a goroutine that exits while locked to it, so a task must survive other
// goroutines doing exactly that while it runs.
func TestPythonExecutorRuntimeSurvivesWorkerThreadExits(t *testing.T) {
	executor := newHelperExecutor(t, "slow-respond")

	ctx, stop := context.WithCancel(context.Background())
	var churn sync.WaitGroup
	for range runtime.GOMAXPROCS(0) + 2 {
		churn.Go(func() {
			for ctx.Err() == nil {
				// A batch fills the local run queues, so idle threads,
				// including the one that started the runtime, steal from
				// them and get terminated.
				var batch sync.WaitGroup
				for range 32 {
					batch.Go(func() {
						runtime.LockOSThread()
						// Returning without UnlockOSThread terminates the thread.
					})
				}
				batch.Wait()
			}
		})
	}
	t.Cleanup(func() {
		stop()
		churn.Wait()
	})

	// Several concurrent tasks widen the window in which a thread that
	// started a runtime is free to pick up a goroutine that kills it.
	var tasks sync.WaitGroup
	for i := range 16 {
		tasks.Go(func() {
			output, err := executor.Execute(context.Background(), echoTask, noProgress)
			var procErr *ProcessError
			if errors.As(err, &procErr) {
				t.Errorf("task %d: runtime killed while the worker was alive: %v", i, err)
				return
			}
			if err != nil || output != "done" {
				t.Errorf("task %d: Execute() = %q, %v; want %q", i, output, err, "done")
			}
		})
	}
	tasks.Wait()
}
