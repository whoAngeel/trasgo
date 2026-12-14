//go:build linux

package executor

import (
	"os/exec"
	"runtime"
	"syscall"
)

// configureTermination starts the runtime in its own process group, makes
// cancellation send SIGTERM first (exec kills the process after WaitDelay if
// it is still running) and asks the kernel to SIGKILL the runtime if the
// worker dies without stopping it.
//
// The own process group keeps terminal signals (Ctrl+C reaches the whole
// foreground group) away from the runtime: shutting the worker down cancels
// the context, and the executor stops the runtime itself, so the stop is
// reported as an interruption instead of a process failure. Signals target
// the runtime process only, not its group. The group does not affect the
// parent death signal.
//
// The parent death signal (PR_SET_PDEATHSIG) covers the case the executor
// cannot handle: the worker killed with SIGKILL or crashing while a task
// runs. Without it the runtime would keep running, possibly holding the GPU,
// with nobody left to read its result; the job itself is recovered by lease
// expiry and redelivery. SIGKILL is used because the worker is gone: there
// is no one to report a graceful stop to, and Python only runs signal
// handlers between bytecodes, so a SIGTERM could wait for a long GPU call.
// Go sets the signal in the child before exec and kills the child if the
// parent already died in between (syscall/exec_linux.go, forkAndExecInChild).
// Limits: only the runtime process gets the signal, not processes it starts
// (runner.py starts none), and the kernel sends it when the thread that
// started the runtime exits, not the process: see pinThreadToRuntime.
func configureTermination(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
}

// pinThreadToRuntime locks the calling goroutine to its OS thread until the
// returned function is called. Execute calls it before starting the runtime
// and releases it after Wait, so the thread that started the runtime cannot
// exit while the runtime runs. Otherwise the Go scheduler could hand that
// thread to a goroutine that locks it and returns, which terminates the
// thread and makes the kernel kill a healthy runtime (go.dev/issue/27505).
func pinThreadToRuntime() (unpin func()) {
	runtime.LockOSThread()
	return runtime.UnlockOSThread
}
