package main

import (
	"context"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/deliver"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// The message box's resolve through the Console's own ActionFunc (mvp.md
// task 15), over a played Mate host. What is under test is the whole bridge -
// reach the agent, verify it can take the line, hand it over, record. Reply
// and peek, which go to a crew, are internal/core's
// TestReplyAndPeekReachADirectCrew.

// boxFixture is a workspace with a started Mate and one recorded crew with a
// question - the state a reader is in when they press a key on a box entry.
// The crew has a record and no host: a resolve goes to the Mate.
type boxFixture struct {
	ws     *store.Workspace
	deps   spawn.Deps
	action coreapi.ActionFunc
	// mate is the name of the Mate's agent.
	mate string
}

// host is the Mate's host: the one of its last start.
func (f boxFixture) host() *matehosttest.Host { return playedMate(f.deps) }

func newBoxFixture(t *testing.T) boxFixture {
	t.Helper()
	ws, deps := consoleFixture(t, "shop")
	action := engineAction(t, ws, deps)

	if _, err := action(context.Background(), coreapi.ActionRequest{
		Action: coreapi.ActionStart, Target: "shop", TargetKind: "mate",
	}); err != nil {
		t.Fatalf("start the Mate: %v", err)
	}
	meta, err := ws.ReadMateMeta("shop")
	if err != nil {
		t.Fatalf("ReadMateMeta: %v", err)
	}
	recordCrew(t, ws, "shop", "k3", map[string]string{spawn.MetaTask: "pick a database"})
	if err := ws.AppendStatus("shop", "k3", "needs-decision: pick A or B"); err != nil {
		t.Fatalf("AppendStatus: %v", err)
	}
	return boxFixture{ws: ws, deps: deps, action: action, mate: meta[spawn.MetaAgent]}
}

// resolveRequest is the request the rail builds for the one inbox item
// (internal/ui/console/box_keys.go's boxResolveChoice), read off the same
// query.BoxView the rail draws so the test cannot invent a line the console
// would never send. It reads Inbox, not Entries: that is what the rail
// draws, and an item that is not in the inbox is not one a reader can act
// on.
func (f boxFixture) resolveRequest(t *testing.T) coreapi.ActionRequest {
	t.Helper()
	box := query.LoadBox(f.ws, "shop")
	if !box.IsKnown() {
		t.Fatalf("LoadBox: %s", box.Reason)
	}
	if len(box.Value.Inbox) != 1 {
		t.Fatalf("inbox = %+v, want exactly the one needs-decision item", box.Value.Inbox)
	}
	e := box.Value.Inbox[0]
	if e.Verb != "needs-decision" || !e.Resolvable() {
		t.Fatalf("inbox item = %+v, want a resolvable needs-decision", e)
	}
	return coreapi.ActionRequest{
		Action: coreapi.ActionResolve, Target: "shop", TargetKind: "project",
		Crew: e.Crew, Input: e.Resolve, Key: e.AssignKey,
	}
}

func sentLines(t *testing.T, ws *store.Workspace) []store.SentEntry {
	t.Helper()
	entries, _, err := ws.ReadSent("shop", 0)
	if err != nil {
		t.Fatalf("ReadSent: %v", err)
	}
	return entries
}

// TestConsoleBoxResolveSendsTheResolveLineAndRecordsIt is Enter on an inbox
// item: the marked `resolve:` line reaches the Mate carrying the
// crew's own question, the file to read, and the command that answers the
// crew. The status text is quoted rather than copied as the record: the file
// the line points at is still the record, which is why the path is there.
func TestConsoleBoxResolveSendsTheResolveLineAndRecordsIt(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	wantResolve := query.BoxResolveLine("shop", "k3", "pick A or B", f.ws.CrewStatus("shop", "k3"))
	req := f.resolveRequest(t)
	if req.Input != wantResolve {
		t.Fatalf("resolve line = %q, want %q", req.Input, wantResolve)
	}
	for _, part := range []string{
		`resolve: k3 asked: "pick A or B"`,
		"read " + f.ws.CrewStatus("shop", "k3"),
		`answer what the brief leaves to you with mate send shop k3 "<one line>"`,
		// CON-93: the line hands over the question, not a captain's decision.
		"a decides: captain choice goes to the captain as news",
	} {
		if !strings.Contains(wantResolve, part) {
			t.Errorf("resolve line %q does not carry %q", wantResolve, part)
		}
	}
	if strings.Contains(wantResolve, ", decide,") {
		t.Errorf("resolve line %q still tells the Mate to decide", wantResolve)
	}

	out, err := f.action(context.Background(), req)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if !strings.HasPrefix(out, "sent to "+f.mate) {
		t.Errorf("outcome = %q, want it to say the line was sent to the idle Mate at once", out)
	}

	if lines := f.host().Lines(); len(lines) != 1 || lines[0] != deliver.Marker+wantResolve {
		t.Fatalf("delivered %q to the Mate, want the marker then the resolve line, once", lines)
	}

	sent := sentLines(t, f.ws)
	if len(sent) != 1 {
		t.Fatalf("sent.log = %+v, want exactly one line", sent)
	}
	if sent[0].Source != store.SourceApp || sent[0].Target != store.TargetMate {
		t.Errorf("sent.log line = %+v, want app -> mate", sent[0])
	}
	if sent[0].Text != wantResolve {
		t.Errorf("sent.log text = %q, want the resolve line without the marker", sent[0].Text)
	}
	// The path in the line must be absolute: the Mate's cwd is its own
	// workspace directory, not the project's, so `crews/k3.status` (relative
	// to the project) resolves to nothing there.
	if !strings.Contains(wantResolve, "read "+f.ws.Root()) {
		t.Fatalf("resolve line %q does not name a path rooted at the workspace (%s)", wantResolve, f.ws.Root())
	}
}

// TestConsoleBoxResolveEmptiesTheInbox is rule 1 of the inbox, end to end
// through the action seam: the crew's own next status line is what closes
// the item, and `resolve` on its own does not - handing the question to the
// Mate is not an answer to the crew.
func TestConsoleBoxResolveEmptiesTheInbox(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	if _, err := f.action(context.Background(), f.resolveRequest(t)); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	box := query.LoadBox(f.ws, "shop")
	if len(box.Value.Inbox) != 1 {
		t.Fatalf("inbox after a resolve = %+v, want the item still open until the crew is answered", box.Value.Inbox)
	}
	if err := f.ws.AppendSent("shop", store.SentEntry{
		Source: store.SourceMate, Target: store.CrewTarget("k3"), Text: "go with A",
	}); err != nil {
		t.Fatalf("AppendSent: %v", err)
	}
	box = query.LoadBox(f.ws, "shop")
	if len(box.Value.Inbox) != 0 {
		t.Fatalf("inbox after the Mate answered = %+v, want empty", box.Value.Inbox)
	}
	if len(box.Value.Entries) == 0 {
		t.Fatal("the merged log is empty; the inbox filter must not shrink the record")
	}
}

// TestConsoleBoxResolveQueuesBehindTheCaptainsMessage is the rule mvp.md
// section 4 puts on the Mate - the captain's own message goes first - under
// task 30's queue: an assign that meets one waiting for its turn is not
// refused, it waits in the Mate's outbox, leaves no trace in sent.log (the
// box must never show the Mate a message no agent received), and the inbox
// row says it is queued. Once the message is gone the console's sender loop
// delivers it exactly once, and the row says when.
func TestConsoleBoxResolveQueuesBehindTheCaptainsMessage(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	f.host().Set(matehost.State{Queued: 1})
	req := f.resolveRequest(t)

	out, err := f.action(context.Background(), req)
	if err != nil {
		t.Fatalf("resolve behind the captain's message: %v", err)
	}
	if !strings.HasPrefix(out, "queued for the Mate") || !strings.Contains(out, matehost.ErrQueued.Error()) {
		t.Errorf("outcome = %q, want it queued and why", out)
	}
	if lines := f.host().Lines(); len(lines) != 0 {
		t.Fatalf("a queued resolve delivered %q to the Mate before the captain's message", lines)
	}
	if sent := sentLines(t, f.ws); len(sent) != 0 {
		t.Fatalf("a queued resolve wrote %+v to sent.log, want nothing", sent)
	}
	items, err := f.ws.ReadOutbox("shop")
	if err != nil {
		t.Fatalf("ReadOutbox: %v", err)
	}
	if len(items) != 1 || !items[0].Queued() || items[0].Key != req.Key || items[0].Text != req.Input ||
		!strings.Contains(items[0].LastRefusal, "message") {
		t.Fatalf("outbox = %+v, want the resolve line queued under its entry's key with the refusal", items)
	}
	row := f.inboxRow(t)
	if row.Assigned.State != query.BoxAssignQueued {
		t.Fatalf("inbox row = %+v, want it marked assigned, queued", row)
	}

	// The captain's message had its turn and that turn ended: the console's
	// loop, not another keystroke, delivers the assign.
	f.host().Set(matehost.State{})
	loop := spawn.MateOutbox(f.ws, f.deps)
	for i := 0; i < 3; i++ {
		if err := loop.Drain(context.Background()); err != nil {
			t.Fatalf("Drain: %v", err)
		}
	}
	lines := f.host().Lines()
	if len(lines) != 1 || lines[0] != deliver.Marker+req.Input {
		t.Fatalf("delivered %q to the Mate, want the marked resolve line exactly once", lines)
	}
	sent := sentLines(t, f.ws)
	if len(sent) != 1 || sent[0].Source != store.SourceApp || sent[0].Target != store.TargetMate || sent[0].Text != req.Input {
		t.Fatalf("sent.log = %+v, want the one app -> mate line", sent)
	}
	row = f.inboxRow(t)
	if row.Assigned.State != query.BoxAssignSent || row.Assigned.SentAt.IsZero() {
		t.Fatalf("inbox row = %+v, want it marked assigned with a time - and still in the inbox", row)
	}
}

// TestConsoleBoxResolveQueuesBehindABusyMate is the case task 24 measured
// four or five times in a row: the Mate mid-turn. The assign returns at once,
// queued, instead of refusing.
func TestConsoleBoxResolveQueuesBehindABusyMate(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	f.host().Set(matehost.State{Busy: true})

	out, err := f.action(context.Background(), f.resolveRequest(t))
	if err != nil {
		t.Fatalf("resolve into a busy Mate: %v", err)
	}
	if !strings.Contains(out, "queued for the Mate ("+matehost.ErrBusy.Error()+")") {
		t.Errorf("outcome = %q, want it queued behind the turn", out)
	}
	if lines := f.host().Lines(); len(lines) != 0 {
		t.Fatalf("delivered %q to a Mate mid-turn", lines)
	}
}

// TestConsoleBoxResolveTwiceQueuesOnce is the dedup: the same inbox entry
// assigned again, while queued or after it was sent, is not queued a second
// time, and the outcome says when it was.
func TestConsoleBoxResolveTwiceQueuesOnce(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	f.host().Set(matehost.State{Busy: true})
	req := f.resolveRequest(t)
	if _, err := f.action(context.Background(), req); err != nil {
		t.Fatalf("first resolve: %v", err)
	}
	out, err := f.action(context.Background(), req)
	if err != nil {
		t.Fatalf("second resolve: %v", err)
	}
	if !strings.HasPrefix(out, "already assigned ") || !strings.Contains(out, "still queued") {
		t.Errorf("outcome = %q, want \"already assigned HH:MM\" and that it is still queued", out)
	}

	f.host().Set(matehost.State{})
	out, err = f.action(context.Background(), req)
	if err != nil {
		t.Fatalf("third resolve: %v", err)
	}
	if !strings.HasPrefix(out, "already assigned ") || !strings.Contains(out, ", sent ") {
		t.Errorf("outcome = %q, want \"already assigned HH:MM\" and when it was sent", out)
	}
	if _, err := f.action(context.Background(), req); err != nil {
		t.Fatalf("fourth resolve: %v", err)
	}
	if lines := f.host().Lines(); len(lines) != 1 {
		t.Fatalf("delivered %q to the Mate across four presses, want one line", lines)
	}
	items, err := f.ws.ReadOutbox("shop")
	if err != nil {
		t.Fatalf("ReadOutbox: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("outbox = %+v, want one item", items)
	}
}

func (f boxFixture) inboxRow(t *testing.T) query.BoxEntry {
	t.Helper()
	box := query.LoadBox(f.ws, "shop")
	if !box.IsKnown() || len(box.Value.Inbox) != 1 {
		t.Fatalf("inbox = %+v (%s), want the one item still waiting", box.Value.Inbox, box.Reason)
	}
	return box.Value.Inbox[0]
}
