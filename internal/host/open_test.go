package host

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestResolveExecKeepsAbsolute(t *testing.T) {
	t.Parallel()
	if got := ResolveExec("/opt/mate"); got != "/opt/mate" {
		t.Fatalf("ResolveExec(absolute) = %q, want /opt/mate", got)
	}
}

func TestResolveExecLooksUpPATH(t *testing.T) {
	t.Parallel()
	got := ResolveExec("sh")
	if !filepath.IsAbs(got) || filepath.Base(got) != "sh" {
		t.Fatalf("ResolveExec(sh) = %q, want an absolute sh", got)
	}
}

func TestREPLArgvRunsTheMatesREPLInThePane(t *testing.T) {
	t.Parallel()
	got := REPLArgv("/opt/mate", "/ws", "shop")
	want := []string{"/opt/mate", "mate-agent", "repl", "shop", "--workspace", "/ws", "--in-pane"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
