package autopilot_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/autopilot"
	"github.com/nguyenngocanh94/mate/internal/box"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/outbox"
	"github.com/nguyenngocanh94/mate/internal/send"
	"github.com/nguyenngocanh94/mate/internal/store"
)

const project = "shop"

// start is the moment every fixture's clock begins at, so a digest line in a
// failure message is the same one on every run.
var start = time.Date(2026, 9, 18, 14, 30, 0, 0, time.UTC)

// fakeClock is the injected clock of mvp.md task 19: every threshold in the
// daemon - the digest window, the five minutes before `wedged` - is crossed
// by moving this rather than by waiting.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *fakeClock { return &fakeClock{now: start} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// instant is a Sleeper that never waits, so a test drives real durations
// through send.Send's settle and enter retries at memory speed. The hook, if
// set, runs on every sleep - which is how a test driving the running daemon
// knows a tick has finished without waiting ninety seconds for it.
type instant struct{ hook func() }

func (i instant) Sleep(ctx context.Context, _ time.Duration) error {
	if i.hook != nil {
		i.hook()
	}
	return ctx.Err()
}

type fixture struct {
	t     *testing.T
	ws    *store.Workspace
	host  *matehosttest.Host
	clock *fakeClock
	pilot *autopilot.Pilot
	// onMeta, when set, runs while the outbox reads mate.meta, which is the
	// window between the daemon reading the flag and delivering the line.
	onMeta func()
}

// outboxWorkspace is the workspace as the outbox sees it.
type outboxWorkspace struct {
	*store.Workspace
	f *fixture
}

func (w outboxWorkspace) ReadMateMeta(project string) (map[string]string, error) {
	if w.f.onMeta != nil {
		w.f.onMeta()
	}
	return w.Workspace.ReadMateMeta(project)
}

// newFixture builds a workspace with one registered project, a fake host with
// an idle Mate, and a daemon over both.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	ws, err := store.Init(matehosttest.Dir(t), store.Defaults{})
	if err != nil {
		t.Fatalf("store.Init: %v", err)
	}
	repo := filepath.Join(ws.ProjectHome(project), project)
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ws.AddProject(project, store.ProjectConfig{Repos: []store.RepoConfig{{Path: repo, DefaultBranch: "main"}}}); err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	f := &fixture{t: t, ws: ws, clock: newClock()}
	f.mate(true)
	f.host = matehosttest.Start(t, ws.MateDir(project))
	f.pilot = autopilot.New(ws, f.deps(nil))
	return f
}

// mate records the project's Mate as running, or as stopped.
func (f *fixture) mate(running bool) {
	f.t.Helper()
	meta := map[string]string{"harness": "claude", store.MetaMateMode: store.MateModeHeadless}
	if running {
		meta["agent"] = "mate-" + project
	}
	if err := f.ws.WriteMateMeta(project, meta); err != nil {
		f.t.Fatal(err)
	}
}

// busy and idle are the Mate in a turn and between turns.
func (f *fixture) busy() { f.host.Set(matehost.State{Busy: true}) }
func (f *fixture) idle() { f.host.Set(matehost.State{}) }

// deps builds the daemon's collaborators over this fixture: an outbox sender
// over the fake host, and the daemon over that. onSleep, when given, runs at
// the end of every tick of a running daemon.
func (f *fixture) deps(onSleep func()) autopilot.Deps {
	return f.depsOver(f.ws, onSleep)
}

func (f *fixture) depsOver(ws *store.Workspace, onSleep func()) autopilot.Deps {
	return autopilot.Deps{
		Outbox:  outbox.New(outboxWorkspace{ws, f}, f.outboxDeps()),
		Clock:   f.clock,
		Sleeper: instant{hook: onSleep},
	}
}

func (f *fixture) outboxDeps() outbox.Deps {
	return outbox.Deps{Harnesses: catalog.Default(), Clock: f.clock, Sleeper: instant{}}
}

// drain is one pass of the console's outbox loop over this workspace.
func (f *fixture) drain() {
	f.t.Helper()
	ws, err := store.Open(f.ws.Root())
	if err != nil {
		f.t.Fatalf("store.Open: %v", err)
	}
	if err := outbox.New(ws, f.outboxDeps()).Drain(context.Background()); err != nil {
		f.t.Fatalf("Drain: %v", err)
	}
}

// outboxItems is the project's `mate/.outbox`.
func (f *fixture) outboxItems() []store.OutboxItem {
	f.t.Helper()
	items, err := f.ws.ReadOutbox(project)
	if err != nil {
		f.t.Fatalf("ReadOutbox: %v", err)
	}
	return items
}

// restart is a second daemon over the same workspace, as a reopened console
// builds: same files, no memory of the first one.
func (f *fixture) restart() *autopilot.Pilot {
	f.t.Helper()
	ws, err := store.Open(f.ws.Root())
	if err != nil {
		f.t.Fatalf("store.Open: %v", err)
	}
	return autopilot.New(ws, f.depsOver(ws, nil))
}

// addProject registers a second project, manual by default.
func (f *fixture) addProject(name string) {
	f.t.Helper()
	repo := filepath.Join(f.ws.ProjectHome(name), name)
	if err := os.MkdirAll(repo, 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := f.ws.AddProject(name, store.ProjectConfig{Repos: []store.RepoConfig{{Path: repo, DefaultBranch: "main"}}}); err != nil {
		f.t.Fatalf("AddProject(%s): %v", name, err)
	}
}

func (f *fixture) auto(on bool) {
	f.t.Helper()
	if err := f.ws.SetMode(project, on); err != nil {
		f.t.Fatalf("SetAuto(%v): %v", on, err)
	}
}

func (f *fixture) status(crew, line string) {
	f.t.Helper()
	if err := f.ws.AppendStatus(project, crew, line); err != nil {
		f.t.Fatalf("AppendStatus(%s, %q): %v", crew, line, err)
	}
}

// statusAt is status with the file's modification time set to at, which is
// the time the box reads for a status line.
func (f *fixture) statusAt(crew, line string, at time.Time) {
	f.t.Helper()
	f.status(crew, line)
	if err := os.Chtimes(f.ws.CrewStatus(project, crew), at, at); err != nil {
		f.t.Fatalf("Chtimes: %v", err)
	}
}

func (f *fixture) incident(crew string, kind box.IncidentKind, state, text string) {
	f.t.Helper()
	if err := f.ws.AppendIncident(project, store.IncidentEntry{
		Time:  f.clock.Now(),
		Crew:  crew,
		Kind:  string(kind),
		State: state,
		Text:  text,
	}); err != nil {
		f.t.Fatalf("AppendIncident: %v", err)
	}
}

func (f *fixture) crewMeta(crew string, meta map[string]string) {
	f.t.Helper()
	if err := f.ws.WriteCrewMeta(project, crew, meta); err != nil {
		f.t.Fatalf("WriteCrewMeta: %v", err)
	}
}

func (f *fixture) tick() error {
	f.t.Helper()
	return f.pilot.Tick(context.Background())
}

func (f *fixture) mustTick() {
	f.t.Helper()
	if err := f.tick(); err != nil {
		f.t.Fatalf("Tick: %v", err)
	}
}

// delivered is every line the Mate's host took, in order.
func (f *fixture) delivered() []string { return f.host.Lines() }

// sent is what `sent.log` records, which is the daemon's own claim about what
// the Mate received.
func (f *fixture) sent() []store.SentEntry {
	f.t.Helper()
	entries, _, err := f.ws.ReadSent(project, 0)
	if err != nil {
		f.t.Fatalf("ReadSent: %v", err)
	}
	return entries
}

func (f *fixture) incidents() []store.IncidentEntry {
	f.t.Helper()
	entries, _, err := f.ws.ReadIncidents(project, 0)
	if err != nil {
		f.t.Fatalf("ReadIncidents: %v", err)
	}
	return entries
}

func (f *fixture) view() box.View {
	f.t.Helper()
	v, err := box.Load(f.ws, project)
	if err != nil {
		f.t.Fatalf("box.Load: %v", err)
	}
	return v
}

func (f *fixture) cursor() map[string]int64 {
	f.t.Helper()
	c, err := f.ws.ReadAutoCursor(project)
	if err != nil {
		f.t.Fatalf("ReadAutoCursor: %v", err)
	}
	return c
}

func (f *fixture) daemonStatus() autopilot.Status {
	f.t.Helper()
	return f.pilot.Snapshot()[project]
}

// requireOneDigest asserts the daemon delivered exactly one line and returns it.
func (f *fixture) requireOneDigest() string {
	f.t.Helper()
	lines := f.delivered()
	if len(lines) != 1 {
		f.t.Fatalf("delivered %d line(s), want exactly one digest: %#v", len(lines), lines)
	}
	if !strings.HasPrefix(lines[0], send.Marker) {
		f.t.Fatalf("the digest carries no from-app marker: %q", lines[0])
	}
	return lines[0]
}
