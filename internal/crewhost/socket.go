package crewhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"time"
)

// ProtocolVersion is the version of the socket's requests and answers. A
// host outlives the binary that started it, so a client may be newer, or
// older after a downgrade. `state` and `stop` keep their shape for ever, so
// any mate can look at and end any host; new fields are added, never given
// another meaning; and an op a host does not know is refused by name. What
// cannot be said that way raises this, and a client then refuses all but
// those two of a host whose version is not its own.
const ProtocolVersion = 1

// Delivery is what became of a message.
type Delivery string

const (
	// Took: the agent has it.
	Took Delivery = "took"
	// Kept: the host has it on disk. The agent takes it at its next step,
	// or, when it ended first, from the Crew's next host. One it refuses
	// then is in State.RefusedMessages.
	Kept Delivery = "kept"
)

// Socket ops: one JSON request and one JSON answer a connection.
const (
	opState     = "state"
	opSay       = "say"
	opFind      = "find"
	opInterrupt = "interrupt"
	opStop      = "stop"
)

type request struct {
	Op string `json:"op"`
	// Version is the client's ProtocolVersion.
	Version int    `json:"version"`
	ID      string `json:"id,omitempty"`
	Text    string `json:"text,omitempty"`
	// WaitMS bounds a say's wait for the agent to take the message, and a
	// stop's for the agent to exit on its own.
	WaitMS int64 `json:"wait_ms,omitempty"`
}

type response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	State *State `json:"state,omitempty"`
	// Delivery is what became of the message a say gave, or a find is about.
	Delivery Delivery `json:"delivery,omitempty"`
	// Interrupted is whether an interrupt found a turn.
	Interrupted bool `json:"interrupted,omitempty"`
	// Forced says why the agent did not exit on its own.
	Forced string `json:"forced,omitempty"`
}

// serve answers ln until it is closed.
func (h *Host) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			// Out of descriptors, or a client that hung up first: a host that
			// stopped listening for that could only be killed.
			h.logf("accept: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		h.count(1, 0)
		go func() {
			defer conn.Close()
			var req request
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			err := json.NewDecoder(bufio.NewReader(conn)).Decode(&req)
			h.count(-1, 1)
			defer h.count(0, -1)
			var resp response
			if err != nil {
				resp.Error = err.Error()
			} else {
				resp = h.answer(req)
			}
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			_ = json.NewEncoder(conn).Encode(resp)
			if req.Op == opStop {
				h.finish()
			}
		}()
	}
}

func (h *Host) count(reading, answering int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reading += reading
	h.answering += answering
}

func (h *Host) answer(req request) response {
	wait := time.Duration(req.WaitMS) * time.Millisecond
	if (req.Op == opSay || req.Op == opFind || req.Op == opInterrupt) && req.Version != ProtocolVersion {
		return response{Error: otherVersion(ProtocolVersion, req.Version)}
	}
	switch req.Op {
	case opState:
		s := h.State()
		return response{OK: true, State: &s}
	case opSay:
		delivery, err := h.Say(req.ID, req.Text, wait)
		if err != nil {
			return response{Error: err.Error()}
		}
		s := h.State()
		return response{OK: true, Delivery: delivery, State: &s}
	case opFind:
		return response{OK: true, Delivery: h.Find(req.ID)}
	case opInterrupt:
		return response{OK: true, Interrupted: h.Interrupt()}
	case opStop:
		return response{OK: true, Forced: h.Stop(wait)}
	}
	return response{Error: fmt.Sprintf("unknown op %q", req.Op)}
}

// otherVersion is the refusal of two versions to talk of anything but the
// host's state and its stop.
func otherVersion(host, client int) string {
	return fmt.Sprintf("the crew's host speaks version %d of its protocol and this mate version %d: its state can be read and it can be stopped, nothing else; relaunch the crew to run it on this mate", host, client)
}

// listen binds the socket at path for its owner alone. The host lock says
// no other host is alive, so a file already there is a crashed one's.
func listen(path string) (net.Listener, error) {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

// Client talks to a host's socket.
type Client struct {
	Path string
	// Timeout bounds one request beyond the wait it asks for; zero means
	// 5 seconds.
	Timeout time.Duration
}

// Dial is a client for the Crew in crewDir.
func Dial(crewDir string) Client { return Client{Path: SocketPath(crewDir)} }

// RefusedError is the host's own answer to a request: it was reached and
// said no.
type RefusedError struct{ Reason string }

func (e *RefusedError) Error() string { return e.Reason }

// Refused reports whether err is a host's answer rather than a host that
// could not be reached.
func Refused(err error) bool {
	var r *RefusedError
	return errors.As(err, &r)
}

func (c Client) do(ctx context.Context, req request) (response, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+time.Duration(req.WaitMS)*time.Millisecond)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Path)
	if err != nil {
		return response{}, fmt.Errorf("crew host: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	defer context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })()
	req.Version = ProtocolVersion
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return response{}, fmt.Errorf("crew host: %s: %w", req.Op, err)
	}
	var resp response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return response{}, fmt.Errorf("crew host: %s: %w", req.Op, err)
	}
	if !resp.OK {
		return resp, &RefusedError{Reason: resp.Error}
	}
	return resp, nil
}

// State asks the host how its agent is.
func (c Client) State(ctx context.Context) (State, error) {
	resp, err := c.do(ctx, request{Op: opState})
	if err != nil {
		return State{}, err
	}
	if resp.State == nil {
		return State{}, &RefusedError{Reason: "the crew host answered no state"}
	}
	return *resp.State, nil
}

// speaks refuses a host of another version, before it is asked for what may
// mean something else to it.
func (c Client) speaks(ctx context.Context) error {
	s, err := c.State(ctx)
	if err == nil && s.Version != ProtocolVersion {
		err = &RefusedError{Reason: otherVersion(s.Version, ProtocolVersion)}
	}
	return err
}

// Say gives the agent a message and waits up to wait for it to be taken. id
// is a UUID (NewID) that stays the message's own. A *RefusedError kept
// nothing. Any other error says nothing about the message: say it again
// under the same id, to whichever host answers by then, and the agent gets
// it once.
func (c Client) Say(ctx context.Context, id, text string, wait time.Duration) (Delivery, error) {
	if err := c.speaks(ctx); err != nil {
		return "", err
	}
	resp, err := c.do(ctx, request{Op: opSay, ID: id, Text: text, WaitMS: wait.Milliseconds()})
	return resp.Delivery, err
}

// Find asks what became of the message id: Kept when the agent has not taken
// it, Took when it took it in the conversation it is in now
// (Launch.Conversation), empty when neither.
func (c Client) Find(ctx context.Context, id string) (Delivery, error) {
	if err := c.speaks(ctx); err != nil {
		return "", err
	}
	resp, err := c.do(ctx, request{Op: opFind, ID: id})
	return resp.Delivery, err
}

// Interrupt ends the running turn; it reports whether there was one.
func (c Client) Interrupt(ctx context.Context) (bool, error) {
	if err := c.speaks(ctx); err != nil {
		return false, err
	}
	resp, err := c.do(ctx, request{Op: opInterrupt})
	return resp.Interrupted, err
}

// Stop ends the agent and then the host. The agent has wait to exit on its
// own; forced says why it did not. End is the stop that also deals with a
// host that does not answer.
func (c Client) Stop(ctx context.Context, wait time.Duration) (forced string, err error) {
	// Room for the signals that follow an agent that stays, and for those to
	// what it leaves.
	c.Timeout = 6*killWait + 5*time.Second
	resp, err := c.do(ctx, request{Op: opStop, WaitMS: wait.Milliseconds()})
	return resp.Forced, err
}
