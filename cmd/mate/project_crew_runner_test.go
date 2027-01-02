package main

import (
	"os"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/store"
)

// setCrewRunner leaves value in both settings of w, as an older mate did.
func setCrewRunner(t *testing.T, w *store.Workspace, value string) {
	t.Helper()
	cfg, err := w.LoadProject("shop")
	if err != nil {
		t.Fatal(err)
	}
	cfg.CrewRunner = value
	if err := w.SaveProject("shop", cfg); err != nil {
		t.Fatal(err)
	}
	if err := w.LoadConfig(); err != nil {
		t.Fatal(err)
	}
	if err := w.SetCrewRunner(value); err != nil {
		t.Fatal(err)
	}
}

// `mate crew runner` and `mate project crew-runner` answer that there is
// nothing to choose, record what older notes tell people to type, refuse
// "herdr" with the same sentence, and change nothing then.
func TestTheCrewRunnerCommandsSayThereIsNothingToChoose(t *testing.T) {
	t.Parallel()
	w := wakeFixture(t)
	settings := func() [2]string {
		t.Helper()
		other, err := store.Open(w.Root())
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := other.LoadProject("shop")
		if err != nil {
			t.Fatal(err)
		}
		return [2]string{other.CrewRunner(), cfg.CrewRunner}
	}
	for _, step := range []struct {
		args []string
		code int
		want [2]string
	}{
		{[]string{"crew", "runner"}, 0, [2]string{"", ""}},
		{[]string{"project", "crew-runner", "shop"}, 0, [2]string{"", ""}},
		{[]string{"crew", "runner", "direct"}, 0, [2]string{"direct", ""}},
		{[]string{"project", "crew-runner", "shop", "direct"}, 0, [2]string{"direct", "direct"}},
		{[]string{"crew", "runner", "herdr"}, 2, [2]string{"direct", "direct"}},
		{[]string{"project", "crew-runner", "shop", "herdr"}, 2, [2]string{"direct", "direct"}},
		{[]string{"project", "crew-runner", "shop", "tmux"}, 2, [2]string{"direct", "direct"}},
		{[]string{"project", "crew-runner", "shop", "workspace"}, 0, [2]string{"direct", ""}},
	} {
		code, out, errOut := runMate(t, append(step.args, "--workspace", w.Root())...)
		said, silent := out, errOut
		if step.code != 0 {
			said, silent = errOut, out
		}
		if code != step.code || strings.Count(said, crewRunnerLine) != 1 || strings.Count(said, "\n") != 1 || silent != "" {
			t.Errorf("%v: exit %d, %q, %q; want %d and one line that says %q", step.args, code, out, errOut, step.code, crewRunnerLine)
		}
		if got := settings(); got != step.want {
			t.Errorf("%v: the settings are %q, want %q", step.args, got, step.want)
		}
	}
	if data, err := os.ReadFile(w.ProjectFile("shop")); err != nil || strings.Contains(string(data), "crew_runner") {
		t.Errorf("project.yaml keeps the key: %q, %v", data, err)
	}
	for _, args := range [][]string{{"crew", "runner", "direct", "shop"}, {"project", "crew-runner"}, {"project", "crew-runner", "nowhere"}} {
		if code, _, _ := runMate(t, append(args, "--workspace", w.Root())...); code == 0 {
			t.Errorf("%v was accepted", args)
		}
	}
}

// A setting an older mate left is said once by each command that a person asks
// about it, beside the same answer, until the command it names ended it.
func TestTheCrewRunnerCommandsSayWhatAnOlderMateLeft(t *testing.T) {
	t.Parallel()
	w := wakeFixture(t)
	setCrewRunner(t, w, "herdr")
	says := func(wantWorkspace, wantProject int, args ...string) {
		t.Helper()
		code, out, errOut := runMate(t, append(args, "--workspace", w.Root())...)
		ws, project := strings.Count(errOut, `workspace.yaml's crew.runner is "herdr"`), strings.Count(errOut, `project.yaml's crew_runner is "herdr"`)
		if code != 0 || out != crewRunnerLine+"\n" || ws != wantWorkspace || project != wantProject || strings.Count(errOut, "\n") != ws+project {
			t.Errorf("%v: exit %d, %q, %q; want %d and %d notes", args, code, out, errOut, wantWorkspace, wantProject)
		}
	}
	says(1, 1, "crew", "runner")
	says(1, 1, "project", "crew-runner", "shop")
	says(0, 1, "crew", "runner", "direct")
	says(0, 0, "project", "crew-runner", "shop", "workspace")
	says(0, 0, "crew", "runner")
}
