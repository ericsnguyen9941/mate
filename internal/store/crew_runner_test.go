package store_test

import (
	"os"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/store"
)

// What an older mate left in either setting still loads, is kept as it was by
// a save of anything else, and is worth one sentence with the command that ends
// it.
func TestALeftOverCrewRunnerLoadsAndIsSaidOnce(t *testing.T) {
	t.Parallel()
	w := newProjectWorkspace(t)
	if data, err := os.ReadFile(w.WorkspaceFile()); err != nil || strings.Contains(string(data), "runner") {
		t.Fatalf("workspace.yaml of a captain who never chose = %q, %v", data, err)
	}
	for _, value := range []string{"herdr", "tmux", "7", "", store.CrewRunnerDirect} {
		if err := w.SetCrewRunner(value); err != nil {
			t.Fatal(err)
		}
		cfg, err := w.LoadProject("shop")
		if err != nil {
			t.Fatal(err)
		}
		cfg.CrewRunner = value
		if err := w.SaveProject("shop", cfg); err != nil {
			t.Fatal(err)
		}
		other, err := store.Open(w.Root())
		if err != nil {
			t.Fatalf("crew.runner %q: %v", value, err)
		}
		all := other.Config()
		all.Crew.Autocompact = 150000
		if err := saveAsAnotherProcess(other, all); err != nil {
			t.Fatal(err)
		}
		if other, err = store.Open(w.Root()); err != nil || other.CrewRunner() != value {
			t.Fatalf("crew.runner = %q, %v; want %q kept", other.CrewRunner(), err, value)
		}
		if err := w.LoadConfig(); err != nil {
			t.Fatal(err)
		}
		if cfg, err = other.LoadProject("shop"); err != nil || cfg.CrewRunner != value {
			t.Fatalf("crew_runner = %q, %v; want %q kept", cfg.CrewRunner, err, value)
		}
		ws, project := other.CrewRunnerNote(), store.ProjectCrewRunnerNote("shop", cfg)
		if value == "" || value == store.CrewRunnerDirect {
			if ws != "" || project != "" {
				t.Errorf("%q is noted: %q, %q", value, ws, project)
			}
			continue
		}
		const says = "chooses nothing any more: every Crew runs without a terminal"
		if !strings.Contains(ws, `crew.runner is "`+value+`"`) || !strings.Contains(ws, says) || !strings.Contains(ws, "`mate crew runner direct`") {
			t.Errorf("the workspace's note = %q", ws)
		}
		if !strings.Contains(project, `crew_runner is "`+value+`"`) || !strings.Contains(project, says) || !strings.Contains(project, "`mate project crew-runner shop workspace`") {
			t.Errorf("the project's note = %q", project)
		}
	}
}

func TestCrewDirectAndRecorded(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		meta             map[string]string
		direct, recorded bool
	}{
		"no meta":        {nil, false, false},
		"left in a pane": {map[string]string{"agent": "crew-k3", "pane": "w1:p2"}, false, true},
		"pane stopped":   {map[string]string{"session_id": "s"}, false, false},
		"direct running": {map[string]string{"runner": "direct", "agent": "crew-k3", "pid": "7"}, true, true},
		"direct stopped": {map[string]string{"runner": "direct", "session_id": "s"}, true, false},
		"on a node":      {map[string]string{"node": "mini"}, false, false},
	} {
		if got := store.CrewDirect(tc.meta); got != tc.direct {
			t.Errorf("%s: CrewDirect = %v", name, got)
		}
		if got := store.CrewRecorded(tc.meta); got != tc.recorded {
			t.Errorf("%s: CrewRecorded = %v", name, got)
		}
	}
}

// A project whose captain never chose a runner has a project.yaml without
// the key, as before there was one.
func TestSaveProjectLeavesAnUnsetCrewRunnerOut(t *testing.T) {
	t.Parallel()
	w := newProjectWorkspace(t)
	data, err := os.ReadFile(w.ProjectFile("shop"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "crew_runner") {
		t.Fatalf("project.yaml = %q", data)
	}
}
