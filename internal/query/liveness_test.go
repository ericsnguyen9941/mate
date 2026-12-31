package query

import (
	"context"
	"strings"
	"testing"
)

func crewByID(p ProjectNode, id string) CrewNode {
	for _, c := range p.Crews {
		if c.CrewID == id {
			return c
		}
	}
	return CrewNode{}
}

func TestLoadLiveDeliberateStopStaysCreated(t *testing.T) {
	ws := newWorkspace(t, "shop")
	// A stop removes what named the agent: nothing recorded, nothing to
	// reconcile.
	if err := ws.WriteMateMeta("shop", map[string]string{"harness": "claude", "mode": "headless", "session_id": "s-1", "stopped_at": "2026-12-31T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	snap, err := LoadLive(context.Background(), ws, testHarnesses, nil, Liveness{Hosts: map[string]bool{"shop": false}})
	if err != nil {
		t.Fatal(err)
	}
	if got := snap.Projects[0].Mate.Designated.Value.Status; got != MateCreated {
		t.Fatalf("mate status = %q, want created: a deliberate stop is not a lost host", got)
	}
}

// A crew that an older mate left in a pane keeps its recorded binding, which
// says what it is worth: whether its agent runs costs a look at the machine's
// processes, and no load takes one.
func TestLoadLiveACrewLeftInAPaneKeepsItsRecord(t *testing.T) {
	ws := newWorkspace(t, "shop")
	if err := ws.WriteCrewMeta("shop", "k1", map[string]string{
		"task": "ship", "agent": "crew-k1", "pane": "w1:p1", "tab": "w1:t1", "session": "fm-x", "state": "spawned"}); err != nil {
		t.Fatal(err)
	}
	for name, live := range map[string]Liveness{"nobody asked": {}, "a dead host of its name": {CrewHosts: map[CrewKey]bool{{Project: "shop", Crew: "k1"}: false}}} {
		snap, err := LoadLive(context.Background(), ws, testHarnesses, nil, live)
		if err != nil {
			t.Fatal(err)
		}
		c := crewByID(snap.Projects[0], "k1")
		if b := c.Binding; b.State != Known || b.Value.Runtime != PaneRuntime || b.Value.Pane != "w1:p1" || !strings.Contains(b.Reason, "in a Herdr pane; this does not prove the agent is alive") {
			t.Errorf("%s: binding = %+v", name, b)
		}
	}
}

// A Mate that an older mate ran in a pane is not one this mate can reach,
// whatever its host is said to answer: it reads as stopped, so `s` brings it
// back, and its row says why.
func TestLoadLiveAMateLeftInAPaneIsStopped(t *testing.T) {
	ws := newWorkspace(t, "shop")
	if err := ws.WriteMateMeta("shop", map[string]string{"harness": "claude", "agent": "mate-shop", "pane": "w1:p1", "session": "fm-x"}); err != nil {
		t.Fatal(err)
	}
	for name, live := range map[string]Liveness{
		"a host answers": {Hosts: map[string]bool{"shop": true}},
		"not asked":      {},
	} {
		snap, err := LoadLive(context.Background(), ws, testHarnesses, nil, live)
		if err != nil {
			t.Fatal(err)
		}
		m := snap.Projects[0].Mate
		if m.Designated.Value.Status != MateStopped || m.Binding.State != Absent || !strings.Contains(m.Binding.Reason, "in a Herdr pane (w1:p1)") {
			t.Errorf("%s: status = %q, binding = %+v", name, m.Designated.Value.Status, m.Binding)
		}
		if !findAction(t, m.Actions, "resume").Available || findAction(t, m.Actions, "stop").Available {
			t.Errorf("%s: actions = %+v, want resume and no stop", name, m.Actions)
		}
	}
}

// A Mate's host (CON-225) says on its socket whether the Mate runs.
func TestLoadLiveDetachedHostAnswersForItsMate(t *testing.T) {
	ws := newWorkspace(t, "shop")
	if err := ws.WriteMateMeta("shop", map[string]string{
		"harness": "claude", "agent": "mate-shop", "mode": "headless", "pid": "4242", "socket": "/x/host.sock", "session": "fm-x"}); err != nil {
		t.Fatal(err)
	}
	load := func(live Liveness) MateNode {
		t.Helper()
		snap, err := LoadLive(context.Background(), ws, testHarnesses, nil, live)
		if err != nil {
			t.Fatal(err)
		}
		return snap.Projects[0].Mate
	}
	for name, tc := range map[string]struct {
		live   Liveness
		status MateStatus
		bound  bool
	}{
		"host answers":   {Liveness{Hosts: map[string]bool{"shop": true}}, MateRunning, true},
		"host gone":      {Liveness{Hosts: map[string]bool{"shop": false}}, MateStopped, false},
		"host not asked": {Liveness{Hosts: map[string]bool{"blog": false}}, MateRunning, true},
		"nothing asked":  {Liveness{}, MateRunning, true},
	} {
		m := load(tc.live)
		if got := m.Designated.Value.Status; got != tc.status {
			t.Errorf("%s: status = %q, want %q", name, got, tc.status)
		}
		if bound := m.Binding.State == Known && m.Binding.Value.Status == BindingActive; bound != tc.bound {
			t.Errorf("%s: binding = %+v, want active %v", name, m.Binding, tc.bound)
		}
		if tc.bound && (m.Binding.Value.Runtime != "host" || m.Binding.Value.Pane != "") {
			t.Errorf("%s: binding = %+v, want the host's, with no pane", name, m.Binding.Value)
		}
		if got := findAction(t, m.Actions, "stop").Available; got != tc.bound {
			t.Errorf("%s: stop available = %v, want %v", name, got, tc.bound)
		}
		if got := findAction(t, m.Actions, "resume").Available; got != !tc.bound {
			t.Errorf("%s: resume available = %v, want %v", name, got, !tc.bound)
		}
		if findAction(t, m.Actions, "start").Available {
			t.Errorf("%s: start is offered for a recorded Mate", name)
		}
	}
}

func TestMateGone(t *testing.T) {
	pane := map[string]string{"agent": "mate-shop", "pane": "w1:p1"}
	// A host that an older mate started in a pane answers like any other.
	hostInPane := map[string]string{"agent": "mate-shop", "pane": "w1:p1", "mode": "headless"}
	host := map[string]string{"agent": "mate-shop", "mode": "headless", "pid": "1"}
	stopped := map[string]string{"mode": "headless"}
	for name, tc := range map[string]struct {
		live Liveness
		meta map[string]string
		want bool
	}{
		"pane":              {Liveness{Hosts: map[string]bool{"shop": true}}, pane, true},
		"pane unasked":      {Liveness{}, pane, true},
		"host in a pane":    {Liveness{Hosts: map[string]bool{"shop": true}}, hostInPane, false},
		"it does not say":   {Liveness{Hosts: map[string]bool{"shop": false}}, hostInPane, true},
		"host answers":      {Liveness{Hosts: map[string]bool{"shop": true}}, host, false},
		"host silent":       {Liveness{Hosts: map[string]bool{"shop": false}}, host, true},
		"host unasked":      {Liveness{}, host, false},
		"stopped, recorded": {Liveness{Hosts: map[string]bool{"shop": false}}, stopped, false},
	} {
		if got := tc.live.MateGone("shop", tc.meta); got != tc.want {
			t.Errorf("%s: gone = %v, want %v", name, got, tc.want)
		}
	}
}

// A crew is its host's to answer for.
func TestLoadLiveItsHostAnswersForADirectCrew(t *testing.T) {
	ws := newWorkspace(t, "shop")
	write := func(meta map[string]string) {
		t.Helper()
		if err := ws.WriteCrewMeta("shop", "k1", meta); err != nil {
			t.Fatal(err)
		}
	}
	load := func(live Liveness) CrewNode {
		t.Helper()
		snap, err := LoadLive(context.Background(), ws, testHarnesses, nil, live)
		if err != nil {
			t.Fatal(err)
		}
		return crewByID(snap.Projects[0], "k1")
	}
	says := func(alive bool) Liveness {
		return Liveness{CrewHosts: map[CrewKey]bool{{Project: "shop", Crew: "k1"}: alive}}
	}
	write(map[string]string{"runner": "direct", "agent": "crew-k1", "pid": "4242", "state": "spawned"})
	for name, live := range map[string]Liveness{"alive": says(true), "nobody asked": {}} {
		c := load(live)
		if c.Binding.State != Known || c.Binding.Value.Status != BindingActive || c.Binding.Value.Runtime != "host" || c.Binding.Value.Pane != "" {
			t.Errorf("%s: binding = %+v", name, c.Binding)
		}
		if got := findAction(t, c.Actions, "stop"); !got.Available {
			t.Errorf("%s: stop = %+v", name, got)
		}
	}
	if c := load(says(false)); c.Binding.State != Absent || !strings.Contains(c.Binding.Reason, "pid 4242") {
		t.Errorf("dead: binding = %+v", c.Binding)
	}
	write(map[string]string{"runner": "direct", "state": "spawned"})
	if c := load(says(true)); c.Binding.State != Absent || !strings.Contains(c.Binding.Reason, "stopped") {
		t.Errorf("stopped: binding = %+v", c.Binding)
	}
}
