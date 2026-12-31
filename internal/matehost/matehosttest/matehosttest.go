// Package matehosttest plays a Mate's host in tests: it answers the host's
// socket with the state the test sets and keeps the lines delivered to it, so
// a test about who talks to a Mate needs no harness, no turn and no model.
package matehosttest

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/matehost"
)

// Host is a Mate's host whose state the test sets.
type Host struct {
	t         testing.TB
	ln        net.Listener
	done      chan struct{}
	mu        sync.Mutex
	state     matehost.State
	lines     []string
	ops       []string
	hung      bool
	pid       int
	reloads   []matehost.Launch
	noReload  bool
	stays     bool
	items     []matehost.Item
	onDeliver func(text string)
	conns     map[net.Conn]bool
}

// Dir makes a directory whose sockets a unix socket path holds, which a
// t.TempDir under a long TMPDIR is not. It is removed when the test ends.
func Dir(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "mh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// Start answers mateDir's socket until the test ends or Close is called. The
// Mate it plays is idle.
func Start(t testing.TB, mateDir string) *Host {
	t.Helper()
	path := matehost.SocketPath(mateDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	h := &Host{t: t, ln: ln, done: make(chan struct{}), conns: map[net.Conn]bool{}}
	go h.serve()
	t.Cleanup(h.Close)
	return h
}

// Close ends the host: its socket refuses the next client.
func (h *Host) Close() {
	_ = h.ln.Close()
	<-h.done
	h.mu.Lock()
	defer h.mu.Unlock()
	for conn := range h.conns {
		_ = conn.Close()
	}
}

// Set makes state what the host says it is doing. A busy one, or one with a
// captain's message queued, refuses an app line as the real host does.
func (h *Host) Set(state matehost.State) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.state = state
}

// Hang makes the host take a request and never answer it, until it is called
// with false.
func (h *Host) Hang(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hung = on
}

// OnDeliver runs do with each line the host takes, before it answers.
func (h *Host) OnDeliver(do func(text string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onDeliver = do
}

// NoReload makes the host answer a reload as one older than the op does.
func (h *Host) NoReload() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.noReload = true
}

// Stay makes the host outlive its stop and every signal, as one whose
// shutdown hangs.
func (h *Host) Stay() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stays = true
}

// SetHistory makes items the turns the host has run, oldest first.
func (h *Host) SetHistory(items ...matehost.Item) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.items = items
}

// Reloads are the launches the host was switched to, oldest first.
func (h *Host) Reloads() []matehost.Launch {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.reloads)
}

// Lines are the app lines delivered to the Mate, marker and all.
func (h *Host) Lines() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.lines)
}

// Ops are the requests the host was sent, in order.
func (h *Host) Ops() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.ops)
}

func (h *Host) serve() {
	defer close(h.done)
	for {
		conn, err := h.ln.Accept()
		if err != nil {
			return
		}
		h.mu.Lock()
		h.conns[conn] = true
		h.mu.Unlock()
		go h.answer(conn)
	}
}

type answer struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Busy  bool            `json:"busy,omitempty"`
	State *matehost.State `json:"state,omitempty"`
	Items []matehost.Item `json:"items,omitempty"`
}

type request struct {
	Op     string           `json:"op"`
	Text   string           `json:"text"`
	Launch *matehost.Launch `json:"launch"`
}

func (h *Host) answer(conn net.Conn) {
	defer func() {
		h.mu.Lock()
		delete(h.conns, conn)
		h.mu.Unlock()
		_ = conn.Close()
	}()
	var req request
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return
	}
	h.mu.Lock()
	h.ops = append(h.ops, req.Op)
	hung, stays := h.hung, h.stays
	h.mu.Unlock()
	if hung {
		// The client's own deadline ends this read.
		_, _ = conn.Read(make([]byte, 1))
		return
	}
	_ = json.NewEncoder(conn).Encode(h.take(req))
	if req.Op == matehost.OpStop && !stays {
		_ = h.ln.Close()
	}
}

// refusal is why the host starts no turn and changes no session now, "" when
// it can (matehost.Host.Deliver).
func (h *Host) refusal() string {
	switch {
	case h.state.Stopping:
		return matehost.ErrStopping.Error()
	case h.state.Busy:
		return matehost.ErrBusy.Error()
	case h.state.Queued > 0 || len(h.state.Held) > 0:
		return matehost.ErrQueued.Error()
	}
	return ""
}

func (h *Host) take(req request) answer {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch req.Op {
	case matehost.OpPing, matehost.OpStop:
		return answer{OK: true}
	case matehost.OpState:
		state := h.state
		state.PID = h.pid
		return answer{OK: true, State: &state}
	case matehost.OpHistory:
		return answer{OK: true, Items: h.items}
	case matehost.OpClearDraft:
		h.state.Draft = ""
		return answer{OK: true}
	case matehost.OpDeliver:
		if why := h.refusal(); why != "" {
			return answer{Error: why, Busy: true}
		}
		h.lines = append(h.lines, req.Text)
		if do := h.onDeliver; do != nil {
			// It may set the host's state.
			h.mu.Unlock()
			do(req.Text)
			h.mu.Lock()
		}
		return answer{OK: true}
	case matehost.OpReload:
		if h.noReload || req.Launch == nil {
			break
		}
		if why := h.refusal(); why != "" {
			return answer{Error: why, Busy: true}
		}
		h.reloads = append(h.reloads, *req.Launch)
		return answer{OK: true}
	}
	return answer{Error: fmt.Sprintf("unknown op %q", req.Op)}
}
