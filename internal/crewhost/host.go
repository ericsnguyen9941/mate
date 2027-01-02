package crewhost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

// Status is what a held agent is doing.
type Status string

const (
	// StatusStarting: the process runs and has taken no turn yet.
	StatusStarting Status = "starting"
	// StatusWorking: a turn runs.
	StatusWorking Status = "working"
	// StatusBackground: no turn runs, but work one left behind does, and
	// wakes the agent when it ends.
	StatusBackground Status = "background"
	// StatusIdle: the agent waits for a message.
	StatusIdle Status = "idle"
	// StatusNeeds: the last turn ended on something only a person can fix
	// (State.Need). The next turn clears it.
	StatusNeeds Status = "needs"
)

// State is what a host answers about its agent.
type State struct {
	Version  int `json:"version"`
	PID      int `json:"pid"`
	AgentPID int `json:"agent_pid"`
	// SessionID and Model are the harness's, once the session is open.
	SessionID string `json:"session_id,omitempty"`
	Model     string `json:"model,omitempty"`
	Status    Status `json:"status"`
	// Since is when Status began.
	Since time.Time `json:"since"`
	// LastLineAt is when the agent last wrote anything at all: the proof
	// it is not hung while a turn runs.
	LastLineAt time.Time `json:"last_line_at"`
	// Step is the tool call that runs now, empty between two.
	Step     string             `json:"step,omitempty"`
	Need     harness.DirectNeed `json:"need,omitempty"`
	NeedText string             `json:"need_text,omitempty"`
	// Background is how many pieces of work earlier turns left running.
	Background int `json:"background,omitempty"`
	// Failed is why the last turn did not end on its own terms, until the
	// next one starts.
	Failed string `json:"failed,omitempty"`
	// Briefed is whether the agent has the launch's first message.
	Briefed bool `json:"briefed"`
	// Unsent counts the messages the agent has not taken, the first
	// message included.
	Unsent int `json:"unsent"`
	// Refused is the agent's last refusal of a message or a session, until
	// a turn starts.
	Refused string `json:"refused,omitempty"`
	// RefusedMessages are the messages the agent refused with nobody there
	// to hear it, oldest first: their senders were told Kept, or it is the
	// launch's first one. Each counts as unsent and stays here until the
	// agent takes it, which it is asked to when the message is said again
	// under its id, and by the Crew's next host.
	RefusedMessages []RefusedMessage `json:"refused_messages,omitempty"`
}

// RefusedMessage is one the agent did not take. The log has all of its text
// (Item.Message).
type RefusedMessage struct {
	ID string `json:"id"`
	// Text is how the message begins, Sum the Sum of all of it.
	Text string    `json:"text"`
	Sum  string    `json:"sum"`
	Why  string    `json:"why"`
	At   time.Time `json:"at"`
}

// Sum tells one message's text from another's.
func Sum(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// message is one the agent has not taken yet.
type message struct {
	ID   string    `json:"id"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
	// first is the launch's own message. No later host gives it, since a
	// relaunch brings its own; UntakenPrompt still tells what it was.
	first bool
	// again is a message an earlier host left (harness.DirectMessage).
	again bool
	// done is closed when the agent took or refused it. refused is why it
	// was, at refusedAt.
	done      chan struct{}
	refused   string
	refusedAt time.Time
	// waiters are the callers who hear that.
	waiters int
}

// messages is MessagesName: what the next host must know of the messages
// given to this one.
type messages struct {
	// Unsent are the messages the agent has not taken, oldest first.
	Unsent []*message `json:"unsent"`
	// Taken are the last maxTaken it has, oldest first: a caller that never
	// heard so says the message again.
	Taken []taken `json:"taken"`
	// Launch is the ID of the last launch a host held, Prompt its first
	// message while the agent has not taken it (UntakenPrompt).
	Launch string `json:"launch,omitempty"`
	Prompt string `json:"prompt,omitempty"`
}

// taken is a message the agent has, and the Launch.Conversation it took it
// in.
type taken struct {
	ID string `json:"id"`
	In string `json:"in,omitempty"`
}

func (b messages) took(id string) bool {
	return slices.ContainsFunc(b.Taken, func(t taken) bool { return t.ID == id })
}

// maxTaken is how many taken ids are kept. A caller repeats a message
// within seconds or minutes, not after this many others.
const maxTaken = 200

// Options are what a Host runs with.
type Options struct {
	// CrewDir is the Crew's directory, where every file of this package is.
	CrewDir string
	Launch  Launch
	Agent   harness.DirectAgent
	// Env is the environment the agent starts from, before the launch's
	// own (LoginEnv).
	Env []string
	// Stderr takes the agent's stderr.
	Stderr io.Writer
}

// Host holds one agent process.
type Host struct {
	opts   Options
	conn   harness.DirectConn
	stderr io.Writer
	log    *os.File
	ln     net.Listener
	// unlock lets the Crew's host lock go.
	unlock func()

	cmd *exec.Cmd
	// agent is cmd's process as the record names it.
	agent         proc
	stdin, stdout *os.File

	// done is closed by finish: Run returns.
	done     chan struct{}
	doneOnce sync.Once
	// died is closed when the agent's process has ended, exited when all it
	// left has too and its last words are in the log; readAll at the end of
	// its stdout.
	died, exited, readAll chan struct{}
	// looks asks lookLoop for a look at what runs below the agent.
	looks chan struct{}

	// looking is held through a look and guards reaped, after which there is
	// no agent to look below, and running, which is written under mu too. It
	// is taken before mu.
	looking sync.Mutex
	reaped  bool
	running []proc

	mu sync.Mutex
	// reading and answering count the connections whose request is not read
	// yet, and those owed an answer.
	reading, answering int

	state  State
	opened bool
	// unopened: the session did not open, so the agent can take nothing.
	unopened   bool
	turning    bool
	background int
	// steps are the running calls, oldest first.
	steps  []harness.ToolCall
	unsent []*message
	// taken are the messages the agent has, so one said again is not given
	// twice.
	taken    []taken
	out      [][]byte
	outReady chan struct{}
	// tookAt is when the agent took a message that no turn has followed yet.
	tookAt time.Time
	// closing refuses new messages; eof closes the agent's stdin once out
	// is written.
	closing, eof bool
	// forced is why the agent did not end on its own, why how it ended.
	forced, why string
	// released: the lock is let go, and the Crew's files are the next
	// host's to write.
	released bool
}

// errWithdrawn is a launch that is not the Crew's any more.
var errWithdrawn = errors.New("crewhost: the crew was stopped, or launched anew, before this host held it")

// errStopping refuses a message to an agent that is being ended.
var errStopping = errors.New("the agent is stopping")

// Start takes the Crew's host lock, starts the agent and says the launch's
// first message, then what an earlier host of the Crew could not hand over.
// A Crew another host holds is ErrHeld. The launch must still be the one in
// the Crew's directory: End withdraws it, so a host that was slow to start
// does not open an agent on a Crew that was stopped meanwhile.
func Start(opts Options) (*Host, error) {
	if err := opts.Launch.valid(); err != nil {
		return nil, err
	}
	if err := CheckSocketPath(opts.CrewDir); err != nil {
		return nil, err
	}
	self, err := thisProc()
	if err != nil {
		return nil, fmt.Errorf("crewhost: %w", err)
	}
	unlock, err := takeLock(opts.CrewDir, lockHolder{proc: self, Version: ProtocolVersion})
	if err != nil {
		return nil, err
	}
	h, err := start(opts, unlock)
	if err != nil {
		unlock()
		return nil, err
	}
	return h, nil
}

// start is Start under the lock. The socket comes first: a stop that finds
// the lock held finds somebody to ask.
func start(opts Options, unlock func()) (_ *Host, err error) {
	if err := launchStands(opts.CrewDir, opts.Launch); err != nil {
		return nil, err
	}
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	h := &Host{
		opts: opts, unlock: unlock, stderr: &sharedWriter{w: opts.Stderr},
		done: make(chan struct{}), died: make(chan struct{}), exited: make(chan struct{}), readAll: make(chan struct{}),
		looks: make(chan struct{}, 1), outReady: make(chan struct{}, 1),
	}
	if h.ln, err = listen(SocketPath(opts.CrewDir)); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = h.ln.Close()
			if h.log != nil {
				_ = h.log.Close()
			}
		}
	}()
	if h.log, err = openLog(opts.CrewDir); err != nil {
		return nil, err
	}
	left, err := h.readMessages()
	if err != nil {
		return nil, err
	}
	h.taken = left.Taken
	ended, err := endLeftover(opts.CrewDir)
	if err != nil {
		return nil, err
	}
	if ended.any {
		h.logf("ended what an earlier host had left running")
	}
	// Only now: what a harness keeps of the session is still the earlier
	// agent's to write while that runs.
	direct, err := opts.Agent.Direct(harness.DirectSpec{Launch: opts.Launch.Args, Cwd: opts.Launch.Dir})
	if err != nil {
		return nil, err
	}
	h.conn = direct.Conn
	now := time.Now()
	h.unsent = append(h.unsent, &message{ID: NewID(), Text: opts.Launch.Prompt, At: now, first: true})
	for _, m := range left.Unsent {
		m.again = true
		h.unsent = append(h.unsent, m)
	}
	if err := h.keep(h.unsent); err != nil {
		return nil, fmt.Errorf("crewhost: keep the messages: %w", err)
	}
	env := launchEnv(opts.Env, opts.Launch, direct.Env)
	program, err := lookProgram(opts.Launch.Program, opts.Launch.Dir, env)
	if err != nil {
		return nil, err
	}
	if err := h.startAgent(program, direct.Args, env); err != nil {
		return nil, err
	}
	h.state = State{Version: ProtocolVersion, PID: os.Getpid(), AgentPID: h.agent.PID, Status: StatusStarting, Since: now, LastLineAt: now}
	h.logf("pid %d holds %s, pid %d", os.Getpid(), program, h.agent.PID)
	if len(direct.Omitted) > 0 {
		h.logf("the agent runs without what its data channel cannot carry: %s", strings.Join(direct.Omitted, ", "))
	}

	h.mu.Lock()
	h.send(h.conn.Open())
	for _, m := range h.unsent {
		h.give(m)
	}
	h.mu.Unlock()
	go h.writeLoop()
	go h.readLoop()
	go h.lookLoop()
	go h.reap()
	return h, nil
}

// launchStands reports whether l is still the launch in crewDir.
func launchStands(crewDir string, l Launch) error {
	now, err := ReadLaunch(crewDir)
	if errors.Is(err, os.ErrNotExist) {
		return errWithdrawn
	}
	if err != nil {
		return err
	}
	a, errA := json.Marshal(now)
	b, errB := json.Marshal(l)
	if err := errors.Join(errA, errB); err != nil {
		return err
	}
	if string(a) != string(b) {
		return errWithdrawn
	}
	return nil
}

const (
	// answerWait is how long a host that ends waits for the answers it still
	// owes: every stop is told how it went.
	answerWait = 5 * time.Second
	// readWait is how long it waits for a request on its way. A connection
	// that says nothing must not hold the lock.
	readWait = 500 * time.Millisecond
)

// Run serves the socket until the agent ends or a stop ended it, then lets
// the Crew's host lock go.
func (h *Host) Run(ctx context.Context) error {
	defer h.release()
	go h.serve(h.ln)
	why := ""
	select {
	case <-h.exited:
	case <-h.done:
	case <-ctx.Done():
		why = "it was told to end; "
		h.Stop(killWait)
	}
	_ = h.ln.Close()
	owed := func(reading bool) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.answering > 0 || reading && h.reading > 0
	}
	for began := time.Now(); owed(time.Since(began) < readWait) && time.Since(began) < answerWait; {
		time.Sleep(5 * time.Millisecond)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.why == "" {
		h.why = "it still runs"
	}
	if h.forced != "" {
		h.why += "; " + h.forced
	}
	h.logf("ends: %sthe agent's end: %s", why, h.why)
	return nil
}

// release lets the lock go. After it, nothing of this host writes the
// Crew's files, even when an agent that would not die outlives it.
func (h *Host) release() {
	h.mu.Lock()
	h.released = true
	h.mu.Unlock()
	h.unlock()
}

// logf writes a line to the host's own output.
func (h *Host) logf(format string, args ...any) {
	fmt.Fprintf(h.stderr, "%s mate crew host %s %s: %s\n",
		time.Now().UTC().Format(time.RFC3339), h.opts.Launch.Project, h.opts.Launch.Crew, fmt.Sprintf(format, args...))
}

func (h *Host) finish() { h.doneOnce.Do(func() { close(h.done) }) }

// State is what the agent is doing now.
func (h *Host) State() State {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.state
	s.Unsent, s.Background = len(h.unsent), h.background
	for _, m := range h.unsent {
		if m.refused != "" {
			s.RefusedMessages = append(s.RefusedMessages, RefusedMessage{ID: m.ID, Text: cut(m.Text, maxTextLine), Sum: Sum(m.Text), Why: cut(m.refused, maxTextLine), At: m.refusedAt})
		}
	}
	if n := len(h.steps); n > 0 {
		s.Step = strings.TrimSpace(h.steps[n-1].Name + " " + h.steps[n-1].Detail)
	}
	return s
}

// Say gives the agent a message and waits up to wait for it to be taken.
// The message is on disk before the agent gets it, so a host that dies
// leaves it for the next one, and an id said before is not given again,
// unless the agent refused it (State.RefusedMessages): then it is, with the
// text it first had. On an error nothing was kept.
func (h *Host) Say(id, text string, wait time.Duration) (Delivery, error) {
	if strings.TrimSpace(text) == "" {
		return "", errors.New("the message is empty")
	}
	if id == "" {
		return "", errors.New("the message has no id")
	}
	h.mu.Lock()
	if (messages{Taken: h.taken}).took(id) {
		h.mu.Unlock()
		return Took, nil
	}
	m := h.waiting(id)
	if m == nil {
		if h.closing || h.released {
			h.mu.Unlock()
			return "", errStopping
		}
		m = &message{ID: id, Text: text, At: time.Now()}
		if err := h.keep(append(slices.Clone(h.unsent), m)); err != nil {
			h.mu.Unlock()
			return "", fmt.Errorf("the message could not be kept: %w", err)
		}
		h.unsent = append(h.unsent, m)
		h.give(m)
	} else if m.refused != "" && !h.closing && !h.released {
		h.give(m)
	}
	m.waiters++
	done := m.done
	h.mu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-done:
	case <-h.exited:
	case <-timer.C:
	}
	// Under mu, so that a refusal is either heard here or known to have been
	// heard by nobody (settle).
	h.mu.Lock()
	defer h.mu.Unlock()
	m.waiters--
	switch {
	case h.waiting(id) == m:
		if m.first && h.closing {
			return "", errStopping // no later host has it (message.first)
		}
		return Kept, nil
	case m.refused != "":
		return "", errors.New("the agent refused the message: " + m.refused)
	}
	return Took, nil
}

// Find is Client.Find.
func (h *Host) Find(id string) Delivery {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.waiting(id) != nil:
		return Kept
	case slices.Contains(h.taken, taken{ID: id, In: h.opts.Launch.Conversation}):
		return Took
	}
	return ""
}

// Interrupt ends the running turn.
func (h *Host) Interrupt() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	lines := h.conn.Interrupt()
	h.send(lines)
	return len(lines) > 0
}

// Stop ends the agent and all it runs: its turn is interrupted, its stdin
// closed once the turn has ended, and an agent still there after wait is
// signalled. forced says why it did not exit on its own. Any number may run
// at once, and each is told how it went; the least patient sets the pace.
func (h *Host) Stop(wait time.Duration) (forced string) {
	// What runs now must be gone at the end, whoever the interrupted turn or
	// the agent's own exit leaves it to; what the last look saw and the agent
	// has left to init since must not.
	h.look()
	h.mu.Lock()
	first := !h.closing
	h.closing = true
	h.mu.Unlock()
	deadline := time.Now().Add(wait)
	h.mu.Lock()
	if first {
		h.send(h.conn.Stop())
	}
	h.mu.Unlock()
	// The last quarter is the agent's to exit in.
	began := time.Now()
	for quiet := began.Add(wait * 3 / 4); h.busy(began) && time.Now().Before(quiet); {
		if h.dead(20 * time.Millisecond) {
			break
		}
	}
	h.mu.Lock()
	h.eof = true
	h.wakeWriter()
	h.mu.Unlock()

	if !h.dead(time.Until(deadline)) {
		for _, s := range []struct {
			sig  syscall.Signal
			name string
		}{{syscall.SIGTERM, "SIGTERM"}, {syscall.SIGKILL, "SIGKILL"}} {
			h.signal(s.sig)
			h.mu.Lock()
			h.forced = fmt.Sprintf("the agent did not exit within %s; sent %s", wait, s.name)
			h.mu.Unlock()
			if h.dead(killWait) {
				break
			}
		}
	}
	// reap ends what it left.
	ended := h.gone(4 * killWait)
	h.mu.Lock()
	defer h.mu.Unlock()
	if !ended {
		return strings.TrimPrefix(h.forced+", and it still runs", ", ")
	}
	return h.forced
}

// turnWait is how long after a message was taken its turn may start.
const turnWait = time.Second

// busy is whether a stop that began at began still has a turn to wait for.
// A message on its way to the agent starts one even after stdin has closed,
// when nothing can interrupt it any more, so it is waited for too. The conn
// alone knows which are on their way and which it still keeps, and will
// never give (DirectConn.Stop): an agent that has opened its session has
// killWait to take one. One just taken is about to start its turn, unless
// the resumed session had it.
func (h *Host) busy(began time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	given := !h.unopened && slices.ContainsFunc(h.unsent, func(m *message) bool { return m.refused == "" })
	return h.turning || given && (!h.opened || time.Since(began) < killWait) ||
		!h.tookAt.IsZero() && time.Since(h.tookAt) < turnWait
}

// give queues m, one of unsent, for the agent; the caller holds mu.
func (h *Host) give(m *message) {
	m.done, m.refused = make(chan struct{}), ""
	h.record(Item{At: time.Now(), Kind: ItemAsked, ID: m.ID, Text: m.Text})
	h.send(h.conn.Say(harness.DirectMessage{ID: m.ID, Text: m.Text, Again: m.again}))
}

// waiting is the message id among those the agent has not taken.
func (h *Host) waiting(id string) *message {
	for _, m := range h.unsent {
		if m.ID == id {
			return m
		}
	}
	return nil
}

// settle ends the wait for the message id, refused empty when the agent took
// it. A refusal somebody hears is the end of the message; one that nobody
// does leaves it among the unsent, for State to show and the next host to
// give.
func (h *Host) settle(now time.Time, id, refused string) {
	m := h.waiting(id)
	if m == nil {
		return
	}
	if m.refused, m.refusedAt = refused, now; refused == "" || m.waiters > 0 {
		h.unsent = slices.DeleteFunc(slices.Clone(h.unsent), func(o *message) bool { return o == m })
	}
	if refused == "" {
		h.taken = append(h.taken, taken{ID: id, In: h.opts.Launch.Conversation})
		if n := len(h.taken); n > maxTaken {
			h.taken = slices.Clone(h.taken[n-maxTaken:])
		}
		h.state.Briefed = h.state.Briefed || m.first
	}
	if err := h.keep(h.unsent); err != nil {
		h.logf("keep the messages: %v", err)
	}
	if !closed(m.done, 0) {
		close(m.done)
	}
}

// send queues lines for the writer; the caller holds mu.
func (h *Host) send(lines [][]byte) {
	if len(lines) == 0 {
		return
	}
	h.out = append(h.out, lines...)
	h.wakeWriter()
}

func (h *Host) wakeWriter() {
	select {
	case h.outReady <- struct{}{}:
	default:
	}
}

func (h *Host) read(line []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	h.state.LastLineAt = now
	events, answer := h.conn.Read(line)
	for _, e := range events {
		h.apply(now, e)
	}
	h.send(answer)
	h.settleStatus(now)
}

// apply is one event's mark on the state and the log; mu is held.
func (h *Host) apply(now time.Time, e harness.DirectEvent) {
	switch e.Kind {
	case harness.DirectOpened:
		h.opened = true
		h.state.SessionID, h.state.Model = e.SessionID, e.Model
	case harness.DirectTook:
		// ItemAsked is the message's line in the log.
		h.settle(now, e.ID, "")
		if !h.turning {
			h.tookAt = now
		}
		return
	case harness.DirectTurn:
		h.turning, h.tookAt = true, time.Time{}
		h.state.Need, h.state.NeedText, h.state.Refused, h.state.Failed = "", "", "", ""
		h.wantLook()
	case harness.DirectStep:
		h.steps = append(h.steps, e.Call)
		h.wantLook()
	case harness.DirectStepEnd:
		h.wantLook()
		for i, c := range h.steps {
			if c.ID == e.Result.ID {
				h.steps = append(h.steps[:i:i], h.steps[i+1:]...)
				break
			}
		}
		if !e.Result.IsError {
			return
		}
	case harness.DirectTurnEnd:
		h.turning, h.steps = false, nil
		h.wantLook()
		if e.Failed {
			h.state.Failed = e.Text
		}
	case harness.DirectBackground:
		h.background = e.Count
		h.wantLook()
	case harness.DirectNeeds:
		// A question was already answered for the captain, who is not
		// there: the turn goes on, and the Crew reports what it needs.
		if e.Need != harness.NeedAnswer {
			h.state.Need, h.state.NeedText = e.Need, e.Text
		}
	case harness.DirectRefused:
		h.refused(now, e)
		return
	}
	h.record(itemOf(now, e))
}

// refused is a DirectRefused: of a message, of the session, or of something
// else mate asked for. An agent whose session did not open may run on, and
// refuse every message for ever: it is ended, as one that exits over the
// same ends its host.
func (h *Host) refused(now time.Time, e harness.DirectEvent) {
	why := e.Text
	if why == "" {
		why = "it did not say why"
	}
	h.state.Refused = why
	it := itemOf(now, e)
	it.Text = why
	if m := h.waiting(e.ID); m != nil {
		it.Message = m.Text
	}
	h.record(it)
	h.settle(now, e.ID, why)
	if e.ID == "" && !h.opened && !h.unopened {
		h.unopened = true
		h.logf("the agent's session did not open: %s; ending the agent", why)
		go h.Stop(killWait)
	}
}

func (h *Host) settleStatus(now time.Time) {
	s := StatusStarting
	switch {
	case h.turning:
		s = StatusWorking
	case h.state.Need != "":
		s = StatusNeeds
	case h.background > 0:
		s = StatusBackground
	case h.opened:
		s = StatusIdle
	}
	if s != h.state.Status {
		h.state.Status, h.state.Since = s, now
	}
}

// record appends it to the log; mu is held.
func (h *Host) record(it Item) {
	if h.log == nil {
		return
	}
	line, err := json.Marshal(it)
	if err == nil {
		_, err = h.log.Write(append(line, '\n'))
	}
	if err != nil {
		h.logf("write the log: %v", err)
	}
}

// keep writes MessagesName for the next host, with unsent as what the agent
// has not taken; mu is held.
func (h *Host) keep(unsent []*message) error {
	if h.released {
		return errors.New("the host has let the crew go")
	}
	box := messages{Unsent: []*message{}, Taken: h.taken, Launch: h.opts.Launch.ID}
	for _, m := range unsent {
		if m.first {
			box.Prompt = m.Text
		} else {
			box.Unsent = append(box.Unsent, m)
		}
	}
	return writeJSON(filepath.Join(h.opts.CrewDir, MessagesName), box)
}

// readMessages is what the last host left. A file that does not parse was
// damaged from outside: it is set aside for a person to read, since a Crew
// that never starts again loses more than it.
func (h *Host) readMessages() (messages, error) {
	path := filepath.Join(h.opts.CrewDir, MessagesName)
	box, err := readMessages(h.opts.CrewDir)
	if errors.Is(err, errDamaged) {
		if rerr := os.Rename(path, path+".bad"); rerr != nil {
			return messages{}, fmt.Errorf("crewhost: %s: %w", MessagesName, errors.Join(err, rerr))
		}
		h.logf("%s could not be read (%v); it is now %s.bad, and a message in it was not given", MessagesName, err, MessagesName)
		return messages{}, nil
	}
	return box, err
}

// errDamaged is a MessagesName that does not parse.
var errDamaged = errors.New("it is not what a host writes")

// readMessages is what MessagesName in crewDir says, nothing when there is
// none.
func readMessages(crewDir string) (messages, error) {
	var box messages
	data, err := os.ReadFile(filepath.Join(crewDir, MessagesName))
	if os.IsNotExist(err) {
		return box, nil
	}
	if err != nil {
		return box, err
	}
	if err := json.Unmarshal(data, &box); err != nil {
		return messages{}, fmt.Errorf("%w: %w", errDamaged, err)
	}
	box.Unsent = slices.DeleteFunc(box.Unsent, func(m *message) bool { return m == nil || m.ID == "" || box.took(m.ID) })
	return box, nil
}

// Unsent are the messages the agent of the Crew in crewDir never took,
// oldest first, without the launch's own: what a Forget drops.
func Unsent(crewDir string) ([]string, error) {
	box, err := readMessages(crewDir)
	var out []string
	for _, m := range box.Unsent {
		out = append(out, m.Text)
	}
	return out, err
}

// UntakenPrompt is the first message of the Crew's last launch when no agent
// took it, empty when one did. A relaunch asks, since no host gives it again.
func UntakenPrompt(crewDir string) (string, error) {
	box, err := readMessages(crewDir)
	if err != nil {
		return "", err
	}
	// A launch no host has held is there until its Crew is stopped (End).
	if l, err := ReadLaunch(crewDir); err == nil && l.ID != box.Launch {
		return l.Prompt, nil
	}
	return box.Prompt, nil
}

// carryPrompt keeps the prompt of a launch no host has held for
// UntakenPrompt, before the launch goes. The caller holds the host lock.
func carryPrompt(crewDir string) error {
	l, err := ReadLaunch(crewDir)
	if err != nil {
		return nil // no launch, or none that could have run
	}
	box, err := readMessages(crewDir)
	if errors.Is(err, errDamaged) {
		return nil // the next host sets it aside
	}
	if err != nil || l.ID == box.Launch {
		return err
	}
	box.Launch, box.Prompt = l.ID, l.Prompt
	if box.Unsent == nil {
		box.Unsent = []*message{}
	}
	return writeJSON(filepath.Join(crewDir, MessagesName), box)
}

// NewID is a random UUID for a message (harness.DirectMessage).
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
