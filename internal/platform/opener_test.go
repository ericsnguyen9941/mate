package platform_test

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/platform"
)

func TestURLOpenerFor(t *testing.T) {
	for _, tc := range []struct {
		goos, name string
		args       []string
	}{
		{goos: "darwin", name: "open"},
		{goos: "linux", name: "xdg-open"},
		{goos: "freebsd", name: "xdg-open"},
		{goos: "windows", name: "rundll32", args: []string{"url.dll,FileProtocolHandler"}},
	} {
		name, args := platform.URLOpenerFor(tc.goos)
		if name != tc.name || !slices.Equal(args, tc.args) {
			t.Errorf("URLOpenerFor(%q) = %q %q, want %q %q", tc.goos, name, args, tc.name, tc.args)
		}
	}
}

// URLOpener is URLOpenerFor the system mate runs on.
func TestURLOpenerIsThisSystems(t *testing.T) {
	name, args := platform.URLOpener()
	wantName, wantArgs := platform.URLOpenerFor(runtime.GOOS)
	if name != wantName || !slices.Equal(args, wantArgs) {
		t.Fatalf("URLOpener() = %q %q, want %q %q", name, args, wantName, wantArgs)
	}
}

func TestTreeCopierFor(t *testing.T) {
	for goos, want := range map[string]string{"darwin": "/bin/cp -cpR", "linux": "cp -a"} {
		name, args := platform.TreeCopierFor(goos)
		if got := strings.Join(append([]string{name}, args...), " "); got != want {
			t.Errorf("TreeCopierFor(%q) = %q, want %q", goos, got, want)
		}
	}
}

func TestDevToolsFor(t *testing.T) {
	if program, check, install := platform.DevToolsFor("darwin"); program != "/usr/bin/xcode-select" || !slices.Equal(check, []string{"-p"}) || !slices.Equal(install, []string{"--install"}) {
		t.Errorf("DevToolsFor(darwin) = %q %q %q", program, check, install)
	}
	if program, _, _ := platform.DevToolsFor("linux"); program != "" {
		t.Errorf("DevToolsFor(linux) = %q", program)
	}
}
