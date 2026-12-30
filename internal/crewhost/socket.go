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
	// or, when it ended first, from the Crew's next host.
	Kept Delivery = "kept"
)

// Socket ops: one JSON request and one JSON answer a connection.
const (
	opState     = "state"
	opSay       = "say"
	opInterrupt = "interrupt"
	opStop      = "stop"
)

type request struct {
	Op   string `json:"op"`
	ID   string `json:"id,omitempty"`
	Text string `json:"text,omitempty"`
	// WaitMS bounds a say's wait for the agent to take the message, and a
	// stop's for the agent to exit on its own.
	WaitMS int64 `json:"wait_ms,omitempty"`
}

type response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	State *State `json:"state,omitempty"`
	// Delivery is what became of the message a say gave.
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
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			var req request
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&req); err != nil {
				_ = json.NewEncoder(conn).Encode(response{Error: err.Error()})
				return
			}
			_ = json.NewEncoder(conn).Encode(h.answer(req))
			if req.Op == opStop {
				h.finish()
			}
		}()
	}
}

func (h *Host) answer(req request) response {
	wait := time.Duration(req.WaitMS) * time.Millisecond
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
	case opInterrupt:
		return response{OK: true, Interrupted: h.Interrupt()}
	case opStop:
		return response{OK: true, Forced: h.Stop(wait)}
	}
	return response{Error: fmt.Sprintf("unknown op %q", req.Op)}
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

// Say gives the agent a message and waits up to wait for it to be taken. id
// is a UUID (NewID) that stays the message's own. A *RefusedError kept
// nothing. Any other error says nothing about the message: say it again
// under the same id, to whichever host answers by then, and the agent gets
// it once.
func (c Client) Say(ctx context.Context, id, text string, wait time.Duration) (Delivery, error) {
	resp, err := c.do(ctx, request{Op: opSay, ID: id, Text: text, WaitMS: wait.Milliseconds()})
	return resp.Delivery, err
}

// Interrupt ends the running turn; it reports whether there was one.
func (c Client) Interrupt(ctx context.Context) (bool, error) {
	resp, err := c.do(ctx, request{Op: opInterrupt})
	return resp.Interrupted, err
}

// Stop ends the agent and then the host. The agent has wait to exit on its
// own; forced says why it did not. End is the stop that also deals with a
// host that does not answer.
func (c Client) Stop(ctx context.Context, wait time.Duration) (forced string, err error) {
	// Room for the signals that follow an agent that stays.
	c.Timeout = 3*killWait + 5*time.Second
	resp, err := c.do(ctx, request{Op: opStop, WaitMS: wait.Milliseconds()})
	return resp.Forced, err
}
