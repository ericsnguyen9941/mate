package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

// codexDirect is Codex's DirectAgent: `codex app-server`, JSON-RPC with one
// document per line both ways and no "jsonrpc" member. Everything this file
// states about it was measured on codex-cli 0.180.0, 2026-12-30.
//
// The launch's permission bypass becomes the thread's approval policy and
// sandbox. Under them Codex asked nothing: not about a directory it had never
// seen, whose project config and MCP servers it loads at once, nor for an MCP
// server's question, which it declines itself. A hook nobody trusted is
// skipped. AGENTS.override.md is read from the directory as in a pane.
type codexDirect struct{}

// directLaunch is what the argv of Codex.Build says.
type directLaunch struct {
	// overrides are the -c values the process takes as they are.
	overrides []string
	// model, effort and resume belong to the thread, not to the process.
	model, effort, resume string
}

// directBypass is the flag Build gives every launch. Nobody sits behind a
// host, so a launch that wants to ask is not carried.
const directBypass = "--dangerously-bypass-approvals-and-sandbox"

func parseDirectLaunch(argv []string) (directLaunch, error) {
	var l directLaunch
	args := argv
	resuming, bypass := len(args) > 0 && args[0] == "resume", false
	if resuming {
		args = args[1:]
	}
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch {
		case arg == directBypass:
			bypass = true
		case (arg == "-c" || arg == "-m") && len(args) == 0:
			return l, fmt.Errorf("codex app-server: %s has no value", arg)
		case arg == "-m":
			l.model, args = args[0], args[1:]
		case arg == "-c":
			key, value, ok := strings.Cut(args[0], "=")
			switch {
			case !ok:
				return l, fmt.Errorf("codex app-server: -c %q is not key=value", args[0])
			case key == "model_reasoning_effort":
				// A resumed thread keeps the effort it was saved with over a
				// -c of the process; only the thread's own config wins.
				l.effort = strings.Trim(value, `"`)
			case key == "model":
				// The same, and Build passes a model with -m.
				return l, fmt.Errorf("codex app-server: -c %q would be ignored by a resumed session; pass -m", args[0])
			default:
				l.overrides = append(l.overrides, args[0])
			}
			args = args[1:]
		case resuming && len(args) == 0 && uuid.Validate(arg) == nil:
			l.resume = arg
		default:
			return l, fmt.Errorf("codex app-server: it is not known how to carry the argument %q", arg)
		}
	}
	if resuming && l.resume == "" {
		return l, errors.New("codex app-server: the launch resumes no session id")
	}
	if !bypass {
		return l, fmt.Errorf("codex app-server: a launch without %s would ask for permission, and nobody is there to give it", directBypass)
	}
	return l, nil
}

// Direct implements harness.DirectAgent.
func (codexDirect) Direct(spec harness.DirectSpec) (harness.DirectLaunch, error) {
	l, err := parseDirectLaunch(spec.Launch)
	if err != nil {
		return harness.DirectLaunch{}, err
	}
	if !filepath.IsAbs(spec.Cwd) {
		return harness.DirectLaunch{}, fmt.Errorf("codex app-server: the directory %q is not absolute", spec.Cwd)
	}
	args := []string{"app-server"}
	for _, o := range l.overrides {
		args = append(args, "-c", o)
	}
	// Opening a thread with full access makes Codex trust its directory and
	// add it to config.toml, a line for each worktree. Trusted on the command
	// line it writes nothing, in a linked worktree too. A dotted key with the
	// path in it, projects."/repo".trust_level, is ignored.
	args = append(args, "-c", fmt.Sprintf(`projects={%s={trust_level="trusted"}}`, directQuote(spec.Cwd)))
	return harness.DirectLaunch{Args: args, Conn: &directConn{
		cwd: spec.Cwd, launch: l,
		asks: map[int]directAsk{}, ended: map[string]bool{}, work: map[string]*directWork{},
	}}, nil
}

// directQuote is s as a TOML basic string, which takes JSON's escapes.
func directQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// directConn drives one thread of one app-server.
//
// What Codex does that shapes it:
//   - turn/start and turn/steer are answered before the session has the
//     message: of 8 processes killed at the answer, none had it in the
//     rollout; of 16 killed at the message's own item, all had it, with its
//     client id.
//   - A message steered into a turn that is interrupted before its next step
//     is dropped, by that turn and by every later one.
//   - turn/interrupt is refused between turn/start's answer and turn/started.
//   - An interrupted turn leaves its commands running, and
//     thread/backgroundTerminals/clean is answered about 55 ms before they are
//     gone. The commands' own item/completed is what says so.
//   - A sub-agent is another thread on the same pipe. Interrupting its parent
//     stops neither it nor its commands.
//   - Nothing left behind by a turn wakes Codex: neither a command nor a
//     sub-agent that ends later starts a turn. So DirectBackground, which
//     promises that, is never reported, and an idle Crew is idle.
type directConn struct {
	cwd    string
	launch directLaunch

	// asks are the requests Codex has not answered, by id.
	asks  map[int]directAsk
	asked int

	// thread is the session's id once it is open; refused is why it is not.
	thread, refused string

	// waiting are the messages to give, in the order they were said. given
	// are those in a request whose message Codex has not recorded yet.
	waiting, given []*directMessage
	said           int
	// busy: a request about a message is unanswered. The next one waits for
	// it, which is what keeps the order.
	busy bool

	// turn is the turn to steer: known from turn/start's answer on. closed is
	// one that refused a steer. turning is whether DirectTurn was reported,
	// from turn/started on. ended are the turns that completed.
	turn, closed string
	turning      bool
	ended        map[string]bool

	// stopping holds every message back until the turn, its commands and its
	// sub-agents have ended. stopNext is an interrupt that came while a turn
	// was being started.
	stopping, stopNext bool
	// quit is Stop: no message is given any more.
	quit bool
	// stopped is how the interrupted turn ended, and trouble what could not
	// be stopped.
	stopped *directTurn
	trouble []string

	// work is what runs in each thread: the session's own and sub-agents'.
	work map[string]*directWork
}

// directMessage is a message on its way to Codex.
type directMessage struct {
	harness.DirectMessage
	order int
	// turn is the turn Codex put it in, once it said so. starts is whether
	// it was given to start one.
	turn   string
	starts bool
	took   bool
}

// directWork is what runs in one thread.
type directWork struct {
	turn string
	// commands have started and not ended, those of earlier turns included.
	commands map[string]bool
	// interrupted is the turn an interrupt was asked for, clean the request
	// that ends the commands, and cleaned its answer.
	interrupted string
	clean       int
	cleaned     bool
}

func (w *directWork) idle() bool { return w.turn == "" && len(w.commands) == 0 }

// directAsk is a request's purpose.
type directAsk struct {
	method string
	// thread and turn are what an interrupt or a clean is about.
	thread, turn string
	message      *directMessage
}

func (c *directConn) request(ask directAsk, params any) []byte {
	c.asked++
	c.asks[c.asked] = ask
	return directDoc(map[string]any{"id": c.asked, "method": ask.method, "params": params})
}

// Open implements harness.DirectConn.
func (c *directConn) Open() [][]byte {
	return [][]byte{c.request(directAsk{method: "initialize"}, map[string]any{
		"clientInfo": map[string]any{"name": "mate", "title": "mate", "version": "1"},
		// thread/backgroundTerminals/clean is refused without it.
		"capabilities": map[string]any{"experimentalApi": true, "requestAttestation": false},
	})}
}

// openThread is what follows initialize's answer.
func (c *directConn) openThread() [][]byte {
	params := map[string]any{"cwd": c.cwd, "approvalPolicy": "never", "sandbox": "danger-full-access"}
	if c.launch.model != "" {
		params["model"] = c.launch.model
	}
	if c.launch.effort != "" {
		params["config"] = map[string]any{"model_reasoning_effort": c.launch.effort}
	}
	method := "thread/start"
	if c.launch.resume != "" {
		method = "thread/resume"
		params["threadId"], params["excludeTurns"] = c.launch.resume, true
	}
	return [][]byte{directDoc(map[string]any{"method": "initialized"}), c.request(directAsk{method: method}, params)}
}

// Say implements harness.DirectConn.
func (c *directConn) Say(m harness.DirectMessage) [][]byte {
	c.said++
	// Only a session this process resumed can hold what an earlier one was
	// given.
	m.Again = m.Again && c.launch.resume != ""
	c.waiting = append(c.waiting, &directMessage{DirectMessage: m, order: c.said})
	return c.next()
}

// next gives Codex the oldest message, if one can be given now.
func (c *directConn) next() [][]byte {
	if c.quit || len(c.waiting) == 0 || c.busy || c.stopping || c.stopNext || (c.thread == "" && c.refused == "") {
		return nil
	}
	if c.turn != "" && c.turn == c.closed {
		return nil // Its end is on the way, and the message starts the next one.
	}
	m := c.waiting[0]
	c.busy = true
	if m.Again {
		return c.look(m, "")
	}
	c.waiting = c.waiting[1:]
	c.given = append(c.given, m)
	m.turn, m.starts = "", c.turn == ""
	params := map[string]any{
		"threadId":            c.thread,
		"clientUserMessageId": m.ID,
		"input":               []any{map[string]any{"type": "text", "text": m.Text, "text_elements": []any{}}},
	}
	ask := directAsk{method: "turn/start", message: m}
	if !m.starts {
		ask.method, ask.turn = "turn/steer", c.turn
		params["expectedTurnId"] = c.turn
	}
	return [][]byte{c.request(ask, params)}
}

// look asks for a page of the session's history, one turn, newest first, to
// find m in it. Codex keeps a message's client id with it.
// thread/items/list would be the smaller page, but is refused for a session
// saved in the older format; this one answered for both, and went through
// 750 commands with 15 MB of output in 0.3 s.
func (c *directConn) look(m *directMessage, cursor string) [][]byte {
	params := map[string]any{"threadId": c.thread, "limit": 1, "itemsView": "full"}
	if cursor != "" {
		params["cursor"] = cursor
	}
	return [][]byte{c.request(directAsk{method: "thread/turns/list", message: m}, params)}
}

// Interrupt implements harness.DirectConn. An interrupt that comes while a
// turn is being started writes nothing yet: Codex refuses it until the turn
// has started, and it is sent then.
func (c *directConn) Interrupt() [][]byte {
	if !c.turning {
		c.stopNext = c.stopNext || c.turn != "" || slices.ContainsFunc(c.given, func(m *directMessage) bool { return m.starts && m.turn == "" })
		return nil
	}
	if c.stopping {
		// Asked again: ask Codex again about whatever still runs.
		for _, w := range c.work {
			w.interrupted = ""
			if len(w.commands) > 0 {
				w.clean, w.cleaned = 0, false
			}
		}
	}
	c.stopping = true
	return c.stop()
}

// Stop implements harness.DirectConn.
func (c *directConn) Stop() [][]byte {
	c.quit = true
	return c.Interrupt()
}

// stop asks Codex to end what still runs, a thread at a time: its turn, then
// the commands the turn left. The session's own thread is first, so that it
// does not act on its sub-agents ending.
func (c *directConn) stop() [][]byte {
	var out [][]byte
	ids := slices.SortedFunc(maps.Keys(c.work), func(a, b string) int {
		if a == c.thread {
			return -1
		}
		if b == c.thread {
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, id := range ids {
		w := c.work[id]
		switch {
		case w.turn != "" && w.interrupted != w.turn:
			w.interrupted = w.turn
			out = append(out, c.request(directAsk{method: "turn/interrupt", thread: id, turn: w.turn}, map[string]any{"threadId": id, "turnId": w.turn}))
		case w.turn == "" && w.clean == 0:
			out = append(out, c.request(directAsk{method: "thread/backgroundTerminals/clean", thread: id}, map[string]any{"threadId": id}))
			w.clean = c.asked
		}
	}
	return out
}

// settle reports the end of an interrupted turn once nothing of it runs.
func (c *directConn) settle() []harness.DirectEvent {
	if !c.stopping || c.stopped == nil {
		return nil
	}
	for _, w := range c.work {
		if !w.idle() || !w.cleaned {
			return nil
		}
	}
	end := c.stopped.end()
	if len(c.trouble) > 0 {
		why := c.trouble
		if end.Text != "" {
			why = append([]string{end.Text}, why...)
		}
		end.Failed, end.Text = true, strings.Join(why, "; ")
	}
	c.stopping, c.stopped, c.trouble, c.turning = false, nil, nil, false
	for id := range c.work {
		if id != c.thread {
			delete(c.work, id)
			continue
		}
		c.work[id] = &directWork{commands: map[string]bool{}}
	}
	return []harness.DirectEvent{end}
}

// directLine is one line of the app-server: an answer has an id, a
// notification a method, and a request of its own both.
type directLine struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Read implements harness.DirectConn.
func (c *directConn) Read(line []byte) (events []harness.DirectEvent, answer [][]byte) {
	var l directLine
	if json.Unmarshal(line, &l) != nil {
		return nil, nil
	}
	switch {
	case l.Method != "" && len(l.ID) > 0:
		events, answer = c.askedOfUs(l)
	case l.Method != "":
		events = c.notified(l)
	case len(l.ID) > 0:
		id, err := strconv.Atoi(string(l.ID))
		ask, ok := c.asks[id]
		if err != nil || !ok {
			return nil, nil
		}
		delete(c.asks, id)
		events, answer = c.answered(id, ask, l)
	default:
		return nil, nil
	}
	if c.stopping {
		answer = append(answer, c.stop()...)
		events = append(events, c.settle()...)
	}
	return events, append(answer, c.next()...)
}

func (c *directConn) answered(id int, ask directAsk, l directLine) ([]harness.DirectEvent, [][]byte) {
	failure := ""
	if l.Error != nil {
		failure = l.Error.Message
	}
	switch ask.method {
	case "initialize":
		if failure != "" {
			return c.unopened(ask.method + ": " + failure), nil
		}
		return nil, c.openThread()
	case "thread/start", "thread/resume":
		return c.opened(ask.method, failure, l.Result), nil
	case "turn/start", "turn/steer":
		return c.gave(ask, failure, l.Result), nil
	case "thread/turns/list":
		return c.looked(ask.message, failure, l.Result)
	case "turn/interrupt":
		return c.interrupted(ask, failure), nil
	case "thread/backgroundTerminals/clean":
		w := c.work[ask.thread]
		if w == nil || w.clean != id {
			return nil, nil
		}
		w.cleaned = true
		if failure != "" && (ask.thread == c.thread || len(w.commands) > 0) {
			// Nothing will end them, so nothing is waited for.
			c.trouble = append(c.trouble, "Codex did not end the commands it left running: "+failure)
			clear(w.commands)
		}
	}
	return nil, nil
}

func (c *directConn) opened(method, failure string, result json.RawMessage) []harness.DirectEvent {
	var r struct {
		Model  string `json:"model"`
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if failure == "" && (json.Unmarshal(result, &r) != nil || r.Thread.ID == "") {
		failure = "the answer names no thread"
	}
	if failure != "" {
		return c.unopened(method + ": " + failure)
	}
	// The thread's id is the rollout's session id and in its file name. The
	// file itself appears with the first turn, not before.
	c.thread = r.Thread.ID
	c.work[c.thread] = &directWork{commands: map[string]bool{}}
	return []harness.DirectEvent{{Kind: harness.DirectOpened, SessionID: r.Thread.ID, Model: r.Model}}
}

// unopened is the end of an attempt to open the session. Messages are still
// given: Codex refuses each, and that answer is the event its caller needs.
func (c *directConn) unopened(why string) []harness.DirectEvent {
	c.refused = why
	return []harness.DirectEvent{{Kind: harness.DirectRefused, Text: why}}
}

// gave is the answer to a message's request. It is no proof the session has
// the message, only of which turn it is to be in.
func (c *directConn) gave(ask directAsk, failure string, result json.RawMessage) []harness.DirectEvent {
	m := ask.message
	c.busy = false
	if failure != "" {
		c.forget(m)
		if !m.starts {
			// The turn ended first, or takes no message. Whichever it is,
			// the message starts the next one.
			c.closed = ask.turn
			c.giveBack(m)
			return nil
		}
		c.stopNext = false
		if c.refused != "" {
			failure = c.refused
		}
		return []harness.DirectEvent{{Kind: harness.DirectRefused, ID: m.ID, Text: failure}}
	}
	var r struct {
		TurnID string `json:"turnId"`
		Turn   struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	_ = json.Unmarshal(result, &r)
	if m.turn = r.TurnID; m.starts {
		m.turn = r.Turn.ID
	}
	switch {
	case c.ended[m.turn] && !m.took:
		return c.missed(m, directTurn{ID: m.turn})
	case !c.ended[m.turn] && m.starts && c.turn == "":
		c.turn = m.turn
	}
	return nil
}

// looked is a page of history asked for m.
func (c *directConn) looked(m *directMessage, failure string, result json.RawMessage) ([]harness.DirectEvent, [][]byte) {
	var page struct {
		Data []struct {
			Items []struct {
				Type     string `json:"type"`
				ClientID string `json:"clientId"`
			} `json:"items"`
		} `json:"data"`
		NextCursor string `json:"nextCursor"`
	}
	_ = json.Unmarshal(result, &page)
	for _, turn := range page.Data {
		for _, it := range turn.Items {
			if it.Type == "userMessage" && it.ClientID == m.ID {
				c.busy = false
				return c.took(m.ID), nil
			}
		}
	}
	if page.NextCursor != "" {
		return nil, c.look(m, page.NextCursor)
	}
	// Not in the session, or Codex will not say (failure): a message said
	// twice does less harm than one lost.
	m.Again, c.busy = false, false
	return nil, nil
}

func (c *directConn) interrupted(ask directAsk, failure string) []harness.DirectEvent {
	w := c.work[ask.thread]
	// "no active turn to interrupt" and "expected active turn id" say the
	// turn ended first; its turn/completed is on the way.
	if failure == "" || w == nil || w.turn != ask.turn || strings.Contains(failure, "active turn") {
		return nil
	}
	if ask.thread != c.thread {
		c.trouble = append(c.trouble, "Codex did not stop a sub-agent: "+failure)
		delete(c.work, ask.thread)
		return nil
	}
	// The turn goes on, and takes messages again.
	c.stopping = false
	return []harness.DirectEvent{{Kind: harness.DirectRefused, Text: "turn/interrupt: " + failure}}
}

func (c *directConn) notified(l directLine) []harness.DirectEvent {
	switch l.Method {
	case "turn/started", "turn/completed", "item/started", "item/completed", "thread/closed":
	default:
		return nil
	}
	var p struct {
		ThreadID string     `json:"threadId"`
		Turn     directTurn `json:"turn"`
		Item     directItem `json:"item"`
	}
	if json.Unmarshal(l.Params, &p) != nil || p.ThreadID == "" {
		return nil
	}
	own := p.ThreadID == c.thread
	w := c.work[p.ThreadID]
	if w == nil {
		w = &directWork{commands: map[string]bool{}}
	}
	var out []harness.DirectEvent
	switch l.Method {
	case "turn/started":
		*w = directWork{turn: p.Turn.ID, commands: w.commands}
		if own {
			out = c.started(p.Turn)
		}
	case "turn/completed":
		w.turn = ""
		if own {
			out = c.completed(p.Turn)
		}
	case "item/started":
		if p.Item.Type == "commandExecution" {
			// A clean asked for before it does not end it.
			w.commands[p.Item.ID] = true
			w.clean, w.cleaned = 0, false
		}
		if own {
			out = p.Item.started()
		}
	case "item/completed":
		delete(w.commands, p.Item.ID)
		if own {
			out = c.itemCompleted(p.Item)
		}
	case "thread/closed":
		w.turn = ""
		clear(w.commands)
	}
	switch {
	case own || !w.idle():
		c.work[p.ThreadID] = w
	case !c.stopping:
		delete(c.work, p.ThreadID)
	}
	return out
}

func (c *directConn) started(t directTurn) []harness.DirectEvent {
	c.turn = t.ID
	if c.stopNext || c.quit {
		c.stopNext, c.stopping = false, true
	}
	if c.turning {
		// Codex goes on with a goal by itself; while stopping, that turn is
		// part of the one being stopped.
		return nil
	}
	c.turning = true
	return []harness.DirectEvent{{Kind: harness.DirectTurn}}
}

func (c *directConn) completed(t directTurn) []harness.DirectEvent {
	c.ended[t.ID], c.stopNext = true, false
	if c.turn == t.ID {
		c.turn = ""
	}
	var out []harness.DirectEvent
	if !c.turning {
		// It ended before it began: its reader is still owed a turn.
		c.turning = true
		out = append(out, harness.DirectEvent{Kind: harness.DirectTurn})
	}
	for _, m := range slices.Clone(c.given) {
		if m.turn == t.ID {
			out = append(out, c.missed(m, t)...)
		}
	}
	if need := t.Error.need(); need != "" {
		out = append(out, harness.DirectEvent{Kind: harness.DirectNeeds, Need: need, Text: t.why()})
	}
	if c.stopping {
		c.stopped = &t
		return out
	}
	c.turning = false
	return append(out, t.end())
}

// missed is a message Codex put in turn t, which ended without it. One that
// was to join the turn starts the next. One that was to start it is given
// again only when the turn was interrupted: a turn that failed or was refused
// by a hook before it took its message would do so for ever.
func (c *directConn) missed(m *directMessage, t directTurn) []harness.DirectEvent {
	c.forget(m)
	if m.starts && !c.stopping {
		why := t.why()
		if why == "" {
			why = "Codex ended the turn without taking the message"
		}
		return []harness.DirectEvent{{Kind: harness.DirectRefused, ID: m.ID, Text: why}}
	}
	c.giveBack(m)
	return nil
}

func (c *directConn) forget(m *directMessage) {
	c.given = slices.DeleteFunc(c.given, func(o *directMessage) bool { return o == m })
}

// giveBack puts m where it was among the messages that wait.
func (c *directConn) giveBack(m *directMessage) {
	c.waiting = append(c.waiting, m)
	slices.SortStableFunc(c.waiting, func(a, b *directMessage) int { return a.order - b.order })
}

// took is the message's own item in the session, or in its history: from
// then on a kill -9 does not lose it.
func (c *directConn) took(id string) []harness.DirectEvent {
	found := false
	is := func(m *directMessage) bool {
		if m.ID != id {
			return false
		}
		m.took, found = true, true
		return true
	}
	c.given, c.waiting = slices.DeleteFunc(c.given, is), slices.DeleteFunc(c.waiting, is)
	if !found {
		return nil
	}
	return []harness.DirectEvent{{Kind: harness.DirectTook, ID: id}}
}

// directTurn is a turn as turn/started and turn/completed carry it.
type directTurn struct {
	ID     string       `json:"id"`
	Status string       `json:"status"`
	Error  *directError `json:"error"`
}

func (t directTurn) why() string {
	switch {
	case t.Error != nil && t.Error.Message != "":
		return t.Error.Message
	case t.Status == "" || t.Status == "completed":
		return ""
	}
	return "the turn was " + t.Status
}

func (t directTurn) end() harness.DirectEvent {
	return harness.DirectEvent{Kind: harness.DirectTurnEnd, Failed: t.Status != "completed", Text: t.why()}
}

// directError is why a turn failed. An `error` notification carries the same
// document, also for each retry (willRetry) while the turn goes on, so only
// the one turn/completed carries is read.
type directError struct {
	Message string `json:"message"`
	// Info is a word, or an object with a word for its one key and the HTTP
	// status under it.
	Info json.RawMessage `json:"codexErrorInfo"`
}

// need is what a person must do about the error, empty for one that is not
// theirs to fix. A 403 is not a sign-in: it is also how a region or a proxy
// refuses.
func (e *directError) need() harness.DirectNeed {
	if e == nil {
		return ""
	}
	var word string
	if json.Unmarshal(e.Info, &word) == nil {
		switch word {
		case "unauthorized":
			return harness.NeedSignIn
		case "usageLimitExceeded", "rateLimitExceeded", "apiKeySpendLimitExceeded",
			"projectSpendLimitExceeded", "organizationSpendLimitExceeded", "gatewaySpendLimitExceeded":
			return harness.NeedQuota
		}
		return ""
	}
	var status map[string]struct {
		HTTP int `json:"httpStatusCode"`
	}
	_ = json.Unmarshal(e.Info, &status)
	for _, s := range status {
		switch s.HTTP {
		case 401:
			return harness.NeedSignIn
		case 402, 429:
			return harness.NeedQuota
		}
	}
	return ""
}

// directItem is a thread item, the fields of every kind this file reads.
type directItem struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Status    string          `json:"status"`
	ClientID  string          `json:"clientId"`
	Text      string          `json:"text"`
	Command   string          `json:"command"`
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Query     string          `json:"query"`
	Path      string          `json:"path"`
	Kind      string          `json:"kind"`
	AgentPath string          `json:"agentPath"`
	Changes   []struct {
		Path string `json:"path"`
	} `json:"changes"`
	Questions []struct {
		Title string `json:"title"`
	} `json:"questions"`
}

// call is the item as the tool call the rollout has for it, false for one
// that is no call.
func (it directItem) call() (harness.ToolCall, bool) {
	call := harness.ToolCall{ID: it.ID}
	switch it.Type {
	case "commandExecution":
		call.Name, call.Detail = "exec_command", shellScript(it.Command)
	case "fileChange":
		call.Name = "apply_patch"
		if n := len(it.Changes); n > 0 {
			call.Detail = it.Changes[0].Path
			if n > 1 {
				call.Detail += fmt.Sprintf(" and %d more", n-1)
			}
		}
	case "mcpToolCall":
		call.Name, call.Detail = "mcp__"+it.Server+"__"+it.Tool, argumentDetail(it.Arguments)
	case "dynamicToolCall":
		call.Name, call.Detail = it.Tool, argumentDetail(it.Arguments)
	case "webSearch":
		call.Name, call.Detail = "web_search", it.Query
	case "imageView":
		call.Name, call.Detail = "view_image", it.Path
	case "subAgentActivity":
		if it.Kind != "started" {
			return call, false
		}
		call.Name, call.Detail = "spawn_agent", it.AgentPath
	case "sleep":
		call.Name = "sleep"
	case "imageGeneration":
		call.Name = "image_generation"
	default:
		return call, false
	}
	call.Detail, _, _ = strings.Cut(strings.TrimSpace(call.Detail), "\n")
	return call, true
}

func (it directItem) started() []harness.DirectEvent {
	call, ok := it.call()
	if !ok {
		return nil
	}
	return []harness.DirectEvent{{Kind: harness.DirectStep, Call: call}}
}

func (c *directConn) itemCompleted(it directItem) []harness.DirectEvent {
	switch it.Type {
	case "userMessage":
		return c.took(it.ClientID)
	case "agentMessage":
		return it.saidAloud()
	}
	if _, ok := it.call(); !ok {
		return nil
	}
	failed := it.Status == "failed" || it.Status == "declined"
	return []harness.DirectEvent{{Kind: harness.DirectStepEnd, Result: harness.ToolResult{ID: it.ID, IsError: failed}}}
}

// saidAloud is what the agent said. request_user_input_async puts a question
// to the user the same way and goes on without the answer, so nothing is
// owed to it, but a person was asked.
func (it directItem) saidAloud() []harness.DirectEvent {
	var out []harness.DirectEvent
	if strings.TrimSpace(it.Text) != "" {
		out = append(out, harness.DirectEvent{Kind: harness.DirectSaid, Text: it.Text})
	}
	var titles []string
	for _, q := range it.Questions {
		titles = append(titles, q.Title)
	}
	if len(titles) > 0 {
		out = append(out, harness.DirectEvent{Kind: harness.DirectNeeds, Need: harness.NeedAnswer, Text: strings.Join(titles, "\n")})
	}
	return out
}

// argumentDetail is the argument of a call that says most about it.
func argumentDetail(arguments json.RawMessage) string {
	var in map[string]any
	if json.Unmarshal(arguments, &in) != nil {
		return ""
	}
	for _, key := range []string{"command", "file_path", "path", "pattern", "url", "query", "description"} {
		if v, ok := in[key].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// shellScript is the script of a command Codex reports as one shell-quoted
// string, `/bin/zsh -lc 'go test ./...'`; any other command is returned as it
// is.
func shellScript(command string) string {
	words, ok := shellWords(command)
	if !ok || len(words) != 3 || (words[1] != "-lc" && words[1] != "-c") {
		return command
	}
	return words[2]
}

// shellWords splits a command a program quoted: single and double quotes and
// backslashes, no expansion. ok is false for a quote that does not close.
func shellWords(s string) (words []string, ok bool) {
	var word strings.Builder
	in, quote := false, byte(0)
	for i := 0; i < len(s); i++ {
		b := s[i]
		switch {
		case quote == 0 && (b == ' ' || b == '\t' || b == '\n'):
			if in {
				words = append(words, word.String())
				word.Reset()
			}
			in = false
			continue
		case quote == 0 && (b == '\'' || b == '"'):
			quote = b
		case b == quote:
			quote = 0
		case b == '\\' && quote != '\'' && i+1 < len(s) && (quote == 0 || strings.IndexByte("\\\"$`", s[i+1]) >= 0):
			i++
			word.WriteByte(s[i])
		default:
			word.WriteByte(b)
		}
		in = true
	}
	if in {
		words = append(words, word.String())
	}
	return words, quote == 0
}

// directNobody is what Codex's model reads where a person would have
// answered.
const directNobody = "Nobody can answer here. Follow your brief: write a needs-decision status line with the question, then end your turn."

// askedOfUs answers what Codex asks its client, at once: the turn waits for
// the answer, and nobody is there. Under the bypass the only one seen was a
// question of the model's own, with a feature on that is off by default. An
// approval that comes all the same is one the bypass does not cover, so it is
// declined, not given.
func (c *directConn) askedOfUs(l directLine) ([]harness.DirectEvent, [][]byte) {
	var p struct {
		Command    json.RawMessage `json:"command"`
		Reason     string          `json:"reason"`
		ServerName string          `json:"serverName"`
		Message    string          `json:"message"`
		Questions  []struct {
			ID       string `json:"id"`
			Question string `json:"question"`
		} `json:"questions"`
	}
	_ = json.Unmarshal(l.Params, &p)
	var result any
	var text string
	switch l.Method {
	case "item/tool/requestUserInput":
		answers := map[string]any{}
		var asked []string
		for _, q := range p.Questions {
			answers[q.ID] = map[string]any{"answers": []string{directNobody}}
			asked = append(asked, q.Question)
		}
		result, text = map[string]any{"answers": answers}, strings.Join(asked, "\n")
	case "mcpServer/elicitation/request":
		result, text = map[string]any{"action": "decline", "content": nil, "_meta": nil}, p.ServerName+": "+p.Message
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		result, text = map[string]any{"decision": "decline"}, approvalText(l.Method, p.Command, p.Reason)
	case "execCommandApproval", "applyPatchApproval":
		result = map[string]any{"decision": map[string]any{"denied": map[string]any{"rejection": directNobody}}}
		text = approvalText(l.Method, p.Command, p.Reason)
	case "item/permissions/requestApproval":
		result, text = map[string]any{"permissions": map[string]any{}, "scope": "turn"}, approvalText(l.Method, nil, p.Reason)
	default:
		return nil, [][]byte{directDoc(map[string]any{"id": l.ID, "error": map[string]any{"code": -32601, "message": "mate does not answer " + l.Method}})}
	}
	return []harness.DirectEvent{{Kind: harness.DirectNeeds, Need: harness.NeedAnswer, Text: text}},
		[][]byte{directDoc(map[string]any{"id": l.ID, "result": result})}
}

// approvalText is what an approval was asked for: the command, a string or an
// argv, then Codex's reason.
func approvalText(method string, command json.RawMessage, reason string) string {
	parts := []string{method}
	var script string
	var argv []string
	switch {
	case json.Unmarshal(command, &script) == nil && script != "":
		parts = append(parts, shellScript(script))
	case json.Unmarshal(command, &argv) == nil && len(argv) > 0:
		parts = append(parts, strings.Join(argv, " "))
	}
	if reason != "" {
		parts = append(parts, reason)
	}
	return strings.Join(parts, ": ")
}

// directDoc marshals a document of this file's own making, which always
// marshals.
func directDoc(doc any) []byte {
	b, err := json.Marshal(doc)
	if err != nil {
		panic("codex: marshal a direct line: " + err.Error())
	}
	return b
}
