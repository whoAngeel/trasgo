//go:build linux

package workspace

import (
	"fmt"
	"os"
	"syscall"
)

func checkOwner(info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot inspect directory owner")
	}
	if int(stat.Uid) != os.Getuid() {
		return fmt.Errorf("workspace directory must be owned by uid %d, got uid %d", os.Getuid(), stat.Uid)
	}
	return nil
}
