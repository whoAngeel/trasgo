// Package workspace owns the lifecycle of the OCR workspace directory: it
// validates the directory, creates it with private permissions, holds an
// exclusive lock so two workers cannot share it, and removes execution
// directories left behind by an abrupt worker death.
package workspace

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const (
	// JobDirPrefix is the prefix of per-execution directories created by the
	// OCR executor. The suffix is one or more decimal digits.
	JobDirPrefix = "trasgo-job-"
	// JobDirTemplate is the template passed to os.MkdirTemp for every OCR
	// execution directory.
	JobDirTemplate = JobDirPrefix + "*"
	// LockFileName is the workspace lock file. It is never removed or
	// truncated.
	LockFileName = ".worker.lock"

	legacyJobDirPrefix = "ocr-job-"
)

var (
	// ErrLocked indicates that another worker already holds the workspace
	// lock.
	ErrLocked = errors.New("workspace is locked")
	// ErrUnsupported indicates that workspace locking is not available on this
	// platform.
	ErrUnsupported = errors.New("workspace locking is only implemented on linux")
)

// Workspace is an open, locked OCR workspace directory. Close releases the
// lock; the directory and its lock file are kept.
type Workspace struct {
	dir  string
	lock *os.File
}

// Dir returns the workspace directory path.
func (w *Workspace) Dir() string {
	if w == nil {
		return ""
	}
	return w.dir
}

// Close releases the exclusive lock and closes the lock file descriptor. It
// never removes or truncates the lock file. Close is safe to call on a nil
// workspace and more than once.
func (w *Workspace) Close() error {
	if w == nil || w.lock == nil {
		return nil
	}
	lock := w.lock
	w.lock = nil
	return releaseLock(lock)
}

// IsJobDir reports whether name follows the execution directory naming
// convention trasgo-job-<digits>.
func IsJobDir(name string) bool {
	return strings.HasPrefix(name, JobDirPrefix) && isDigits(strings.TrimPrefix(name, JobDirPrefix))
}

// IsLegacyJobDir reports whether name follows the stage 9.6.5c execution
// directory convention ocr-job-<digits>. Legacy directories are kept.
func IsLegacyJobDir(name string) bool {
	return strings.HasPrefix(name, legacyJobDirPrefix) && isDigits(strings.TrimPrefix(name, legacyJobDirPrefix))
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Validate performs pure checks on dir without creating or modifying
// anything. It rejects relative, uncleaned and dangerous directories (root,
// shared temp directories, the user home and any directory with the sticky
// bit set), paths through symlinks and existing paths with an unexpected type
// or owner.
func Validate(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("workspace directory must be an absolute path, got %q", dir)
	}
	if filepath.Clean(dir) != dir {
		return fmt.Errorf("workspace directory must be clean, got %q (want %q)", dir, filepath.Clean(dir))
	}
	if dir == string(os.PathSeparator) {
		return fmt.Errorf("workspace directory must not be the root directory")
	}

	dangerous := []string{os.TempDir(), "/tmp", "/var/tmp", "/dev/shm"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dangerous = append(dangerous, home)
	}
	for _, candidate := range dangerous {
		if candidate == "" {
			continue
		}
		if dir == filepath.Clean(candidate) {
			return fmt.Errorf("workspace directory must not be %q", dir)
		}
	}

	info, err := os.Lstat(dir)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSticky != 0 {
			return fmt.Errorf("workspace directory must not be a shared directory with the sticky bit set: %q", dir)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("workspace directory must be a real directory, not a symlink: %q", dir)
		}
		if !info.IsDir() {
			return fmt.Errorf("workspace directory must be a directory: %q", dir)
		}
		if err := checkOwner(info); err != nil {
			return fmt.Errorf("workspace directory %q: %w", dir, err)
		}
	case os.IsNotExist(err):
		// The leaf does not exist yet; ensure no existing component is a
		// symlink.
	default:
		return fmt.Errorf("inspect workspace directory %q: %w", dir, err)
	}

	return rejectSymlinkComponents(dir)
}

// rejectSymlinkComponents checks the nearest existing path component and
// verifies it resolves to itself, so no existing component is a symlink.
func rejectSymlinkComponents(dir string) error {
	existing := dir
	for {
		_, err := os.Lstat(existing)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) {
			return fmt.Errorf("inspect workspace path %q: %w", existing, err)
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		existing = parent
	}

	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return fmt.Errorf("resolve workspace path %q: %w", existing, err)
	}
	if resolved != existing {
		return fmt.Errorf("workspace directory %q must not contain symlinks (resolves to %q)", dir, resolved)
	}
	return nil
}

// Open validates dir, creates or checks the directory, acquires the exclusive
// workspace lock and then removes leftover execution directories. If the lock
// is held by another worker it returns ErrLocked without cleaning up.
func Open(dir string) (*Workspace, error) {
	if err := Validate(dir); err != nil {
		return nil, err
	}
	if err := ensureDir(dir); err != nil {
		return nil, err
	}
	lock, err := acquireLock(dir)
	if err != nil {
		return nil, err
	}
	ws := &Workspace{dir: dir, lock: lock}
	if err := Cleanup(dir); err != nil {
		_ = ws.Close()
		return nil, fmt.Errorf("cleanup workspace %q: %w", dir, err)
	}
	return ws, nil
}

// ensureDir creates the leaf directory when its parent exists and verifies
// that it is a real directory owned by the current user with 0700
// permissions.
func ensureDir(dir string) error {
	parent := filepath.Dir(dir)
	parentInfo, err := os.Lstat(parent)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("workspace parent directory %q does not exist", parent)
		}
		return fmt.Errorf("inspect workspace parent %q: %w", parent, err)
	}
	if parentInfo.Mode()&os.ModeSymlink != 0 || !parentInfo.IsDir() {
		return fmt.Errorf("workspace parent %q must be a real directory", parent)
	}
	resolvedParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return fmt.Errorf("resolve workspace parent %q: %w", parent, err)
	}
	if resolvedParent != parent {
		return fmt.Errorf("workspace directory %q must not contain symlinks (parent resolves to %q)", dir, resolvedParent)
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create workspace directory %q: %w", dir, err)
	}

	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("resolve workspace directory %q: %w", dir, err)
	}
	if resolved != dir {
		return fmt.Errorf("workspace directory %q must not contain symlinks (resolves to %q)", dir, resolved)
	}

	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("inspect workspace directory %q: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("workspace directory must be a real directory, got %q", dir)
	}
	if err := checkOwner(info); err != nil {
		return fmt.Errorf("workspace directory %q: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("set workspace permissions on %q: %w", dir, err)
	}
	return nil
}

// Cleanup removes recognized execution directories (trasgo-job-<digits>) that
// are real directories. Everything else is kept and logged by name. Legacy
// ocr-job-<digits> directories are never removed automatically.
func Cleanup(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(dir, name)
		if name == LockFileName {
			log.Printf("workspace: entry kept: %s", path)
			continue
		}

		info, err := entry.Info()
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			log.Printf("workspace: entry kept (cannot inspect %s): %v", path, err)
			continue
		}

		isRealDir := info.IsDir() && info.Mode()&os.ModeSymlink == 0
		if IsJobDir(name) && isRealDir {
			if err := os.RemoveAll(path); err != nil {
				return fmt.Errorf("remove stale execution directory %q: %w", path, err)
			}
			continue
		}
		if IsLegacyJobDir(name) {
			log.Printf("workspace: legacy workspace entry kept, remove manually: %s", path)
			continue
		}
		log.Printf("workspace: entry kept: %s", path)
	}
	return nil
}
