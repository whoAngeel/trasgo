//go:build !linux

package workspace

import (
	"os"
)

// acquireLock is not implemented outside Linux. There is no fallback lock.
func acquireLock(_ string) (*os.File, error) {
	return nil, ErrUnsupported
}

func releaseLock(_ *os.File) error {
	return nil
}
