package crewhost

import (
	"os"
	"slices"
	"testing"
	"time"
)

func TestFamilyIsWhatRunsBelowAndBesideTheKnown(t *testing.T) {
	t.Parallel()
	then := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	self := os.Getpid()
	at := func(pid, ppid, pgid int) proc { return proc{PID: pid, PPID: ppid, PGID: pgid, Started: then} }
	const base = 1 << 22 // above any real pid, this process's own too
	agent, shell := base+100, base+200
	all := procs{}
	for _, p := range []proc{
		at(1, 0, 1), at(self, 1, self),
		at(agent, self, agent), at(agent+1, agent, agent), // the agent and a child in its group
		at(shell, agent, shell), at(shell+1, shell, shell), // a shell in a group of its own
		at(shell+2, 1, shell),    // its command, left to init
		at(base+300, 1, 300),     // a stranger
		at(base+400, self, self), // another child of the host
	} {
		all[p.PID] = p
	}
	pidsOf := func(known ...proc) (out []int) {
		for _, p := range all.family(known) {
			out = append(out, p.PID)
		}
		return out
	}
	if got, want := pidsOf(at(agent, 0, 0)), []int{agent, agent + 1, shell, shell + 1, shell + 2}; !slices.Equal(got, want) {
		t.Errorf("family of the agent = %v, want %v", got, want)
	}
	// Known by an earlier look, the agent gone.
	if got, want := pidsOf(at(shell+1, 0, 0)), []int{shell, shell + 1, shell + 2}; !slices.Equal(got, want) {
		t.Errorf("family of a command = %v, want %v", got, want)
	}
	other := at(agent, 0, 0)
	other.Started = then.Add(-time.Minute)
	if got := pidsOf(other, at(base+999, 0, 0)); got != nil {
		t.Errorf("family of a pid that started at another time = %v, want none", got)
	}
	// This process may run below the agent: `mate crew stop` typed by it.
	if got := pidsOf(all[self]); got != nil {
		t.Errorf("family of this process = %v", got)
	}
	if got := all.orphans(agent); got != nil {
		t.Errorf("orphans of a leader that runs = %v", got)
	}
	delete(all, shell)
	if got := all.orphans(shell); len(got) != 2 {
		t.Errorf("orphans = %v, want the two the shell left", got)
	}
}

// The start is the same whatever the language and the time zone of whoever
// asks: the next host may be started from another shell.
func TestAStartDoesNotDependOnTheReader(t *testing.T) {
	t.Setenv("TZ", "Asia/Ho_Chi_Minh")
	t.Setenv("LC_ALL", "vi_VN.UTF-8")
	a, err := thisProc()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TZ", "America/New_York")
	b, err := thisProc()
	if err != nil {
		t.Fatal(err)
	}
	if !a.Started.Equal(b.Started) || time.Since(a.Started) < 0 || time.Since(a.Started) > time.Hour {
		t.Errorf("this process started at %v and %v", a.Started, b.Started)
	}
}

func TestAFailedLookIsNotAnEmptyOne(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := os.WriteFile(os.Getenv("PATH")+"/ps", []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := listProcs(); err == nil {
		t.Errorf("listProcs = %v with a ps that prints nothing", got)
	}
}

// Where the system says which boot and tick a process started at, a clock
// that stepped since the last look does not make it another one.
func TestAStartOutlivesAStepOfTheClock(t *testing.T) {
	t.Parallel()
	then := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	all := procs{7: {PID: 7, Started: then.Add(time.Hour), Start: "boot/42"}}
	for name, tc := range map[string]struct {
		known proc
		want  bool
	}{
		"the same, by a clock an hour behind": {proc{PID: 7, Started: then, Start: "boot/42"}, true},
		"another in the same second":          {proc{PID: 7, Started: then.Add(time.Hour), Start: "boot/43"}, false},
		"known by the clock alone":            {proc{PID: 7, Started: then.Add(time.Hour)}, true},
	} {
		if got := all.runs(tc.known); got != tc.want {
			t.Errorf("%s: runs = %v, want %v", name, got, tc.want)
		}
	}
}

func TestKeptIsWithoutWhatTheAgentLetGo(t *testing.T) {
	t.Parallel()
	then := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	at := func(pid, ppid, pgid int) proc { return proc{PID: pid, PPID: ppid, PGID: pgid, Started: then} }
	agent := at(100, 2, 100)
	noted := []proc{
		at(200, 100, 200), // a command of the agent, in a group of its own
		at(201, 200, 200), // what that runs
		at(300, 100, 300), // a launcher that ends
		at(301, 300, 301), // the daemon it started
		at(302, 301, 302), // and what the daemon runs
		at(303, 300, 300), // what it left in its own group
		at(304, 302, 301), // whose own starter ends, in the daemon's group
		at(400, 100, 400),
	}
	now := procs{}
	for _, p := range []proc{
		at(200, 1, 200), at(201, 200, 200), at(301, 1, 301), at(302, 301, 302), at(303, 1, 300), at(304, 1, 301),
	} {
		now[p.PID] = p
	}
	var got []int
	for _, p := range now.kept(agent, noted) {
		got = append(got, p.PID)
	}
	if want := []int{200, 201, 300, 303, 400}; !slices.Equal(got, want) {
		t.Errorf("kept = %v, want %v", got, want)
	}
}

// Where the program mate starts is a wrapper, the agent proper is its child in
// its group, and that one's commands are the agent's own.
func TestKeptHasTheCommandsOfAWrappedAgent(t *testing.T) {
	t.Parallel()
	then := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	at := func(pid, ppid, pgid int) proc { return proc{PID: pid, PPID: ppid, PGID: pgid, Started: then} }
	noted := []proc{at(101, 100, 100), at(102, 101, 100), at(200, 102, 200), at(300, 200, 300)}
	now := procs{200: at(200, 1, 200), 300: at(300, 200, 300)}
	if got := pids(now.family(now.kept(at(100, 2, 100), noted))); got != "pid 200, 300" {
		t.Errorf("kept = %v, want the command and what it runs", got)
	}
}
