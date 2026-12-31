package spawn_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// requireLive gates every TestLive* proof in this package: the harness
// binaries and their sign-ins are machine facts, so MATE_LIVE=1 is the single
// opt-in that says this machine has them. scripts/gotestreport allows TestLive* and nothing else
// to skip.
func requireLive(t *testing.T) {
	t.Helper()
	if os.Getenv("MATE_LIVE") != "1" {
		t.Skip("set MATE_LIVE=1 to run live proofs")
	}
}

// binaryPath builds the mate binary the rendered manual points at, so the
// live Mate's AGENTS.md names a real executable rather than the test binary.
func binaryPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mate")
	cmd := exec.Command("go", "build", "-o", bin, "github.com/nguyenngocanh94/mate/cmd/mate")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build mate: %v\n%s", err, out)
	}
	return bin
}

func liveGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
