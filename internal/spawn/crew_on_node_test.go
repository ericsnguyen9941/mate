package spawn_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A node's side of its crews: a workspace that is a hub's node. The hub's side
// and the ssh between them are tested in cmd/mate/node_test.go.

// becomeNode makes w a hub's node, crews and all: what a node is after its
// mate was upgraded.
func becomeNode(t *testing.T, w *store.Workspace) {
	t.Helper()
	data, err := os.ReadFile(w.WorkspaceFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.WorkspaceFile(), append(data, "\nnode_of: hub-1\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.LoadConfig(); err != nil || w.NodeOf() != "hub-1" {
		t.Fatalf("node of %q, %v", w.NodeOf(), err)
	}
}

// paneCrewOnANode is crew k3 in the pane that an earlier mate of the node
// gave it.
func paneCrewOnANode(t *testing.T) (*directCrews, spawn.CrewResult) {
	t.Helper()
	d := newDirectCrews(t)
	setCrewRunner(t, d.w, store.CrewRunnerHerdr)
	res := d.spawn(t)
	if res.Pane == "" {
		t.Fatalf("result = %+v, want a pane", res)
	}
	becomeNode(t, d.w)
	return d, res
}

// terminalOnly is a harness that cannot run without a terminal.
type terminalOnly struct{ harness.Profile }

func (p terminalOnly) Capabilities() harness.Capabilities {
	c := p.Profile.Capabilities()
	c.Direct = harness.Cap[harness.DirectAgent]{Status: harness.CapUnknown, Reason: "nobody measured it"}
	return c
}

func terminalOnlyHarnesses(t *testing.T, r harness.Registry) harness.Registry {
	t.Helper()
	p, err := r.Lookup(claude.KindClaude)
	if err != nil {
		t.Fatal(err)
	}
	out, err := harness.NewRegistry(map[harness.AgentRole]harness.Kind{harness.RoleCrew: claude.KindClaude}, terminalOnly{p})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestANodeRunsEveryCrewInAHost(t *testing.T) {
	d := newDirectCrews(t)
	setCrewRunner(t, d.w, store.CrewRunnerHerdr)
	if err := d.w.SetCrewRunner(store.CrewRunnerHerdr); err != nil {
		t.Fatal(err)
	}
	becomeNode(t, d.w)
	if res := d.spawn(t); res.PID == "" || res.Pane != "" || res.RunnerNote != "" || !store.CrewDirect(d.meta(t)) {
		t.Errorf("result = %+v, meta = %v", res, d.meta(t))
	}
	noHerdr(t, d.rt, 0)
}

// Both sides refuse a harness that needs a terminal before there is anything
// to clean up: the hub before it looks for the node.
func TestACrewOnANodeIsRefusedAHarnessThatNeedsATerminal(t *testing.T) {
	for _, node := range []string{"", "mini"} {
		d := newDirectCrews(t)
		if node == "" {
			becomeNode(t, d.w)
		}
		d.deps.Harnesses = terminalOnlyHarnesses(t, d.deps.Harnesses)
		_, err := spawn.SpawnCrew(context.Background(), d.w, d.deps, spawn.SpawnCrewRequest{
			Project: "shop", Crew: "k3", Harness: claude.KindClaude, BriefText: brieftest.Ship("work"), Node: node,
		})
		if err == nil || !strings.Contains(err.Error(), "nothing was created") || !strings.Contains(err.Error(), "the claude harness cannot (nobody measured it)") {
			t.Errorf("node %q: err = %v", node, err)
		}
		for _, path := range []string{d.dir, d.w.CrewMeta("shop", "k3"), d.w.WorktreeDir("shop", "k3")} {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("node %q: %s is there: %v", node, path, err)
			}
		}
	}
}

// A crew the node's earlier mate left in a pane moves to a host with the next
// start of its agent, which ends the one in the pane first.
func TestARelaunchOnANodeMovesAPaneCrewToAHost(t *testing.T) {
	for name, opt := range map[string]spawn.RelaunchOptions{
		"by hand": {},
		"resumed": {Resume: true},
		"fresh":   {Fresh: &spawn.FreshSession{Message: "fix F1"}},
	} {
		t.Run(name, func(t *testing.T) {
			d, _ := paneCrewOnANode(t)
			live := -1
			d.OnStart(func(string) { live = d.rt.LiveAgentCount() })
			res := d.relaunch(t, opt)
			if !res.Stopped || res.PID == "" || res.Pane != "" || live != 0 {
				t.Errorf("result = %+v, %d agents lived in panes when the host started", res, live)
			}
			meta := d.meta(t)
			if !store.CrewDirect(meta) || meta[store.MetaCrewPID] == "" || meta[store.MetaCrewSocket] == "" {
				t.Errorf("meta = %v", meta)
			}
			for _, key := range []string{spawn.MetaPane, spawn.MetaTab, spawn.MetaWorkspace, spawn.MetaSession} {
				if v, ok := meta[key]; ok {
					t.Errorf("meta has %s=%q", key, v)
				}
			}
			want := session(2)
			if opt.Resume {
				want = session(1) + " resumed"
			}
			if ran := d.Ran(); len(ran) != 1 || ran[0] != want {
				t.Errorf("agents = %q, want %q", ran, want)
			}
		})
	}
}

// Whoever cannot know that the agent in the pane ended starts none beside it.
func TestAPaneCrewOnANodeStaysWhenItsAgentMayLive(t *testing.T) {
	broken := map[string]func(d *directCrews){
		"Herdr is not there":   func(d *directCrews) { d.rt.SessionLookupErr = errors.New("herdr: executable file not found") },
		"the agent stays":      func(d *directCrews) { d.rt.StopErr = errors.New("herdr: it does not stop") },
		"the harness needs it": func(d *directCrews) { d.deps.Harnesses = terminalOnlyHarnesses(t, d.deps.Harnesses) },
	}
	ctx := context.Background()
	for name, breaks := range broken {
		t.Run(name, func(t *testing.T) {
			d, _ := paneCrewOnANode(t)
			before := d.meta(t)
			breaks(d)
			for _, opt := range []spawn.RelaunchOptions{{}, {Resume: true, Lost: true}, {Fresh: &spawn.FreshSession{Message: "fix F1"}}} {
				if res, err := spawn.RelaunchCrew(ctx, d.w, d.deps, "shop", "k3", "", opt); err == nil {
					t.Errorf("a relaunch with %+v went through: %+v", opt, res)
				}
			}
			if name != "the harness needs it" { // which only a start cares about
				if res, err := spawn.StopCrew(ctx, d.w, d.deps, "shop", "k3", true); err == nil {
					t.Errorf("a stop went through: %+v", res)
				}
				if _, err := spawn.HaltCrew(ctx, d.w, d.deps, "shop", "k3"); err == nil {
					t.Error("a halt went through")
				}
			}
			if len(d.Starts()) != 0 || d.rt.LiveAgentCount() != 1 {
				t.Errorf("%d hosts, %d agents in panes", len(d.Starts()), d.rt.LiveAgentCount())
			}
			if after := d.meta(t); !maps.Equal(before, after) {
				t.Errorf("meta = %v, had %v", after, before)
			}
			if _, err := os.Stat(d.w.WorktreeDir("shop", "k3")); err != nil {
				t.Errorf("the worktree: %v", err)
			}
		})
	}
}

// Two that found the same pane crew lost start one agent for it.
func TestALostPaneCrewOnANodeIsStartedOnce(t *testing.T) {
	d, res := paneCrewOnANode(t)
	d.rt.ClosePane(res.Pane)
	d.rt.SessionNotRunning = true
	lost := spawn.RelaunchOptions{Resume: true, Lost: true}
	ctx := context.Background()

	unlock, err := d.w.LockCrewStop(ctx, "shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := spawn.RelaunchCrew(ctx, d.w, d.deps, "shop", "k3", "", lost); !errors.Is(err, spawn.ErrCrewNotLost) {
		t.Errorf("beside a stop: %v", err)
	}
	unlock()
	if again := d.relaunch(t, lost); again.PID == "" || !again.Resumed {
		t.Errorf("result = %+v", again)
	}
	if _, err := spawn.RelaunchCrew(ctx, d.w, d.deps, "shop", "k3", "", lost); !errors.Is(err, spawn.ErrCrewNotLost) {
		t.Errorf("once it runs again: %v", err)
	}
	if len(d.Starts()) != 1 {
		t.Errorf("%d hosts were started", len(d.Starts()))
	}
}

// Whoever writes to a crew of a node is on the hub, whose own core has nothing
// to do with that crew's host.
func TestALineToADeadHostOnANodeNamesTheNodesCore(t *testing.T) {
	d := newDirectCrews(t)
	becomeNode(t, d.w)
	d.spawn(t)
	d.Kill(d.dir)
	_, err := spawn.SayToCrew(context.Background(), d.w, "shop", "k3", spawn.CrewLine{Text: "hello", Source: store.SourceMate})
	if err == nil || !strings.Contains(err.Error(), "this node's core starts it again") || strings.Contains(err.Error(), "mate core status") {
		t.Errorf("err = %v", err)
	}
}
