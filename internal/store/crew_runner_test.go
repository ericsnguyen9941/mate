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
		if got := (store.ProjectConfig{CrewRunner: value}).CrewRunnerMode(); got != want {
			t.Errorf("crew_runner %q runs %q, want %q", value, got, want)
		}
	}
	if store.ValidCrewRunner("") || store.ValidCrewRunner("tmux") || !store.ValidCrewRunner(store.CrewRunnerHerdr) || !store.ValidCrewRunner(store.CrewRunnerDirect) {
		t.Error("ValidCrewRunner accepts something other than herdr and direct")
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
