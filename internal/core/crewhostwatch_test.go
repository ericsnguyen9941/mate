package core

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/recovery"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

func recordCrewHost(t *testing.T, w *store.Workspace, crew string, pid int, more map[string]string) {
	t.Helper()
	meta := map[string]string{"runner": "direct", spawn.MetaAgent: "crew-" + crew, "pid": strconv.Itoa(pid), spawn.MetaState: spawn.CrewStateSpawned}
	for k, v := range more {
		meta[k] = v
	}
	if err := w.WriteCrewMeta("shop", crew, meta); err != nil {
		t.Fatal(err)
	}
}

// A direct crew's host that goes on dying is started again three times, then
// the captain is told once. A crew that is over or stopped has no host to look
// at.
func TestCrewHostWatchGivesUpAfterTheLimit(t *testing.T) {
	w := shopWorkspace(t)
	recordCrewHost(t, w, "k3", 100, nil)
	recordCrewHost(t, w, "over", 1, map[string]string{spawn.MetaState: spawn.CrewStateFinished})
	recordCrewHost(t, w, "stopped", 1, map[string]string{spawn.MetaAgent: ""})
	f, h := newFakeHosts(t, w)
	h.of = crewHosts{w}
	h.restart = func(_ context.Context, owner, pid string) (recovery.Item, bool) {
		f.restarts = append(f.restarts, owner+" "+pid)
		n, _ := strconv.Atoi(pid)
		recordCrewHost(t, w, "k3", n+1, nil)
		return recovery.Item{Project: "shop", Crew: "k3", Resumed: true}, true
	}
	for range 12 {
		h.check(context.Background())
	}
	if want := []string{"shop/k3 100", "shop/k3 101", "shop/k3 102"}; !slices.Equal(f.restarts, want) {
		t.Fatalf("restarts = %q, want %q", f.restarts, want)
	}
	line := "Crew shop/k3: host died 4 times in 10m; not restarting"
	if len(f.told) != 1 || !strings.HasPrefix(f.told[0], line) || h.read()["shop/k3"] != line {
		t.Errorf("told = %q, notices = %v", f.told, h.read())
	}
	snap := withCrewHostWatch(query.Snapshot{Projects: []query.ProjectNode{{ProjectID: "shop", Crews: []query.CrewNode{{CrewID: "k2"}, {CrewID: "k3"}}}}}, h.read())
	if crews := snap.Projects[0].Crews; crews[0].Error.IsKnown() || crews[1].Error.Value != query.ErrorReason(line) || snap.Runtime.Notice != line {
		t.Errorf("snapshot = %+v", snap)
	}
}

// Each restart costs a turn, so a crew that dies a few minutes after every one
// is given up too, though never often enough for the shorter limit.
func TestCrewHostWatchGivesUpOnASlowLoop(t *testing.T) {
	w := shopWorkspace(t)
	recordCrewHost(t, w, "k3", 100, nil)
	f, h := newFakeHosts(t, w)
	h.of, h.limits = crewHosts{w}, crewHostLimits
	clock := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return clock }
	var log bytes.Buffer
	h.log = &log
	h.restart = func(_ context.Context, owner, pid string) (recovery.Item, bool) {
		f.restarts = append(f.restarts, owner+" "+pid)
		n, _ := strconv.Atoi(pid)
		recordCrewHost(t, w, "k3", n+1, nil)
		return recovery.Item{Project: "shop", Crew: "k3", Resumed: true}, true
	}
	run := func(deaths int, every time.Duration) {
		for range deaths {
			h.check(context.Background())
			h.check(context.Background())
			clock = clock.Add(every)
		}
	}
	run(20, 25*time.Minute)
	if len(f.restarts) != 20 || f.told != nil {
		t.Fatalf("a death every 25 minutes: %d restarts, told %q, want all 20 and nothing told", len(f.restarts), f.told)
	}
	if !strings.Contains(log.String(), "(1 of 3 in 10m)") || strings.Contains(log.String(), "(2 of 3") {
		t.Errorf("log:\n%s", log.String())
	}
	clock, f.restarts = clock.Add(2*time.Hour), nil
	run(360, 4*time.Minute)
	line := "Crew shop/k3: host died 7 times in 120m; not restarting"
	if len(f.restarts) != 6 || len(f.told) != 1 || !strings.HasPrefix(f.told[0], line) || h.read()["shop/k3"] != line {
		t.Errorf("a death every 4 minutes: %d restarts, told %q, notices %v", len(f.restarts), f.told, h.read())
	}
}

// The core starts a killed host again on its session, and touches none that
// it finds alive.
func TestTheCoreRestartsAKilledCrewHostAndLeavesALiveOne(t *testing.T) {
	w, deps, hosts, _ := directCrew(t)
	deps.Runtime, deps.Names = nil, nil // nothing here needs one
	dir := w.CrewDir("shop", "k3")
	crewtest.AwaitStatus(t, dir, crewhost.StatusIdle)
	var asked atomic.Int64
	engine := func() *Engine {
		t.Helper()
		e := New(Options{Workspace: w, Spawn: deps, Harnesses: testHarnesses, Stderr: &bytes.Buffer{}})
		e.crewHosts.every = 10 * time.Millisecond
		alive := e.crewHosts.alive
		e.crewHosts.alive = func(ctx context.Context, owner string) (bool, bool) {
			asked.Add(1)
			return alive(ctx, owner)
		}
		if err := e.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		return e
	}
	agent := func() int {
		s, err := crewhost.Dial(dir).State(context.Background())
		if err != nil {
			return 0
		}
		return s.AgentPID
	}
	first := agent()
	// As a start leaves it that was killed while it waited for the agent.
	meta, err := w.ReadCrewMeta("shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	session, pid := meta[spawn.MetaSessionID], meta["pid"]
	if err := w.UpdateCrewMeta("shop", "k3", map[string]string{spawn.MetaSessionID: "", "pid": ""}); err != nil {
		t.Fatal(err)
	}
	for range 2 { // a core, and the one after it
		asked.Store(0)
		e := engine()
		crewtest.Eventually(t, "the core has looked at the host", func() bool { return asked.Load() >= 3 })
		e.Stop()
	}
	if agent() != first || len(hosts.Starts()) != 1 {
		t.Fatalf("agent pid %d became %d, %d hosts", first, agent(), len(hosts.Starts()))
	}

	if meta, err = w.ReadCrewMeta("shop", "k3"); err != nil || session == "" || meta[spawn.MetaSessionID] != session || meta["pid"] != pid {
		t.Fatalf("meta = %v, %v; want session %s and pid %s", meta, err, session, pid)
	}

	e := engine()
	defer e.Stop()
	hosts.Kill(dir)
	crewtest.Eventually(t, "the crew runs again", func() bool { pid := agent(); return pid != 0 && pid != first })
	crewtest.Eventually(t, "the second agent has said that it runs", func() bool { return len(hosts.Ran()) == 2 })
	ran := hosts.Ran()
	if ran[1] != ran[0]+" resumed" {
		t.Errorf("agents = %q, want the second on the first's session", ran)
	}
}

// A core that stops while it starts a crew again leaves no half of it: no
// host, and a meta by which the next core does the same work.
func TestACoreStoppedInARestartLeavesTheCrewToTheNext(t *testing.T) {
	w, deps, hosts, _ := directCrew(t)
	dir := w.CrewDir("shop", "k3")
	engine := func() *Engine {
		t.Helper()
		e := New(Options{Workspace: w, Spawn: deps, Harnesses: testHarnesses, Stderr: &bytes.Buffer{}})
		e.crewHosts.every = 10 * time.Millisecond
		if err := e.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		return e
	}
	hosts.Kill(dir)
	hosts.Set(crewtest.Deaf)
	e := engine()
	crewtest.Eventually(t, "the restart waits for its agent", func() bool { return len(hosts.Ran()) == 2 })
	e.Stop()
	if alive, asked := crewhost.Alive(context.Background(), dir); alive || !asked {
		t.Fatalf("alive = %v, asked = %v after the core stopped", alive, asked)
	}

	hosts.Unset(crewtest.Deaf)
	e = engine()
	defer e.Stop()
	crewtest.Eventually(t, "the next core brings the crew back", func() bool {
		s, err := crewhost.Dial(dir).State(context.Background())
		return err == nil && s.Briefed
	})
	if ran := hosts.Ran(); len(ran) != 3 || ran[2] != ran[0]+" resumed" {
		t.Errorf("agents = %q, want the third on the first's session", ran)
	}
}

func TestTheCoreStartsACrewWhoseSpawnDiedWithItsHost(t *testing.T) {
	w, deps, hosts, _ := directCrew(t)
	dir := w.CrewDir("shop", "k3")
	if err := w.UpdateCrewMeta("shop", "k3", map[string]string{"pid": ""}); err != nil {
		t.Fatal(err)
	}
	hosts.Kill(dir)
	e := New(Options{Workspace: w, Spawn: deps, Harnesses: testHarnesses, Stderr: &bytes.Buffer{}})
	defer e.Stop()
	e.crewHosts.check(context.Background())
	e.crewHosts.check(context.Background())
	meta, err := w.ReadCrewMeta("shop", "k3")
	if alive, _ := crewhost.Alive(context.Background(), dir); err != nil || !alive || meta["pid"] == "" || len(hosts.Starts()) != 2 {
		t.Fatalf("alive = %v, meta = %v, %v, %d hosts", alive, meta, err, len(hosts.Starts()))
	}
}

// Whoever stops a crew, or starts it again, holds its lock with the host
// gone: that is no death.
func TestCrewHostWatchLeavesACrewThatIsBeingStopped(t *testing.T) {
	w, deps, hosts, _ := directCrew(t)
	e := New(Options{Workspace: w, Spawn: deps, Harnesses: testHarnesses, Stderr: &bytes.Buffer{}})
	defer e.Stop()
	unlock, err := w.LockCrewStop(context.Background(), "shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	hosts.Kill(w.CrewDir("shop", "k3"))
	for range 4 {
		e.crewHosts.check(context.Background())
	}
	if len(hosts.Starts()) != 1 {
		t.Fatalf("%d hosts were started", len(hosts.Starts()))
	}
	unlock()
	e.crewHosts.check(context.Background())
	e.crewHosts.check(context.Background())
	if len(hosts.Starts()) != 2 {
		t.Fatalf("%d hosts were started, want the dead one started again", len(hosts.Starts()))
	}
}

// leaveInPane makes crew k3, whose host died, one that an older mate ran in a
// Herdr pane, and returns its worktree as the process list names it.
func leaveInPane(t *testing.T, w *store.Workspace, hosts *crewtest.Hosts) string {
	t.Helper()
	hosts.Kill(w.CrewDir("shop", "k3"))
	meta, err := w.ReadCrewMeta("shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{store.MetaCrewRunner, store.MetaCrewPID, store.MetaCrewSocket} {
		delete(meta, key)
	}
	meta[spawn.MetaPane] = "w1:p1"
	if err := w.WriteCrewMeta("shop", "k3", meta); err != nil {
		t.Fatal(err)
	}
	tree, err := filepath.EvalSymlinks(w.WorktreeDir("shop", "k3"))
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// A crew left in a pane is started in a host once the core found, at two
// looks, that nothing works in its worktree; never beside its agent, and never
// after ending one. The watch reads the process list once a minute at most, and
// snapshots do not read it each time.
func TestTheCoreStartsAPaneCrewOnceItsAgentEnded(t *testing.T) {
	w, deps, hosts, _ := directCrew(t)
	tree := leaveInPane(t, w, hosts)
	run := matehosttest.Machine(process.InDir{PID: 501, Name: "claude", Dir: tree})
	deps.Runtime, deps.Names, deps.Processes = nil, nil, run
	e := New(Options{Workspace: w, Spawn: deps, Harnesses: testHarnesses, Stderr: &bytes.Buffer{}})
	defer e.Stop()
	clock := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	e.crewHosts.now = func() time.Time { return clock }
	ctx := context.Background()
	check := func(step time.Duration, times int) {
		t.Helper()
		for range times {
			e.crewHosts.check(ctx)
			clock = clock.Add(step)
		}
	}
	check(5*time.Second, 24) // two minutes of looks
	if len(run.Calls) != 2 || len(hosts.Starts()) != 1 {
		t.Fatalf("%d readings of the process list, %d hosts; want one a minute and none started", len(run.Calls), len(hosts.Starts()))
	}
	for range 5 {
		if snap, err := e.FreshSnapshot(ctx); err != nil || len(snap.Projects) != 1 {
			t.Fatalf("snapshot = %+v, %v", snap, err)
		}
	}
	// One is what the Crew's row may take for its own words.
	if len(run.Calls) > 3 {
		t.Fatalf("five snapshots read the process list %d times", len(run.Calls)-2)
	}

	nobody := &process.FakeRunner{}
	run.Handler = nobody.Run // which says nothing of anybody
	run.Default = process.Result{}
	check(time.Minute, 3)
	if len(hosts.Starts()) != 1 {
		t.Fatal("a host was started though nobody could tell")
	}

	run.Handler, run.Default = nil, matehosttest.Machine().Default
	check(time.Minute, 1)
	if len(hosts.Starts()) != 1 {
		t.Fatal("a host was started after one look")
	}
	check(time.Minute, 1)
	meta, err := w.ReadCrewMeta("shop", "k3")
	if err != nil || !store.CrewDirect(meta) || len(hosts.Starts()) != 2 {
		t.Fatalf("meta = %v, %v; %d hosts", meta, err, len(hosts.Starts()))
	}
	if ran := hosts.Ran(); len(ran) != 2 || ran[1] != ran[0]+" resumed" {
		t.Errorf("agents = %q, want the second on the first's session", ran)
	}
	if notices := e.crewHosts.read(); len(notices) != 0 {
		t.Errorf("notices = %v", notices)
	}
}
