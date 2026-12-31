package main

import (
	"os"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/store"
)

// `mate project crew-runner` prints the setting, herdr when project.yaml
// says nothing, records herdr or direct, refuses anything else, and says so
// when the file holds a value nobody knows.
func TestProjectCrewRunnerRecordsTheCaptainsChoice(t *testing.T) {
	t.Parallel()
	w := wakeFixture(t)
	code, out, errOut := runMate(t, "project", "crew-runner", "shop", "--workspace", w.Root())
	if code != 0 || !strings.HasPrefix(out, "crew runner: herdr - ") || errOut != "" {
		t.Fatalf("unset: exit %d, %q, %q", code, out, errOut)
	}
	code, out, _ = runMate(t, "project", "crew-runner", "shop", "direct", "--workspace", w.Root())
	if code != 0 || !strings.HasPrefix(out, "crew runner: direct - ") {
		t.Fatalf("direct: exit %d, %q", code, out)
	}
	if cfg, err := w.LoadProject("shop"); err != nil || cfg.CrewRunner != store.CrewRunnerDirect {
		t.Fatalf("project.yaml crew_runner = %q, %v; want direct", cfg.CrewRunner, err)
	}
	if code, _, _ = runMate(t, "project", "crew-runner", "shop", "tmux", "--workspace", w.Root()); code == 0 {
		t.Fatal("a value other than herdr or direct was accepted")
	}
	cfg, err := w.LoadProject("shop")
	if err != nil || cfg.CrewRunner != store.CrewRunnerDirect {
		t.Fatalf("a refused value changed the setting to %q, %v", cfg.CrewRunner, err)
	}
	cfg.CrewRunner = "tmux"
	if err := w.SaveProject("shop", cfg); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runMate(t, "project", "crew-runner", "shop", "--workspace", w.Root())
	if code != 0 || !strings.HasPrefix(out, "crew runner: herdr - ") || !strings.Contains(errOut, `"tmux"`) {
		t.Fatalf("unknown value: exit %d, %q, %q", code, out, errOut)
	}
}

// `mate crew runner` sets it for every project without its own word, says
// which have one, and `mate project crew-runner <project> workspace` drops it.
func TestCrewRunnerIsSetForTheWholeWorkspace(t *testing.T) {
	t.Parallel()
	w := wakeFixture(t)
	run := func(want string, args ...string) string {
		t.Helper()
		code, out, errOut := runMate(t, append(args, "--workspace", w.Root())...)
		if code != 0 || !strings.HasPrefix(out, want) || errOut != "" {
			t.Fatalf("%v: exit %d, %q, %q; want %q", args, code, out, errOut, want)
		}
		return out
	}
	const herdr, direct = "crew runner: herdr - ", "crew runner: direct - "
	run(herdr, "crew", "runner")
	run(direct, "crew", "runner", "direct")
	if out := run(direct, "project", "crew-runner", "shop"); !strings.Contains(out, "the workspace's setting") {
		t.Errorf("a project without its own: %q", out)
	}
	if out := run(herdr, "project", "crew-runner", "shop", "herdr"); !strings.Contains(out, "the project's own setting") {
		t.Errorf("a project with its own: %q", out)
	}
	if out := run(direct, "crew", "runner"); !strings.Contains(out, "shop has its own: herdr") {
		t.Errorf("the workspace does not name the project that differs: %q", out)
	}
	run(direct, "project", "crew-runner", "shop", "workspace")
	if data, err := os.ReadFile(w.ProjectFile("shop")); err != nil || strings.Contains(string(data), "crew_runner") {
		t.Errorf("project.yaml keeps the key: %q, %v", data, err)
	}
	if out := run(direct, "crew", "runner"); strings.Contains(out, "has its own") {
		t.Errorf("no project differs: %q", out)
	}
	for _, args := range [][]string{{"tmux"}, {"direct", "shop"}} {
		if code, _, _ := runMate(t, append(append([]string{"crew", "runner"}, args...), "--workspace", w.Root())...); code == 0 {
			t.Errorf("crew runner %v was accepted", args)
		}
	}
	run(direct, "crew", "runner")
	if err := w.LoadConfig(); err != nil {
		t.Fatal(err)
	}
	if err := w.SetCrewRunner("tmux"); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := runMate(t, "crew", "runner", "--workspace", w.Root()); code != 0 || !strings.HasPrefix(out, herdr) || !strings.Contains(errOut, `"tmux"`) {
		t.Errorf("unknown value: exit %d, %q, %q", code, out, errOut)
	}
}
