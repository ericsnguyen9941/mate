package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/spawn"
)

// The Crew row's Stop entry closes the task the way `mate crew stop` does:
// the same spawn.StopCrew call, reported in the same words. Unlanded work is
// refused before anything changes, exactly as on the command line; the Console
// has no discard, so the work stays put.
func TestConsoleStopCrewClosesTheTaskLikeTheCLI(t *testing.T) {
	t.Parallel()
	w, deps, _, _ := directCrew(t)
	worktree := w.WorktreeDir("shop", "k3")
	commitInCrew(t, w, "work.go", "work")
	stop := func() (string, error) {
		return engineAction(t, w, deps)(context.Background(), coreapi.ActionRequest{
			Action: coreapi.ActionStop, Target: "shop", TargetKind: "crew", Crew: "k3",
		})
	}
	alive := func() bool {
		alive, asked := spawn.CrewHostAlive(context.Background(), w, "shop", "k3")
		return alive || !asked
	}

	if _, err := stop(); err == nil || !strings.Contains(err.Error(), "nothing was stopped") {
		t.Fatalf("stop crew with unlanded work: err = %v, want the unlanded-work refusal", err)
	}
	if _, err := os.Stat(worktree); err != nil || !alive() {
		t.Fatalf("a refused stop touched the worktree (%v) or the agent (alive %v)", err, alive())
	}

	runGitOrFatal(t, worktree, "reset", "-q", "--hard", "main")
	out, err := stop()
	if err != nil {
		t.Fatalf("stop crew action: %v", err)
	}
	if !strings.HasPrefix(out, "shop/k3: agent crew-k3 (stopped)") || !strings.Contains(out, "worktree and branch removed") {
		t.Fatalf("stop crew line = %q, want the CLI's report of a clean teardown", out)
	}
	if _, err := os.Stat(worktree); !os.IsNotExist(err) || alive() {
		t.Fatalf("after a clean stop: worktree %v, agent alive %v", err, alive())
	}
}
