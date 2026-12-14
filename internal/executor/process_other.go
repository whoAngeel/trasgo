//go:build !unix

package executor

import "os/exec"

// Without POSIX signals, cancellation uses exec's default: kill immediately.
func configureTermination(*exec.Cmd) {}

func pinThreadToRuntime() (unpin func()) { return func() {} }
