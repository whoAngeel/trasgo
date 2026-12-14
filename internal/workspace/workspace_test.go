//go:build linux

package workspace

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func workspacePath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "ws")
}

func makeDir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

// markedDir creates an initialized workspace directory, as an earlier Open
// would have left it.
func markedDir(t *testing.T, path string) {
	t.Helper()
	makeDir(t, path)
	writeFile(t, filepath.Join(path, MarkerFileName), MarkerContent)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOpenCloseReopen(t *testing.T) {
	dir := workspacePath(t)

	ws, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if ws.Dir() != dir {
		t.Fatalf("Dir() = %q, want %q", ws.Dir(), dir)
	}
	if err := ws.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	lockPath := filepath.Join(dir, LockFileName)
	if _, err := os.Lstat(lockPath); err != nil {
		t.Fatalf("lock file missing after Close: %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() after Close error = %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("reopened Close() error = %v", err)
	}
}

func TestOpenWhileLockedReturnsErrLockedAndKeepsEntries(t *testing.T) {
	dir := workspacePath(t)
	ws, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer ws.Close()

	jobDir := filepath.Join(dir, "trasgo-job-123")
	makeDir(t, jobDir)
	writeFile(t, filepath.Join(jobDir, "file"), "job")
	unknown := filepath.Join(dir, "unknown.txt")
	writeFile(t, unknown, "keep")

	if _, err := Open(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("second Open() error = %v, want ErrLocked", err)
	} else if !strings.Contains(err.Error(), "another worker holds "+filepath.Join(dir, LockFileName)) {
		t.Fatalf("second Open() error = %v, want another worker holds lock path", err)
	}

	if _, err := os.Lstat(filepath.Join(jobDir, "file")); err != nil {
		t.Fatalf("recognized job dir was touched while locked: %v", err)
	}
	if _, err := os.Lstat(unknown); err != nil {
		t.Fatalf("unknown file was touched while locked: %v", err)
	}
}

func TestOpenRemovesPlantedExecutionDirectory(t *testing.T) {
	dir := workspacePath(t)
	markedDir(t, dir)
	jobDir := filepath.Join(dir, "trasgo-job-123")
	makeDir(t, jobDir)
	writeFile(t, filepath.Join(jobDir, "file"), "stale")

	ws, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer ws.Close()

	if _, err := os.Lstat(jobDir); !os.IsNotExist(err) {
		t.Fatalf("stale execution directory still exists: err = %v", err)
	}
}

func TestOpenKeepsUnknownLegacyAndLockEntries(t *testing.T) {
	dir := workspacePath(t)
	markedDir(t, dir)
	unknownFile := filepath.Join(dir, "unknown.txt")
	writeFile(t, unknownFile, "keep")
	unknownDir := filepath.Join(dir, "unknown-dir")
	makeDir(t, unknownDir)
	writeFile(t, filepath.Join(unknownDir, "nested"), "keep")
	legacyDir := filepath.Join(dir, "ocr-job-1")
	makeDir(t, legacyDir)
	writeFile(t, filepath.Join(legacyDir, "legacy"), "keep")
	lockPath := filepath.Join(dir, LockFileName)
	writeFile(t, lockPath, "keep-lock-content")

	ws, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	for _, path := range []string{unknownFile, unknownDir, filepath.Join(unknownDir, "nested"), legacyDir, filepath.Join(legacyDir, "legacy")} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("entry %q was removed: %v", path, err)
		}
	}
	if err := ws.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	content, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("lock file missing after Close: %v", err)
	}
	if string(content) != "keep-lock-content" {
		t.Fatalf("lock file content = %q, want preserved content", content)
	}
}

func TestOpenKeepsSymlinkNamedLikeJobDir(t *testing.T) {
	dir := workspacePath(t)
	markedDir(t, dir)
	outside := filepath.Join(t.TempDir(), "outside")
	makeDir(t, outside)
	outsideFile := filepath.Join(outside, "file")
	writeFile(t, outsideFile, "outside")
	link := filepath.Join(dir, "trasgo-job-9")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	ws, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer ws.Close()

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("symlink entry was removed: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("entry mode = %v, want symlink", info.Mode())
	}
	if content, err := os.ReadFile(outsideFile); err != nil || string(content) != "outside" {
		t.Fatalf("outside file content = %q, err = %v; want intact", content, err)
	}
}

func TestValidateRejectsDangerousDirectories(t *testing.T) {
	stickyBase := t.TempDir()
	stickyDir := filepath.Join(stickyBase, "sticky")
	makeDir(t, stickyDir)
	if err := os.Chmod(stickyDir, 0o700|os.ModeSticky); err != nil {
		t.Fatal(err)
	}

	realParent := filepath.Join(t.TempDir(), "real")
	makeDir(t, realParent)
	linkParent := filepath.Join(filepath.Dir(realParent), "link")
	if err := os.Symlink(realParent, linkParent); err != nil {
		t.Fatal(err)
	}
	symlinkTarget := filepath.Join(linkParent, "ws")

	cases := map[string]string{
		"root":         "/",
		"temp dir":     os.TempDir(),
		"/tmp":         "/tmp",
		"/var/tmp":     "/var/tmp",
		"/dev/shm":     "/dev/shm",
		"sticky bit":   stickyDir,
		"symlink path": symlinkTarget,
		"relative":     "relative/workspace",
		"unclean":      filepath.Join(t.TempDir(), "ws") + string(os.PathSeparator) + "..",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cases["home"] = home
	}
	for name, dir := range cases {
		t.Run(name, func(t *testing.T) {
			if err := Validate(dir); err == nil {
				t.Fatalf("Validate(%q) error = nil, want error", dir)
			}
		})
	}

	if _, err := Open(symlinkTarget); err == nil {
		t.Fatal("Open() through symlinked parent error = nil, want error")
	}
	if _, err := os.Lstat(filepath.Join(realParent, "ws")); !os.IsNotExist(err) {
		t.Fatalf("Open() created workspace through symlinked parent: err = %v", err)
	}
}

func TestLockFileDescriptorNotInherited(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not found")
	}
	dir := workspacePath(t)
	ws, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer ws.Close()

	output, err := exec.Command("sh", "-c", "ls -l /proc/self/fd").CombinedOutput()
	if err != nil {
		t.Fatalf("child ls failed: %v\n%s", err, output)
	}
	lockPath := filepath.Join(dir, LockFileName)
	if strings.Contains(string(output), lockPath) {
		t.Fatalf("lock file %q was inherited by child process:\n%s", lockPath, output)
	}
}

func TestHelperHoldWorkspace(t *testing.T) {
	dir := os.Getenv("TRASGO_WORKSPACE_HELPER_DIR")
	if dir == "" {
		t.Skip("helper process only")
	}
	ws, err := Open(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open workspace: %v\n", err)
		os.Exit(2)
	}
	jobDir := filepath.Join(dir, "trasgo-job-777")
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "create job dir: %v\n", err)
		os.Exit(3)
	}
	if err := os.WriteFile(filepath.Join(jobDir, "data"), []byte("data"), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "create job data: %v\n", err)
		os.Exit(4)
	}
	fmt.Println("ready")
	for {
		time.Sleep(time.Hour)
		_ = ws.Dir()
	}
}

func TestOpenRecoversAfterSIGKILL(t *testing.T) {
	dir := workspacePath(t)
	markedDir(t, dir)
	unknown := filepath.Join(dir, "unknown.txt")
	writeFile(t, unknown, "keep")

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperHoldWorkspace$")
	cmd.Env = append(os.Environ(), "TRASGO_WORKSPACE_HELPER_DIR="+dir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	timer := time.AfterFunc(10*time.Second, func() {
		_ = cmd.Process.Kill()
	})
	defer timer.Stop()

	scanner := bufio.NewScanner(stdout)
	ready := false
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) == "ready" {
			ready = true
			break
		}
	}
	if !ready {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("helper did not become ready: scan err = %v, stderr = %s", scanner.Err(), stderr.String())
	}

	if _, err := Open(dir); !errors.Is(err, ErrLocked) {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("Open() while helper holds lock error = %v, want ErrLocked", err)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_ = cmd.Wait()

	ws, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() after SIGKILL error = %v", err)
	}
	defer ws.Close()

	if _, err := os.Lstat(filepath.Join(dir, "trasgo-job-777")); !os.IsNotExist(err) {
		t.Fatalf("stale trasgo-job-777 still exists after recovery: err = %v", err)
	}
	if content, err := os.ReadFile(unknown); err != nil || string(content) != "keep" {
		t.Fatalf("unknown file content = %q, err = %v; want intact", content, err)
	}
}

func TestOpenInitializesNewAndEmptyDirectories(t *testing.T) {
	created := workspacePath(t)
	empty := workspacePath(t)
	makeDir(t, empty)
	if err := os.Chmod(empty, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{created, empty} {
		ws, err := Open(dir)
		if err != nil {
			t.Fatalf("Open(%q) error = %v", dir, err)
		}
		content, err := os.ReadFile(filepath.Join(dir, MarkerFileName))
		if err != nil || string(content) != MarkerContent {
			t.Fatalf("marker in %q = %q, err = %v; want %q", dir, content, err, MarkerContent)
		}
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("mode of %q = %v, err = %v; want 0700", dir, info.Mode().Perm(), err)
		}
		if err := ws.Close(); err != nil {
			t.Fatal(err)
		}
		// An initialized workspace reopens with its marker unchanged.
		reopened, err := Open(dir)
		if err != nil {
			t.Fatalf("reopen %q error = %v", dir, err)
		}
		_ = reopened.Close()
	}
}

func TestOpenRejectsUnmarkedNonEmptyDirectoryWithoutChanges(t *testing.T) {
	dir := workspacePath(t)
	makeDir(t, dir)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	jobDir := filepath.Join(dir, "trasgo-job-1")
	makeDir(t, jobDir)
	writeFile(t, filepath.Join(dir, "data.txt"), "keep")

	_, err := Open(dir)
	if !errors.Is(err, ErrNotWorkspace) {
		t.Fatalf("Open() error = %v, want ErrNotWorkspace", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries after rejected Open = %d, want 2 (nothing created or removed)", len(entries))
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v, err = %v; want 0755 unchanged", info.Mode().Perm(), err)
	}
}

func TestOpenRejectsInvalidMarker(t *testing.T) {
	wrong := workspacePath(t)
	makeDir(t, wrong)
	writeFile(t, filepath.Join(wrong, MarkerFileName), "something else\n")

	linked := workspacePath(t)
	makeDir(t, linked)
	target := filepath.Join(t.TempDir(), "marker")
	writeFile(t, target, MarkerContent)
	if err := os.Symlink(target, filepath.Join(linked, MarkerFileName)); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{wrong, linked} {
		if _, err := Open(dir); !errors.Is(err, ErrNotWorkspace) {
			t.Fatalf("Open(%q) error = %v, want ErrNotWorkspace", dir, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, LockFileName)); !os.IsNotExist(err) {
			t.Fatalf("lock file created in rejected %q: err = %v", dir, err)
		}
	}
}

func TestOpenRejectsSymlinkLockFile(t *testing.T) {
	dir := workspacePath(t)
	markedDir(t, dir)
	target := filepath.Join(t.TempDir(), "target")
	writeFile(t, target, "outside")
	if err := os.Symlink(target, filepath.Join(dir, LockFileName)); err != nil {
		t.Fatal(err)
	}

	if ws, err := Open(dir); err == nil {
		_ = ws.Close()
		t.Fatal("Open() with a symlinked lock file error = nil, want error")
	}
	if content, err := os.ReadFile(target); err != nil || string(content) != "outside" {
		t.Fatalf("symlink target = %q, err = %v; want untouched", content, err)
	}
}
