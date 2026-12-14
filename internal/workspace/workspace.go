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
	// MarkerFileName identifies a directory as a Trasgo OCR workspace. A
	// non-empty directory without it is never used, changed or cleaned.
	MarkerFileName = ".trasgo-workspace"
	// MarkerContent is the identity and format version stored in the marker.
	MarkerContent = "trasgo-ocr-workspace v1\n"

	legacyJobDirPrefix = "ocr-job-"
)

var (
	// ErrLocked indicates that another worker already holds the workspace
	// lock.
	ErrLocked = errors.New("workspace is locked")
	// ErrUnsupported indicates that workspace locking is not available on this
	// platform.
	ErrUnsupported = errors.New("workspace locking is only implemented on linux")
	// ErrNotWorkspace indicates a non-empty directory without a valid
	// workspace marker. It is left untouched.
	ErrNotWorkspace = errors.New("directory is not a trasgo workspace")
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
// workspace lock, initializes the marker of a new or empty directory and then
// removes leftover execution directories. A non-empty directory without a
// valid marker is rejected with ErrNotWorkspace before anything is created or
// changed in it. If the lock is held by another worker it returns ErrLocked
// without cleaning up.
func Open(dir string) (*Workspace, error) {
	if err := Validate(dir); err != nil {
		return nil, err
	}
	if err := ensureDir(dir); err != nil {
		return nil, err
	}
	// Read-only check before the lock file is created, so a foreign
	// directory is rejected without any change.
	if _, err := inspectMarker(dir); err != nil {
		return nil, err
	}
	lock, err := acquireLock(dir)
	if err != nil {
		return nil, err
	}
	ws := &Workspace{dir: dir, lock: lock}
	// Check again under the lock: initialization and cleanup run only while
	// this worker holds it.
	if err := ws.initialize(); err != nil {
		_ = ws.Close()
		return nil, err
	}
	if err := Cleanup(dir); err != nil {
		_ = ws.Close()
		return nil, fmt.Errorf("cleanup workspace %q: %w", dir, err)
	}
	return ws, nil
}

func (w *Workspace) initialize() error {
	marked, err := inspectMarker(w.dir)
	if err != nil {
		return err
	}
	if !marked {
		if err := writeMarker(w.dir); err != nil {
			return err
		}
	}
	if err := os.Chmod(w.dir, 0o700); err != nil {
		return fmt.Errorf("set workspace permissions on %q: %w", w.dir, err)
	}
	return nil
}

// inspectMarker reports whether dir holds a valid marker. A directory whose
// only entry is the lock file counts as empty (unmarked, false). Any other
// content without a valid marker, or an invalid marker, is ErrNotWorkspace.
func inspectMarker(dir string) (bool, error) {
	path := filepath.Join(dir, MarkerFileName)
	info, err := os.Lstat(path)
	switch {
	case err == nil:
		if !info.Mode().IsRegular() {
			return false, fmt.Errorf("%w: %s is not a regular file", ErrNotWorkspace, path)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return false, fmt.Errorf("read workspace marker %s: %w", path, err)
		}
		if string(content) != MarkerContent {
			return false, fmt.Errorf("%w: %s has unexpected content", ErrNotWorkspace, path)
		}
		return true, nil
	case !os.IsNotExist(err):
		return false, fmt.Errorf("inspect workspace marker %s: %w", path, err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, fmt.Errorf("read workspace directory %q: %w", dir, err)
	}
	for _, entry := range entries {
		if entry.Name() != LockFileName {
			return false, fmt.Errorf("%w: %q is not empty and has no %s", ErrNotWorkspace, dir, MarkerFileName)
		}
	}
	return false, nil
}

// writeMarker writes the marker through a temporary file and a rename, so a
// crash never leaves a partial marker behind.
func writeMarker(dir string) error {
	temp, err := os.CreateTemp(dir, MarkerFileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("create workspace marker: %w", err)
	}
	tempPath := temp.Name()
	_, writeErr := temp.WriteString(MarkerContent)
	syncErr := temp.Sync()
	closeErr := temp.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("write workspace marker: %w", err)
	}
	if err := os.Rename(tempPath, filepath.Join(dir, MarkerFileName)); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("install workspace marker: %w", err)
	}
	return nil
}

// ensureDir creates the leaf directory (0700) when its parent exists and
// verifies that it is a real directory owned by the current user. It does not
// change an existing directory: permissions are set only after the directory
// is accepted as a workspace, under the lock.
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

	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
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
		if name == LockFileName || name == MarkerFileName {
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
