//go:build linux

package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// acquireLock opens <dir>/.worker.lock and takes an exclusive non-blocking
// flock on it. Go opens files with O_CLOEXEC on Unix, so child processes such
// as the Python runtime do not inherit this descriptor; never pass it in
// ExtraFiles.
func acquireLock(dir string) (*os.File, error) {
	path := filepath.Join(dir, LockFileName)
	// O_RDWR|O_CREATE never truncates an existing lock file.
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open workspace lock %s: %w", path, err)
	}
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, fmt.Errorf("%w: another worker holds %s", ErrLocked, path)
		}
		return nil, fmt.Errorf("lock workspace %s: %w", path, err)
	}
	return file, nil
}

// releaseLock unlocks and closes the lock file descriptor. It never removes
// or truncates the lock file.
func releaseLock(file *os.File) error {
	unlockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	closeErr := file.Close()
	return errors.Join(unlockErr, closeErr)
}
