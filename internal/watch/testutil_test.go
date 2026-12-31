package watch_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/watch"
)

// The fixtures every rule test in this package runs on: a real workspace
// through internal/store, crews whose hosts the test plays, and a clock the
// test moves by hand. Nothing here fakes internal/watch itself - the tests
// drive Poll and then read `incidents.log` back through store, which is the
// contract mvp.md section 4b states.

// fakeClock is the injected clock. The observer reads it once per round, so
// a test advances it between Polls to cross a threshold without waiting.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 9, 18, 11, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fixture is one workspace with one project and one open crew, k3, whose host
// the test plays.
type fixture struct {
	t     *testing.T
	ws    *store.Workspace
	clock *fakeClock
	w     *watch.Watcher
	mu    sync.Mutex
	hosts map[string]func(ctx context.Context) (watch.DirectState, error)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, ws: newWorkspace(t), clock: newClock(),
		hosts: map[string]func(context.Context) (watch.DirectState, error){}}
	f.recordCrew("k3")
	f.w = watch.New(f.ws, f.deps())
	return f
}

func (f *fixture) deps() watch.Deps {
	return watch.Deps{
		Clock:        f.clock,
		StaleAfter:   3 * time.Minute,
		PollInterval: 5 * time.Second,
		Direct: func(ctx context.Context, project, crew string) (watch.DirectState, error) {
			f.mu.Lock()
			host := f.hosts[crew]
			f.mu.Unlock()
			if host == nil {
				return watch.DirectState{}, errors.New("no host of " + project + "/" + crew)
			}
			return host(ctx)
		},
	}
}

func (f *fixture) host(crew string, answer func(context.Context) (watch.DirectState, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts[crew] = answer
}

// crewIs has crew's agent begin kind now, with a line.
func (f *fixture) crewIs(crew string, kind crewstate.HealthKind, detail string) watch.DirectState {
	s := watch.DirectState{Alive: true, Health: crewstate.Health{Kind: kind, Detail: detail, Source: "host"},
		Since: f.clock.Now(), LastLineAt: f.clock.Now()}
	f.host(crew, func(context.Context) (watch.DirectState, error) { return s, nil })
	return s
}

func (f *fixture) crewDies(crew string) {
	f.host(crew, func(context.Context) (watch.DirectState, error) { return watch.DirectState{}, nil })
}

func newWorkspace(t *testing.T) *store.Workspace {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "shop", "shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := store.Init(dir, store.Defaults{})
	if err != nil {
		t.Fatalf("store.Init: %v", err)
	}
	if err := w.AddProject("shop", store.ProjectConfig{Repos: []store.RepoConfig{{Path: "shop/shop"}}}); err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	return w
}

// recordCrew writes the meta a spawned crew has and has its agent wait.
func (f *fixture) recordCrew(crew string) {
	f.t.Helper()
	f.writeMeta(crew, directMeta(crew, nil))
	f.crewIs(crew, crewstate.HealthIdle, "its last turn ended")
}

// directMeta is what a spawn records of a crew, with no word that would close
// it, changed by more.
func directMeta(crew string, more map[string]string) map[string]string {
	meta := map[string]string{"harness": "claude", "runner": "direct", "agent": "crew-" + crew, "pid": "100", "state": "spawned"}
	for k, v := range more {
		meta[k] = v
	}
	return meta
}

func (f *fixture) writeMeta(crew string, meta map[string]string) {
	f.t.Helper()
	if err := f.ws.WriteCrewMeta("shop", crew, meta); err != nil {
		f.t.Fatalf("WriteCrewMeta(%s): %v", crew, err)
	}
}

func (f *fixture) appendStatus(crew, line string) {
	f.t.Helper()
	if err := f.ws.AppendStatus("shop", crew, line); err != nil {
		f.t.Fatalf("AppendStatus(%s, %q): %v", crew, line, err)
	}
}

func (f *fixture) poll() {
	f.t.Helper()
	if err := f.w.Poll(context.Background()); err != nil {
		f.t.Fatalf("Poll: %v", err)
	}
}

// pollIgnoringErrors is for the rounds where a read is meant to fail: the
// round still has to finish, and the assertion is about what it did not
// write.
func (f *fixture) pollIgnoringErrors() {
	f.t.Helper()
	_ = f.w.Poll(context.Background())
}

func (f *fixture) incidents() []store.IncidentEntry {
	f.t.Helper()
	entries, _, err := f.ws.ReadIncidents("shop", 0)
	if err != nil {
		f.t.Fatalf("ReadIncidents: %v", err)
	}
	return entries
}

// assertIncidents compares the whole log against "<crew> <kind> <state>"
// lines, in order: an incident's history is the sequence, so a test that
// checked only the last line would pass on a log that opened the same
// incident three times.
func (f *fixture) assertIncidents(want ...string) {
	f.t.Helper()
	got := make([]string, 0, len(want))
	for _, e := range f.incidents() {
		got = append(got, e.Crew+" "+e.Kind+" "+e.State)
	}
	if len(got) != len(want) {
		f.t.Fatalf("incidents.log =\n  %v\nwant\n  %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			f.t.Fatalf("incidents.log =\n  %v\nwant\n  %v", got, want)
		}
	}
}

func (f *fixture) health(crew string) (watch.Health, bool) {
	f.t.Helper()
	return f.w.Health("shop", crew)
}
