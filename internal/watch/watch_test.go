package watch_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/send"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/watch"
)

// What the observer does whatever a crew's host says: which crews it watches,
// what it writes and never writes, and how it runs. The rules that open and
// resolve `stale` and `runtime_lost` are in direct_test.go.

// ---------- incidents ----------

// An incident left open on a crew that has since closed is resolved: the
// crew is not coming back to clear it, and a log full of open incidents on
// closed crews is noise the next reader has to rule out one by one.
func TestWatchResolvesTheIncidentsOfAClosedCrew(t *testing.T) {
	f := newFixture(t)
	f.poll()
	f.crewDies("k3")
	f.clock.advance(5 * time.Second)
	f.poll()
	f.assertIncidents("k3 runtime_lost open")

	f.writeMeta("k3", map[string]string{"harness": "codex", "state": "failed", "stopped_at": "2026-09-18T11:00:10Z"})
	f.clock.advance(5 * time.Second)
	f.poll()
	f.assertIncidents("k3 runtime_lost open", "k3 runtime_lost resolved")
	if text := f.incidents()[1].Text; !strings.Contains(text, "closed") {
		t.Fatalf("resolve text = %q, want it to say the crew was closed", text)
	}

	f.clock.advance(5 * time.Second)
	f.poll()
	f.assertIncidents("k3 runtime_lost open", "k3 runtime_lost resolved")
}

// The host dies while stale is open: a second finding, not a replacement, and
// resolving one does not resolve the other.
func TestWatchKeepsTheTwoKindsApart(t *testing.T) {
	f := newFixture(t)
	f.appendStatus("k3", "working: reading the tests")
	f.poll()
	f.clock.advance(4 * time.Minute)
	f.poll()
	f.assertIncidents("k3 stale open")

	f.crewDies("k3")
	f.clock.advance(5 * time.Second)
	f.poll()
	f.assertIncidents("k3 stale open", "k3 runtime_lost open")

	f.crewIs("k3", crewstate.HealthNeeds, "sign-in")
	f.clock.advance(5 * time.Second)
	f.poll()
	f.assertIncidents("k3 stale open", "k3 runtime_lost open", "k3 runtime_lost resolved", "k3 stale resolved")
}

func TestWatchConcludesNothingForACrewWithNoAgentRecorded(t *testing.T) {
	f := newFixture(t)
	// A crew whose spawn never got as far as an agent: mvp.md says that is
	// `state=failed` written by spawn, not an incident opened by the
	// observer.
	f.writeMeta("k3", map[string]string{"harness": "codex", "state": "spawned"})
	f.poll()
	f.clock.advance(10 * time.Minute)
	f.poll()
	f.assertIncidents()
	if _, ok := f.health("k3"); ok {
		t.Fatal("health was recorded for a crew the observer could not look at")
	}
}

func TestWatchNeverWritesToTheStatusFile(t *testing.T) {
	f := newFixture(t)
	f.appendStatus("k3", "working: reading the tests")
	before, err := os.ReadFile(f.ws.CrewStatus("shop", "k3"))
	if err != nil {
		t.Fatal(err)
	}

	f.poll()
	f.clock.advance(4 * time.Minute)
	f.poll()
	f.crewDies("k3")
	f.clock.advance(5 * time.Second)
	f.poll()

	after, err := os.ReadFile(f.ws.CrewStatus("shop", "k3"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("the observer wrote to the status file:\nbefore %q\nafter  %q", before, after)
	}
	if len(f.incidents()) == 0 {
		t.Fatal("the round found nothing at all; this test would pass vacuously")
	}
}

// ---------- a crew an older mate left in a Herdr pane ----------

// recordPaneCrew writes the meta such a crew has. Asking its host fails the
// test: it has none.
func (f *fixture) recordPaneCrew(crew string) {
	f.t.Helper()
	meta := map[string]string{"harness": "codex", "agent": "crew-" + crew, "session": "mate-lab",
		"tab": "tab-" + crew, "pane": "pane-" + crew, "state": "spawned"}
	if !store.CrewInPane(meta) {
		f.t.Fatalf("%v is no crew in a pane", meta)
	}
	f.writeMeta(crew, meta)
	f.host(crew, func(context.Context) (watch.DirectState, error) {
		f.t.Errorf("the host of %s was asked", crew)
		return watch.DirectState{}, nil
	})
}

// Nobody can tell its silence from work, so nothing is opened for it and it
// has no health; what it writes, and its close, still resolve what an older
// mate opened.
func TestWatchReadsOnlyTheFilesOfACrewLeftInAPane(t *testing.T) {
	f := newFixture(t)
	f.appendStatus("k3", "wait-mate: done")
	f.recordPaneCrew("p1")
	f.appendStatus("p1", "working: reading the tests")
	for _, kind := range []string{"stale", "runtime_lost"} {
		if err := f.ws.AppendIncident("shop", store.IncidentEntry{Time: f.clock.Now(), Crew: "p1", Kind: kind,
			State: store.IncidentOpen, Text: "by an older mate"}); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		f.poll()
		f.clock.advance(time.Hour)
	}
	f.assertIncidents("p1 stale open", "p1 runtime_lost open")
	if h, ok := f.health("p1"); ok {
		t.Errorf("health = %+v, want none", h)
	}

	f.appendStatus("p1", "working: still here")
	f.poll()
	f.assertIncidents("p1 stale open", "p1 runtime_lost open", "p1 stale resolved")
	for range 3 {
		f.clock.advance(time.Hour)
		f.poll()
	}
	f.assertIncidents("p1 stale open", "p1 runtime_lost open", "p1 stale resolved")

	f.writeMeta("p1", map[string]string{"harness": "codex", "state": "finished", "stopped_at": "2026-09-18T11:00:10Z"})
	f.poll()
	f.assertIncidents("p1 stale open", "p1 runtime_lost open", "p1 stale resolved", "p1 runtime_lost resolved")
}

// ---------- which crews are watched ----------

func TestWatchIgnoresClosedCrews(t *testing.T) {
	for name, meta := range map[string]map[string]string{
		"stopped_at": {"harness": "codex", "agent": "crew-k3", "pane": "pane-k3", "stopped_at": "2026-09-18T11:00:00Z"},
		"finished":   directMeta("k3", map[string]string{"state": "finished"}),
		"failed":     directMeta("k3", map[string]string{"state": "failed"}),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.writeMeta("k3", meta)
			f.crewDies("k3")

			f.poll()
			f.clock.advance(10 * time.Minute)
			f.poll()
			f.assertIncidents()
			if _, ok := f.health("k3"); ok {
				t.Fatal("a closed crew still has health")
			}
		})
	}
}

func TestWatchForgetsACrewOnceItIsClosed(t *testing.T) {
	f := newFixture(t)
	f.poll()
	if _, ok := f.health("k3"); !ok {
		t.Fatal("the open crew has no health after a poll")
	}

	f.writeMeta("k3", directMeta("k3", map[string]string{"state": "finished"}))
	f.clock.advance(5 * time.Second)
	f.poll()
	if _, ok := f.health("k3"); ok {
		t.Fatal("a closed crew keeps its health; the console would keep drawing it")
	}
}

// ---------- health ----------

func TestWatchSnapshotIsACopy(t *testing.T) {
	f := newFixture(t)
	f.poll()
	snap := f.w.Snapshot()
	if len(snap) != 1 {
		t.Fatalf("snapshot = %+v, want one crew", snap)
	}
	delete(snap, watch.CrewRef{Project: "shop", Crew: "k3"})
	if _, ok := f.health("k3"); !ok {
		t.Fatal("deleting from a snapshot changed the watcher's own map")
	}
}

func TestWatchWatchesEveryProject(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.ws.Root()+"/blog/blog", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.ws.AddProject("blog", store.ProjectConfig{Repos: []store.RepoConfig{{Path: "blog/blog"}}}); err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	if err := f.ws.WriteCrewMeta("blog", "k9", directMeta("k9", nil)); err != nil {
		t.Fatal(err)
	}
	f.crewIs("k9", crewstate.HealthIdle, "its last turn ended")

	f.poll()
	if _, ok := f.w.Health("blog", "k9"); !ok {
		t.Fatal("a project registered after New is not watched")
	}
}

// A working agent writes lines all the time, so QuietFor stays near zero:
// ComposerFor is how long it has been busy, and starts again when it is not.
func TestPollCountsHowLongTheComposerHasBeenBusy(t *testing.T) {
	f := newFixture(t)
	f.poll()
	f.clock.advance(5 * time.Second)
	f.crewIs("k3", crewstate.HealthBusy, "a turn runs")
	f.poll()
	f.clock.advance(5 * time.Second)
	f.crewIs("k3", crewstate.HealthBusy, "a turn runs")
	f.poll()
	h, ok := f.health("k3")
	if !ok || h.Composer != send.StateBusy || h.QuietFor != 0 || h.ComposerFor != 5*time.Second {
		t.Fatalf("health = %+v (%v), want busy for 5s and quiet for none", h, ok)
	}
	f.clock.advance(5 * time.Second)
	f.crewIs("k3", crewstate.HealthIdle, "its last turn ended")
	f.poll()
	if h, _ := f.health("k3"); h.Composer != send.StateEmpty || h.ComposerFor != 0 {
		t.Fatalf("after going idle: %+v, want ComposerFor reset", h)
	}
}

// ---------- the polling goroutine ----------

// stepSleeper hands the run loop back one round at a time: Sleep releases a
// waiting test and then blocks until the test asks for the next round, so
// the test never sleeps for real and never races the loop.
type stepSleeper struct {
	rounds chan struct{}
	resume chan struct{}
}

func newStepSleeper() *stepSleeper {
	return &stepSleeper{rounds: make(chan struct{}, 8), resume: make(chan struct{})}
}

func (s *stepSleeper) Sleep(ctx context.Context, _ time.Duration) error {
	select {
	case s.rounds <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-s.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestWatchStartPollsUntilStopped(t *testing.T) {
	f := newFixture(t)
	f.appendStatus("k3", "working: reading the tests")
	sleeper := newStepSleeper()
	deps := f.deps()
	deps.Sleeper = sleeper
	w := watch.New(f.ws, deps)

	w.Start(context.Background())
	waitRound(t, sleeper)
	if _, ok := w.Health("shop", "k3"); !ok {
		t.Fatal("the first round recorded no health")
	}

	f.clock.advance(4 * time.Minute)
	sleeper.resume <- struct{}{}
	waitRound(t, sleeper)
	f.assertIncidents("k3 stale open")

	w.Stop()
	// Stop waits for the round in flight, so a poll after it is impossible:
	// anything appended now must still be there unchanged.
	before := len(f.incidents())
	f.clock.advance(10 * time.Minute)
	time.Sleep(20 * time.Millisecond)
	if got := len(f.incidents()); got != before {
		t.Fatalf("incidents kept arriving after Stop: %d, want %d", got, before)
	}
}

func waitRound(t *testing.T, s *stepSleeper) {
	t.Helper()
	select {
	case <-s.rounds:
	case <-time.After(2 * time.Second):
		t.Fatal("the watcher did not finish a round")
	}
}
