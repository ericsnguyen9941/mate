package spawn_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/platform"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// paneKeys are the meta keys of the pane an older mate ran a crew in.
var paneKeys = []string{spawn.MetaPane, spawn.MetaTab, spawn.MetaWorkspace, spawn.MetaSession}

// leftAgent is the agent an older mate started in a Herdr pane: a process of
// this test's own that works in a crew's worktree.
type leftAgent struct {
	pid  int
	dir  string
	over chan struct{}
}

func startLeftAgent(t *testing.T, dir string) *leftAgent {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "600")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &leftAgent{pid: cmd.Process.Pid, dir: real, over: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(a.over)
	}()
	t.Cleanup(func() { a.end(cmd) })
	return a
}

func (a *leftAgent) end(cmd *exec.Cmd) {
	if a.lives() {
		_ = cmd.Process.Kill()
	}
	<-a.over
}

func (a *leftAgent) lives() bool {
	select {
	case <-a.over:
		return false
	default:
		return true
	}
}

// leftCrews is directCrews whose crew k3 an older mate left in a Herdr pane,
// with work of its own in a conversation, and agent at work in its worktree.
type leftCrews struct {
	*directCrews
	agent *leftAgent
	// looks counts the readings of the process list.
	looks atomic.Int64
	// list is the process list; a test may break it.
	list func() (process.Result, error)
}

// leaveInPane makes the crew's meta what an older mate wrote for one it ran in
// a pane.
func leaveInPane(t *testing.T, w *store.Workspace, crew string) {
	t.Helper()
	meta, err := w.ReadCrewMeta("shop", crew)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{store.MetaCrewRunner, store.MetaCrewPID, store.MetaCrewSocket} {
		delete(meta, key)
	}
	for _, key := range paneKeys {
		meta[key] = "herdr-" + key + "-" + crew
	}
	if err := w.WriteCrewMeta("shop", crew, meta); err != nil {
		t.Fatal(err)
	}
	if !store.CrewInPane(meta) {
		t.Fatalf("not a crew in a pane: %v", meta)
	}
}

func newLeftCrews(t *testing.T) *leftCrews {
	t.Helper()
	l := &leftCrews{directCrews: newDirectCrews(t)}
	res := l.spawn(t)
	l.Kill(l.dir)
	leaveInPane(t, l.w, "k3")
	l.agent = startLeftAgent(t, res.Worktree)
	l.list = func() (process.Result, error) {
		if l.agent.lives() {
			return processes(inDir{l.agent.pid, "2.1.358", l.agent.dir}).Default, nil
		}
		return processes().Default, nil
	}
	l.deps.Processes = &process.FakeRunner{Handler: func(context.Context, process.Spec) (process.Result, error) {
		l.looks.Add(1)
		return l.list()
	}}
	return l
}

// The next start somebody asks for moves the crew to a host, on this machine
// and on a node: it ends the agent in the pane first, and keeps the branch, the
// worktree and, when it resumes, the conversation.
func TestARelaunchMovesACrewOutOfItsPane(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		opt  spawn.RelaunchOptions
		node bool
		ran  string
	}{
		"by hand":           {ran: session(2)},
		"resumed":           {opt: spawn.RelaunchOptions{Resume: true}, ran: session(1) + " resumed"},
		"on a node":         {node: true, ran: session(2)},
		"resumed on a node": {opt: spawn.RelaunchOptions{Resume: true}, node: true, ran: session(1) + " resumed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLeftCrews(t)
			if tc.node {
				becomeNode(t, l.w)
			}
			starts, lived := 0, false
			l.OnStart(func(string) { starts++; lived = lived || l.agent.lives() })
			res := l.relaunch(t, tc.opt)
			if !res.Stopped || res.AlreadyGone || !res.FromPane || res.PID == "" || starts != 1 || lived {
				t.Errorf("result = %+v, %d hosts, one beside the old agent: %v", res, starts, lived)
			}
			meta := l.meta(t)
			if !store.CrewDirect(meta) || meta[store.MetaCrewPID] == "" || meta[store.MetaCrewSocket] == "" || meta[spawn.MetaBranch] != "mate/k3" {
				t.Errorf("meta = %v", meta)
			}
			for _, key := range paneKeys {
				if v, ok := meta[key]; ok {
					t.Errorf("meta has %s=%q", key, v)
				}
			}
			if ran := l.Ran(); len(ran) != 2 || ran[1] != tc.ran {
				t.Errorf("agents = %q, want the second to be %q", ran, tc.ran)
			}
			if again := l.relaunch(t, tc.opt); again.FromPane {
				t.Error("the second relaunch says it too")
			}
		})
	}
}

// Whoever cannot know that the agent in the pane ended starts none beside it,
// and says of the crew what was said before.
func TestACrewInAPaneStaysWhenItsAgentMayLive(t *testing.T) {
	t.Parallel()
	const cannotTell, stays, needsIt = "nobody can tell", "the agent stays", "the harness needs a terminal"
	for _, node := range []bool{false, true} {
		for _, name := range []string{cannotTell, stays, needsIt} {
			t.Run(fmt.Sprintf("%s, node %v", name, node), func(t *testing.T) {
				t.Parallel()
				l := newLeftCrews(t)
				if node {
					becomeNode(t, l.w)
				}
				before, want := l.meta(t), ""
				switch name {
				case cannotTell:
					l.list = func() (process.Result, error) { return process.Result{}, errors.New("no lsof") }
					want = "nobody can tell"
				case stays:
					// Listed for as long as anybody asks.
					l.list = func() (process.Result, error) {
						return processes(inDir{l.agent.pid, "2.1.358", l.agent.dir}).Default, nil
					}
					want = "still runs"
				case needsIt:
					l.deps.Harnesses = terminalOnlyHarnesses(t, l.deps.Harnesses)
					want = "without a terminal"
				}
				ctx := context.Background()
				for _, opt := range []spawn.RelaunchOptions{{Resume: true, Lost: true}, {}, {Resume: true}} {
					if _, err := spawn.RelaunchCrew(ctx, l.w, l.deps, "shop", "k3", "", opt); err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("a relaunch with %+v: %v, want %q", opt, err, want)
					}
				}
				if name != needsIt { // which only a start cares about
					if _, err := spawn.StopCrew(ctx, l.w, l.deps, "shop", "k3", true); err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("a stop: %v, want %q", err, want)
					}
					if _, err := spawn.HaltCrew(ctx, l.w, l.deps, "shop", "k3"); err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("a halt: %v, want %q", err, want)
					}
					if _, err := spawn.RemoveProject(ctx, l.w, l.deps, "shop", spawn.RemoveProjectOptions{}); err == nil || !strings.Contains(err.Error(), "still registered") {
						t.Errorf("a removal: %v", err)
					}
				}
				if name != stays && !l.agent.lives() {
					t.Error("the agent was ended")
				}
				if len(l.Starts()) != 1 { // of its spawn
					t.Errorf("%d hosts were started", len(l.Starts())-1)
				}
				if after := l.meta(t); !maps.Equal(before, after) {
					t.Errorf("meta = %v, had %v", after, before)
				}
				if _, err := os.Stat(l.w.WorktreeDir("shop", "k3")); err != nil {
					t.Errorf("the worktree: %v", err)
				}
			})
		}
	}
}

// What nobody asked for ends no agent: a lost crew's start leaves one whose
// agent works in the worktree as it is, and starts it once it has ended there,
// once, whoever else looks.
func TestALostCrewInAPaneIsStartedOnceItsAgentEnded(t *testing.T) {
	t.Parallel()
	for _, node := range []bool{false, true} {
		t.Run(fmt.Sprintf("node %v", node), func(t *testing.T) {
			t.Parallel()
			l := newLeftCrews(t)
			if node {
				becomeNode(t, l.w)
			}
			lost := spawn.RelaunchOptions{Resume: true, Lost: true}
			ctx := context.Background()
			before := l.meta(t)
			_, err := spawn.RelaunchCrew(ctx, l.w, l.deps, "shop", "k3", "", lost)
			var left *spawn.PaneCrewLeft
			if !errors.As(err, &left) || !strings.Contains(left.Why, fmt.Sprintf("(2.1.358, pid %d)", l.agent.pid)) || !strings.Contains(left.Why, "`mate crew relaunch shop k3`") {
				t.Errorf("while its agent works: %v", err)
			}
			if !l.agent.lives() || len(l.Starts()) != 1 || !maps.Equal(before, l.meta(t)) {
				t.Errorf("agent lives: %v; %d hosts; meta = %v", l.agent.lives(), len(l.Starts())-1, l.meta(t))
			}

			if err := platform.Signal(l.agent.pid, syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			<-l.agent.over
			unlock, err := l.w.LockCrewStop(ctx, "shop", "k3")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := spawn.RelaunchCrew(ctx, l.w, l.deps, "shop", "k3", "", lost); !errors.Is(err, spawn.ErrCrewNotLost) {
				t.Errorf("beside a stop: %v", err)
			}
			unlock()
			if again := l.relaunch(t, lost); again.PID == "" || !again.Resumed || again.Stopped || !again.FromPane {
				t.Errorf("result = %+v", again)
			}
			if _, err := spawn.RelaunchCrew(ctx, l.w, l.deps, "shop", "k3", "", lost); !errors.Is(err, spawn.ErrCrewNotLost) {
				t.Errorf("once it runs again: %v", err)
			}
			if len(l.Starts()) != 2 {
				t.Errorf("%d hosts were started", len(l.Starts())-1)
			}
		})
	}
}

// A fresh session is a message to the crew, and none reaches its agent.
func TestAFreshSessionIsRefusedForACrewInAPane(t *testing.T) {
	t.Parallel()
	l := newLeftCrews(t)
	before := l.meta(t)
	_, err := spawn.RelaunchCrew(context.Background(), l.w, l.deps, "shop", "k3", "", spawn.RelaunchOptions{Fresh: &spawn.FreshSession{Message: "fix F1"}})
	if want := spawn.PaneCrewRefusal("shop", "k3").Error(); err == nil || err.Error() != want {
		t.Errorf("err = %v, want %s", err, want)
	}
	if _, err := os.Stat(l.w.CrewSessionInput("shop", "k3", 2)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the message was written: %v", err)
	}
	if !l.agent.lives() || len(l.Starts()) != 1 || !maps.Equal(before, l.meta(t)) {
		t.Errorf("agent lives: %v; %d hosts; meta = %v", l.agent.lives(), len(l.Starts())-1, l.meta(t))
	}
}

// A stop keeps its order and its refusals: unlanded work leaves the agent at
// work, and the task closes once nothing works in the worktree any more.
func TestStopOfACrewInAPane(t *testing.T) {
	t.Parallel()
	for name, discard := range map[string]bool{"landed": false, "unlanded": true, "its agent gone": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLeftCrews(t)
			ctx := context.Background()
			if discard {
				commitInWorktree(t, l.w.WorktreeDir("shop", "k3"), "a.txt", "a")
				if _, err := spawn.StopCrew(ctx, l.w, l.deps, "shop", "k3", false); !errors.Is(err, spawn.ErrUnlandedWork) || !l.agent.lives() || l.looks.Load() != 0 {
					t.Fatalf("err = %v, the agent lives: %v", err, l.agent.lives())
				}
			}
			gone := name == "its agent gone"
			if gone {
				if err := platform.Signal(l.agent.pid, syscall.SIGKILL); err != nil {
					t.Fatal(err)
				}
				<-l.agent.over
			}
			res, err := spawn.StopCrew(ctx, l.w, l.deps, "shop", "k3", discard)
			if err != nil {
				t.Fatal(err)
			}
			if l.agent.lives() || !res.FromPane || !res.Confirmed || res.AlreadyGone != gone || (res.Forced == "") != gone || !res.WorktreeRemoved || !res.BranchRemoved {
				t.Errorf("the agent lives: %v; result = %+v", l.agent.lives(), res)
			}
			if line := res.CrewLine("shop", "k3"); strings.Count(line, spawn.PaneTabNote) != 1 {
				t.Errorf("said %q", line)
			}
			if meta := l.meta(t); !crewstate.State(meta[spawn.MetaState]).Closed() || meta[spawn.MetaPane] != "" || meta[spawn.MetaAgent] != "" {
				t.Errorf("meta = %v", meta)
			}
		})
	}
}

// Removing a project clears the record of a crew whose agent is gone and keeps
// its work, and stops one whose agent runs.
func TestRemoveProjectWithACrewInAPane(t *testing.T) {
	t.Parallel()
	for name, gone := range map[string]bool{"running": false, "gone": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLeftCrews(t)
			if gone {
				commitInWorktree(t, l.w.WorktreeDir("shop", "k3"), "a.txt", "a")
				if err := platform.Signal(l.agent.pid, syscall.SIGKILL); err != nil {
					t.Fatal(err)
				}
				<-l.agent.over
			}
			res, err := spawn.RemoveProject(context.Background(), l.w, l.deps, "shop", spawn.RemoveProjectOptions{})
			if err != nil || !res.Removed || len(res.Stopped) != 1 || res.Stopped[0].Cleared != gone || !res.Stopped[0].Stop.FromPane || l.agent.lives() {
				t.Fatalf("RemoveProject = %+v, %v; the agent lives: %v", res, err, l.agent.lives())
			}
			meta := l.meta(t)
			if store.CrewRecorded(meta) || crewstate.State(meta[spawn.MetaState]).Closed() == gone {
				t.Errorf("meta = %v", meta)
			}
			if _, err := os.Stat(l.w.WorktreeDir("shop", "k3")); (err == nil) != gone {
				t.Errorf("the worktree: %v", err)
			}
		})
	}
}

// An id whose crew may still run in a pane is not given to another one.
func TestSpawnOverACrewInAPane(t *testing.T) {
	t.Parallel()
	l := newLeftCrews(t)
	if _, err := l.trySpawn(claude.KindClaude); err == nil || !strings.Contains(err.Error(), "already running") || !strings.Contains(err.Error(), "stop it first") {
		t.Errorf("while its agent works: %v", err)
	}
	l.list = func() (process.Result, error) { return process.Result{}, errors.New("no lsof") }
	if _, err := l.trySpawn(claude.KindClaude); err == nil || !strings.Contains(err.Error(), "nobody can tell") {
		t.Errorf("when nobody can tell: %v", err)
	}
	l.list = func() (process.Result, error) { return processes().Default, nil }
	if _, err := l.trySpawn(claude.KindClaude); err == nil || !strings.Contains(err.Error(), "mate/k3 already exists") {
		t.Errorf("once it is gone: %v", err)
	}
}

// One reading of the process list serves every such crew, and a workspace
// without one costs none.
func TestPaneCrewsLooksOnceForAllAndNotAtAllForNone(t *testing.T) {
	t.Parallel()
	l := newLeftCrews(t)
	crewtest.Spawn(t, l.w, l.deps, "shop", "k4", claude.KindClaude)
	crewtest.Spawn(t, l.w, l.deps, "shop", "k5", claude.KindClaude)
	l.Kill(l.w.CrewDir("shop", "k4"))
	leaveInPane(t, l.w, "k4")
	looks := spawn.PaneCrews(context.Background(), l.w, l.deps)
	k3, k4 := looks[query.CrewKey{Project: "shop", Crew: "k3"}], looks[query.CrewKey{Project: "shop", Crew: "k4"}]
	if len(looks) != 2 || k3.Gone() || k3.Agent.PID != l.agent.pid || !k4.Gone() || l.looks.Load() != 1 {
		t.Errorf("looks = %+v, taken from %d readings", looks, l.looks.Load())
	}
	for _, crew := range []string{"k3", "k4"} {
		if err := l.w.UpdateCrewMeta("shop", crew, map[string]string{spawn.MetaState: spawn.CrewStateFinished}); err != nil {
			t.Fatal(err)
		}
	}
	if looks := spawn.PaneCrews(context.Background(), l.w, l.deps); len(looks) != 0 || l.looks.Load() != 1 {
		t.Errorf("with every such crew closed: %+v, %d readings", looks, l.looks.Load())
	}
}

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
		// It works on in a directory that was deleted.
		"its worktree gone": {processes(inDir{4242, "2.1.358", filepath.Join(filepath.Dir(real), "shop-gone")}), map[string]string{spawn.MetaPane: "w1:p1", spawn.MetaWorktree: rel[:len(rel)-len("k3")] + "gone"}, crewstate.HealthUnrecognised, "pid 4242"},
		"no worktree":       {processes(), map[string]string{spawn.MetaPane: "w1:p1"}, crewstate.HealthUnrecognised, "nobody can tell"},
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
