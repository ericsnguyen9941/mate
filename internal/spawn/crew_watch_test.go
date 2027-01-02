package spawn_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/platform"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/watch"
)

func (d *directCrews) watched(t *testing.T) watch.DirectState {
	t.Helper()
	s, err := spawn.CrewHostWatch(d.w)(context.Background(), "shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCrewHostWatchSaysWhatTheAgentDoes(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	if s := d.watched(t); s.Alive {
		t.Errorf("a crew that never ran = %+v", s)
	}
	d.spawn(t)
	for _, tt := range []struct {
		text   string
		status crewhost.Status
		want   string
	}{
		{"hello", crewhost.StatusIdle, "idle (its last turn ended)"},
		{"background build", crewhost.StatusBackground, "busy (1 background task(s) running)"},
		{"quota please", crewhost.StatusNeeds, "needs (quota: You have hit your limit)"},
		{"work on", crewhost.StatusWorking, "busy (a turn runs)"},
	} {
		crewtest.Say(t, d.dir, tt.text, tt.status)
		s, held := d.watched(t), d.state(t)
		if !s.Alive || s.Health.String() != tt.want || s.Health.Source != "host" || len(s.Refused)+len(s.Notes) != 0 ||
			!s.Since.Equal(held.Since) || !s.LastLineAt.Equal(held.LastLineAt) || s.Since.IsZero() {
			t.Errorf("%s: %+v, want %q", tt.text, s, tt.want)
		}
	}
	d.Kill(d.dir)
	if s := d.watched(t); s.Alive || s.Health != (crewstate.Health{}) {
		t.Errorf("a killed host = %+v", s)
	}
}

func TestCrewHostWatchNamesTheMessagesTheAgentRefused(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	at := time.Date(2026, 12, 30, 10, 0, 1, 0, time.Local)
	serveRefusingHost(t, d.dir, crewhost.RefusedMessage{ID: "m1", Text: "use blue", Why: "not signed\nin", At: at})
	s := d.watched(t)
	if len(s.Refused) != 1 || !strings.HasPrefix(s.Refused[0], `10:00:01 refused by the agent: "use blue" (not signed in)`) {
		t.Errorf("refused = %q", s.Refused)
	}
	if want := []string{"1 message(s) wait for the agent to take them"}; !slices.Equal(s.Notes, want) {
		t.Errorf("notes = %q, want %q", s.Notes, want)
	}
}

// A host that takes the question and says nothing is not dead: it runs and
// gives no answer. It holds nobody for longer than the caller has.
func TestCrewHostWatchGivesUpOnAHostThatHangs(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	if err := os.MkdirAll(d.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(d.dir, crewhost.LockName))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if ok, err := platform.TryLock(lock); !ok || err != nil {
		t.Fatalf("lock = %v, %v", ok, err)
	}
	if _, err := lock.WriteString(`{"pid":` + strconv.Itoa(os.Getpid()) + "}\n"); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", crewhost.SocketPath(d.dir))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if s, err := spawn.CrewHostWatch(d.w)(ctx, "shop", "k3"); err == nil {
		t.Errorf("a host that hangs = %+v, want an error", s)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("it took %s", took)
	}
	if s, err := spawn.CrewHostWatch(d.w)(context.Background(), "shop", "k3"); err == nil || !s.Alive {
		t.Errorf("a host that hangs, given all the time = %+v, %v; want one that runs, and an error", s, err)
	}
}

// The observer over a real host's life: nothing is lost while a relaunch
// has no host running, a host that was killed is, and it is found again.
func TestTheObserverFollowsADirectCrewThroughARelaunch(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	crewtest.AwaitStatus(t, d.dir, crewhost.StatusIdle)
	watcher := watch.New(d.w, watch.Deps{Direct: spawn.CrewHostWatch(d.w)})
	poll := func() {
		t.Helper()
		if err := watcher.Poll(context.Background()); err != nil {
			t.Error(err)
		}
	}
	incidents := func(want ...string) {
		t.Helper()
		entries, _, err := d.w.ReadIncidents("shop", 0)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range entries {
			got = append(got, e.Kind+" "+e.State)
		}
		if !slices.Equal(got, want) {
			t.Errorf("incidents = %q, want %q", got, want)
		}
	}
	poll()
	looks := 0
	d.OnStart(func(string) {
		looks++
		if alive, _ := crewhost.Alive(context.Background(), d.dir); alive {
			t.Error("a host runs before the relaunch started one")
		}
		poll()
	})
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	poll()
	if looks != 1 {
		t.Fatalf("the observer looked %d times in the middle of the relaunch", looks)
	}
	incidents()

	d.OnStart(nil)
	d.Kill(d.dir)
	poll()
	incidents("runtime_lost open")
	if h, ok := watcher.Health("shop", "k3"); !ok || h.AgentPresent {
		t.Errorf("health = %+v (ok=%v)", h, ok)
	}
	entries, _, _ := d.w.ReadIncidents("shop", 0)
	if !strings.Contains(entries[0].Text, "pid "+strconv.Itoa(os.Getpid())) {
		t.Errorf("text = %q", entries[0].Text)
	}
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	poll()
	incidents("runtime_lost open", "runtime_lost resolved")

	if _, err := spawn.HaltCrew(context.Background(), d.w, d.deps, "shop", "k3"); err != nil {
		t.Fatal(err)
	}
	poll()
	incidents("runtime_lost open", "runtime_lost resolved")
}
