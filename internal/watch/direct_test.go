package watch_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/send"
	"github.com/nguyenngocanh94/mate/internal/watch"
)

// directFixture is the shop fixture with a direct crew, d1, whose host the
// test plays, beside k3 in its Herdr pane.
type directFixture struct {
	*fixture
	mu    sync.Mutex
	hosts map[string]func(ctx context.Context) (watch.DirectState, error)
	// patience is how long a round waits for the hosts.
	patience time.Duration
}

func newDirectFixture(t *testing.T) *directFixture {
	t.Helper()
	f := &directFixture{fixture: newFixture(t), hosts: map[string]func(context.Context) (watch.DirectState, error){},
		patience: testHerdrTimeout}
	// Only d1 speaks, unless a test says otherwise.
	f.appendStatus("k3", "wait-mate: done")
	f.recordDirect("d1", nil)
	f.idle()
	f.w = watch.New(f.ws, f.directDeps())
	return f
}

func (f *directFixture) directDeps() watch.Deps {
	deps := f.deps()
	deps.HostTimeout = f.patience
	// Every question to Herdr about a crew begins with its handle.
	pane := deps.Handle
	deps.Handle = func(ctx context.Context, project, crew string) (runtime.AgentHandle, harness.ScreenProfile, error) {
		if strings.HasPrefix(crew, "d") {
			f.t.Errorf("Herdr was asked about the direct crew %s", crew)
		}
		return pane(ctx, project, crew)
	}
	deps.Direct = func(ctx context.Context, project, crew string) (watch.DirectState, error) {
		f.mu.Lock()
		host := f.hosts[crew]
		f.mu.Unlock()
		if host == nil {
			return watch.DirectState{}, errors.New("no host of " + project + "/" + crew)
		}
		return host(ctx)
	}
	return deps
}

func (f *directFixture) recordDirect(crew string, more map[string]string) {
	f.t.Helper()
	meta := map[string]string{"harness": "claude", "runner": "direct", "agent": "crew-" + crew, "pid": "100", "state": "spawned"}
	for k, v := range more {
		meta[k] = v
	}
	f.writeMeta(crew, meta)
}

func (f *directFixture) host(crew string, answer func(context.Context) (watch.DirectState, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts[crew] = answer
}

func (f *directFixture) says(s watch.DirectState) {
	f.host("d1", func(context.Context) (watch.DirectState, error) { return s, nil })
}

// is has d1's agent begin kind now, with a line.
func (f *directFixture) is(kind crewstate.HealthKind, detail string) watch.DirectState {
	s := watch.DirectState{Alive: true, Health: crewstate.Health{Kind: kind, Detail: detail, Source: "host"},
		Since: f.clock.Now(), LastLineAt: f.clock.Now()}
	f.says(s)
	return s
}

func (f *directFixture) idle() watch.DirectState {
	return f.is(crewstate.HealthIdle, "its last turn ended")
}

func (f *directFixture) dies() { f.says(watch.DirectState{}) }

func (f *directFixture) after(d time.Duration) {
	f.t.Helper()
	f.clock.advance(d)
	f.poll()
}

// lastText is the text of the newest incident line, with what it must say.
func (f *directFixture) lastText(want ...string) {
	f.t.Helper()
	all := f.incidents()
	text := all[len(all)-1].Text
	for _, w := range want {
		if !strings.Contains(text, w) {
			f.t.Errorf("incident text = %q, want %q in it", text, w)
		}
	}
}

func TestWatchLeavesADirectCrewAloneWhenNobodyCanAskItsHost(t *testing.T) {
	f := newDirectFixture(t)
	deps := f.directDeps()
	deps.Direct = nil
	f.w = watch.New(f.ws, deps)
	f.poll()
	f.after(time.Hour)
	f.assertIncidents()
	if h, ok := f.health("d1"); ok {
		t.Errorf("health = %+v, want none", h)
	}
}

func TestWatchReadsADirectCrewsHealthFromItsHost(t *testing.T) {
	f := newDirectFixture(t)
	f.poll()
	for _, tt := range []struct {
		kind crewstate.HealthKind
		want send.ComposerState
	}{
		{crewstate.HealthBusy, send.StateBusy},
		{crewstate.HealthIdle, send.StateEmpty},
		{crewstate.HealthNeeds, send.StateUnknown},
		{crewstate.HealthUnrecognised, send.StateUnknown},
	} {
		f.clock.advance(5 * time.Second)
		f.is(tt.kind, "x")
		f.poll()
		f.after(time.Minute)
		h, ok := f.health("d1")
		if !ok || !h.AgentPresent || h.Composer != tt.want || h.Source != "host" ||
			h.QuietFor != time.Minute || h.ComposerFor < time.Minute || !h.ObservedAt.Equal(f.clock.Now()) {
			t.Errorf("%s: health = %+v (ok=%v), want composer %q, quiet for a minute", tt.kind, h, ok, tt.want)
		}
	}
	f.assertIncidents()
}

// ---------- runtime_lost ----------

func TestWatchOpensRuntimeLostForADeadHostAndResolvesItWhenOneAnswers(t *testing.T) {
	f := newDirectFixture(t)
	f.poll()
	f.dies()
	f.after(5 * time.Second)
	f.assertIncidents("d1 runtime_lost open")
	f.lastText("host of crew d1 is gone", "pid 100")
	if h, ok := f.health("d1"); !ok || h.AgentPresent || h.Composer != send.StateUnknown {
		t.Errorf("health = %+v (ok=%v), want the agent gone", h, ok)
	}
	f.after(5 * time.Second)
	f.assertIncidents("d1 runtime_lost open")
	f.idle()
	f.after(5 * time.Second)
	f.assertIncidents("d1 runtime_lost open", "d1 runtime_lost resolved")
}

func TestWatchConcludesNothingFromAHostItCouldNotAsk(t *testing.T) {
	f := newDirectFixture(t)
	f.poll()
	before, _ := f.health("d1")
	f.host("d1", nil)
	for range 3 {
		f.clock.advance(time.Hour)
		f.pollIgnoringErrors()
	}
	f.assertIncidents()
	if h, ok := f.health("d1"); !ok || h != before {
		t.Errorf("health = %+v (ok=%v), want the last one it answered", h, ok)
	}
}

// Whoever stops a direct crew, or starts it again, holds its stop lock with
// no host running, and has rewritten the meta when the lock is free.
func TestWatchDoesNotCallACrewLostThatIsBeingStoppedOrRelaunched(t *testing.T) {
	f := newDirectFixture(t)
	f.poll()
	f.dies()
	unlock, err := f.ws.LockCrewStop(context.Background(), "shop", "d1")
	if err != nil {
		t.Fatal(err)
	}
	f.after(5 * time.Second)
	unlock()
	f.assertIncidents()

	// Over between the question and the look at the lock.
	for _, after := range []map[string]string{
		{"pid": "101"},                     // a relaunch
		{"agent": "", "pid": ""},           // a halt
		{"agent": "", "state": "finished"}, // a stop
	} {
		f.host("d1", func(context.Context) (watch.DirectState, error) {
			f.recordDirect("d1", after)
			return watch.DirectState{}, nil
		})
		f.after(5 * time.Second)
		f.assertIncidents()
		f.recordDirect("d1", nil)
	}

	// A relaunch that came to nothing leaves the meta as it was.
	f.dies()
	f.after(5 * time.Second)
	f.assertIncidents("d1 runtime_lost open")
}

func TestWatchAsksNoHostOfAStoppedDirectCrew(t *testing.T) {
	f := newDirectFixture(t)
	f.recordDirect("d1", map[string]string{"agent": "", "pid": ""})
	f.dies()
	f.poll()
	f.after(time.Hour)
	f.assertIncidents()
}

// ---------- stale ----------

func TestWatchOpensStaleForAnIdleDirectCrew(t *testing.T) {
	f := newDirectFixture(t)
	f.appendStatus("d1", "working: reading the tests")
	f.poll()
	s := f.is(crewstate.HealthIdle, "its last turn failed: overloaded")
	s.Notes = []string{"2 message(s) wait for the agent to take them"}
	f.says(s)
	f.after(2*time.Minute + 59*time.Second)
	f.assertIncidents()
	f.after(time.Second)
	f.assertIncidents("d1 stale open")
	f.lastText("no status line and no turn for 3m0s", "its last turn failed: overloaded", "2 message(s) wait", "last status verb working")

	// Lines that are no turn are not work.
	s.LastLineAt = f.clock.Now()
	f.says(s)
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open")

	f.is(crewstate.HealthBusy, "a turn runs")
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open", "d1 stale resolved")
}

func TestWatchDoesNotOpenStaleForAnIdleDirectCrewThatWaits(t *testing.T) {
	for _, line := range []string{"needs-decision: red or blue?", "wait-mate: done"} {
		f := newDirectFixture(t)
		f.appendStatus("d1", line)
		f.poll()
		f.after(time.Hour)
		f.assertIncidents()
	}
}

func TestWatchResolvesADirectCrewsStaleOnAStatusLine(t *testing.T) {
	f := newDirectFixture(t)
	f.poll()
	f.after(4 * time.Minute)
	f.assertIncidents("d1 stale open")
	f.appendStatus("d1", "working: still here")
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open", "d1 stale resolved")
	f.after(4 * time.Minute)
	f.assertIncidents("d1 stale open", "d1 stale resolved", "d1 stale open")
}

// An observer that starts anew counts from its own first look before it
// opens anything, and takes the host's word for what an earlier one left
// open.
func TestWatchJudgesAnOpenStaleOfADirectCrewAtItsFirstLook(t *testing.T) {
	f := newDirectFixture(t)
	f.clock.advance(time.Hour)
	f.poll()
	f.assertIncidents()
	f.after(3 * time.Minute)
	f.assertIncidents("d1 stale open")

	f.w = watch.New(f.ws, f.directDeps())
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open")

	f.idle() // it took a turn while nobody looked
	f.w = watch.New(f.ws, f.directDeps())
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open", "d1 stale resolved")
}

// What only a person can fix is said whatever the crew's last verb is: the
// agent cannot take the answer it waits for either.
func TestWatchOpensStaleForADirectCrewThatNeedsAPerson(t *testing.T) {
	f := newDirectFixture(t)
	f.appendStatus("d1", "wait-mate: done")
	f.poll()
	f.is(crewstate.HealthNeeds, "quota: You have hit your limit")
	f.after(2 * time.Minute)
	f.assertIncidents()
	f.after(time.Minute)
	f.assertIncidents("d1 stale open")
	f.lastText("the agent needs quota: You have hit your limit", "3m0s")
	f.is(crewstate.HealthBusy, "a turn runs")
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open", "d1 stale resolved")
}

// Work an agent left running, or a call it waits for, may take as long as
// the working ceiling without a line; every line starts the wait again.
func TestWatchOpensStaleForSilentWorkOfADirectCrewPastTheCeiling(t *testing.T) {
	for _, detail := range []string{"1 background task(s) running", "Bash make golden"} {
		f := newDirectFixture(t)
		f.appendStatus("d1", "working: exporting")
		f.poll()
		s := f.is(crewstate.HealthBusy, detail)
		f.after(20 * time.Minute)
		s.LastLineAt = f.clock.Now()
		f.says(s)
		f.after(29 * time.Minute)
		f.assertIncidents()
		f.after(2 * time.Minute)
		f.assertIncidents("d1 stale open")
		f.lastText("reads as busy ("+detail+")", "31m0s", "may be hung", "last status verb working")
		f.after(10 * time.Minute)
		f.assertIncidents("d1 stale open")
		f.is(crewstate.HealthBusy, detail)
		f.after(5 * time.Second)
		f.assertIncidents("d1 stale open", "d1 stale resolved")
	}
}

func TestWatchTakesADirectCrewsCeilingFromProjectYAML(t *testing.T) {
	f := newDirectFixture(t)
	cfg, err := f.ws.LoadProject("shop")
	if err != nil {
		t.Fatal(err)
	}
	cfg.StaleWorkingAfter = "10m"
	if err := f.ws.SaveProject("shop", cfg); err != nil {
		t.Fatal(err)
	}
	f.is(crewstate.HealthBusy, "a turn runs")
	f.poll()
	f.after(9 * time.Minute)
	f.assertIncidents()
	f.after(2 * time.Minute)
	f.assertIncidents("d1 stale open")
}

// ---------- a message refused after it was kept ----------

func TestWatchTellsOfEachMessageADirectCrewRefused(t *testing.T) {
	f := newDirectFixture(t)
	f.appendStatus("d1", "wait-mate: done")
	f.poll()
	s := f.idle()
	s.Refused = []string{`10:00:01 refused by the agent: "use blue" (no such model)`}
	f.says(s)
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open")
	f.lastText(`refused by the agent: "use blue" (no such model)`)

	// Told once, by this observer and the next, and no status line undoes it.
	f.after(time.Hour)
	f.w = watch.New(f.ws, f.directDeps())
	f.after(5 * time.Second)
	f.appendStatus("d1", "wait-mate: anything else?")
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open")

	s.Refused = append(slices.Clone(s.Refused), `11:00:12 refused by the agent: "then red" (no such model)`)
	f.says(s)
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open", "d1 stale resolved", "d1 stale open")
	f.lastText("use blue", "then red")

	s.Refused = nil
	f.says(s)
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open", "d1 stale resolved", "d1 stale open", "d1 stale resolved")
}

// A crew that is stale already does not hide a refusal.
func TestWatchTellsOfARefusalWhileADirectCrewIsStale(t *testing.T) {
	f := newDirectFixture(t)
	s := f.idle()
	f.poll()
	f.after(4 * time.Minute)
	f.assertIncidents("d1 stale open")
	s.Refused = []string{`11:04:00 refused by the agent: "go on" (not signed in)`}
	f.says(s)
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open", "d1 stale resolved", "d1 stale open")
	f.lastText("no turn for 4m5s", `"go on" (not signed in)`)
}

// ---------- a host that runs and says nothing ----------

// newSilentFixture is a direct crew that waits for the Mate, so that only its
// host can be amiss, under a round that has time to find out: what a slow
// machine cuts short is no silence.
func newSilentFixture(t *testing.T) *directFixture {
	t.Helper()
	f := newDirectFixture(t)
	f.patience = 2 * time.Second
	f.w = watch.New(f.ws, f.directDeps())
	f.appendStatus("d1", "wait-mate: done")
	f.poll()
	return f
}

// hangs has d1's host run and give no answer.
func (f *directFixture) hangs() {
	f.host("d1", func(context.Context) (watch.DirectState, error) {
		return watch.DirectState{Alive: true}, errors.New("no answer")
	})
}

// silentAfter is after for a round in which d1's host cannot be read.
func (f *directFixture) silentAfter(d time.Duration) {
	f.clock.advance(d)
	f.pollIgnoringErrors()
}

func TestWatchOpensStaleForAHostThatDoesNotAnswer(t *testing.T) {
	f := newSilentFixture(t)
	f.hangs()
	f.silentAfter(5 * time.Second)
	f.silentAfter(2*time.Minute + 59*time.Second)
	f.assertIncidents()
	f.silentAfter(time.Second)
	f.assertIncidents("d1 stale open")
	f.lastText("host does not answer", "pid 100", "for 3m0s", "mate crew relaunch shop d1")
	f.silentAfter(time.Hour)
	f.assertIncidents("d1 stale open")

	// The next observer waits for the answer too.
	f.w = watch.New(f.ws, f.directDeps())
	f.silentAfter(time.Hour)
	f.assertIncidents("d1 stale open")
	f.idle()
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open", "d1 stale resolved")
}

func TestWatchCountsAHostsSilenceFromItsLastAnswer(t *testing.T) {
	f := newSilentFixture(t)
	silent := func(d time.Duration) {
		f.hangs()
		f.silentAfter(5 * time.Second)
		f.silentAfter(d)
	}
	silent(2 * time.Minute)
	f.idle()
	f.after(5 * time.Second)
	silent(2 * time.Minute)
	f.w = watch.New(f.ws, f.directDeps()) // which starts the count anew
	silent(2 * time.Minute)
	f.assertIncidents()

	// Nor does a stop, or a relaunch, of a host that hangs.
	unlock, err := f.ws.LockCrewStop(context.Background(), "shop", "d1")
	if err != nil {
		t.Fatal(err)
	}
	f.silentAfter(2 * time.Minute)
	unlock()
	silent(2 * time.Minute)
	f.assertIncidents()
	f.silentAfter(time.Minute)
	f.assertIncidents("d1 stale open")
}

// A question that the round itself cut short says nothing about the host.
func TestWatchDoesNotCountAQuestionItCutShortAsSilence(t *testing.T) {
	f := newSilentFixture(t)
	f.hangs()
	f.silentAfter(5 * time.Second)
	f.silentAfter(2 * time.Minute)
	f.host("d1", func(ctx context.Context) (watch.DirectState, error) {
		<-ctx.Done()
		return watch.DirectState{Alive: true}, ctx.Err()
	})
	f.silentAfter(time.Hour)
	f.silentAfter(time.Hour)
	f.hangs()
	f.silentAfter(time.Hour)
	f.silentAfter(59 * time.Second)
	f.assertIncidents()
	f.silentAfter(time.Second)
	f.assertIncidents("d1 stale open")
}

// What to do about a host that hangs is not what an open stale says, and
// what is wrong once it answers is not what the silence said.
func TestWatchSaysAnewWhyADirectCrewIsStaleWhenItsHostHangs(t *testing.T) {
	f := newDirectFixture(t)
	f.patience = 2 * time.Second
	f.w = watch.New(f.ws, f.directDeps())
	f.poll()
	f.after(4 * time.Minute)
	f.assertIncidents("d1 stale open")
	idle := f.hosts["d1"]
	f.hangs()
	f.silentAfter(5 * time.Second)
	f.silentAfter(3 * time.Minute)
	f.assertIncidents("d1 stale open", "d1 stale resolved", "d1 stale open")
	f.lastText("host does not answer")
	f.host("d1", idle)
	f.after(5 * time.Second)
	f.assertIncidents("d1 stale open", "d1 stale resolved", "d1 stale open", "d1 stale resolved", "d1 stale open")
	f.lastText("no status line and no turn for 7m10s")
}

// ---------- one runtime does not hold the other ----------

func TestWatchObservesADirectCrewWhileHerdrIsGone(t *testing.T) {
	f := newDirectFixture(t)
	f.appendStatus("k3", "working: reading the tests")
	f.poll()
	for _, call := range []string{"dead", "hung"} {
		rt := newHangingRuntime(f.rt)
		deps := f.directDeps()
		deps.Runtime, deps.HerdrTimeout = rt, testHerdrTimeout
		deps.Session = func(context.Context) error { return errors.New("herdr is not running") }
		if call == "hung" {
			rt.hang(rt.inspect, "crew-k3", true)
			deps.Session = nil
		} else {
			f.rt.InspectErr = errors.New("connection refused")
		}
		f.w = watch.New(f.ws, deps)
		d := &deadlineFixture{fixture: f.fixture}
		began := len(f.incidents())
		f.idle()
		d.boundedPoll()
		f.clock.advance(4 * time.Minute)
		d.boundedPoll()

		if got := f.incidents()[began:]; len(got) != 1 || got[0].Crew != "d1" || got[0].Kind != "stale" || !got[0].Open() {
			t.Fatalf("%s: incidents = %+v, want d1 stale alone", call, got)
		}
		if h, ok := f.health("d1"); !ok || !h.AgentPresent || !h.ObservedAt.Equal(f.clock.Now()) {
			t.Errorf("%s: health of d1 = %+v (ok=%v), want one of this round", call, h, ok)
		}
		if _, ok := f.health("k3"); ok {
			t.Errorf("%s: k3 has a health nobody could read", call)
		}
		if notice, _ := f.w.RuntimeNotice(); notice == "" || strings.Contains(notice, "d1") {
			t.Errorf("%s: notice = %q, want one that is not about d1", call, notice)
		}
		f.idle()
		f.clock.advance(5 * time.Second)
		d.boundedPoll()
	}
}

func TestWatchWaitsOnceForHostsThatHang(t *testing.T) {
	f := newDirectFixture(t)
	hung := []string{"d2", "d3", "d4", "d5", "d6", "d7", "d8", "d9"}
	var asked, most atomic.Int32
	for _, crew := range hung {
		f.recordDirect(crew, nil)
		f.host(crew, func(ctx context.Context) (watch.DirectState, error) {
			asked.Add(1)
			defer asked.Add(-1)
			<-ctx.Done()
			if n := asked.Load(); n > most.Load() {
				most.Store(n)
			}
			return watch.DirectState{}, ctx.Err()
		})
	}
	deps := f.directDeps()
	deps.HostTimeout = 200 * time.Millisecond
	f.w = watch.New(f.ws, deps)
	f.pollIgnoringErrors()
	if most.Load() != int32(len(hung)) {
		t.Errorf("%d of %d hosts that hang were waited for together", most.Load(), len(hung))
	}
	for _, crew := range []string{"d1", "k3"} {
		if _, ok := f.health(crew); !ok {
			t.Errorf("no health of %s", crew)
		}
	}
	f.clock.advance(time.Hour)
	f.pollIgnoringErrors()
	for _, e := range f.incidents() {
		if slices.Contains(hung, e.Crew) {
			t.Errorf("a host that hangs opened %s", e.Kind)
		}
	}
	if notice, _ := f.w.RuntimeNotice(); notice != "" {
		t.Errorf("notice = %q: Herdr answered", notice)
	}
}
