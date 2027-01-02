package webapp

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/onboard"
)

// A thread is a conversation: a project's Mate, or one of its Crews. A run
// is one turn of it, and an item one row of the turn: what was asked, what
// the agent said, a tool it called.

// stamp is a time as the page reads it.
func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// epoch is what ordinals count from.
var epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// ordinal is the place of the k-th row of what began at at. The page sorts
// by it, so a row keeps its own as others come and go.
func ordinal(at time.Time, k int) int64 {
	return max(0, at.Sub(epoch).Milliseconds())*100_000 + int64(k) + 1
}

// builder makes a thread's projection, row by row.
type builder struct {
	thread   string
	provider string
	model    string
	runs     []obj
	items    []obj
	messages []obj
	requests []obj
	waiting  []waiting
	last     time.Time
	// began is when the run in hand did, rows how many it has.
	began time.Time
	rows  int
	// sent finds the id the page gave a message it sent, so the page knows
	// it again; nil or "" when it was not sent from here.
	sent func(text string, at time.Time) string
	// files parts a message's words from the files that went with it.
	files func(text string) (words string, files []any)
	// fresh is a Mate nobody has written to, except the app (onboard.Greeting),
	// and greetings how often the app has.
	fresh     bool
	greetings int
	// chat is which of the agent's chats this is: one more with each that was
	// put away.
	chat int
}

// waiting is a message the Mate has not started on. The page shows it over
// the composer, as a run of its own that is queued.
type waiting struct {
	run     obj
	message string
	text    string
	held    int  // its id at the host while it waits out its undo, else 0
	last    bool // the last of the queue, the one the host gives back
}

func (b *builder) run() obj { return b.runs[len(b.runs)-1] }

func (b *builder) newRun(at time.Time, message string) obj {
	return obj{
		"id": message + ".run", "threadId": b.thread, "ordinal": ordinal(at, 0),
		"providerInstanceId": b.provider, "modelSelection": obj{"instanceId": b.provider, "model": b.model},
		"providerThreadId": nil, "userMessageId": message,
		"rootNodeId": nil, "activeAttemptId": nil, "status": "running",
		"requestedAt": stamp(at), "startedAt": stamp(at), "completedAt": nil,
		"checkpointId": nil, "contextHandoffId": nil,
	}
}

// begin opens the next run, which answers message.
func (b *builder) begin(at time.Time, message string) {
	b.runs = append(b.runs, b.newRun(at, message))
	b.began, b.rows = at, 0
}

func (b *builder) end(at time.Time, status string) {
	if len(b.runs) == 0 {
		return
	}
	b.run()["status"], b.run()["completedAt"] = status, stamp(at)
}

// item adds a row. ended is zero for one still going.
func (b *builder) item(kind string, at, ended time.Time, status string, more obj) obj {
	it := obj{
		"type": kind, "id": fmt.Sprintf("%s.i%d", b.thread, at.UnixMicro()), "threadId": b.thread, "runId": nil,
		"nodeId": nil, "providerThreadId": nil, "providerTurnId": nil, "nativeItemRef": nil, "parentItemId": nil,
		"ordinal": ordinal(at, b.rows), "status": status, "title": nil,
		"startedAt": stamp(at), "completedAt": nil, "updatedAt": stamp(at),
	}
	if len(b.runs) > 0 {
		it["runId"], it["id"], it["ordinal"] = b.run()["id"], fmt.Sprintf("%s.i%d", b.run()["id"], b.rows), ordinal(b.began, b.rows)
	}
	b.rows++
	if !ended.IsZero() {
		it["completedAt"], it["updatedAt"] = stamp(ended), stamp(ended)
	}
	maps.Copy(it, more)
	b.items = append(b.items, it)
	b.last = at
	return it
}

// words is a message of the captain's as the page shows it.
func (b *builder) words(text string) (string, []any) {
	if b.files != nil {
		if words, files := b.files(text); files != nil {
			return words, files
		}
	}
	return text, []any{}
}

func (b *builder) message(role string, at time.Time, text string, files []any, streaming bool, id, run any) {
	b.messages = append(b.messages, obj{
		"id": id, "threadId": b.thread, "runId": run, "nodeId": nil, "role": role,
		"text": text, "attachments": files, "streaming": streaming, "createdAt": stamp(at), "updatedAt": stamp(at),
		"createdBy": map[string]string{"user": "user", "assistant": "agent"}[role], "creationSource": "web",
	})
}

// messageID is the id the page gave text when it sent it, or one of the
// thread's own.
func (b *builder) messageID(text string, at time.Time) string {
	if b.sent != nil {
		if id := b.sent(text, at); id != "" {
			return id
		}
	}
	return fmt.Sprintf("%s.m%d", b.thread, at.UnixMicro())
}

// asked opens a run with the message it answers. A message that comes
// while the agent works joins the run going on.
func (b *builder) asked(at time.Time, text string) {
	id, intent := b.messageID(text, at), "turn_start"
	if len(b.runs) > 0 && b.run()["status"] == "running" {
		intent = "steer"
	} else {
		b.begin(at, id)
	}
	text, files := b.words(text)
	it := b.item("user_message", at, at, "completed", obj{
		"createdBy": "user", "creationSource": "web", "messageId": id, "inputIntent": intent,
		"text": text, "attachments": files})
	b.message("user", at, text, files, false, id, it["runId"])
}

func (b *builder) said(at time.Time, text string, going bool) {
	status, ended := "completed", at
	if going {
		status, ended = "running", time.Time{}
	}
	it := b.item("assistant_message", at, ended, status, obj{"text": text, "streaming": going})
	it["messageId"] = it["id"].(string) + ".m"
	b.message("assistant", at, text, []any{}, going, it["messageId"], it["runId"])
}

func (b *builder) notice(at time.Time, level, text string) {
	b.item("system_notice", at, at, "completed", obj{"message": text, "level": level})
}

// waits adds a message the Mate has not started on.
func (b *builder) waits(at time.Time, id, text string, held int, last bool) {
	run := b.newRun(at, id)
	run["status"], run["startedAt"], run["queuePosition"] = "queued", nil, len(b.waiting)+1
	b.waiting = append(b.waiting, waiting{run: run, message: id, text: text, held: held, last: last})
	text, files := b.words(text)
	b.message("user", at, text, files, false, id, run["id"])
}

// answerID names the one question each of the page's requests asks.
const answerID = "answer"

// question adds a news: what the Mate asks the captain, which the page
// shows over the composer until it is answered or put aside. answer is one
// on its way, "" when there is none.
func (b *builder) question(n matehost.News, answer string, aside bool) {
	id := fmt.Sprintf("%s.news%d", b.thread, n.ID)
	req := obj{"id": id, "nodeId": id + ".node", "providerTurnId": nil, "nativeRequestRef": nil, "kind": "user_input",
		"status": "expired", "responseCapability": obj{"type": "message"},
		"createdAt": stamp(n.OpenedAt), "resolvedAt": stamp(n.At)}
	row, ended := "completed", any(stamp(n.At))
	if answer == "" && !n.Owed() {
		answer = n.Answer
	}
	switch {
	case answer != "":
		if words, _ := b.words(answer); words != "" {
			answer = words
		}
		req["status"], req["answers"] = "resolved", obj{answerID: answer}
	case n.Owed() && aside:
		req["status"], row = "cancelled", "cancelled"
	case n.Owed():
		req["status"], req["resolvedAt"], row, ended = "pending", nil, "waiting", nil
	}
	// The question first: the thread's row of it has room for one line.
	text := []string{cmp.Or(strings.TrimSpace(n.Question), n.Title)}
	if len(n.Context) > 0 {
		text = append(text, "")
	}
	for _, line := range n.Context {
		text = append(text, "- "+line)
	}
	for _, note := range n.Notes {
		if n.Owed() && note.At.After(n.AnsweredAt) { // what it says since, asking again
			text = append(text, "", note.Text)
		}
	}
	ask := obj{"id": answerID, "header": fmt.Sprintf("#%d · %s", n.ID, n.Title), "question": strings.TrimSpace(strings.Join(text, "\n"))}
	options := []any{}
	for _, o := range n.Options {
		label := strings.ToUpper(o.Key) + ". " + o.Text
		about := label // the page leaves out one that says the same
		if o.Recommended {
			about = "Mate khuyên chọn"
		}
		options = append(options, obj{"label": label, "description": about, "value": o.Answer()})
	}
	ask["options"] = options
	if n.Proposal != "" {
		ask["initialAnswer"] = n.Proposal
	}
	b.requests = append(b.requests, req)
	b.items = append(b.items, obj{
		"type": "user_input_request", "id": id + ".row", "threadId": b.thread, "runId": nil,
		"nodeId": nil, "providerThreadId": nil, "providerTurnId": nil, "nativeItemRef": nil, "parentItemId": nil,
		"ordinal": ordinal(n.OpenedAt, 99_998), "status": row, "title": nil,
		"startedAt": stamp(n.OpenedAt), "completedAt": ended, "updatedAt": stamp(n.At),
		"requestId": id, "questions": []any{ask}, "responseMode": "message",
	})
}

// pending is the oldest question the page still asks, nil when none.
func (b *builder) pending() any {
	for _, r := range b.requests {
		if r["status"] == "pending" {
			return obj{"id": r["id"], "kind": r["kind"], "createdAt": r["createdAt"], "blocking": false}
		}
	}
	return nil
}

// shellTools are the tools that run a command, in each harness's own name.
var shellTools = map[string]bool{"Bash": true, "shell": true, "exec_command": true, "commandExecution": true, "run_command": true}

func (b *builder) tool(at, ended time.Time, name, detail, status string) obj {
	if shellTools[name] {
		return b.item("command_execution", at, ended, status, obj{"input": detail})
	}
	return b.item("dynamic_tool", at, ended, status, obj{"toolName": name, "input": obj{"detail": detail}})
}

// historyLimit is how many of a Mate's turns the page looks back over.
const historyLimit = 200

// shown reports whether a finished turn is in the chat: what mate's other
// pages show there (matehost.Item.InChat), and what was said of a news,
// which they show in its topic and this page has no other place for.
func shown(it matehost.Item) bool {
	return it.InChat() || it.News != 0 && (it.Source == matehost.SourceCaptain || !it.Silent && !matehost.Silent(it.Reply))
}

// newsText is an answer to a news as the thread shows it.
func newsText(news int, text string) string { return fmt.Sprintf("#%d · %s", news, text) }

// mateThread is the Mate's chat: its turns, the one it is on, what it asks,
// and what waits for it.
func (b *builder) mateThread(turns []matehost.Item, now mateNow, news []matehost.News, aside map[int]time.Time) {
	var last time.Time
	for _, it := range turns {
		last = it.At
		if shown(it) {
			b.turn(it)
		}
	}
	if it := now.turn; it != nil && it.At.After(last) && (!it.Done || shown(*it)) {
		b.turn(*it)
	}
	theirs := func(it matehost.Item) bool { return it.Source == matehost.SourceCaptain && !greeted(it.Text) }
	b.fresh = len(turns) < historyLimit && !slices.ContainsFunc(turns, theirs) && (now.turn == nil || !theirs(*now.turn)) &&
		!slices.ContainsFunc(now.queue, func(text string) bool { return !greeted(text) }) &&
		!slices.ContainsFunc(now.held, func(h matehost.Held) bool { return !greeted(h.Text) })
	answers := map[int]string{}
	at := b.last
	for i, text := range now.queue {
		if greeted(text) {
			continue
		}
		at = at.Add(time.Millisecond)
		b.waits(at, b.messageID(text, time.Now()), text, 0, i == len(now.queue)-1)
	}
	for _, h := range now.held {
		text := h.Text
		if greeted(text) { // on its way: nothing to take back, and no words of theirs
			b.turn(matehost.Item{At: h.At, Source: matehost.SourceCaptain, Text: text})
			continue
		}
		switch h.Kind {
		case matehost.HeldAnswer:
			answers[h.News], text = h.Text, newsText(h.News, h.Text)
		case matehost.HeldOkay:
			continue
		}
		b.waits(h.At, b.messageID(text, h.At), text, h.ID, false)
	}
	for _, n := range news {
		old := len(b.runs) == 0 || n.OpenedAt.Before(epoch) || ordinal(n.OpenedAt, 0) < b.first()
		if n.Owed() || !old {
			b.question(n, answers[n.ID], !aside[n.ID].IsZero() && !n.At.After(aside[n.ID]))
		}
	}
	slices.SortStableFunc(b.items, func(x, y obj) int { return cmp.Compare(x["ordinal"].(int64), y["ordinal"].(int64)) })
}

// first is where the thread's first run starts: the page may keep what an
// earlier read showed before it.
func (b *builder) first() int64 {
	if len(b.runs) == 0 {
		return 0
	}
	return b.runs[0]["ordinal"].(int64)
}

// greeted reports whether a message is the one the app sends a new Mate.
func greeted(text string) bool { _, ok := onboard.Greeted(text); return ok }

// turn is one of the Mate's turns, done or going.
func (b *builder) turn(it matehost.Item) {
	if done, ok := onboard.Greeted(it.Text); ok && it.Source == matehost.SourceCaptain {
		// One id while it waits at the host and once it runs, though the
		// time is another: to the page it is the same turn.
		b.greetings++
		b.begin(it.At, fmt.Sprintf("%s.greeting%d", b.thread, b.greetings))
		for _, text := range done {
			b.notice(it.At, "info", text)
		}
	} else if it.Source == matehost.SourceApp {
		b.begin(it.At, fmt.Sprintf("%s.m%d", b.thread, it.At.UnixMicro()))
		b.notice(it.At, "info", matehost.Summary(it.Text))
	} else if it.News != 0 {
		b.asked(it.At, newsText(it.News, it.Text))
	} else {
		b.asked(it.At, it.Text)
	}
	at := it.At
	for _, t := range it.Tools {
		if !t.Started.IsZero() {
			at = t.Started
		}
		ended, status := at.Add(time.Duration(t.MS)*time.Millisecond), "completed"
		switch {
		case t.Error:
			status = "failed"
		case !t.Done && !it.Done:
			ended, status = time.Time{}, "running"
		}
		b.tool(at, ended, t.Name, t.Detail, status)
		if !ended.IsZero() {
			at = ended
		}
	}
	if !it.Done {
		if text := it.Reply[min(it.Lead, len(it.Reply)):]; strings.TrimSpace(text) != "" {
			b.said(at, text, true)
		}
		return
	}
	ended := it.At.Add(time.Duration(it.MS) * time.Millisecond)
	if it.Reply != "" && it.Reply != it.Error {
		b.said(ended, it.Reply, false)
	}
	switch {
	case it.Error != "":
		b.notice(ended, "error", it.Error)
		b.end(ended, "failed")
	case it.Interrupted:
		b.end(ended, "interrupted")
	default:
		b.end(ended, "completed")
	}
}

// allRuns are the thread's runs and those that wait.
func (b *builder) allRuns() []obj {
	all := slices.Clone(b.runs)
	for _, w := range b.waiting {
		all = append(all, w.run)
	}
	return all
}

// changes are the events that take the page from the thread as it was to
// the thread as it is: a run, message or row that is new or no longer the
// same. ok is false when some went away, which only a snapshot can say.
func (b *builder) changes(was *builder, at string) (events []any, ok bool) {
	if b.chat != was.chat {
		return nil, false
	}
	ok = true
	diff := func(was, now []obj, fresh, changed string) {
		old := make(map[any]obj, len(was))
		for _, v := range was {
			old[v["id"]] = v
		}
		for _, v := range now {
			before, seen := old[v["id"]]
			delete(old, v["id"])
			if seen && reflect.DeepEqual(v, before) {
				continue
			}
			kind := changed
			if !seen {
				kind = fresh
			}
			events = append(events, obj{"id": fmt.Sprintf("%s.e%d", b.thread, eventCount.Add(1)), "type": kind,
				"threadId": b.thread, "occurredAt": at, "payload": v})
		}
		for _, v := range old {
			// One older than all that was read now is only out of reach.
			if n, has := v["ordinal"].(int64); has && n >= b.first() {
				ok = false
			}
		}
	}
	diff(was.allRuns(), b.allRuns(), "run.created", "run.updated")
	diff(was.messages, b.messages, "message.updated", "message.updated")
	diff(was.requests, b.requests, "runtime-request.updated", "runtime-request.updated")
	diff(was.items, b.items, "turn-item.updated", "turn-item.updated")
	return events, ok
}

// eventCount numbers the events, over all threads.
var eventCount atomic.Int64

// crewLimit is how many lines of a Crew's log the page looks back over.
const crewLimit = 4000

// crewThread is a Crew's own words and steps: its host's log, at path.
func (b *builder) crewThread(path string) {
	items, _ := crewhost.TailFile(path, crewLimit)
	if len(items) == crewLimit { // cut: begin at a message, so rows keep their ids
		first := slices.IndexFunc(items, func(it crewhost.Item) bool { return it.Kind == crewhost.ItemAsked })
		items = items[max(0, first):]
	}
	steps := map[string]obj{}
	finish := func(id string, at time.Time, status string) {
		if step := steps[id]; step != nil {
			step["status"], step["completedAt"], step["updatedAt"] = status, stamp(at), stamp(at)
			delete(steps, id)
		}
	}
	for _, it := range items {
		switch it.Kind {
		case string(harness.DirectSaid), string(harness.DirectStep), string(harness.DirectTurnEnd), crewhost.ItemExit:
			// Claude's log does not say a step ended: the agent going on does.
			for id := range steps {
				finish(id, it.At, "completed")
			}
		}
		switch it.Kind {
		case crewhost.ItemAsked:
			b.asked(it.At, it.Text)
		case string(harness.DirectSaid):
			b.said(it.At, it.Text, false)
		case string(harness.DirectStep):
			steps[it.ID] = b.tool(it.At, time.Time{}, it.Name, it.Text, "running")
		case string(harness.DirectStepEnd):
			status := "completed"
			if it.Failed {
				status = "failed"
			}
			finish(it.ID, it.At, status)
		case string(harness.DirectTurnEnd):
			switch {
			case it.Failed && it.Text == harness.DirectInterrupted:
				b.end(it.At, "interrupted")
			case it.Failed:
				b.notice(it.At, "error", it.Text)
				b.end(it.At, "failed")
			default:
				b.end(it.At, "completed")
			}
		case string(harness.DirectNeeds), string(harness.DirectRefused):
			b.notice(it.At, "warning", it.Text)
		case crewhost.ItemExit:
			if len(b.runs) > 0 && b.run()["status"] == "running" {
				b.end(it.At, "interrupted")
			}
		}
	}
}

// oldCrew is a Crew an older mate ran in a pane, which left no log: its brief.
func (b *builder) oldCrew(crewDir string) {
	brief := filepath.Join(crewDir, "brief.md")
	text, err := os.ReadFile(brief)
	info, statErr := os.Stat(brief)
	if err != nil || statErr != nil || strings.TrimSpace(string(text)) == "" {
		return
	}
	b.asked(info.ModTime(), string(text))
	b.end(info.ModTime(), "completed")
}

// projection is the whole thread as the page wants it.
func (b *builder) projection(thread obj) obj {
	visible := make([]obj, 0, len(b.items))
	for i, it := range b.items {
		visible = append(visible, obj{"position": i, "visibility": "local", "sourceThreadId": b.thread,
			"sourceItemId": it["id"], "item": it})
	}
	none := []any{}
	return obj{
		"thread": thread, "runs": list(b.allRuns()), "attempts": none, "nodes": none, "subagents": none,
		"providerSessions": none, "providerThreads": none, "providerTurns": none, "runtimeRequests": list(b.requests),
		"messages": list(b.messages), "plans": none, "turnItems": list(b.items),
		"checkpointScopes": none, "checkpoints": none, "contextHandoffs": none, "contextTransfers": none,
		"visibleTurnItems": visible, "updatedAt": thread["updatedAt"],
	}
}

// list is v, empty rather than null on the wire.
func list(v []obj) []obj { return append([]obj{}, v...) }
