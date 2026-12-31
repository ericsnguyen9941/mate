package claude

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

// claudeDirect is Claude's DirectAgent: `claude -p` with stream-json both
// ways, one process for the whole session. Measured on Claude Code 2.1.352
// under a Crew's own flags (docs/research/agent-data-channel-2026-12-30.md):
// the brief, CLAUDE.md, project skills, hooks and .mcp.json load as in a
// pane, no dialog waits for a key, and work left in the background wakes the
// agent after its turn.
type claudeDirect struct{}

// directFlags make a launch a conversation over pipes.
// --replay-user-messages echoes each message as the agent takes it, which
// is the proof of delivery.
var directFlags = []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--replay-user-messages"}

// Direct implements harness.DirectAgent. The launch's own flags stay:
// brief, settings, model, permission bypass and session are the Crew's.
func (claudeDirect) Direct(spec harness.DirectSpec) (harness.DirectLaunch, error) {
	return harness.DirectLaunch{
		Args: append(append([]string(nil), spec.Launch...), directFlags...),
		Conn: &directConn{},
	}, nil
}

// directConn reads Claude's events. Claude says nothing until the first
// message, and opens every turn - its own ones too - with system/init.
type directConn struct {
	opened     bool
	turning    bool
	interrupts int
	// cut is whether the running turn was asked to end.
	cut bool
	// stopped is Stop: nothing more is said, and no turn goes on.
	stopped    bool
	background int
	// needed is the need the running turn already reported, so its result
	// does not report it twice.
	needed harness.DirectNeed
}

// Open implements harness.DirectConn: Claude needs no greeting.
func (c *directConn) Open() [][]byte { return nil }

type directText struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Say implements harness.DirectConn. The message's uuid is its ID; Claude
// keeps it on the echo and in the session, which is why Again needs nothing
// here. Measured on 2.1.352 (2026-12-30) with --resume: a uuid whose turn the
// session finished is echoed and starts no turn; one whose turn a kill -9 cut
// off runs again, and the session still holds the message once.
func (c *directConn) Say(m harness.DirectMessage) [][]byte {
	if c.stopped {
		return nil
	}
	return directLines(map[string]any{"type": "user", "uuid": m.ID, "message": directText{"user", m.Text}})
}

// Interrupt implements harness.DirectConn.
func (c *directConn) Interrupt() [][]byte {
	if !c.turning {
		return nil
	}
	c.interrupts++
	c.cut = true
	return directLines(map[string]any{
		"type":       "control_request",
		"request_id": fmt.Sprintf("interrupt-%d", c.interrupts),
		"request":    map[string]any{"subtype": "interrupt"},
	})
}

// Stop implements harness.DirectConn. Claude queues what it was given while a
// turn ran and starts the next turn with it, so that turn is interrupted as
// it starts.
func (c *directConn) Stop() [][]byte {
	c.stopped = true
	return c.Interrupt()
}

// directLine is what StreamEvent leaves out of a line: what only a held
// process sends.
type directLine struct {
	UUID     string `json:"uuid"`
	IsReplay bool   `json:"isReplay"`
	Parent   string `json:"parent_tool_use_id"`
	Model    string `json:"model"`
	// Error is an assistant message's `error`, a word such as
	// authentication_failed; a control_response's is under Response.
	Error     json.RawMessage   `json:"error"`
	Tasks     []json.RawMessage `json:"tasks"`
	APIStatus int               `json:"api_error_status"`
	RequestID string            `json:"request_id"`
	Request   struct {
		Subtype  string          `json:"subtype"`
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
	} `json:"request"`
}

// Read implements harness.DirectConn.
func (c *directConn) Read(line []byte) ([]harness.DirectEvent, [][]byte) {
	ev, ok := ParseStreamLine(line)
	if !ok {
		return nil, nil
	}
	var l directLine
	_ = json.Unmarshal(line, &l)
	switch ev.Type {
	case "system":
		out := c.system(ev, l)
		if c.stopped && ev.Subtype == "init" {
			return out, c.Interrupt()
		}
		return out, nil
	case "user":
		var out []harness.DirectEvent
		if l.IsReplay && l.UUID != "" {
			out = append(out, harness.DirectEvent{Kind: harness.DirectTook, ID: l.UUID})
		}
		for _, r := range ev.Results {
			out = append(out, harness.DirectEvent{Kind: harness.DirectStepEnd, Result: r})
		}
		return out, nil
	case "assistant":
		return c.assistant(ev, l), nil
	case "result":
		return c.result(ev, l), nil
	case "control_request":
		return c.asked(l)
	}
	return nil, nil
}

func (c *directConn) system(ev StreamEvent, l directLine) []harness.DirectEvent {
	switch ev.Subtype {
	case "init":
		var out []harness.DirectEvent
		if !c.opened {
			c.opened = true
			out = append(out, harness.DirectEvent{Kind: harness.DirectOpened, SessionID: ev.SessionID, Model: l.Model})
		}
		if !c.turning {
			c.turning, c.needed = true, ""
			out = append(out, harness.DirectEvent{Kind: harness.DirectTurn})
		}
		return out
	case "background_tasks_changed":
		if len(l.Tasks) == c.background {
			return nil
		}
		c.background = len(l.Tasks)
		return []harness.DirectEvent{{Kind: harness.DirectBackground, Count: c.background}}
	}
	return nil
}

func (c *directConn) assistant(ev StreamEvent, l directLine) []harness.DirectEvent {
	var out []harness.DirectEvent
	// A subagent's words are its parent's, not the crew's.
	if ev.Text != "" && l.Parent == "" {
		out = append(out, harness.DirectEvent{Kind: harness.DirectSaid, Text: ev.Text})
	}
	for _, call := range ev.Calls {
		out = append(out, harness.DirectEvent{Kind: harness.DirectStep, Call: call})
	}
	var word string
	if json.Unmarshal(l.Error, &word) == nil {
		out = append(out, c.need(errorNeed(word, 0), ev.Text)...)
	}
	return out
}

func (c *directConn) result(ev StreamEvent, l directLine) []harness.DirectEvent {
	cut := c.cut
	c.turning, c.cut = false, false
	if !ev.IsError {
		return []harness.DirectEvent{{Kind: harness.DirectTurnEnd}}
	}
	why := strings.TrimSpace(ev.Text)
	if why == "" {
		why = ev.Subtype
	}
	if cut {
		why = harness.DirectInterrupted
	}
	out := c.need(errorNeed("", l.APIStatus), why)
	return append(out, harness.DirectEvent{Kind: harness.DirectTurnEnd, Failed: true, Text: why})
}

// need reports n once a turn.
func (c *directConn) need(n harness.DirectNeed, text string) []harness.DirectEvent {
	if n == "" || n == c.needed {
		return nil
	}
	c.needed = n
	return []harness.DirectEvent{{Kind: harness.DirectNeeds, Need: n, Text: text}}
}

// errorNeed is what a person must do about an API error, by Claude's word
// for it or its HTTP status; empty for one that is not theirs to fix.
func errorNeed(word string, status int) harness.DirectNeed {
	switch {
	case word == "authentication_failed" || word == "oauth_org_not_allowed" || status == 401 || status == 403:
		return harness.NeedSignIn
	case word == "rate_limit" || word == "billing_error" || status == 429 || status == 402:
		return harness.NeedQuota
	}
	return ""
}

// asked answers what Claude asks its host. Permissions are bypassed, so a
// can_use_tool that still comes is a tool made to ask a person: nobody is
// there, and Claude is told so instead of waiting for ever.
func (c *directConn) asked(l directLine) ([]harness.DirectEvent, [][]byte) {
	if l.Request.Subtype != "can_use_tool" {
		return nil, directLines(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": l.RequestID, "error": "mate does not answer " + l.Request.Subtype,
		}})
	}
	return []harness.DirectEvent{{Kind: harness.DirectNeeds, Need: harness.NeedAnswer, Text: l.Request.ToolName + " " + toolDetail(l.Request.ToolName, l.Request.Input)}},
		directLines(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "success", "request_id": l.RequestID, "response": map[string]any{
				"behavior": "deny", "message": "Nobody can answer here. Follow your brief: write a needs-decision status line with the question, then end your turn.",
			},
		}})
}

// directLines marshals documents of this package's own making, which
// always marshal.
func directLines(docs ...any) [][]byte {
	out := make([][]byte, 0, len(docs))
	for _, d := range docs {
		b, err := json.Marshal(d)
		if err != nil {
			panic("claude: marshal a direct line: " + err.Error())
		}
		out = append(out, b)
	}
	return out
}
