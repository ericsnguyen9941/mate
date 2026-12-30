package crewhost

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/platform"
)

// The agent's process, from its start to the last thing it left running.

// gate is what the agent's process runs first: it becomes the agent once
// the host says its pid is on disk. A host killed before that closes the
// pipe, and the process ends without having been an agent, so none ever runs
// that the next host could not find.
const gate = `read -r go <&3 || exit 126; exec 3<&-; exec "$0" "$@"`

const (
	// killWait is how long an agent has to die of a signal.
	killWait = 3 * time.Second
	// pipeGrace is how long the pipes of an agent that has ended may stay
	// silent before they are closed: a process that left the agent's family
	// can hold them open for ever.
	pipeGrace = 2 * time.Second
	// noteDelay lets a command the agent just started start its own before
	// the host looks at them; noteGap is the least time between two looks,
	// each of which is a ps.
	noteDelay = time.Second
	noteGap   = 10 * time.Second
)

// startAgent starts program behind the gate, records it and lets it run. On
// an error no agent ever ran.
func (h *Host) startAgent(program string, args, env []string) (err error) {
	var ends []*os.File
	pipe := func() (r, w *os.File) {
		if err != nil {
			return nil, nil
		}
		if r, w, err = os.Pipe(); err == nil {
			ends = append(ends, r, w)
		}
		return r, w
	}
	inR, inW := pipe()
	outR, outW := pipe()
	goR, goW := pipe()
	kept := map[*os.File]bool{}
	defer func() {
		for _, f := range ends {
			if !kept[f] {
				_ = f.Close()
			}
		}
	}()
	if err != nil {
		return err
	}
	h.cmd = exec.Command("/bin/sh", append([]string{"-c", gate, program}, args...)...)
	h.cmd.Dir, h.cmd.Env = h.opts.Launch.Dir, env
	h.cmd.Stdin, h.cmd.Stdout, h.cmd.ExtraFiles = inR, outW, []*os.File{goR}
	// A file goes to the agent as it is; anything else is a pipe exec reads,
	// which a command the agent left could hold open: WaitDelay lets go.
	h.cmd.Stderr, h.cmd.WaitDelay = h.stderr, pipeGrace
	if f, ok := h.opts.Stderr.(*os.File); ok {
		h.cmd.Stderr = f
	}
	if err := platform.StartNewGroup(h.cmd); err != nil {
		return fmt.Errorf("crewhost: start %s: %w", program, err)
	}
	err = h.open(goW)
	if err != nil {
		_ = goW.Close()
		_ = h.cmd.Wait()
		removeAgentRecord(h.opts.CrewDir)
		return fmt.Errorf("crewhost: start %s: %w", program, err)
	}
	kept[inW], kept[outR] = true, true
	h.stdin, h.stdout = inW, outR
	return nil
}

// open records the process behind the gate and opens it.
func (h *Host) open(gate *os.File) error {
	t, err := listProcs()
	if err != nil {
		return err
	}
	p, ok := t[h.cmd.Process.Pid]
	if !ok {
		return errors.New("its process ended before it ran")
	}
	h.agent = p
	if err := writeAgentRecord(h.opts.CrewDir, agentRecord{proc: p}); err != nil {
		return fmt.Errorf("record its pid: %w", err)
	}
	_, err = gate.WriteString("go\n")
	return err
}

// writeLoop writes the agent's stdin, apart from every lock: an agent that
// does not read must not stop its host from reading it. Closing stdin is
// how an agent is told to exit.
func (h *Host) writeLoop() {
	defer h.stdin.Close()
	for {
		h.mu.Lock()
		lines, eof := h.out, h.eof
		h.out = nil
		h.mu.Unlock()
		for _, line := range lines {
			if _, err := h.stdin.Write(append(line[:len(line):len(line)], '\n')); err != nil {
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
		case <-h.died:
			return
		}
	}
}

// readLoop reads the agent's stdout to its end.
func (h *Host) readLoop() {
	defer close(h.readAll)
	r := bufio.NewReaderSize(h.stdout, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			h.read(line)
		}
		if err != nil {
			return
		}
	}
}

// reap waits for the agent's process, whatever still holds its pipes, ends
// what it left running, takes the last of what it said, and closes exited.
func (h *Host) reap() {
	err := h.cmd.Wait()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // it exited 0, and only its stderr was still held
	}
	h.mu.Lock()
	stopping := h.closing
	h.closing = true
	h.mu.Unlock()
	close(h.died)

	// The last look at what ran below it: from here on that is init's.
	h.looking.Lock()
	h.reaped = true
	running := h.running
	h.looking.Unlock()
	if !stopping {
		if t, err := listProcs(); err == nil {
			running = t.kept(h.agent, running)
		}
	}
	_, left := endFamily(running, h.agent.PID, syscall.SIGTERM, killWait)
	h.drain()
	_ = h.stdin.Close()

	why := "code 0"
	if err != nil {
		why = err.Error()
	}
	h.mu.Lock()
	h.why = why
	h.record(Item{At: time.Now(), Kind: ItemExit, Text: why, Failed: h.unopened || err != nil && !stopping})
	_ = h.log.Close()
	h.log = nil
	switch {
	case left != nil:
		// The record stays, for the next host to try again.
		if h.forced != "" {
			h.forced += "; "
		}
		h.forced += fmt.Sprintf("what the agent ran did not end: %v", left)
	case !h.released:
		removeAgentRecord(h.opts.CrewDir)
	}
	h.mu.Unlock()
	if left != nil {
		h.logf("end what the agent left running: %v", left)
	}
	close(h.exited)
}

// drain waits until the reader has all the agent wrote. It is cut off once
// it has read nothing for pipeGrace, and in any case after ten of those: a
// process that is not the agent's any more may be writing there.
func (h *Host) drain() {
	defer h.stdout.Close()
	// The reader holds mu while it takes a line, so a slow one is waited for.
	lastLine := func() time.Time {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.state.LastLineAt
	}
	for end := time.Now().Add(10 * pipeGrace); time.Now().Before(end); {
		before := lastLine()
		if closed(h.readAll, pipeGrace) {
			return
		}
		if lastLine().Equal(before) {
			break
		}
	}
	_ = h.stdout.Close()
	<-h.readAll
}

// wantLook asks for a look at what runs below the agent; mu is held.
func (h *Host) wantLook() {
	select {
	case h.looks <- struct{}{}:
	default:
	}
}

// lookLoop looks after the agent did something, so an idle one costs
// nothing.
func (h *Host) lookLoop() {
	for {
		select {
		case <-h.looks:
		case <-h.died:
			return
		}
		if h.dead(noteDelay) {
			return
		}
		h.look()
		if h.dead(noteGap - noteDelay) {
			return
		}
	}
}

// look notes what runs below the agent, in the host and in the record. What
// a command put in the background and left to init is no longer the
// agent's: it outlives a closed pane too. Once a stop has begun, what it
// saw first stays noted, since the stop is what may orphan it.
func (h *Host) look() {
	h.looking.Lock()
	defer h.looking.Unlock()
	_ = h.lookNow()
}

// lookNow is look for a caller that holds looking. It returns what it saw,
// nil when that says nothing about the agent.
func (h *Host) lookNow() procs {
	if h.reaped {
		return nil
	}
	t, err := listProcs()
	if err != nil {
		h.logf("look at what the agent runs: %v", err)
		return nil
	}
	if !t.runs(h.agent) {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	known := []proc{h.agent}
	if h.closing {
		known = append(known, h.running...)
	}
	running := slices.DeleteFunc(t.family(known), func(p proc) bool { return p.PID == h.agent.PID })
	if slices.Equal(running, h.running) {
		return t
	}
	h.running = running
	if h.released {
		return t
	}
	if err := writeAgentRecord(h.opts.CrewDir, agentRecord{proc: h.agent, Running: running}); err != nil {
		h.logf("record what the agent runs: %v", err)
	}
	return t
}

// signal sends sig to the agent and to all that runs below it.
func (h *Host) signal(sig syscall.Signal) {
	h.looking.Lock()
	defer h.looking.Unlock()
	if t := h.lookNow(); t != nil {
		t.signal(append([]proc{h.agent}, h.running...), sig)
	} else if !h.dead(0) {
		// A child not waited for keeps its pid, and so its group.
		_ = platform.SignalGroup(h.agent.PID, sig)
	}
}

// dead waits up to wait for the agent's process to have ended.
func (h *Host) dead(wait time.Duration) bool { return closed(h.died, wait) }

// gone waits up to wait for the agent, and all it ran, to have ended.
func (h *Host) gone(wait time.Duration) bool { return closed(h.exited, wait) }

func closed(c <-chan struct{}, wait time.Duration) bool {
	select {
	case <-c:
		return true
	default:
	}
	if wait <= 0 {
		return false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-c:
		return true
	case <-timer.C:
		return false
	}
}

// sharedWriter is one writer for the host and for exec, which copies the
// agent's stderr from a goroutine of its own.
type sharedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *sharedWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
