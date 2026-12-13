//go:build unix

package executor

import (
	"os/exec"
	"syscall"
)

// configureTermination makes cancellation send SIGTERM first; exec kills the
// process after WaitDelay if it is still running.
func configureTermination(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
}
