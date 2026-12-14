//go:build unix && !linux

package executor

import (
	"os/exec"
	"syscall"
)

// configureTermination starts the runtime in its own process group and makes
// cancellation send SIGTERM first; exec kills the process after WaitDelay if
// it is still running.
//
// The own process group keeps terminal signals (Ctrl+C reaches the whole
// foreground group) away from the runtime: shutting the worker down cancels
// the context, and the executor stops the runtime itself, so the stop is
// reported as an interruption instead of a process failure. Signals target
// the runtime process only, not its group.
func configureTermination(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
}

// pinThreadToRuntime is only needed with a parent death signal (Linux).
func pinThreadToRuntime() (unpin func()) { return func() {} }
