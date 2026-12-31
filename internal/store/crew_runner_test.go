package store_test

import (
	"os"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/store"
)

func TestCrewRunnerMode(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]string{
		"":                     store.CrewRunnerHerdr,
		store.CrewRunnerHerdr:  store.CrewRunnerHerdr,
		store.CrewRunnerDirect: store.CrewRunnerDirect,
		"tmux":                 store.CrewRunnerHerdr,
	} {
		if got := store.CrewRunnerMode(value); got != want {
			t.Errorf("crew_runner %q runs %q, want %q", value, got, want)
		}
	}
	if store.ValidCrewRunner("") || store.ValidCrewRunner("tmux") || !store.ValidCrewRunner(store.CrewRunnerHerdr) || !store.ValidCrewRunner(store.CrewRunnerDirect) {
		t.Error("ValidCrewRunner accepts something other than herdr and direct")
	}
}

// The workspace's word holds for a project without its own, reaches a handle
// another process opened, and leaves the rest of the `crew:` block alone.
func TestCrewRunnerIsTheWorkspacesUnlessTheProjectHasItsOwn(t *testing.T) {
	t.Parallel()
	w := newProjectWorkspace(t)
	if data, err := os.ReadFile(w.WorkspaceFile()); err != nil || strings.Contains(string(data), "runner") {
		t.Fatalf("workspace.yaml of a captain who never chose = %q, %v", data, err)
	}
	if got := w.CrewRunnerFor(store.ProjectConfig{}); got != "" {
		t.Errorf("neither says: %q", got)
	}
	cfg := w.Config()
	cfg.Crew.Autocompact = 150000
	if err := saveAsAnotherProcess(w, cfg); err != nil {
		t.Fatal(err)
	}
	if err := w.LoadConfig(); err != nil {
		t.Fatal(err)
	}
	if err := w.SetCrewRunner(store.CrewRunnerDirect); err != nil {
		t.Fatal(err)
	}
	other, err := store.Open(w.Root())
	if err != nil {
		t.Fatal(err)
	}
	if got := other.CrewAutocompact(); got != 150000 {
		t.Errorf("crew.autocompact = %d after the runner was set", got)
	}
	for own, want := range map[string]string{
		"":                     store.CrewRunnerDirect,
		store.CrewRunnerHerdr:  store.CrewRunnerHerdr,
		store.CrewRunnerDirect: store.CrewRunnerDirect,
		"tmux":                 "tmux",
	} {
		if got := other.CrewRunnerFor(store.ProjectConfig{CrewRunner: own}); got != want {
			t.Errorf("the project says %q: %q, want %q", own, got, want)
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
		"herdr running":  {map[string]string{"agent": "crew-k3", "pane": "w1:p2"}, false, true},
		"herdr stopped":  {map[string]string{"session_id": "s"}, false, false},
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
