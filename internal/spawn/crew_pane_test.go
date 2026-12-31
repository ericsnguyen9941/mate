package spawn_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// The health of a crew an older mate left open in a Herdr pane comes from the
// process list alone: something works in its worktree, nothing does, or nobody
// can tell.
func TestPaneCrewHealthIsWhatWorksInTheWorktree(t *testing.T) {
	t.Parallel()
	w := newWorkspace(t, "shop")
	tree := w.WorktreeDir("shop", "k3")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(tree)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(w.Root(), tree)
	if err != nil {
		t.Fatal(err)
	}
	meta := map[string]string{spawn.MetaAgent: "crew-k3", spawn.MetaPane: "w1:p1", spawn.MetaWorktree: rel}
	if !store.CrewInPane(meta) {
		t.Fatal("a meta with a pane and no runner is not a crew in a pane")
	}
	for name, c := range map[string]struct {
		run  *process.FakeRunner
		meta map[string]string
		kind crewstate.HealthKind
		want string
	}{
		"runs":  {processes(inDir{50, "zsh", real}, inDir{4242, "2.1.358", filepath.Join(real, "sub")}), meta, crewstate.HealthUnrecognised, "(2.1.358, pid 4242)"},
		"ended": {processes(inDir{50, "zsh", real}, inDir{51, "claude", real + "-other"}), meta, crewstate.HealthAgentGone, "`mate crew relaunch shop k3`"},
		"cannot tell": {&process.FakeRunner{Handler: func(context.Context, process.Spec) (process.Result, error) {
			return process.Result{}, errors.New("no lsof")
		}}, meta, crewstate.HealthUnrecognised, "nobody can tell"},
		"no worktree": {processes(), map[string]string{spawn.MetaPane: "w1:p1"}, crewstate.HealthUnrecognised, "nobody can tell"},
	} {
		got := spawn.PaneCrewHealth(context.Background(), w, spawn.Deps{Processes: c.run}, "shop", "k3", c.meta)
		if got.Kind != c.kind || got.Source != spawn.PaneCrewSource || !strings.Contains(got.Detail, c.want) {
			t.Errorf("%s: %+v, want %s and %q", name, got, c.kind, c.want)
		}
	}
	for _, meta := range []map[string]string{
		{store.MetaCrewRunner: store.CrewRunnerDirect, spawn.MetaPane: "w1:p1"},
		{spawn.MetaAgent: "crew-k3"},
	} {
		if store.CrewInPane(meta) {
			t.Errorf("%v is taken for a crew in a pane here", meta)
		}
	}
}
