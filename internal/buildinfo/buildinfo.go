// Package buildinfo reports the version of the running binary.
//
// The Go toolchain embeds it at build time: a release built from a commit
// tagged vX.Y.Z reports that tag, any other commit a pseudo-version
// (v0.0.0-<date>-<commit>), and go run reports devel. No -ldflags are needed,
// so reproducible builds stay byte-identical.
package buildinfo

import (
	"fmt"
	"io"
	"runtime/debug"
)

// Version returns the embedded version and commit, for example
// "v0.1.0 (commit 5eb6013f6075)".
func Version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "devel"
	}
	return format(info)
}

func format(info *debug.BuildInfo) string {
	version := info.Main.Version
	if version == "" || version == "(devel)" {
		version = "devel"
	}
	var revision string
	modified := false
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	if revision == "" {
		return version
	}
	if len(revision) > 12 {
		revision = revision[:12]
	}
	if modified {
		return fmt.Sprintf("%s (commit %s, modified)", version, revision)
	}
	return fmt.Sprintf("%s (commit %s)", version, revision)
}

// PrintIfRequested writes "<name> <version>" to w and returns true when the
// only argument is --version or -version. Any other arguments are left to the
// caller, which keeps its current behaviour.
func PrintIfRequested(w io.Writer, name string, args []string) bool {
	if len(args) != 2 || (args[1] != "--version" && args[1] != "-version") {
		return false
	}
	fmt.Fprintf(w, "%s %s\n", name, Version())
	return true
}
