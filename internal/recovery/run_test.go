package recovery

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/gitx"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

const sessionA = "11111111-2222-3333-4444-555555555555"

// herdrDown is a Fake whose server is gone until EnsureSession brings it back,
// and which notes what was true when each call arrived.
type herdrDown struct {
	*runtime.Fake
	mu     sync.Mutex
	order  []string
	onCall func(op string)
}

func (h *herdrDown) note(op string) {
	h.mu.Lock()
	h.order = append(h.order, op)
	h.mu.Unlock()
	if h.onCall != nil {
		h.onCall(op)
	}
}

func (h *herdrDown) EnsureSession(ctx context.Context, spec runtime.SessionSpec) (runtime.SessionHandle, error) {
	h.note("EnsureSession")
	h.Fake.SessionNotRunning = false
	return h.Fake.EnsureSession(ctx, spec)
}

func (h *herdrDown) StartAgent(ctx context.Context, spec runtime.AgentStartSpec) (runtime.AgentHandle, error) {
	h.note("StartAgent")
	return h.Fake.StartAgent(ctx, spec)
}

func deps(t *testing.T, rt runtime.Adapter, names runtime.LiveNameRegistry) spawn.Deps {
	t.Helper()
	return spawn.Deps{
		Harnesses:            catalog.Default(),
		Runtime:              rt,
		Names:                names,
		ConfigHome:           t.TempDir(),
		Binary:               filepath.Join(t.TempDir(), "mate"),
		ReadinessTimeout:     time.Second,
		StartupPromptTimeout: 50 * time.Millisecond,
		StartTimeout:         10 * time.Second,
		Sleep:                func(context.Context, time.Duration) error { return nil },
		Now:                  func() time.Time { return time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC) },
		NewSessionID:         func() string { return "99999999-8888-7777-6666-555555555555" },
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
// still names a host that is dead, and four crews' panes that no longer
// exist. k1 is the one that was
// working; k2 is over; k3 was stopped on purpose (no pane); k4 never had a
// worktree to go back to.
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
	write("k4", map[string]string{"task": "no tree", "state": "spawned", "agent": "crew-k4", "pane": "w1:p4", "repo": "shop"})
	return w
}

func TestRunRestartsWhatTheMachineLostAndLeavesTheRest(t *testing.T) {
	w, _ := moved(t, lostWorkspace(t))
	fake := runtime.NewFake()
	fake.SessionNotRunning = true
	rt := &herdrDown{Fake: fake}
	attachedAtEnsure := false
	rt.onCall = func(op string) {
		if op == "EnsureSession" {
			attachedAtEnsure, _ = gitx.New().WorktreeAttached(context.Background(), w.WorktreeDir("shop", "k1"))
		}
	}
	d := deps(t, rt, fake.Names)
	hosts := matehosttest.Play(t, w, &d, "shop")
	var seen []Progress
	res := Run(context.Background(), w, d, func(p Progress) { seen = append(seen, p) })

	if res.Err != nil {
		t.Fatalf("Run: %v", res.Err)
	}
	if !attachedAtEnsure {
		t.Fatal("the worktree was still detached when Herdr was started: the links must be repaired first")
	}
	if len(rt.order) == 0 || rt.order[0] != "EnsureSession" {
		t.Fatalf("calls = %v, want the server started before any agent", rt.order)
	}
	var names []string
	for _, it := range res.Items {
		names = append(names, it.Name())
	}
	if got := strings.Join(names, ","); got != "mate shop,crew shop/k1,crew shop/k4" {
		t.Fatalf("restarted = %s, want the Mate and the two crews with a pane (k2 is over, k3 stopped on purpose)", got)
	}
	for _, it := range res.Items[:2] {
		if it.Err != nil || !it.Resumed {
			t.Fatalf("%s = err %v resumed %v, want it back with its conversation", it.Name(), it.Err, it.Resumed)
		}
	}
	if k4 := res.Items[2]; k4.Err == nil || !strings.Contains(k4.Err.Error(), "worktree") {
		t.Fatalf("k4 = %+v, want the missing worktree named; it must not stop the others", k4)
	}
	for id, pane := range map[string]string{"k2": "w1:p3", "k3": ""} {
		meta, _ := w.ReadCrewMeta("shop", id)
		if meta[spawn.MetaPane] != pane {
			t.Fatalf("crew %s was touched: %v", id, meta)
		}
	}
	if len(seen) == 0 || seen[len(seen)-1] != (Progress{Done: 3, Total: 3}) {
		t.Fatalf("progress = %v, want it to end at 3 of 3", seen)
	}
	mate, _ := w.ReadMateMeta("shop")
	if len(hosts.Launches()) != 1 || mate[spawn.MetaPID] == "4242" || mate[spawn.MetaResumed] != "true" {
		t.Fatalf("mate meta = %v after %d starts, want one new host and its session resumed", mate, len(hosts.Launches()))
	}
}

func TestRunStartsNothingForAWorkspaceWithNothingLost(t *testing.T) {
	w := crewWorkspace(t, filepath.Join(t.TempDir(), "ws"))
	// Both stopped on purpose: neither meta names an agent.
	if err := w.WriteMateMeta("shop", map[string]string{spawn.MetaHarness: "claude", spawn.MetaSessionID: sessionA}); err != nil {
		t.Fatal(err)
	}
	fake := runtime.NewFake()
	fake.SessionNotRunning = true
	rt := &herdrDown{Fake: fake}
	res := Run(context.Background(), w, deps(t, rt, fake.Names), nil)
	if !res.Idle() {
		t.Fatalf("result = %+v, want a pass with nothing to do", res)
	}
	if len(rt.order) != 0 {
		t.Fatalf("calls = %v; a workspace with nothing lost must not start a Herdr server", rt.order)
	}
}

func TestRunLeavesLiveAgentsAlone(t *testing.T) {
	w := lostWorkspace(t)
	fake := runtime.NewFake()
	rt := &herdrDown{Fake: fake}
	session, err := fake.EnsureSession(context.Background(), runtime.SessionSpec{
		WorkspaceID: runtime.WorkspaceID(store.SessionName(w.Root())), Name: w.Session(), ConfigHome: t.TempDir(), Names: fake.Names})
	if err != nil {
		t.Fatal(err)
	}
	host := matehosttest.Start(t, w.MateDir("shop"))
	for name, pane := range map[string]string{"crew-k1": "w1:p2", "crew-k4": "w1:p4"} {
		fake.PutAgent(runtime.AgentHandle{Session: session, Name: name, Tab: runtime.TabHandle{Session: session, PaneID: pane}}, runtime.AgentIdle)
	}
	res := Run(context.Background(), w, deps(t, rt, fake.Names), nil)
	if !res.Idle() || len(rt.order) != 0 {
		t.Fatalf("result = %+v calls = %v, want nothing touched when every agent is alive", res, rt.order)
	}
	if ops := host.Ops(); slices.Contains(ops, matehost.OpStop) || slices.Contains(ops, matehost.OpDeliver) {
		t.Fatalf("the live Mate was sent %v", ops)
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
	fake := runtime.NewFake()
	fake.SessionNotRunning = true
	rt := &herdrDown{Fake: fake}
	d := deps(t, rt, fake.Names)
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
	fake := runtime.NewFake()
	fake.SessionNotRunning = true
	rt := &herdrDown{Fake: fake}
	d := deps(t, rt, fake.Names)
	hosts := matehosttest.Play(t, w, &d, "shop")
	var wg sync.WaitGroup
	results := make([]Result, 2)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = Run(context.Background(), w, d, nil)
		}()
	}
	wg.Wait()
	// k4 fails every time (no worktree) and is the one thing both attempt;
	// the Mate and k1 must have been started exactly once between them.
	starts := 0
	for _, op := range rt.order {
		if op == "StartAgent" {
			starts++
		}
	}
	if starts != 1 || len(hosts.Launches()) != 1 {
		t.Fatalf("StartAgent calls = %d (%v), hosts started %d; want the Mate and k1 once each", starts, rt.order, len(hosts.Launches()))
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
			fake := runtime.NewFake()
			d := deps(t, fake, fake.Names)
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
