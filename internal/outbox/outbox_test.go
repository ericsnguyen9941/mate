package outbox_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/deliver"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/outbox"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// The rules of docs/mvp.md task 30, each against a host whose state the test
// sets and a fake clock: busy then idle sends exactly once, a Mate with the
// captain's own message waiting receives nothing, a restart mid-queue resumes
// and still sends once, a duplicate is not queued again, and five minutes of
// waiting is a `wedged` incident on the Mate that the next delivery resolves.

const project = "shop"

var start = time.Date(2026, 9, 24, 9, 0, 0, 0, time.UTC)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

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

type instant struct{}

func (instant) Sleep(ctx context.Context, _ time.Duration) error { return ctx.Err() }

type fixture struct {
	t     *testing.T
	ws    *store.Workspace
	host  *matehosttest.Host
	clock *fakeClock
	// harnesses is what deps registers: the catalog, unless a test swaps it.
	harnesses harness.Registry
}

// newFixture is a workspace whose Mate runs and is idle.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := workspaceFixture(t)
	f.mate("claude", "")
	f.host = matehosttest.Start(t, f.ws.MateDir(project))
	return f
}

// workspaceFixture is a workspace with a project and no Mate.
func workspaceFixture(t *testing.T) *fixture {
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
	return &fixture{t: t, ws: ws, clock: &fakeClock{now: start}, harnesses: catalog.Default()}
}

// mate records a running Mate on the harness, with its transcript when it is
// known.
func (f *fixture) mate(kind, transcript string) {
	f.t.Helper()
	meta := map[string]string{"harness": kind, "agent": "mate-" + project, store.MetaMateMode: store.MateModeHeadless}
	if transcript != "" {
		meta[outbox.MateMetaTranscript] = transcript
	}
	if err := f.ws.WriteMateMeta(project, meta); err != nil {
		f.t.Fatal(err)
	}
}

// busy and idle are the Mate in a turn and between turns.
func (f *fixture) busy() { f.host.Set(matehost.State{Busy: true}) }
func (f *fixture) idle() { f.host.Set(matehost.State{}) }

func (f *fixture) deps() outbox.Deps {
	return outbox.Deps{Harnesses: f.harnesses, Clock: f.clock, Sleeper: instant{}}
}

// sender is a sender over its own workspace handle, the way each console
// component opens its own.
func (f *fixture) sender() *outbox.Sender {
	f.t.Helper()
	ws, err := store.Open(f.ws.Root())
	if err != nil {
		f.t.Fatalf("store.Open: %v", err)
	}
	return outbox.New(ws, f.deps())
}

func (f *fixture) assign(s *outbox.Sender, key, text string) outbox.Enqueued {
	f.t.Helper()
	got, err := s.Enqueue(project, outbox.Request{Source: store.OutboxSourceAssign, Key: key, Text: text})
	if err != nil {
		f.t.Fatalf("Enqueue: %v", err)
	}
	return got
}

func (f *fixture) drain(s *outbox.Sender) {
	f.t.Helper()
	if err := s.Drain(context.Background()); err != nil {
		f.t.Fatalf("Drain: %v", err)
	}
}

// delivered are the lines the Mate's host took.
func (f *fixture) delivered() []string { return f.host.Lines() }

func (f *fixture) items() []store.OutboxItem {
	f.t.Helper()
	items, err := f.ws.ReadOutbox(project)
	if err != nil {
		f.t.Fatalf("ReadOutbox: %v", err)
	}
	return items
}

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

const resolveLine = `resolve: k3 asked: "pick A or B" — read /w/crews/k3.status, decide, and answer with mate send shop k3 "<one line>"`

// Busy, then idle: the line waits, is delivered once on the first idle pass,
// and is recorded in sent.log exactly as the old synchronous [assign] recorded
// it.
func TestABusyMateGetsTheLineOnceItsTurnEnds(t *testing.T) {
	f := newFixture(t)
	f.busy()
	s := f.sender()
	f.assign(s, "crews/k3.status@0", resolveLine)

	for i := 0; i < 3; i++ {
		f.drain(s)
		f.clock.Advance(outbox.DefaultInterval)
	}
	if lines := f.delivered(); len(lines) != 0 {
		t.Fatalf("delivered %#v to a Mate mid-turn", lines)
	}
	items := f.items()
	if len(items) != 1 || !items[0].Queued() || items[0].Attempts != 3 {
		t.Fatalf("outbox = %+v, want one queued item tried three times", items)
	}
	if !strings.Contains(items[0].LastRefusal, matehost.ErrBusy.Error()) {
		t.Fatalf("last refusal = %q, want the host's busy answer", items[0].LastRefusal)
	}
	if sent := f.sent(); len(sent) != 0 {
		t.Fatalf("sent.log = %+v before anything was delivered", sent)
	}

	f.idle()
	for i := 0; i < 3; i++ {
		f.drain(s)
		f.clock.Advance(outbox.DefaultInterval)
	}

	lines := f.delivered()
	if len(lines) != 1 || lines[0] != deliver.Marker+resolveLine {
		t.Fatalf("delivered %#v, want the marked line exactly once", lines)
	}
	items = f.items()
	if items[0].State != store.OutboxSent || !items[0].SentAt.Equal(start.Add(3*outbox.DefaultInterval)) {
		t.Fatalf("outbox = %+v, want it sent on the first idle pass", items)
	}
	sent := f.sent()
	if len(sent) != 1 || sent[0].Source != store.SourceApp || sent[0].Target != store.TargetMate || sent[0].Text != resolveLine {
		t.Fatalf("sent.log = %+v, want one app -> mate line without the marker", sent)
	}
}

// A message the captain sent that waits for its turn is theirs, and goes
// first: however long it waits, no line is delivered over it.
func TestACaptainsMessageWaitingKeepsTheLineQueued(t *testing.T) {
	f := newFixture(t)
	f.host.Set(matehost.State{Queued: 1})
	s := f.sender()
	f.assign(s, "crews/k3.status@0", resolveLine)

	for i := 0; i < 10; i++ {
		f.drain(s)
		f.clock.Advance(outbox.DefaultInterval)
	}
	if lines := f.delivered(); len(lines) != 0 {
		t.Fatalf("delivered %#v ahead of the captain's own message", lines)
	}
	items := f.items()
	if !items[0].Queued() || !strings.Contains(items[0].LastRefusal, matehost.ErrQueued.Error()) {
		t.Fatalf("outbox = %+v, want it queued with the host's refusal", items)
	}
}

// A console that restarts mid-queue: the new sender reads the file and
// delivers what the old one could not, once, and the old one - were it still
// running - finds nothing left to send.
func TestARestartMidQueueResumesAndSendsOnce(t *testing.T) {
	f := newFixture(t)
	f.busy()
	before := f.sender()
	f.assign(before, "crews/k3.status@0", resolveLine)
	f.drain(before)

	f.idle()
	after := f.sender()
	f.drain(after)
	f.drain(after)
	f.drain(before)

	if lines := f.delivered(); len(lines) != 1 {
		t.Fatalf("delivered %#v across a restart, want exactly one line", lines)
	}
	if sent := f.sent(); len(sent) != 1 {
		t.Fatalf("sent.log = %+v, want one line", sent)
	}
}

// Two senders racing for the same item - the console's loop and an
// [assign]'s immediate attempt - still deliver it once: the attempt runs under
// the outbox's writers' lock.
func TestTwoSendersRacingDeliverOneItemOnce(t *testing.T) {
	f := newFixture(t)
	f.assign(f.sender(), "crews/k3.status@0", resolveLine)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		s := f.sender()
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Attempt(context.Background(), project); err != nil {
				t.Errorf("Attempt: %v", err)
			}
		}()
	}
	wg.Wait()
	if lines := f.delivered(); len(lines) != 1 {
		t.Fatalf("delivered %#v from four racing senders, want one line", lines)
	}
}

// The crash window: sent.log is written right after a verified send and the
// outbox is rewritten after that. A sender that dies between the two leaves
// the item queued with its line already in sent.log; the next sender marks it
// sent from that record instead of delivering it again.
func TestALineAlreadyInSentLogIsNotDeliveredAgain(t *testing.T) {
	f := newFixture(t)
	s := f.sender()
	f.busy()
	f.assign(s, "crews/k3.status@0", resolveLine)
	if err := f.ws.AppendSent(project, store.SentEntry{
		Time: start, Source: store.SourceApp, Target: store.TargetMate, Text: resolveLine,
	}); err != nil {
		t.Fatalf("AppendSent: %v", err)
	}

	f.idle()
	got, err := s.Attempt(context.Background(), project)
	if err != nil {
		t.Fatalf("Attempt: %v", err)
	}
	if !got.Delivered {
		t.Fatalf("attempt = %+v, want the item found delivered", got)
	}
	if lines := f.delivered(); len(lines) != 0 {
		t.Fatalf("delivered %#v although sent.log already holds the line", lines)
	}
	if items := f.items(); items[0].State != store.OutboxSent {
		t.Fatalf("outbox = %+v, want the item marked sent", items)
	}
}

// A duplicate key is not queued again while the first is queued, nor after it
// was sent; the earlier item comes back so the caller can say when.
func TestADuplicateAssignIsNotQueuedAgain(t *testing.T) {
	f := newFixture(t)
	f.busy()
	s := f.sender()
	first := f.assign(s, "crews/k3.status@0", resolveLine)
	if first.Duplicate {
		t.Fatalf("first enqueue = %+v, reported as a duplicate", first)
	}

	f.clock.Advance(time.Minute)
	again := f.assign(s, "crews/k3.status@0", resolveLine)
	if !again.Duplicate || again.Item.ID != first.Item.ID || !again.Item.At.Equal(start) {
		t.Fatalf("second enqueue = %+v, want the first item back as a duplicate", again)
	}

	f.idle()
	f.drain(s)
	third := f.assign(s, "crews/k3.status@0", resolveLine)
	if !third.Duplicate || third.Item.State != store.OutboxSent {
		t.Fatalf("enqueue after the send = %+v, want the sent item back as a duplicate", third)
	}
	f.drain(s)
	if lines := f.delivered(); len(lines) != 1 {
		t.Fatalf("delivered %#v, want the one line", lines)
	}
	if items := f.items(); len(items) != 1 {
		t.Fatalf("outbox = %+v, want one item", items)
	}

	// A different entry of the same crew - its next question - is new.
	if next := f.assign(s, "crews/k3.status@40", resolveLine); next.Duplicate {
		t.Fatalf("a new question was reported as a duplicate: %+v", next)
	}
}

// Five minutes queued is `wedged` on crew `mate`, opened once, and the next
// delivery resolves it.
func TestFiveMinutesQueuedWedgesTheMateAndTheNextSendResolvesIt(t *testing.T) {
	f := newFixture(t)
	f.busy()
	s := f.sender()
	f.assign(s, "crews/k3.status@0", resolveLine)

	f.drain(s)
	f.clock.Advance(outbox.DefaultWedgedAfter - time.Second)
	f.drain(s)
	if got := f.incidents(); len(got) != 0 {
		t.Fatalf("incidents = %+v before five minutes", got)
	}
	f.clock.Advance(time.Second)
	f.drain(s)
	f.clock.Advance(outbox.DefaultInterval)
	f.drain(s)
	// A restarted console does not open a second one: the file is the state.
	f.drain(f.sender())

	opened := f.incidents()
	if len(opened) != 1 || opened[0].Crew != outbox.MateCrew || opened[0].Kind != outbox.WedgedKind ||
		opened[0].State != store.IncidentOpen {
		t.Fatalf("incidents = %+v, want one open wedged incident on the Mate", opened)
	}
	if !strings.Contains(opened[0].Text, "5m0s") || !strings.Contains(opened[0].Text, matehost.ErrBusy.Error()) {
		t.Fatalf("incident text = %q, want how long and why", opened[0].Text)
	}

	f.idle()
	f.drain(s)
	resolved := f.incidents()
	if len(resolved) != 2 || resolved[1].State != store.IncidentResolved ||
		resolved[1].Crew != outbox.MateCrew || resolved[1].Kind != outbox.WedgedKind {
		t.Fatalf("incidents = %+v, want the wedge resolved by the delivery", resolved)
	}
	if lines := f.delivered(); len(lines) != 1 {
		t.Fatalf("delivered %#v, want the one line", lines)
	}
}

// A Mate that is not running is the other way a line fails to arrive, and it
// waits on the same clock and wedges the same way, naming the cause. One an
// older mate left in a pane counts as not running: nothing reaches it.
func TestAMissingMateKeepsTheLineQueuedAndWedges(t *testing.T) {
	for _, tc := range []struct {
		name, cause string
		meta        map[string]string
	}{
		{"none started", "not running", map[string]string{"harness": "claude"}},
		{"in a pane", "start it again", map[string]string{"harness": "claude", "agent": "mate-" + project, "pane": "w1:p1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if err := f.ws.WriteMateMeta(project, tc.meta); err != nil {
				t.Fatal(err)
			}
			s := f.sender()
			f.assign(s, "crews/k3.status@0", resolveLine)
			f.drain(s)
			f.clock.Advance(outbox.DefaultWedgedAfter)
			f.drain(s)

			if items := f.items(); !items[0].Queued() || !strings.Contains(items[0].LastRefusal, tc.cause) {
				t.Fatalf("outbox = %+v, want the line still queued with the cause", items)
			}
			got := f.incidents()
			if len(got) != 1 || !strings.Contains(got[0].Text, tc.cause) {
				t.Fatalf("incidents = %+v, want a wedged incident naming the cause", got)
			}

			f.mate("claude", "")
			f.drain(s)
			if lines := f.delivered(); len(lines) != 1 {
				t.Fatalf("delivered %#v once the Mate was back, want the line", lines)
			}
		})
	}
}

// Only the oldest queued item is tried per pass: the Mate that just received
// a line is starting a turn, and the next one waits for it.
func TestOnePassTriesOnlyTheOldestItem(t *testing.T) {
	f := newFixture(t)
	s := f.sender()
	f.assign(s, "crews/k3.status@0", "resolve: first")
	f.assign(s, "crews/k9.status@0", "resolve: second")

	f.drain(s)
	if lines := f.delivered(); len(lines) != 1 || lines[0] != deliver.Marker+"resolve: first" {
		t.Fatalf("delivered %#v, want the oldest line alone", lines)
	}
	f.drain(s)
	if lines := f.delivered(); len(lines) != 2 || lines[1] != deliver.Marker+"resolve: second" {
		t.Fatalf("delivered %#v, want the second line on the next pass", lines)
	}
}

// An assign is the captain's keystroke and goes out in manual mode, which is
// where [assign] lives; only a digest is withdrawn in manual mode.
func TestAnAssignIsDeliveredInManualMode(t *testing.T) {
	f := newFixture(t)
	if err := f.ws.SetMode(project, false); err != nil {
		t.Fatal(err)
	}
	s := f.sender()
	f.assign(s, "crews/k3.status@0", resolveLine)
	f.drain(s)
	if lines := f.delivered(); len(lines) != 1 {
		t.Fatalf("delivered %#v, want the assign delivered in manual mode", lines)
	}
}

// A multi-line or empty line is refused at the door, not queued to fail
// forever.
func TestEnqueueRefusesWhatCouldNeverBeSent(t *testing.T) {
	f := newFixture(t)
	s := f.sender()
	for _, req := range []outbox.Request{
		{Source: store.OutboxSourceAssign, Key: "k", Text: "two\nlines"},
		{Source: store.OutboxSourceAssign, Key: "k", Text: "  "},
		{Source: store.OutboxSourceAssign, Key: "", Text: "resolve: x"},
		{Source: "mystery", Key: "k", Text: "resolve: x"},
	} {
		if _, err := s.Enqueue(project, req); err == nil {
			t.Errorf("Enqueue(%+v) accepted it", req)
		}
	}
	if items := f.items(); len(items) != 0 {
		t.Fatalf("outbox = %+v, want nothing queued", items)
	}
}

// Start and Stop are the console's own lifecycle: the loop delivers on its
// own goroutine and stops with the workspace.
func TestStartDeliversAndStopEndsIt(t *testing.T) {
	f := newFixture(t)
	f.assign(f.sender(), "crews/k3.status@0", resolveLine)
	s := f.sender()
	s.Start(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if items := f.items(); len(items) == 1 && items[0].State == store.OutboxSent {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.Stop()
	if lines := f.delivered(); len(lines) != 1 {
		t.Fatalf("delivered %#v, want the running loop to deliver once", lines)
	}
}

func TestMaintenanceHoldsQueuedDeliveryUntilRefreshEnds(t *testing.T) {
	f := newFixture(t)
	release, ok, err := f.ws.TryMateMaintenance(project, true)
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	defer release()
	sender := outbox.New(f.ws, f.deps())
	_, err = sender.Enqueue(project, outbox.Request{Source: store.OutboxSourceAssign, Key: "during-refresh", Text: "resolve: work"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := sender.Attempt(context.Background(), project)
	if err != nil || got.Delivered || len(f.delivered()) != 0 {
		t.Fatalf("sent during refresh: %+v %v", got, err)
	}
	release()
	got, err = sender.Attempt(context.Background(), project)
	if err != nil || !got.Delivered {
		t.Fatalf("lost queue after refresh: %+v %v", got, err)
	}
}

// A digest whose words repeat one already delivered is still delivered: the
// sent.log check that stops a dead sender's line going out twice only
// looks past the offset the item was queued at, so an earlier identical
// line - acknowledged or not - never swallows a new one (CON-75).
func TestARepeatedDigestTextIsDeliveredAgain(t *testing.T) {
	f := newFixture(t)
	s := f.sender()
	f.idle()
	f.assign(s, "crews/k3.status@0", resolveLine)
	f.drain(s)
	if lines := f.delivered(); len(lines) != 1 {
		t.Fatalf("delivered %#v, want the first line once", lines)
	}

	f.assign(s, "crews/k3.status@40", resolveLine)
	got, err := s.Attempt(context.Background(), project)
	if err != nil {
		t.Fatalf("Attempt: %v", err)
	}
	if !got.Delivered || len(f.delivered()) != 2 {
		t.Fatalf("attempt = %+v, delivered %#v; want the repeated line a second time", got, f.delivered())
	}
}

// An outbox written before CON-258 - settled digests still carrying their
// cursor - is compacted by the first pass that finds nothing to send, and
// left alone by the next: a quiet project's file is rewritten once.
func TestDrainCompactsAQuietOutboxOnce(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.ws.MateDir(project), ".outbox")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	at := start.Format(time.RFC3339Nano)
	old := `{"id":1,"at":"` + at + `","source":"digest","key":"d1","text":"x","state":"sent","sent_at":"` + at + `","cursor":{"/w/a.status":7}}` + "\n"
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	s := f.sender()
	f.drain(s)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "cursor") || !strings.Contains(string(data), `"key":"d1"`) {
		t.Fatalf("outbox after a pass = %s, want the sent digest kept without its cursor", data)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Second)
	f.drain(s)
	again, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !again.ModTime().Equal(info.ModTime()) || again.Size() != info.Size() {
		t.Fatal("a compacted quiet outbox was written again")
	}
}
