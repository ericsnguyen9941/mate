package crewhost

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/platform"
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
}

// killWait is how long an agent has to die of a signal.
const killWait = 3 * time.Second

// message is one the agent has not taken yet.
type message struct {
	ID   string    `json:"id"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
	// first is the launch's own message. It is not kept past this host: a
	// relaunch brings its own.
	first bool
	// again is a message an earlier host left (harness.DirectMessage).
	again bool
	done  chan struct{}
	// refused is why the agent did not take it; read after done.
	refused string
}

// messages is MessagesName: what the next host must know of the messages
// given to this one.
type messages struct {
	// Unsent are the messages the agent has not taken, oldest first.
	Unsent []*message `json:"unsent"`
	// Taken are the ids of the last maxTaken it has, oldest first: a
	// caller that never heard so says the message again.
	Taken []string `json:"taken"`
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
	opts Options
	conn harness.DirectConn
	cmd  *exec.Cmd
	log  *os.File
	// unlock lets the Crew's host lock go.
	unlock func()

	// done is closed by finish: Run returns.
	done     chan struct{}
	doneOnce sync.Once
	// exited is closed when the agent's process has ended.
	exited chan struct{}

	mu         sync.Mutex
	state      State
	opened     bool
	turning    bool
	background int
	// steps are the running calls, oldest first.
	steps  []harness.ToolCall
	unsent []*message
	// taken are the ids of the messages the agent has, so one said again is
	// not given twice.
	taken    []string
	out      [][]byte
	outReady chan struct{}
	// closing refuses new messages; eof closes the agent's stdin once out
	// is written.
	closing, eof bool
}

// Start takes the Crew's host lock, starts the agent and says the launch's
// first message, then what an earlier host of the Crew could not hand over.
// A Crew another host holds is ErrHeld.
func Start(opts Options) (*Host, error) {
	if err := opts.Launch.valid(); err != nil {
		return nil, err
	}
	if err := CheckSocketPath(opts.CrewDir); err != nil {
		return nil, err
	}
	direct, err := opts.Agent.Direct(harness.DirectSpec{Launch: opts.Launch.Args, Cwd: opts.Launch.Dir})
	if err != nil {
		return nil, err
	}
	unlock, err := takeLock(opts.CrewDir)
	if err != nil {
		return nil, err
	}
	h, err := start(opts, direct, unlock)
	if err != nil {
		unlock()
		return nil, err
	}
	return h, nil
}

// start is Start under the lock.
func start(opts Options, direct harness.DirectLaunch, unlock func()) (*Host, error) {
	left, err := readMessages(opts.CrewDir)
	if err != nil {
		return nil, err
	}
	if _, err := endLeftover(opts.CrewDir); err != nil {
		return nil, err
	}
	env := launchEnv(opts.Env, opts.Launch, direct.Env)
	program, err := lookProgram(opts.Launch.Program, env)
	if err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(opts.CrewDir, LogName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	h := &Host{
		opts: opts, conn: direct.Conn, log: log, unlock: unlock, taken: left.Taken,
		done: make(chan struct{}), exited: make(chan struct{}), outReady: make(chan struct{}, 1),
	}
	h.cmd = exec.Command(program, direct.Args...)
	h.cmd.Dir, h.cmd.Env, h.cmd.Stderr = opts.Launch.Dir, env, opts.Stderr
	stdin, err := h.cmd.StdinPipe()
	if err != nil {
		log.Close()
		return nil, err
	}
	stdout, err := h.cmd.StdoutPipe()
	if err != nil {
		log.Close()
		return nil, err
	}
	if err := platform.StartNewGroup(h.cmd); err != nil {
		log.Close()
		return nil, fmt.Errorf("crewhost: start %s: %w", program, err)
	}
	now := time.Now()
	h.state = State{Version: ProtocolVersion, PID: os.Getpid(), AgentPID: h.cmd.Process.Pid, Status: StatusStarting, Since: now, LastLineAt: now}
	if err := writeAgentRecord(opts.CrewDir, h.cmd.Process.Pid); err != nil {
		// Without the record a crashed host's agent could outlive it
		// unseen, but this one runs: say so and go on.
		fmt.Fprintln(opts.Stderr, "crewhost: record the agent's pid:", err)
	}
	go h.writeLoop(stdin)
	go h.readLoop(stdout)

	h.mu.Lock()
	h.send(h.conn.Open())
	h.give(&message{ID: NewID(), Text: opts.Launch.Prompt, At: now, first: true})
	for _, m := range left.Unsent {
		m.again = true
		h.give(m)
	}
	h.mu.Unlock()
	return h, nil
}

// Run serves the socket until the agent ends or a stop ended it, then lets
// the Crew's host lock go.
func (h *Host) Run(ctx context.Context) error {
	defer h.unlock()
	ln, err := listen(SocketPath(h.opts.CrewDir))
	if err != nil {
		h.Stop(0)
		return err
	}
	defer ln.Close()
	go h.serve(ln)
	select {
	case <-h.done:
	case <-h.exited:
		// A stop's caller is still to be answered; its finish follows.
		h.mu.Lock()
		closing := h.closing
		h.mu.Unlock()
		if closing {
			select {
			case <-h.done:
			case <-time.After(killWait):
			}
		}
	case <-ctx.Done():
		h.Stop(killWait)
	}
	return nil
}

func (h *Host) finish() { h.doneOnce.Do(func() { close(h.done) }) }

// State is what the agent is doing now.
func (h *Host) State() State {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.state
	s.Unsent, s.Background = len(h.unsent), h.background
	if n := len(h.steps); n > 0 {
		s.Step = strings.TrimSpace(h.steps[n-1].Name + " " + h.steps[n-1].Detail)
	}
	return s
}

// Say gives the agent a message and waits up to wait for it to be taken.
// The message is on disk before the agent gets it, so a host that dies
// leaves it for the next one, and an id said before is not given again. On
// an error nothing was kept.
func (h *Host) Say(id, text string, wait time.Duration) (Delivery, error) {
	if strings.TrimSpace(text) == "" {
		return "", errors.New("the message is empty")
	}
	if id == "" {
		return "", errors.New("the message has no id")
	}
	h.mu.Lock()
	if slices.Contains(h.taken, id) {
		h.mu.Unlock()
		return Took, nil
	}
	m := h.waiting(id)
	if m == nil {
		if h.closing || h.gone(0) {
			h.mu.Unlock()
			return "", errors.New("the agent is stopping")
		}
		m = &message{ID: id, Text: text, At: time.Now()}
		if err := h.keep(append(slices.Clone(h.unsent), m)); err != nil {
			h.mu.Unlock()
			return "", fmt.Errorf("the message could not be kept: %w", err)
		}
		h.give(m)
	}
	h.mu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-m.done:
		if m.refused != "" {
			return "", errors.New("the agent refused the message: " + m.refused)
		}
		return Took, nil
	case <-h.exited:
	case <-timer.C:
	}
	return Kept, nil
}

// Interrupt ends the running turn.
func (h *Host) Interrupt() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	lines := h.conn.Interrupt()
	h.send(lines)
	return len(lines) > 0
}

// Stop ends the agent: its turn is interrupted, its stdin closed once the
// turn has ended, and an agent still there after wait has its process group
// signalled. forced says why it did not exit on its own.
func (h *Host) Stop(wait time.Duration) (forced string) {
	deadline := time.Now().Add(wait)
	h.mu.Lock()
	if !h.closing {
		h.closing = true
		h.send(h.conn.Interrupt())
	}
	for h.turning && time.Now().Before(deadline) {
		h.mu.Unlock()
		if h.gone(20 * time.Millisecond) {
			return ""
		}
		h.mu.Lock()
	}
	h.eof = true
	h.wakeWriter()
	h.mu.Unlock()
	if h.gone(time.Until(deadline)) {
		return ""
	}
	for _, s := range []struct {
		sig  syscall.Signal
		name string
	}{{syscall.SIGTERM, "SIGTERM"}, {syscall.SIGKILL, "SIGKILL"}} {
		_ = platform.SignalGroup(h.cmd.Process.Pid, s.sig)
		forced = fmt.Sprintf("the agent did not exit within %s; sent %s", wait, s.name)
		if h.gone(killWait) {
			return forced
		}
	}
	return forced + ", and it still runs"
}

// gone waits up to wait for the agent's process to have ended.
func (h *Host) gone(wait time.Duration) bool {
	select {
	case <-h.exited:
		return true
	default:
	}
	select {
	case <-h.exited:
		return true
	case <-time.After(wait):
		return false
	}
}

// give queues m for the agent; the caller holds mu.
func (h *Host) give(m *message) {
	m.done = make(chan struct{})
	h.unsent = append(h.unsent, m)
	h.record(Item{At: time.Now(), Kind: ItemAsked, ID: m.ID, Text: m.Text})
	h.send(h.conn.Say(harness.DirectMessage{ID: m.ID, Text: m.Text, Again: m.again}))
}

func (h *Host) waiting(id string) *message {
	for _, m := range h.unsent {
		if m.ID == id {
			return m
		}
	}
	return nil
}

// settle ends m's wait, refused empty when the agent took it.
func (h *Host) settle(id, refused string) {
	for i, m := range h.unsent {
		if m.ID != id {
			continue
		}
		h.unsent = append(h.unsent[:i:i], h.unsent[i+1:]...)
		m.refused = refused
		if refused == "" {
			h.taken = append(h.taken, id)
			if n := len(h.taken); n > maxTaken {
				h.taken = slices.Clone(h.taken[n-maxTaken:])
			}
			h.state.Briefed = h.state.Briefed || m.first
		}
		if err := h.keep(h.unsent); err != nil {
			fmt.Fprintln(h.opts.Stderr, "crewhost: keep the messages:", err)
		}
		close(m.done)
		return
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

// writeLoop writes the agent's stdin, apart from every lock: an agent that
// does not read must not stop its host from reading it. Closing stdin is
// how an agent is told to exit.
func (h *Host) writeLoop(stdin io.WriteCloser) {
	defer stdin.Close()
	for {
		h.mu.Lock()
		lines, eof := h.out, h.eof
		h.out = nil
		h.mu.Unlock()
		for _, line := range lines {
			if _, err := stdin.Write(append(line[:len(line):len(line)], '\n')); err != nil {
				return
			}
		}
		if len(lines) > 0 {
			continue
		}
		if eof {
			return
		}
		select {
		case <-h.outReady:
		case <-h.exited:
			return
		}
	}
}

// readLoop reads the agent's stdout to its end, then reaps it.
func (h *Host) readLoop(stdout io.Reader) {
	r := bufio.NewReaderSize(stdout, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			h.read(line)
		}
		if err != nil {
			break
		}
	}
	err := h.cmd.Wait()
	// What the agent left running in its group goes with it, as closing a
	// pane would have done.
	_ = platform.SignalGroup(h.cmd.Process.Pid, syscall.SIGTERM)
	why := "code 0"
	if err != nil {
		why = err.Error()
	}
	h.mu.Lock()
	h.record(Item{At: time.Now(), Kind: ItemExit, Text: why, Failed: err != nil && !h.closing})
	_ = h.log.Close()
	h.log = nil
	h.mu.Unlock()
	removeAgentRecord(h.opts.CrewDir)
	close(h.exited)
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
		h.settle(e.ID, "")
		return
	case harness.DirectTurn:
		h.turning = true
		h.state.Need, h.state.NeedText, h.state.Refused, h.state.Failed = "", "", "", ""
	case harness.DirectStep:
		h.steps = append(h.steps, e.Call)
	case harness.DirectStepEnd:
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
		if e.Failed {
			h.state.Failed = e.Text
		}
	case harness.DirectBackground:
		h.background = e.Count
	case harness.DirectNeeds:
		// A question was already answered for the captain, who is not
		// there: the turn goes on, and the Crew reports what it needs.
		if e.Need != harness.NeedAnswer {
			h.state.Need, h.state.NeedText = e.Need, e.Text
		}
	case harness.DirectRefused:
		h.state.Refused = e.Text
		if e.ID != "" {
			h.settle(e.ID, e.Text)
		}
	}
	h.record(itemOf(now, e))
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
		fmt.Fprintln(h.opts.Stderr, "crewhost: write the log:", err)
	}
}

// keep writes MessagesName for the next host, with unsent as what the agent
// has not taken; mu is held.
func (h *Host) keep(unsent []*message) error {
	box := messages{Unsent: []*message{}, Taken: h.taken}
	for _, m := range unsent {
		if !m.first {
			box.Unsent = append(box.Unsent, m)
		}
	}
	return writeJSON(filepath.Join(h.opts.CrewDir, MessagesName), box)
}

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
		return box, fmt.Errorf("crewhost: %s: %w", MessagesName, err)
	}
	return box, nil
}

// NewID is a random UUID for a message (harness.DirectMessage).
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
