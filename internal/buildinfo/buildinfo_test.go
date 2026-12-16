package buildinfo

import (
	"bytes"
	"runtime/debug"
	"testing"
)

func info(version string, settings ...debug.BuildSetting) *debug.BuildInfo {
	return &debug.BuildInfo{Main: debug.Module{Version: version}, Settings: settings}
}

func TestFormat(t *testing.T) {
	revision := debug.BuildSetting{Key: "vcs.revision", Value: "5eb6013f60755107da9236b4bcf7f442b4159ae7"}
	clean := debug.BuildSetting{Key: "vcs.modified", Value: "false"}
	dirty := debug.BuildSetting{Key: "vcs.modified", Value: "true"}
	tests := []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{name: "tagged release", info: info("v0.1.0", revision, clean), want: "v0.1.0 (commit 5eb6013f6075)"},
		{name: "untagged commit", info: info("v0.0.0-20261216212648-5eb6013f6075", revision, clean), want: "v0.0.0-20261216212648-5eb6013f6075 (commit 5eb6013f6075)"},
		{name: "modified tree", info: info("v0.0.0-20261216212648-5eb6013f6075+dirty", revision, dirty), want: "v0.0.0-20261216212648-5eb6013f6075+dirty (commit 5eb6013f6075, modified)"},
		{name: "go run without vcs", info: info("(devel)"), want: "devel"},
		{name: "empty version", info: info(""), want: "devel"},
		{name: "short revision", info: info("v0.1.0", debug.BuildSetting{Key: "vcs.revision", Value: "5eb6013"}), want: "v0.1.0 (commit 5eb6013)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := format(tt.info); got != tt.want {
				t.Fatalf("format() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPrintIfRequested(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		printed bool
	}{
		{name: "long flag", args: []string{"trasgo-worker", "--version"}, printed: true},
		{name: "single dash", args: []string{"trasgo-worker", "-version"}, printed: true},
		{name: "no arguments", args: []string{"trasgo-worker"}, printed: false},
		{name: "other argument", args: []string{"trasgo-worker", "serve"}, printed: false},
		{name: "extra arguments", args: []string{"trasgo-worker", "--version", "x"}, printed: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if got := PrintIfRequested(&out, "trasgo-worker", tt.args); got != tt.printed {
				t.Fatalf("PrintIfRequested() = %v, want %v", got, tt.printed)
			}
			want := ""
			if tt.printed {
				want = "trasgo-worker " + Version() + "\n"
			}
			if out.String() != want {
				t.Fatalf("output = %q, want %q", out.String(), want)
			}
		})
	}
}
