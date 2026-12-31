package agy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/nguyenngocanh94/mate/internal/harness"
)

// agyDirect is agy's DirectAgent: `agy acp`, the Agent Client Protocol,
// JSON-RPC with one document per line both ways. Everything this file states
// about it was measured on agy 1.6.6, 2026-12-30.
//
// The brief's always-on rule, AGENTS.md and GEMINI.md load as in a pane, and
// a directory nobody trusted raises no question. `agy -p --input-format
// stream-json` was measured too: it takes the launch's flags as they are, but
// a message given while a turn runs waits for its end, and it knows no way to
// interrupt one.
type agyDirect struct {
	// home is the profile's Home; empty is agy's own.
	home string
}

// directBypass is the flag Build gives every launch. Nobody sits behind a
// host, so a launch that wants to ask is not carried.
const directBypass = "--dangerously-skip-permissions"

// directLaunch is what the argv of Agy.Build says and `agy acp` has no flag
// for: it belongs to the session.
type directLaunch struct {
	resume, model, effort string
	omitted               []string
}

func parseDirectLaunch(argv []string) (directLaunch, error) {
	var l directLaunch
	bypass := false
	for len(argv) > 0 {
		arg := argv[0]
		argv = argv[1:]
		if arg == directBypass {
			bypass = true
			continue
		}
		if !slices.Contains([]string{"--settings", "--conversation", "--model", "--effort"}, arg) {
			return l, fmt.Errorf("agy acp: it is not known how to carry the argument %q", arg)
		}
		if len(argv) == 0 || argv[0] == "" {
			return l, fmt.Errorf("agy acp: %s has no value", arg)
		}
		value := argv[0]
		argv = argv[1:]
		switch arg {
		case "--settings":
			omitted, err := omittedSettings(value)
			if err != nil {
				return l, err
			}
			l.omitted = append(l.omitted, omitted...)
		case "--conversation":
			if uuid.Validate(value) != nil {
				return l, fmt.Errorf("agy acp: %q is not a conversation UUID", value)
			}
			l.resume = value
		case "--model":
			l.model = value
		case "--effort":
			l.effort = value
		}
	}
	if !bypass {
		return l, fmt.Errorf("agy acp: a launch without %s would ask for permission, and nobody is there to give it", directBypass)
	}
	return l, nil
}

// omittedSettings names the --settings keys that are lost: `agy acp` takes no
// settings for one session. trustedWorkspaces is not one of them. It is there
// so that no folder dialog opens, and `agy acp` has none.
func omittedSettings(doc string) ([]string, error) {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal([]byte(doc), &settings); err != nil {
		return nil, fmt.Errorf("agy acp: --settings is not a JSON object: %w", err)
	}
	delete(settings, "trustedWorkspaces")
	var out []string
	for _, key := range slices.Sorted(maps.Keys(settings)) {
		out = append(out, fmt.Sprintf("--settings %s=%s", key, settings[key]))
	}
	return out, nil
}

// Direct implements harness.DirectAgent. For a resumed conversation it reads
// agy's mailbox (undeliveredMessages), which session/load does not show, so
// it must be asked once the earlier agent has ended.
func (d agyDirect) Direct(spec harness.DirectSpec) (harness.DirectLaunch, error) {
	l, err := parseDirectLaunch(spec.Launch)
	if err != nil {
		return harness.DirectLaunch{}, err
	}
	if !filepath.IsAbs(spec.Cwd) {
		return harness.DirectLaunch{}, fmt.Errorf("agy acp: the directory %q is not absolute", spec.Cwd)
	}
	conn := newDirectConn(spec.Cwd, l)
	if l.resume != "" {
		home, err := dataHome(d.home)
		if err != nil {
			return harness.DirectLaunch{}, err
		}
		conn.mailbox = undeliveredMessages(home, l.resume)
	}
	return harness.DirectLaunch{Args: []string{"acp", directBypass}, Conn: conn, Omitted: l.omitted}, nil
}

// directMark names a message to agy. ACP gives a prompt no id that outlives
// it: agy drops messageId and _meta. A text block of its own is kept with the
// message, comes back as its own chunk from session/load, also after
// /compact, and the model reads it as the comment it is.
func directMark(id string) string { return "\n<!-- mate message " + id + " -->" }

var directMarked = regexp.MustCompile(`mate message ([0-9A-Za-z-]+) -->`)

// undeliveredMessages are the ids of the messages agy took in while a turn
// ran and had not put in the conversation when it ended. agy writes such a
// message to brain/<conversation>/.system_generated/messages/<uuid>.json,
// its step as base64 protobuf under stepPayload, with an empty file of that
// name under undelivered/ until the conversation has it. The next prompt puts
// it there, in this process or a later one. A file that cannot be read is
// passed over: its message may then be given twice, which does less harm than
// one lost.
func undeliveredMessages(home, conversation string) map[string]bool {
	dir := filepath.Join(home, "brain", conversation, ".system_generated", "messages")
	left, err := os.ReadDir(filepath.Join(dir, "undelivered"))
	if err != nil {
		return nil
	}
	ids := map[string]bool{}
	for _, f := range left {
		raw, err := os.ReadFile(filepath.Join(dir, f.Name()+".json"))
		if err != nil {
			continue
		}
		var m struct {
			StepPayload string `json:"stepPayload"`
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		step, err := base64.StdEncoding.DecodeString(m.StepPayload)
		if err != nil {
			continue
		}
		for _, mark := range directMarked.FindAllSubmatch(step, -1) {
			ids[string(mark[1])] = true
		}
	}
	return ids
}

// directConn drives one session of one `agy acp`.
//
// What agy does that shapes it:
//   - A session/prompt is answered when the turn it is in ends, or at once
//     when a later one joins that turn. So a turn has ended when no prompt is
//     unanswered. Prompts written together are taken in any order, so one is
//     written only once agy has the one before.
//   - A prompt that joins a turn waits in a mailbox on disk for the model's
//     next response, and leaves it before it is in the conversation: of 10
//     processes killed at the answer that says it joined, one had it in
//     neither. When the response that answers to it began, the conversation
//     had it for 1.3 s or more, 92 times of 92. So that is what proves a
//     message was taken.
//   - A prompt that started a turn is in the conversation when the turn
//     ends, however soon: 10 processes killed at the answer of a turn that
//     had failed within 0.1 s all had it, and 2 at that of a cancelled one.
//   - session/cancel ends the turn's commands, a sub-agent's and those that
//     ignore SIGTERM too, before the prompt is answered. A cancel within some
//     20 ms of the prompt is lost. A prompt while a turn is being cancelled is
//     refused.
//   - What was in the mailbox at a cancel stays there until the next prompt.
//   - agy leaves the prompt unanswered while a command, a timer or a sub-agent
//     the turn left behind runs, and the model goes on when it ends. Only a
//     command started as a daemon outlives its turn. When that one ends, agy
//     starts a turn that no prompt asked for, and nothing says it ended.
//   - A question of the agent ends the turn, and the next prompt is the
//     answer to it, not a message.
//   - A turn that failed is answered end_turn, like any other. Its last words
//     are agy's, not the model's (directTrouble).
type directConn struct {
	cwd    string
	launch directLaunch

	// asks are the requests agy has not answered, by id.
	asks  map[int]directAsk
	asked int

	// session is the session's id once it is open; refused is why it is not.
	session, refused string
	offer            directOffer
	model            string
	// noEffort is agy's refusal of the launch's effort.
	noEffort string

	// history are the messages session/load replayed, mailbox those of an
	// earlier process that the conversation gets with the next prompt.
	history, mailbox map[string]bool

	// kept are the messages to give, in the order they were said.
	kept []harness.DirectMessage
	// open are the unanswered prompts, oldest first.
	open []*directPrompt
	// given are the messages agy was given and the model has not been seen
	// to answer to, so they are not taken yet.
	given []*directPrompt
	// loose: agy's mailbox holds messages, and it is not in a turn that
	// would get to them.
	loose bool

	// turning is whether DirectTurn was reported. A turn with no open prompt
	// is one agy started itself, and rest is the request whose answer ends it
	// if the agent does nothing until then.
	turning bool
	rest    int
	// working: agy has a request with the model, or a response or a call has
	// begun, and its end has not been read. The turn cannot have ended on its
	// own terms then, and what agy gets now is not in that response.
	working bool
	// cancelling holds every message back until the turn has ended. hold does
	// after a prompt was refused in mid-turn.
	cancelling, hold bool
	// cut: the last turn was interrupted, and a cancel that came too late for
	// it can still hit the next.
	cut bool
	// quit is Stop: no message is given any more.
	quit bool

	// question is the call of ask_question that waits for its answer.
	question string
	// trouble is what agy last said about a failure of its own.
	trouble string
	// text is the message being said, textID agy's id for it.
	text, textID string
	calls        map[string]*directCall
	background   int
}

func newDirectConn(cwd string, l directLaunch) *directConn {
	return &directConn{
		cwd: cwd, launch: l, asks: map[int]directAsk{},
		history: map[string]bool{}, calls: map[string]*directCall{},
	}
}

// directPrompt is one session/prompt. id is its message's, empty for the
// conn's own.
type directPrompt struct {
	harness.DirectMessage
	// starts is whether it was written to start a turn.
	starts bool
	// has: agy has read it.
	has bool
	// next: the response that begins next answers to it.
	next bool
}

// directCall is a tool call that runs.
type directCall struct {
	// daemon outlives its turn. behind: the model went on without waiting
	// for it.
	daemon, behind bool
}

// directAsk is a request's purpose.
type directAsk struct {
	method string
	// prompt is the one a session/prompt is, or a session/list is about.
	prompt *directPrompt
	// option is the one a session/set_config_option sets.
	option string
}

func (c *directConn) request(ask directAsk, params any) []byte {
	c.asked++
	c.asks[c.asked] = ask
	return directDoc(map[string]any{"id": c.asked, "method": ask.method, "params": params})
}

// probe is a request that changes nothing, to be told that agy has read what
// was written before it. The answer took 20 to 250 ms, where a tool call
// followed its response by 1 to 13 ms. It is not a barrier: once, in a new
// process, it came before agy had begun the turn. So nothing rests on it that
// is not made good later: a cancel is repeated (again), and a message counts
// as taken by the model's answer.
func (c *directConn) probe(p *directPrompt) []byte {
	return c.request(directAsk{method: "session/list", prompt: p}, map[string]any{"cwd": c.cwd})
}

// Open implements harness.DirectConn. No client capability is offered, so
// agy reads files and runs commands itself.
func (c *directConn) Open() [][]byte {
	return [][]byte{c.request(directAsk{method: "initialize"}, map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]any{"name": "mate", "title": "mate", "version": "1"},
	})}
}

func (c *directConn) openSession() [][]byte {
	params := map[string]any{"cwd": c.cwd, "mcpServers": []any{}}
	method := "session/new"
	if c.launch.resume != "" {
		method, params["sessionId"] = "session/load", c.launch.resume
	}
	return [][]byte{c.request(directAsk{method: method}, params)}
}

// Say implements harness.DirectConn.
func (c *directConn) Say(m harness.DirectMessage) [][]byte {
	if c.quit {
		return nil
	}
	c.kept = append(c.kept, m)
	out := c.next()
	if c.session != "" && c.has(m) {
		// known reports it at the next line read; this makes one come.
		out = append(out, c.probe(nil))
	}
	return out
}

// has is whether the resumed conversation holds the message already.
func (c *directConn) has(m harness.DirectMessage) bool {
	return m.Again && (c.history[m.ID] || c.session != "" && c.mailbox[m.ID])
}

// next gives agy the oldest message, if one can be given now.
func (c *directConn) next() [][]byte {
	if c.quit || c.cancelling || c.hold || (c.session == "" && c.refused == "") ||
		slices.ContainsFunc(c.open, func(p *directPrompt) bool { return !p.has }) {
		return nil
	}
	for i, m := range c.kept {
		if c.has(m) {
			continue // known settles it.
		}
		c.kept = slices.Delete(c.kept, i, i+1)
		return c.prompt(m)
	}
	if c.loose && c.session != "" && !c.turning && len(c.open) == 0 {
		return c.prompt(harness.DirectMessage{Text: directGoOn})
	}
	return nil
}

// directGoOn makes agy get to its mailbox, as any prompt does. mate can be
// wrong about a message being there, so it says what to do then.
const directGoOn = "Go on with the messages you have not answered yet. If there is none, end your turn."

func (c *directConn) prompt(m harness.DirectMessage) [][]byte {
	p := &directPrompt{DirectMessage: m, starts: len(c.open) == 0 && !c.turning && !c.working}
	p.next = p.starts
	blocks := []any{map[string]any{"type": "text", "text": m.Text}}
	if m.ID != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": directMark(m.ID)})
		c.given = append(c.given, p)
	}
	alone := len(c.open) == 0
	c.open = append(c.open, p)
	c.loose = c.loose && !p.starts
	out := [][]byte{c.request(directAsk{method: "session/prompt", prompt: p}, map[string]any{"sessionId": c.session, "prompt": blocks})}
	if alone && c.session != "" {
		// No earlier prompt's answer will say that agy has this one.
		out = append(out, c.probe(p))
	}
	return out
}

// Interrupt implements harness.DirectConn. A cancel before agy has started
// the turn is lost, so for a prompt on its way it is written once agy has it
// (probed), and it is repeated while the turn goes on.
func (c *directConn) Interrupt() [][]byte {
	if !c.turning && len(c.open) == 0 {
		return nil
	}
	c.cancelling = true
	if !c.turning {
		return nil
	}
	out := c.cancel()
	if len(c.open) == 0 {
		out = append(out, c.ending())
	}
	return out
}

func (c *directConn) cancel() [][]byte {
	return [][]byte{directDoc(map[string]any{"method": "session/cancel", "params": map[string]any{"sessionId": c.session}})}
}

// again repeats a cancel while the turn it was for goes on. One too many does
// nothing, also right before the next prompt.
func (c *directConn) again() [][]byte {
	if !c.cancelling || !c.turning {
		return nil
	}
	return c.cancel()
}

// ending asks agy the question whose answer ends a turn it started itself.
func (c *directConn) ending() []byte {
	b := c.probe(nil)
	c.rest = c.asked
	return b
}

// Stop implements harness.DirectConn.
func (c *directConn) Stop() [][]byte {
	c.quit = true
	return c.Interrupt()
}

// directLine is one line of agy: an answer has an id, a notification a
// method, and a request of its own both.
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
	named := len(l.ID) > 0 && !bytes.Equal(l.ID, []byte("null"))
	switch {
	case l.Method != "" && named:
		return askedOfUs(l)
	case l.Method == "session/update":
		events, answer = c.updated(l.Params)
	case l.Method == "" && named:
		id, err := strconv.Atoi(string(l.ID))
		ask, ok := c.asks[id]
		if err != nil || !ok {
			return nil, nil
		}
		delete(c.asks, id)
		failure := ""
		if l.Error != nil {
			if failure = l.Error.Message; failure == "" {
				failure = "agy gave no reason"
			}
		}
		events, answer = c.answered(id, ask, failure, l.Result)
	default:
		return nil, nil
	}
	if c.quit && c.turning && !c.cancelling {
		answer = append(answer, c.Interrupt()...)
	}
	return append(events, c.known()...), append(answer, c.next()...)
}

// known settles the kept messages an earlier process gave agy. One in the
// mailbox gets to the model with the next prompt.
func (c *directConn) known() (out []harness.DirectEvent) {
	if c.session == "" && c.refused == "" || c.quit {
		return nil
	}
	c.kept = slices.DeleteFunc(c.kept, func(m harness.DirectMessage) bool {
		if !c.has(m) {
			return false
		}
		if c.history[m.ID] {
			out = append(out, harness.DirectEvent{Kind: harness.DirectTook, ID: m.ID})
		} else {
			c.given = append(c.given, &directPrompt{DirectMessage: m, has: true, next: true})
			c.loose = true
		}
		return true
	})
	return out
}

func (c *directConn) answered(id int, ask directAsk, failure string, result json.RawMessage) ([]harness.DirectEvent, [][]byte) {
	switch ask.method {
	case "initialize":
		if failure != "" {
			return c.unopened(ask.method + ": " + failure), nil
		}
		return nil, c.openSession()
	case "session/new", "session/load":
		return c.offered(ask.method, failure, result)
	case "session/set_model":
		if failure != "" {
			return c.unopened("--model " + c.launch.model + ": " + failure), nil
		}
		return c.setEffort()
	case "session/set_config_option":
		return c.configured(ask, failure, result)
	case "session/list":
		if id == c.rest {
			return c.rested(), nil
		}
		return c.probed(ask.prompt)
	case "session/prompt":
		return c.promptAnswered(ask.prompt, failure, result)
	}
	return nil, nil
}

// directOffer is what agy says of the models when it opens a session.
type directOffer struct {
	SessionID string `json:"sessionId"`
	Models    struct {
		Available []struct {
			ID   string `json:"modelId"`
			Name string `json:"name"`
		} `json:"availableModels"`
		Current string `json:"currentModelId"`
	} `json:"models"`
	ConfigOptions []directOption `json:"configOptions"`
}

type directOption struct {
	ID      string `json:"id"`
	Current string `json:"currentValue"`
	Options []struct {
		Value string `json:"value"`
		Name  string `json:"name"`
	} `json:"options"`
}

// offered is the session, on agy's default model: also a loaded one, whatever
// model it ran on. The launch's own is set before anything is said.
func (c *directConn) offered(method, failure string, result json.RawMessage) ([]harness.DirectEvent, [][]byte) {
	if failure == "" && json.Unmarshal(result, &c.offer) != nil {
		failure = "the answer cannot be read"
	}
	if c.offer.SessionID == "" {
		c.offer.SessionID = c.launch.resume
	}
	if failure == "" && c.offer.SessionID == "" {
		failure = "the answer names no session"
	}
	if failure != "" {
		return c.unopened(method + ": " + failure), nil
	}
	c.model = c.offer.Models.Current
	if c.launch.model == "" {
		return c.setEffort()
	}
	// --model takes an id, a name, or a family whose effort is the launch's.
	want := c.launch.model
	for _, m := range c.offer.Models.Available {
		if m.ID == want || m.Name == want {
			return nil, c.setModel(m.ID)
		}
	}
	for _, o := range c.offer.ConfigOptions {
		for _, v := range o.Options {
			if o.ID == "model" && (v.Value == want || v.Name == want) {
				return nil, c.setOption("model", v.Value)
			}
		}
	}
	return nil, c.setModel(want) // agy says why not.
}

func (c *directConn) setModel(id string) [][]byte {
	c.model = id
	return [][]byte{c.request(directAsk{method: "session/set_model"}, map[string]any{"sessionId": c.offer.SessionID, "modelId": id})}
}

func (c *directConn) setOption(id, value string) [][]byte {
	return [][]byte{c.request(directAsk{method: "session/set_config_option", option: id},
		map[string]any{"sessionId": c.offer.SessionID, "configId": id, "value": value})}
}

func (c *directConn) setEffort() ([]harness.DirectEvent, [][]byte) {
	if c.launch.effort == "" {
		return c.opened(), nil
	}
	return nil, c.setOption("thought_level", c.launch.effort)
}

// configured is the answer to setOption. A Crew on another model than the one
// asked for is not run. One on another effort is, and it is said: which
// efforts there are depends on the model, and agy names them only now.
func (c *directConn) configured(ask directAsk, failure string, result json.RawMessage) ([]harness.DirectEvent, [][]byte) {
	model := ask.option == "model"
	if failure != "" {
		if model {
			return c.unopened("--model " + c.launch.model + ": " + failure), nil
		}
		c.noEffort = "--effort " + c.launch.effort + ": " + failure
		return c.opened(), nil
	}
	var r struct {
		ConfigOptions []directOption `json:"configOptions"`
	}
	_ = json.Unmarshal(result, &r)
	var family, level string
	for _, o := range r.ConfigOptions {
		switch o.ID {
		case "model":
			family = o.Current
		case "thought_level":
			level = o.Current
		}
	}
	if family != "" {
		c.model = family
		for _, m := range c.offer.Models.Available {
			if m.ID == family+"-"+level {
				c.model = m.ID
			}
		}
	}
	if model {
		return c.setEffort()
	}
	return c.opened(), nil
}

// opened: the session's id is its database's name, conversations/<id>.db, the
// one --conversation and the transcript reader take.
func (c *directConn) opened() []harness.DirectEvent {
	c.session = c.offer.SessionID
	out := []harness.DirectEvent{{Kind: harness.DirectOpened, SessionID: c.session, Model: c.model}}
	if c.noEffort != "" {
		out = append(out, harness.DirectEvent{Kind: harness.DirectRefused, Text: c.noEffort})
	}
	return out
}

// unopened is the end of an attempt to open the session. Messages are still
// given: agy refuses each, and that answer is the event its caller needs.
func (c *directConn) unopened(why string) []harness.DirectEvent {
	c.refused = why
	return append(needOf(why), harness.DirectEvent{Kind: harness.DirectRefused, Text: why})
}

// probed: agy has read the prompt p, which no other was open beside.
func (c *directConn) probed(p *directPrompt) ([]harness.DirectEvent, [][]byte) {
	if p == nil || !slices.Contains(c.open, p) {
		return nil, nil
	}
	p.has = true
	if !p.starts {
		p.next = !c.working
	}
	if !p.starts || !c.turning {
		c.working = true
	}
	return c.begin(), c.again()
}

// begin reports a turn, once.
func (c *directConn) begin() []harness.DirectEvent {
	if c.turning {
		return nil
	}
	c.turning = true
	return []harness.DirectEvent{{Kind: harness.DirectTurn}}
}

// responded: the model says something. The messages agy had when this
// response began are in the conversation, and it answers to them.
func (c *directConn) responded() []harness.DirectEvent {
	out := c.begin()
	c.given = slices.DeleteFunc(c.given, func(p *directPrompt) bool {
		if !p.has || !p.next {
			return false
		}
		out = append(out, harness.DirectEvent{Kind: harness.DirectTook, ID: p.ID})
		return true
	})
	// The model waits for its calls unless they went to the background.
	for _, call := range c.calls {
		call.behind = true
	}
	c.working, c.rest = true, 0
	if c.trouble != "" {
		// agy got over it.
		out, c.trouble = append(out, harness.DirectEvent{Kind: harness.DirectSaid, Text: c.trouble}), ""
	}
	return append(out, c.counted()...)
}

// stepped: a response or the call it waited for has ended, so what agy has by
// now is in the conversation before the next one begins. With such a message
// agy asks the model again at once.
func (c *directConn) stepped() (again bool) {
	for _, p := range c.given {
		p.next = p.next || p.has
		again = again || p.next
	}
	return again
}

// counted reports the work left behind when its count changed.
func (c *directConn) counted() []harness.DirectEvent {
	n := 0
	for _, call := range c.calls {
		if call.behind {
			n++
		}
	}
	if n == c.background {
		return nil
	}
	c.background = n
	return []harness.DirectEvent{{Kind: harness.DirectBackground, Count: n}}
}

// flush reports the message being said, which agy sends in pieces, once it is
// whole.
func (c *directConn) flush() []harness.DirectEvent {
	text := strings.TrimSpace(c.text)
	c.text, c.textID = "", ""
	if text == "" {
		return nil
	}
	return []harness.DirectEvent{{Kind: harness.DirectSaid, Text: text}}
}

// directUpdate is a session/update, the fields of every kind read here.
type directUpdate struct {
	SessionID string `json:"sessionId"`
	Update    struct {
		Kind    string          `json:"sessionUpdate"`
		Content json.RawMessage `json:"content"`
		// MessageID is step-<idx>, the response's row in the conversation.
		MessageID string          `json:"messageId"`
		CallID    string          `json:"toolCallId"`
		Name      string          `json:"name"`
		Args      json.RawMessage `json:"args"`
		Status    string          `json:"status"`
		Meta      struct {
			Antigravity struct {
				TurnUsage json.RawMessage `json:"turnUsage"`
			} `json:"antigravity"`
		} `json:"_meta"`
	} `json:"update"`
}

// text is the words of a message chunk. A tool call's content is a list, and
// has none here.
func (u directUpdate) text() string {
	var block struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(u.Update.Content, &block)
	return block.Text
}

func (c *directConn) updated(params json.RawMessage) (out []harness.DirectEvent, answer [][]byte) {
	var u directUpdate
	if json.Unmarshal(params, &u) != nil {
		return nil, nil
	}
	if c.session == "" {
		// session/load says all of the conversation again before it answers.
		if u.Update.Kind == "user_message_chunk" {
			for _, mark := range directMarked.FindAllStringSubmatch(u.text(), -1) {
				c.history[mark[1]] = true
			}
		}
		return nil, nil
	}
	if u.SessionID != c.session {
		return nil, nil
	}
	switch u.Update.Kind {
	case "agent_thought_chunk":
		out = c.responded()
	case "agent_message_chunk":
		out, answer = c.chunk(u)
	case "usage_update":
		// One follows every response, before its calls. It has turnUsage
		// when a prompt is open and none in a turn agy started itself. Also
		// without it, one says where a session starts from.
		if u.Update.Meta.Antigravity.TurnUsage == nil && (len(c.open) > 0 || !c.turning) {
			break
		}
		out = append(c.responded(), c.flush()...)
		c.working = c.stepped()
		if len(c.open) == 0 {
			answer = append(answer, c.ending())
		}
	case "tool_call":
		out = c.called(u)
	case "tool_call_update":
		return c.callUpdated(u)
	}
	return out, append(answer, c.again()...)
}

// directTrouble begins what agy itself says when a turn fails, in one chunk
// and with no usage after it, and then it answers end_turn: "\n⚠ You have
// exhausted your quota on this model.\n", "\n⚠ agent executor error:
// generating and executing: Error 401, Message: ...". The first came at once
// for an allowance that is used up. A rate limit with no more said is retried
// for some 150 s first, in silence.
const directTrouble = "\n⚠ "

func (c *directConn) chunk(u directUpdate) ([]harness.DirectEvent, [][]byte) {
	text, id := u.text(), u.Update.MessageID
	if id == "" && c.question != "" {
		return nil, nil // The question once more, as text.
	}
	var out []harness.DirectEvent
	if id != c.textID {
		out = c.flush()
	}
	if c.text == "" && strings.HasPrefix(text, directTrouble) {
		out = append(out, c.begin()...)
		c.trouble, c.working = strings.TrimSpace(strings.TrimPrefix(text, directTrouble)), false
		if len(c.open) == 0 {
			return out, [][]byte{c.ending()}
		}
		return out, nil
	}
	c.text, c.textID = c.text+text, id
	if id != "" {
		return append(out, c.responded()...), nil
	}
	// agy's own words, such as a slash command's answer. No usage follows.
	out = append(out, c.begin()...)
	if len(c.open) == 0 {
		return out, [][]byte{c.ending()}
	}
	return out, nil
}

func (c *directConn) called(u directUpdate) []harness.DirectEvent {
	id := u.Update.CallID
	if id == "" || c.calls[id] != nil {
		return nil
	}
	out := append(c.begin(), c.flush()...)
	c.working, c.rest = true, 0
	call, daemon := toolCallOf(u)
	c.calls[id] = &directCall{daemon: daemon}
	out = append(out, harness.DirectEvent{Kind: harness.DirectStep, Call: call})
	return append(out, c.callEnded(u)...)
}

func (c *directConn) callUpdated(u directUpdate) (out []harness.DirectEvent, answer [][]byte) {
	id := u.Update.CallID
	if c.calls[id] == nil {
		return nil, nil // A cancelled call is reported twice.
	}
	switch {
	case u.Update.Status == "pending" && u.Update.Name == "ask_question":
		c.question, c.working = id, false
		return []harness.DirectEvent{{Kind: harness.DirectNeeds, Need: harness.NeedAnswer, Text: questionText(u.Update.Args)}}, nil
	case id == c.question:
		c.question = ""
	}
	out = c.callEnded(u)
	if len(out) > 0 && len(c.open) == 0 && c.turning && (c.cancelling || c.cut) {
		answer = append(answer, c.ending()) // No response may follow.
	}
	return out, answer
}

// callEnded is the end of a call, if its status is one. failed is agy's word
// for a call that did not run to its end, as in the conversation; a command
// that exits 1 is completed.
func (c *directConn) callEnded(u directUpdate) []harness.DirectEvent {
	status := u.Update.Status
	if status != "completed" && status != "failed" {
		return nil
	}
	call := c.calls[u.Update.CallID]
	delete(c.calls, u.Update.CallID)
	if !call.behind && !call.daemon {
		c.stepped() // The model waited for it.
	} else {
		// This wakes the agent, in a turn of its own if none runs, and a
		// prompt still open may have come too late for the response to it.
		c.working = true
		for _, p := range c.open {
			p.starts, p.next = p.starts && c.turning, false
		}
	}
	return append([]harness.DirectEvent{{Kind: harness.DirectStepEnd, Result: harness.ToolResult{ID: u.Update.CallID, IsError: status == "failed"}}}, c.counted()...)
}

// directNobody answers a question of the agent.
const directNobody = "Nobody can answer here. Follow your brief: write a needs-decision status line with the question, then end your turn."

func (c *directConn) promptAnswered(p *directPrompt, failure string, result json.RawMessage) ([]harness.DirectEvent, [][]byte) {
	c.open = slices.DeleteFunc(c.open, func(o *directPrompt) bool { return o == p })
	if failure != "" {
		return c.promptRefused(p, failure)
	}
	var r struct {
		StopReason string `json:"stopReason"`
	}
	_ = json.Unmarshal(result, &r)
	switch {
	case len(c.open) > 0 && r.StopReason == "cancelled":
		return nil, nil // The later one is refused, or starts the next turn.
	case len(c.open) > 0:
		c.joined()
		return nil, c.again()
	case c.question != "" && !c.quit && !c.cancelling:
		c.question = ""
		return nil, c.prompt(harness.DirectMessage{Text: directNobody})
	}
	out := append(c.begin(), c.flush()...)
	cancelled := r.StopReason == "cancelled"
	c.given = slices.DeleteFunc(c.given, func(p *directPrompt) bool {
		if !p.starts && (cancelled || c.trouble != "") {
			// The model did not get to it, and the next turn will. After a
			// failure that turn is not begun for it: it would fail as well.
			p.has, p.next = true, true
			c.loose = c.loose || cancelled
			return false
		}
		out = append(out, harness.DirectEvent{Kind: harness.DirectTook, ID: p.ID})
		return true
	})
	why := c.trouble
	switch r.StopReason {
	case "end_turn":
	case "cancelled":
		why = harness.DirectInterrupted
	default:
		why = strings.TrimSpace("the turn stopped: " + r.StopReason + " " + why)
	}
	return append(out, c.end(why)...), nil
}

// joined: a prompt was answered while a later one is open. Either the later
// one joined the turn, or the turn had just ended and it starts the next. The
// caller sees one turn either way.
func (c *directConn) joined() {
	for _, p := range c.open {
		if !p.has {
			p.has, p.next = true, !c.working
		}
	}
	c.working = true
}

// promptRefused is an error for an answer. A message that was to join a turn
// starts the next one instead, and one that came while agy still ended the
// last turn ("the running prompt is being cancelled; wait for it to finish")
// is given again a moment later.
func (c *directConn) promptRefused(p *directPrompt, why string) (out []harness.DirectEvent, answer [][]byte) {
	c.given = slices.DeleteFunc(c.given, func(o *directPrompt) bool { return o == p })
	if early := strings.Contains(why, "being cancelled"); early || !p.starts && p.ID != "" && c.turning {
		if p.ID == "" {
			c.loose = true
		} else {
			c.kept = slices.Insert(c.kept, 0, p.DirectMessage)
		}
		c.hold = true
		if len(c.open) == 0 {
			answer = append(answer, c.ending())
		}
		return nil, answer
	}
	if c.refused != "" {
		why = c.refused
	}
	if p.ID != "" {
		out = append(out, harness.DirectEvent{Kind: harness.DirectRefused, ID: p.ID, Text: why})
	}
	if len(c.open) > 0 {
		return out, nil
	}
	if !c.turning {
		if c.refused == "" {
			out = append(needOf(why), out...)
		}
		c.cancelling = false
		return out, nil
	}
	return append(append(out, c.flush()...), c.end(why)...), nil
}

// rested ends a turn agy started itself: it was asked something after the
// last response, or after a cancel, and has done nothing since. A turn that
// goes on after all is reported as another one.
func (c *directConn) rested() []harness.DirectEvent {
	c.rest = 0
	if len(c.open) > 0 {
		return nil
	}
	if !c.turning {
		c.hold, c.cancelling = false, false // promptRefused asked.
		return nil
	}
	for _, call := range c.calls {
		if !call.behind || !call.daemon && !c.cancelling {
			return nil // Its end is still to come.
		}
	}
	why := c.trouble
	if c.cancelling {
		why = harness.DirectInterrupted
	}
	return append(c.flush(), c.end(why)...)
}

// end reports the end of the turn; why says it failed.
func (c *directConn) end(why string) []harness.DirectEvent {
	if c.cancelling && why != "" {
		// A cancel ends what was left behind too. agy reported each of those
		// before this; one it did not must not count as running for ever.
		clear(c.calls)
	}
	delete(c.calls, c.question) // It waits for the next prompt, and runs nothing.
	for _, call := range c.calls {
		call.behind = true
	}
	c.cut = c.cancelling
	c.turning, c.working, c.cancelling, c.hold = false, false, false, false
	c.question, c.trouble, c.rest = "", "", 0
	c.loose = c.loose && len(c.given) > 0
	out := append(c.counted(), needOf(why)...)
	return append(out, harness.DirectEvent{Kind: harness.DirectTurnEnd, Failed: why != "", Text: why})
}

// needOf is what a person must do about a failure. agy has no word for it but
// the message. A 403 is not a sign-in: it is also how a region or a proxy
// refuses.
func needOf(why string) []harness.DirectEvent {
	low := strings.ToLower(why)
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(low, w) })
	}
	var need harness.DirectNeed
	switch {
	case has("resource_exhausted", "quota", "usage limit", "error 429"):
		need = harness.NeedQuota
	case has("authentication required", "unauthenticated", "error 401", "api key not valid", "not signed in"):
		need = harness.NeedSignIn
	default:
		return nil
	}
	return []harness.DirectEvent{{Kind: harness.DirectNeeds, Need: need, Text: why}}
}

// askedOfUs answers a request of agy's at once. With the permission bypass
// none was seen: a question of the agent's is a tool call (callUpdated), and
// files and commands are asked of a client only when it offers them.
func askedOfUs(l directLine) ([]harness.DirectEvent, [][]byte) {
	switch {
	case l.Method == "session/request_permission":
		var p struct {
			Call struct {
				Title string `json:"title"`
			} `json:"toolCall"`
			Options []struct {
				ID   string `json:"optionId"`
				Kind string `json:"kind"`
			} `json:"options"`
		}
		_ = json.Unmarshal(l.Params, &p)
		outcome := map[string]any{"outcome": "cancelled"}
		for _, o := range p.Options {
			if o.Kind == "reject_once" {
				outcome = map[string]any{"outcome": "selected", "optionId": o.ID}
			}
		}
		return []harness.DirectEvent{{Kind: harness.DirectNeeds, Need: harness.NeedAnswer, Text: p.Call.Title}},
			[][]byte{directDoc(map[string]any{"id": l.ID, "result": map[string]any{"outcome": outcome}})}
	case strings.Contains(l.Method, "elicitation"):
		var p struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(l.Params, &p)
		return []harness.DirectEvent{{Kind: harness.DirectNeeds, Need: harness.NeedAnswer, Text: p.Message}},
			[][]byte{directDoc(map[string]any{"id": l.ID, "result": map[string]any{"action": "decline"}})}
	}
	return nil, [][]byte{directDoc(map[string]any{"id": l.ID, "error": map[string]any{"code": -32601, "message": "mate does not serve " + l.Method}})}
}

// toolCallOf is the call as the conversation names it, and whether it is a
// command that outlives its turn.
func toolCallOf(u directUpdate) (harness.ToolCall, bool) {
	call := harness.ToolCall{ID: u.Update.CallID, Name: u.Update.Name}
	var args map[string]any
	_ = json.Unmarshal(u.Update.Args, &args)
	daemon, _ := args["IsDaemon"].(bool)
	for _, key := range []string{"CommandLine", "Path", "Pattern", "Query", "Url", "ToolName", "Role", "Prompt", "toolSummary"} {
		if v, ok := args[key].(string); ok && strings.TrimSpace(v) != "" {
			call.Detail, _, _ = strings.Cut(strings.TrimSpace(v), "\n")
			break
		}
	}
	return call, daemon
}

// questionText is what ask_question asked, a line for each question.
func questionText(args json.RawMessage) string {
	var in struct {
		Questions []struct {
			Question string   `json:"question"`
			Options  []string `json:"options"`
		} `json:"questions"`
	}
	_ = json.Unmarshal(args, &in)
	var lines []string
	for _, q := range in.Questions {
		line := q.Question
		if len(q.Options) > 0 {
			line += " (" + strings.Join(q.Options, " / ") + ")"
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "ask_question"
	}
	return strings.Join(lines, "\n")
}

// directDoc marshals a JSON-RPC document of this package's own making, which
// always marshals.
func directDoc(doc map[string]any) []byte {
	doc["jsonrpc"] = "2.0"
	b, err := json.Marshal(doc)
	if err != nil {
		panic(errors.Join(errors.New("agy: marshal a direct line"), err))
	}
	return b
}
