package webapp

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/matehost"
)

// A thread is a conversation: a project's Mate, or one of its Crews. A run
// is one turn of it, and an item one row of the turn: what was asked, what
// the agent said, a tool it called.

// stamp is a time as the page reads it.
func stamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// builder makes a thread's projection, row by row.
type builder struct {
	thread   string
	provider string
	model    string
	runs     []obj
	items    []any
	messages []any
	last     time.Time
	// sent finds the id the page gave a message it sent, so the page knows
	// it again; nil or "" when it was not sent from here.
	sent func(text string, at time.Time) string
}

func (b *builder) run() obj { return b.runs[len(b.runs)-1] }

// begin opens the next run, which answers message.
func (b *builder) begin(at time.Time, message string) {
	n := len(b.runs) + 1
	b.runs = append(b.runs, obj{
		"id": fmt.Sprintf("%s.run%d", b.thread, n), "threadId": b.thread, "ordinal": n,
		"providerInstanceId": b.provider, "modelSelection": obj{"instanceId": b.provider, "model": b.model},
		"providerThreadId": nil, "userMessageId": message,
		"rootNodeId": nil, "activeAttemptId": nil, "status": "running",
		"requestedAt": stamp(at), "startedAt": stamp(at), "completedAt": nil,
		"checkpointId": nil, "contextHandoffId": nil,
	})
}

func (b *builder) end(at time.Time, status string) {
	if len(b.runs) == 0 {
		return
	}
	b.run()["status"], b.run()["completedAt"] = status, stamp(at)
}

// item adds a row. ended is zero for one still going.
func (b *builder) item(kind string, at, ended time.Time, status string, more obj) obj {
	n := len(b.items)
	it := obj{
		"type": kind, "id": fmt.Sprintf("%s.i%d", b.thread, n), "threadId": b.thread, "runId": nil,
		"nodeId": nil, "providerThreadId": nil, "providerTurnId": nil, "nativeItemRef": nil, "parentItemId": nil,
		"ordinal": n, "status": status, "title": nil,
		"startedAt": stamp(at), "completedAt": nil, "updatedAt": stamp(at),
	}
	if len(b.runs) > 0 {
		it["runId"] = b.run()["id"]
	}
	if !ended.IsZero() {
		it["completedAt"], it["updatedAt"] = stamp(ended), stamp(ended)
	}
	for k, v := range more {
		it[k] = v
	}
	b.items = append(b.items, it)
	b.last = at
	return it
}

func (b *builder) message(role string, at time.Time, text string, streaming bool, item obj) {
	b.messages = append(b.messages, obj{
		"id": item["messageId"], "threadId": b.thread, "runId": item["runId"], "nodeId": nil, "role": role,
		"text": text, "attachments": []any{}, "streaming": streaming, "createdAt": stamp(at), "updatedAt": stamp(at),
		"createdBy":      map[string]string{"user": "user"}[role] + map[string]string{"assistant": "agent"}[role],
		"creationSource": "web",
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
	return fmt.Sprintf("%s.m%d", b.thread, len(b.items))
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
	it := b.item("user_message", at, at, "completed", obj{
		"createdBy": "user", "creationSource": "web", "messageId": id, "inputIntent": intent,
		"text": text, "attachments": []any{}})
	b.message("user", at, text, false, it)
}

func (b *builder) said(at time.Time, text string, going bool) {
	id, status, ended := fmt.Sprintf("%s.m%d", b.thread, len(b.items)), "completed", at
	if going {
		status, ended = "running", time.Time{}
	}
	it := b.item("assistant_message", at, ended, status, obj{"messageId": id, "text": text, "streaming": going})
	b.message("assistant", at, text, going, it)
}

func (b *builder) notice(at time.Time, level, text string) {
	b.item("system_notice", at, at, "completed", obj{"message": text, "level": level})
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

// mateThread is the Mate's chat, as mate's other pages show it
// (matehost.Item.InChat): its host's history file, then the turn it is on.
func (b *builder) mateThread(mateDir string) {
	for _, it := range matehost.History(matehost.HistoryPath(mateDir), historyLimit) {
		if it.InChat() {
			b.turn(it)
		}
	}
}

// turn is one of the Mate's turns, done or going.
func (b *builder) turn(it matehost.Item) {
	if it.Source == matehost.SourceApp {
		b.begin(it.At, fmt.Sprintf("%s.m%d", b.thread, len(b.items)))
		b.notice(it.At, "info", matehost.Summary(it.Text))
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

// and is the thread with one more turn: the one the Mate is on. The
// thread itself, built from the history file, stays as it is.
func (b *builder) and(it matehost.Item) *builder {
	n := *b
	n.runs, n.items, n.messages = b.runs[:len(b.runs):len(b.runs)], b.items[:len(b.items):len(b.items)], b.messages[:len(b.messages):len(b.messages)]
	n.turn(it)
	return &n
}

// changes are the events that take the page from the thread as it was to
// the thread as it is: a run, message or row that is new or no longer the
// same. ok is false when rows went away, which only a snapshot can say.
func (b *builder) changes(was *builder, at string) (events []any, ok bool) {
	if len(b.items) < len(was.items) || len(b.runs) < len(was.runs) || len(b.messages) < len(was.messages) {
		return nil, false
	}
	add := func(kind string, v any) {
		events = append(events, obj{"id": fmt.Sprintf("%s.e%d", b.thread, time.Now().UnixNano()), "type": kind,
			"threadId": b.thread, "occurredAt": at, "payload": v})
	}
	for i, r := range b.runs {
		if i >= len(was.runs) {
			add("run.created", r)
		} else if !reflect.DeepEqual(r, was.runs[i]) {
			add("run.updated", r)
		}
	}
	for i, m := range b.messages {
		if i >= len(was.messages) || !reflect.DeepEqual(m, was.messages[i]) {
			add("message.updated", m)
		}
	}
	for i, it := range b.items {
		if i >= len(was.items) || !reflect.DeepEqual(it, was.items[i]) {
			add("turn-item.updated", it)
		}
	}
	return events, true
}

// crewThread is a Crew's own words and steps: its host's log. A Crew an
// older mate ran in a pane left none, and shows its brief and what it
// reported.
func (b *builder) crewThread(crewDir string) {
	items, _ := crewhost.Tail(crewDir, 2000)
	if len(items) == 0 {
		b.oldCrew(crewDir)
		return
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
			if it.Failed {
				b.notice(it.At, "error", it.Text)
				b.end(it.At, "failed")
			} else {
				b.end(it.At, "completed")
			}
		case string(harness.DirectNeeds), string(harness.DirectRefused):
			b.notice(it.At, "warning", it.Text)
		case crewhost.ItemExit:
			b.end(it.At, "interrupted")
		}
	}
}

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
	runs, visible := make([]any, 0, len(b.runs)), make([]any, 0, len(b.items))
	for _, r := range b.runs {
		runs = append(runs, r)
	}
	for i, it := range b.items {
		visible = append(visible, obj{"position": i, "visibility": "local", "sourceThreadId": b.thread,
			"sourceItemId": it.(obj)["id"], "item": it})
	}
	none := []any{}
	return obj{
		"thread": thread, "runs": runs, "attempts": none, "nodes": none, "subagents": none,
		"providerSessions": none, "providerThreads": none, "providerTurns": none, "runtimeRequests": none,
		"messages": append([]any{}, b.messages...), "plans": none, "turnItems": append([]any{}, b.items...),
		"checkpointScopes": none, "checkpoints": none, "contextHandoffs": none, "contextTransfers": none,
		"visibleTurnItems": visible, "updatedAt": thread["updatedAt"],
	}
}
