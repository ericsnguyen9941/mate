package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// The Project row's Remove entry is `mate project remove`: a crew that cannot
// be stopped keeps the Project registered; else the crew is stopped before the
// Project leaves workspace.yaml, and its files stay.
func TestConsoleRemoveProjectStopsAgentsThenUnregisters(t *testing.T) {
	t.Parallel()
	w, deps, _, _ := directCrew(t)
	worktree := w.WorktreeDir("shop", "k3")
	commitInCrew(t, w, "work.go", "work")
	remove := func() (string, error) {
		return engineAction(t, w, deps)(context.Background(), coreapi.ActionRequest{
			Action: coreapi.ActionRemoveProject, Target: "shop", TargetKind: "project",
		})
	}

	if _, err := remove(); err == nil || !strings.Contains(err.Error(), "crew k3") {
		t.Fatalf("err = %v, want it to name crew k3", err)
	}
	fresh, err := store.Open(w.Root())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := fresh.Project("shop"); !ok {
		t.Fatal("project was unregistered although a crew is still running")
	}

	runGitOrFatal(t, worktree, "reset", "-q", "--hard", "main")
	line, err := remove()
	if err != nil {
		t.Fatalf("remove project action: %v", err)
	}
	if !strings.Contains(line, "Project shop removed") || !strings.Contains(line, "1 agent(s) stopped") {
		t.Fatalf("line = %q", line)
	}
	if fresh, err = store.Open(w.Root()); err != nil {
		t.Fatal(err)
	}
	if _, ok := fresh.Project("shop"); ok {
		t.Fatal("project is still registered")
	}
	if _, err := os.Stat(filepath.Join(fresh.ProjectDir("shop"), "crews")); err != nil {
		t.Fatalf("crew records not kept: %v", err)
	}
	if alive, asked := spawn.CrewHostAlive(context.Background(), w, "shop", "k3"); alive || !asked {
		t.Fatalf("the crew's agent still runs (alive %v, asked %v)", alive, asked)
	}
	if _, err := os.Stat(worktree); !os.IsNotExist(err) {
		t.Fatalf("a landed crew's worktree should go with its stop: %v", err)
	}
}
