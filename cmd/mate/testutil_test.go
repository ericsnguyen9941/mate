package main

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/platform"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// runGit runs git with cwd dir, via os/exec directly (never through a shell),
// and returns trimmed stdout.
func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// initGitRepo turns dir into a git repository with one commit on branch
// "main". The task requires real `git init` repos in tests, so this is not
// skipped when git is missing: it fails loudly instead.
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git not found on PATH (required for this test): %v", err)
	}
	runGitOrFatal(t, dir, "init", "-b", "main")
	runGitOrFatal(t, dir, "config", "user.email", "mate-test@example.com")
	runGitOrFatal(t, dir, "config", "user.name", "mate test")
	runGitOrFatal(t, dir, "commit", "--allow-empty", "-m", "init")
}

func runGitOrFatal(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// fakeSpawnDeps are the deps of a test's spawns: a frozen clock, sleeps that
// take no time, and a machine on which nothing runs. A crew started with them
// runs where crewtest.Play puts it (directCrew).
func fakeSpawnDeps(t *testing.T) spawn.Deps {
	t.Helper()
	return spawn.Deps{
		Harnesses:        harnesses,
		Binary:           filepath.Join(t.TempDir(), "mate"),
		ReadinessTimeout: time.Second,
		Sleep:            func(context.Context, time.Duration) error { return nil },
		Now:              func() time.Time { return time.Date(2026, 9, 17, 10, 0, 0, 0, time.UTC) },
		NewSessionID:     func() string { return "11111111-2222-3333-4444-555555555555" },
		Processes:        matehosttest.Machine(),
	}
}

// liveCrewWorkspace builds a workspace with one registered git project
// ("shop") ready for spawn.SpawnCrew: a real git repo with a commit on
// "main", the branch spawn's default worktree checkout uses.
func liveCrewWorkspace(t *testing.T, project string) *store.Workspace {
	t.Helper()
	root := t.TempDir()
	w, err := store.Init(root, workspaceDefaults())
	if err != nil {
		t.Fatalf("store.Init: %v", err)
	}
	repo := filepath.Join(w.ProjectHome(project), project)
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	if err := w.AddProject(project, store.ProjectConfig{Repos: []store.RepoConfig{{Path: repo, DefaultBranch: "main"}}}); err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	return w
}

// recordCrew writes the record of a direct crew of project, more over it (""
// takes a key out), and makes its directory. No host runs for it: enough for whatever reads a crew's
// files, and cheaper than one that works (directCrew).
func recordCrew(t *testing.T, w *store.Workspace, project, crew string, more map[string]string) {
	t.Helper()
	meta := map[string]string{
		spawn.MetaHarness: string(claude.KindClaude), spawn.MetaAgent: "crew-" + crew, spawn.MetaState: string(crewstate.StateSpawned),
		store.MetaCrewRunner: store.CrewRunnerDirect, spawn.MetaTask: "do the thing",
	}
	maps.Copy(meta, more)
	maps.DeleteFunc(meta, func(_, value string) bool { return value == "" })
	if err := w.WriteCrewMeta(project, crew, meta); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(w.CrewDir(project, crew), 0o755); err != nil {
		t.Fatal(err)
	}
}

// recordPaneCrew writes the record an older mate left of a crew it ran in a
// Herdr pane and nobody stopped.
func recordPaneCrew(t *testing.T, w *store.Workspace, project, crew string) {
	t.Helper()
	recordCrew(t, w, project, crew, map[string]string{store.MetaCrewRunner: "", spawn.MetaPane: "w1:p2", spawn.MetaTab: "w1:t2",
		spawn.MetaSession: "mate-lab", spawn.MetaWorktree: recordedWorktree(t, w, project, crew)})
}

// recordedWorktree is a crew's worktree as its record names it, from the
// workspace's root.
func recordedWorktree(t *testing.T, w *store.Workspace, project, crew string) string {
	t.Helper()
	rel, err := filepath.Rel(w.Root(), w.WorktreeDir(project, crew))
	if err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(rel)
}

// holdCrew plays a host that has crew k3 of shop and answers nobody: it runs,
// as far as anyone can tell, and whatever is said to it is lost.
func holdCrew(t *testing.T, w *store.Workspace) {
	t.Helper()
	recordCrew(t, w, "shop", "k3", nil)
	f, err := os.Create(filepath.Join(w.CrewDir("shop", "k3"), crewhost.LockName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if _, err := fmt.Fprintf(f, "{\"pid\":%d}\n", os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if err := platform.Lock(f); err != nil {
		t.Fatal(err)
	}
}

// stopFakeCrew stops a crew as `mate crew stop --discard` does.
func stopFakeCrew(t *testing.T, w *store.Workspace, deps spawn.Deps, project, crew string) (spawn.StopResult, error) {
	t.Helper()
	return spawn.StopCrew(context.Background(), w, deps, project, crew, true)
}
