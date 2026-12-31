package recovery

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/gitx"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

const sessionA = "11111111-2222-3333-4444-555555555555"

func deps(t *testing.T) spawn.Deps {
	t.Helper()
	return spawn.Deps{
		Harnesses:        catalog.Default(),
		Binary:           filepath.Join(t.TempDir(), "mate"),
		Processes:        matehosttest.Machine(),
		ReadinessTimeout: time.Second,
		Sleep:            func(context.Context, time.Duration) error { return nil },
		Now:              func() time.Time { return time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC) },
		NewSessionID:     crewhost.NewID,
	}
}

// lostMate records shop's Mate as one whose host is dead.
func lostMate(t *testing.T, w *store.Workspace) {
	t.Helper()
	if err := w.WriteMateMeta("shop", map[string]string{
		spawn.MetaHarness: "claude", spawn.MetaAgent: "mate-shop", spawn.MetaMode: spawn.ModeHeadless,
		spawn.MetaPID: "4242", spawn.MetaSocket: matehost.SocketPath(w.MateDir("shop")), spawn.MetaSessionID: sessionA,
	}); err != nil {
		t.Fatal(err)
	}
}

// lostWorkspace is a workspace after a machine restart: the meta of a Mate
// still names a host that is dead, and the metas of four crews the panes that
// an older mate ran them in. k1 is the one that was working; k2 is over; k3
// was stopped on purpose (no pane); k4 lost the worktree it would go back to.
func lostWorkspace(t *testing.T) *store.Workspace {
	t.Helper()
	w := crewWorkspace(t, filepath.Join(matehosttest.Dir(t), "ws"))
	lostMate(t, w)
	k1, err := w.ReadCrewMeta("shop", "k1")
	if err != nil {
		t.Fatal(err)
	}
	k1[spawn.MetaHarness], k1[spawn.MetaAgent], k1[spawn.MetaPane], k1[spawn.MetaSessionID] = "claude", "crew-k1", "w1:p2", sessionA
	write := func(id string, meta map[string]string) {
		t.Helper()
		if err := w.WriteCrewMeta("shop", id, meta); err != nil {
			t.Fatal(err)
		}
	}
	write("k1", k1)
	write("k2", map[string]string{"task": "done", "state": "finished", "agent": "crew-k2", "pane": "w1:p3", "repo": "shop"})
	write("k3", map[string]string{"task": "paused", "state": "spawned", "agent": "crew-k3", "repo": "shop"})
	write("k4", map[string]string{"task": "no tree", "state": "spawned", "agent": "crew-k4", "pane": "w1:p4", "repo": "shop", "harness": "claude", "worktree": ".worktrees/shop-k4"})
	return w
}

func TestRunRestartsWhatTheMachineLostAndLeavesTheRest(t *testing.T) {
	w, _ := moved(t, lostWorkspace(t))
	d := deps(t)
	mates := matehosttest.Play(t, w, &d, "shop")
	crews := crewtest.Play(t, &d, claude.KindClaude)
	attached := false
	crews.OnStart(func(string) {
		attached, _ = gitx.New().WorktreeAttached(context.Background(), w.WorktreeDir("shop", "k1"))
	})
	var seen []Progress
	res := Run(context.Background(), w, d, func(p Progress) { seen = append(seen, p) })

	if res.Err != nil {
		t.Fatalf("Run: %v", res.Err)
	}
	if !attached {
		t.Fatal("the worktree was still detached when its crew was started: the links must be repaired first")
	}
	var names []string
	for _, it := range res.Items {
		names = append(names, it.Name())
	}
	if got := strings.Join(names, ","); got != "mate shop,crew shop/k1,crew shop/k4" {
		t.Fatalf("restarted = %s; want the Mate and the two crews with a pane (k2 is over, k3 stopped on purpose)", got)
	}
	for _, it := range res.Items[:2] {
		if it.Err != nil || !it.Resumed {
			t.Fatalf("%s = err %v resumed %v, want it back with its conversation", it.Name(), it.Err, it.Resumed)
		}
	}
	if k4 := res.Items[2]; k4.Err == nil || !strings.Contains(k4.Err.Error(), "worktree") {
		t.Fatalf("k4 = %+v, want the missing worktree named; it must not stop the others", k4)
	}
	for id, pane := range map[string]string{"k1": "", "k2": "w1:p3", "k3": "", "k4": "w1:p4"} {
		meta, _ := w.ReadCrewMeta("shop", id)
		if meta[spawn.MetaPane] != pane || store.CrewDirect(meta) != (id == "k1") {
			t.Fatalf("crew %s = %v", id, meta)
		}
	}
	if len(seen) == 0 || seen[len(seen)-1] != (Progress{Done: 3, Total: 3}) {
		t.Fatalf("progress = %v, want it to end at 3 of 3", seen)
	}
	mate, _ := w.ReadMateMeta("shop")
	if len(mates.Launches()) != 1 || mate[spawn.MetaPID] == "4242" || mate[spawn.MetaResumed] != "true" {
		t.Fatalf("mate meta = %v after %d starts, want one new host and its session resumed", mate, len(mates.Launches()))
	}
	if ran := crews.Ran(); !slices.Equal(ran, []string{sessionA + " resumed"}) {
		t.Fatalf("agents = %q, want k1's alone, on its session", ran)
	}
}

func TestRunStartsNothingForAWorkspaceWithNothingLost(t *testing.T) {
	w := crewWorkspace(t, filepath.Join(t.TempDir(), "ws"))
	// Both stopped on purpose: neither meta names an agent.
	if err := w.WriteMateMeta("shop", map[string]string{spawn.MetaHarness: "claude", spawn.MetaSessionID: sessionA}); err != nil {
		t.Fatal(err)
	}
	d := deps(t)
	d.Hosts = spawn.HostFuncs{Start: func(spec spawn.HostSpec) (int, <-chan struct{}, error) {
		t.Errorf("started %q", spec.Argv)
		return 0, nil, errors.New("not here")
	}}
	run := matehosttest.Machine()
	d.Processes = run
	res := Run(context.Background(), w, d, nil)
	if !res.Idle() {
		t.Fatalf("result = %+v, want a pass with nothing to do", res)
	}
	if len(run.Calls) != 0 {
		t.Fatalf("ran %+v; no crew is in a pane", run.Calls)
	}
}

// Whatever runs is left alone, a crew in the pane an older mate gave it too:
// nobody asked for its end.
func TestRunLeavesLiveAgentsAlone(t *testing.T) {
	w := lostWorkspace(t)
	d := deps(t)
	crews := crewtest.Play(t, &d, claude.KindClaude)
	host := matehosttest.Start(t, w.MateDir("shop"))
	k1, err := filepath.EvalSymlinks(w.WorktreeDir("shop", "k1"))
	if err != nil {
		t.Fatal(err)
	}
	run := matehosttest.Machine(
		process.InDir{PID: 501, Name: "claude", Dir: k1},
		process.InDir{PID: 502, Name: "codex", Dir: filepath.Join(filepath.Dir(k1), "shop-k4")}, // which was deleted
	)
	d.Processes = run
	before, _ := w.ReadCrewMeta("shop", "k1")
	res := Run(context.Background(), w, d, nil)
	if !res.Idle() || len(crews.Starts()) != 0 {
		t.Fatalf("result = %+v, %d hosts; want nothing touched when every agent is alive", res, len(crews.Starts()))
	}
	if len(run.Calls) != 1 {
		t.Errorf("the process list was read %d times for two crews", len(run.Calls))
	}
	if after, _ := w.ReadCrewMeta("shop", "k1"); !maps.Equal(before, after) {
		t.Errorf("meta = %v, had %v", after, before)
	}
	if ops := host.Ops(); slices.Contains(ops, matehost.OpStop) || slices.Contains(ops, matehost.OpDeliver) {
		t.Fatalf("the live Mate was sent %v", ops)
	}
}

// A crew in a pane is left when nobody can tell whether its agent runs, and
// when it turns out to run at the last look before its start.
func TestRunLeavesAPaneCrewWhoseAgentMayLive(t *testing.T) {
	for name, tc := range map[string]struct {
		answers []*process.FakeRunner
		looks   int
	}{
		"nobody can tell":       {[]*process.FakeRunner{{}}, 1},
		"it is there after all": {[]*process.FakeRunner{matehosttest.Machine(), nil}, 2}, // the list, and the last look before its start
	} {
		t.Run(name, func(t *testing.T) {
			w := lostWorkspace(t)
			d := deps(t)
			mates := matehosttest.Play(t, w, &d, "shop")
			crews := crewtest.Play(t, &d, claude.KindClaude)
			k1, err := filepath.EvalSymlinks(w.WorktreeDir("shop", "k1"))
			if err != nil {
				t.Fatal(err)
			}
			looks := 0
			d.Processes = &process.FakeRunner{Handler: func(ctx context.Context, spec process.Spec) (process.Result, error) {
				run := tc.answers[min(looks, len(tc.answers)-1)]
				looks++
				if run == nil {
					run = matehosttest.Machine(process.InDir{PID: 501, Name: "claude", Dir: k1})
				}
				return run.Run(ctx, spec)
			}}
			before, _ := w.ReadCrewMeta("shop", "k1")
			res := Run(context.Background(), w, d, nil)
			if after, _ := w.ReadCrewMeta("shop", "k1"); res.Err != nil || !maps.Equal(before, after) {
				t.Fatalf("meta = %v, had %v; %v", after, before, res.Err)
			}
			if looks != tc.looks {
				t.Errorf("the process list was read %d times, want %d", looks, tc.looks)
			}
			if len(crews.Starts()) != 0 || len(mates.Launches()) != 1 {
				t.Errorf("%d crews and %d Mates were started; want the Mate alone", len(crews.Starts()), len(mates.Launches()))
			}
			for _, it := range res.Items {
				if it.Crew == "k1" {
					t.Errorf("k1 is an item too: %+v", it)
				}
			}
		})
	}
}

func TestRunTakesTurnsOnTheRecoveryLock(t *testing.T) {
	w := lostWorkspace(t)
	if err := os.RemoveAll(w.WorktreeDir("shop", "k1")); err != nil {
		t.Fatal(err)
	}
	unlock, err := w.LockRecover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	d := deps(t)
	matehosttest.Play(t, w, &d, "shop")
	done := make(chan Result, 1)
	go func() { done <- Run(context.Background(), w, d, nil) }()
	select {
	case <-done:
		t.Fatal("Run finished while another console held the recovery lock")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	select {
	case res := <-done:
		if res.Err != nil {
			t.Fatalf("Run after the lock was released: %v", res.Err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not resume once the lock was released")
	}
}

func TestTwoConsolesRestartEachAgentOnce(t *testing.T) {
	w := lostWorkspace(t)
	d := deps(t)
	mates := matehosttest.Play(t, w, &d, "shop")
	crews := crewtest.Play(t, &d, claude.KindClaude)
	var wg sync.WaitGroup
	results := make([]Result, 2)
	for i := range results {
		wg.Go(func() { results[i] = Run(context.Background(), w, d, nil) })
	}
	wg.Wait()
	// k4 fails every time (no worktree) and is the one thing both attempt;
	// the Mate and k1 must have been started exactly once between them.
	if len(crews.Starts()) != 1 || len(mates.Launches()) != 1 {
		t.Fatalf("%d crews and %d Mates were started; want the Mate and k1 once each", len(crews.Starts()), len(mates.Launches()))
	}
	if len(results[0].Items)+len(results[1].Items) != 3+1 {
		t.Fatalf("items = %d + %d, want the first pass's three and the second's k4 only", len(results[0].Items), len(results[1].Items))
	}
}

// A Mate that an older mate ran in a pane: its pane died with the machine, so
// it comes back in a host with its conversation; one whose agent still runs
// there is left to it, and so is one nobody can tell of. Neither is started
// a second time, and the row says what to do.
func TestRunBringsBackAPaneMateOnlyWhenItsAgentIsGone(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"gone", ""},
		{"still running", "kill 777"},
		{"cannot be told", "--fresh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := crewWorkspace(t, filepath.Join(matehosttest.Dir(t), "ws"))
			old := map[string]string{
				spawn.MetaHarness: "claude", spawn.MetaAgent: "mate-shop", spawn.MetaPane: "w1:p1",
				spawn.MetaSession: "gone", spawn.MetaSessionID: sessionA,
			}
			if err := w.WriteMateMeta("shop", old); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(w.MateDir("shop"), 0o755); err != nil {
				t.Fatal(err)
			}
			d := deps(t)
			hosts := matehosttest.Play(t, w, &d, "shop")
			switch tc.name {
			case "gone":
				d.Processes = matehosttest.Machine()
			case "still running":
				d.Processes = matehosttest.Machine(process.InDir{PID: 777, Name: "claude", Dir: w.MateDir("shop")})
			default:
				d.Processes = &process.FakeRunner{}
			}

			res := Run(context.Background(), w, d, nil)
			if res.Err != nil || len(res.Items) != 1 || res.Items[0].Crew != "" {
				t.Fatalf("result = %+v, want the Mate alone tried", res)
			}
			it := res.Items[0]
			meta, err := w.ReadMateMeta("shop")
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if it.Err != nil || !it.Resumed || it.Warning == "" || len(hosts.Launches()) != 1 || meta[spawn.MetaSessionID] != sessionA {
					t.Fatalf("item = %+v, meta = %v; want the Mate in a host on its session, and a word about its pane", it, meta)
				}
				return
			}
			if it.Err == nil || !strings.Contains(it.Err.Error(), tc.want) || len(hosts.Launches()) != 0 {
				t.Fatalf("item = %+v after %d starts, want it refused with %q", it, len(hosts.Launches()), tc.want)
			}
			if !maps.Equal(meta, old) {
				t.Fatalf("mate.meta = %v, want it as it was", meta)
			}
		})
	}
}
