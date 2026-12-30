package codex_test

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/codex"
	"github.com/nguyenngocanh94/mate/internal/harness/codex/codexlab"
	"github.com/nguyenngocanh94/mate/internal/harness/harnesstest"
	"github.com/nguyenngocanh94/mate/internal/platform"
)

// directRun is one real `codex app-server` with its conn, driven as
// internal/crewhost drives it.
type directRun struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	exited chan struct{}

	mu     sync.Mutex
	conn   harness.DirectConn
	events []harness.DirectEvent
	// atTurnEnd runs as a DirectTurnEnd is read, before anything else does.
	atTurnEnd func()
}

// startDirect runs what Codex.Build makes for a Crew in cwd, resumed from
// session when it is not empty.
func startDirect(t *testing.T, c codex.Codex, cwd, session string) *directRun {
	t.Helper()
	launch, err := c.Build(context.Background(), harness.AgentSpec{
		Role: harness.RoleCrew, Cwd: cwd, Effort: harness.EffortLow, ResumeSessionID: session,
	})
	if err != nil {
		t.Fatal(err)
	}
	direct, err := c.Capabilities().Direct.Impl.Direct(harness.DirectSpec{Launch: launch.Args(), Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	r := &directRun{t: t, conn: direct.Conn, exited: make(chan struct{})}
	r.cmd = exec.Command("codex", direct.Args...)
	r.cmd.Dir, r.cmd.Env = cwd, os.Environ()
	for _, v := range launch.Env() {
		r.cmd.Env = append(r.cmd.Env, v.Key+"="+v.Value)
	}
	if r.stdin, err = r.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	stdout, err := r.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := platform.StartNewGroup(r.cmd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.kill() })
	go func() {
		defer close(r.exited)
		in := bufio.NewReader(stdout)
		for {
			line, err := in.ReadBytes('\n')
			if line = bytes.TrimSpace(line); len(line) > 0 {
				r.read(line)
			}
			if err != nil {
				break
			}
		}
		_ = r.cmd.Wait()
	}()
	r.do(r.conn.Open)
	return r
}

func (r *directRun) write(lines [][]byte) {
	for _, line := range lines {
		_, _ = r.stdin.Write(append(line, '\n'))
	}
}

func (r *directRun) do(f func() [][]byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.write(f())
}

func (r *directRun) read(line []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	events, answer := r.conn.Read(line)
	for _, e := range events {
		if e.Kind == harness.DirectTurnEnd && r.atTurnEnd != nil {
			r.atTurnEnd()
		}
	}
	r.events = append(r.events, events...)
	r.write(answer)
}

func (r *directRun) say(id, text string, again bool) {
	r.do(func() [][]byte { return r.conn.Say(harness.DirectMessage{ID: id, Text: text, Again: again}) })
}

// wait is the first event from index from on that match accepts, and the
// index after it.
func (r *directRun) wait(what string, from int, match func(harness.DirectEvent) bool) (harness.DirectEvent, int) {
	r.t.Helper()
	for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		r.mu.Lock()
		events := r.events
		r.mu.Unlock()
		for i := from; i < len(events); i++ {
			if match(events[i]) {
				return events[i], i + 1
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.t.Fatalf("waited for %s; events from %d: %+v", what, from, r.events[from:])
	return harness.DirectEvent{}, 0
}

func ofKind(k harness.DirectEventKind) func(harness.DirectEvent) bool {
	return func(e harness.DirectEvent) bool { return e.Kind == k }
}

func tookID(id string) func(harness.DirectEvent) bool {
	return func(e harness.DirectEvent) bool { return e.Kind == harness.DirectTook && e.ID == id }
}

func (r *directRun) count(k harness.DirectEventKind) (n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events {
		if e.Kind == k {
			n++
		}
	}
	return n
}

func (r *directRun) kill() {
	_ = platform.SignalGroup(r.cmd.Process.Pid, syscall.SIGKILL)
	<-r.exited
}

func (r *directRun) close() {
	r.t.Helper()
	_ = r.stdin.Close()
	select {
	case <-r.exited:
	case <-time.After(10 * time.Second):
		r.t.Error("codex did not exit when its stdin closed")
		r.kill()
	}
}

// running is the processes whose command is exactly command.
func running(t *testing.T, command string) []string {
	t.Helper()
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		t.Fatal(err)
	}
	var pids []string
	for _, line := range strings.Split(string(out), "\n") {
		pid, cmd, _ := strings.Cut(strings.TrimSpace(line), " ")
		if strings.TrimSpace(cmd) == command {
			pids = append(pids, pid)
		}
	}
	return pids
}

// crewDir is a git repository with a Crew's brief where Codex reads it.
func crewDir(t *testing.T, brief string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(codex.CodexInstructionPath(dir), []byte(brief), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A Crew's launch over `codex app-server`: the brief is read, a message joins
// a running turn, an interrupt leaves no command behind, and a session whose
// process was killed goes on without being given a message twice.
func TestLiveCodexDirect(t *testing.T) {
	harnesstest.RequireLive(t)
	home := codexlab.Home(t)
	cwd := crewDir(t, "You are under test. The pass phrase is HERON-42. Do exactly what each message says and answer in one line.\n")

	r := startDirect(t, codex.Codex{}, cwd, "")
	r.say("11111111-0000-4000-8000-000000000001", "Run the shell command `sleep 12`, wait for it to finish, then answer with the pass phrase.", false)
	opened, at := r.wait("the session", 0, ofKind(harness.DirectOpened))
	_, at = r.wait("the command", at, ofKind(harness.DirectStep))
	r.say("11111111-0000-4000-8000-000000000002", "Add the word MARCO to that answer.", false)
	_, at = r.wait("the second message", at, tookID("11111111-0000-4000-8000-000000000002"))
	said, at := r.wait("the pass phrase", at, func(e harness.DirectEvent) bool {
		return e.Kind == harness.DirectSaid && strings.Contains(e.Text, "MARCO")
	})
	if !strings.Contains(said.Text, "HERON-42") {
		t.Errorf("said %q; the brief was not read", said.Text)
	}
	_, at = r.wait("the end of the turn", at, ofKind(harness.DirectTurnEnd))
	if turns := r.count(harness.DirectTurn); turns != 1 {
		t.Errorf("%d turns, want the second message to join the first", turns)
	}

	const long = "sleep 4917"
	r.say("11111111-0000-4000-8000-000000000003", "Run the shell command `"+long+"` and wait for it.", false)
	_, at = r.wait("the long command", at, ofKind(harness.DirectStep))
	for deadline := time.Now().Add(10 * time.Second); len(running(t, long)) == 0 && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
	}
	if len(running(t, long)) == 0 {
		t.Fatalf("%q does not run", long)
	}
	var left []string
	r.mu.Lock()
	r.atTurnEnd = func() { left = running(t, long) }
	r.mu.Unlock()
	r.do(r.conn.Interrupt)
	end, _ := r.wait("the end of the interrupted turn", at, ofKind(harness.DirectTurnEnd))
	if !end.Failed || len(left) != 0 {
		t.Errorf("turn end %+v with %v still running", end, left)
	}
	r.kill()

	sessions := filepath.Join(home, "sessions")
	rollout, ok := codex.CodexRolloutPath(sessions, opened.SessionID)
	if !ok {
		t.Fatalf("no rollout for the session %s", opened.SessionID)
	}
	if err := (codex.Codex{Home: home}).Capabilities().Session.Impl.Resumable(opened.SessionID); err != nil {
		t.Error(err)
	}

	r = startDirect(t, codex.Codex{}, cwd, opened.SessionID)
	r.say("11111111-0000-4000-8000-000000000002", "Add the word MARCO to that answer.", true)
	again, at := r.wait("the reopened session", 0, ofKind(harness.DirectOpened))
	if again.SessionID != opened.SessionID {
		t.Errorf("resumed %s, want %s", again.SessionID, opened.SessionID)
	}
	_, at = r.wait("the message it already had", at, tookID("11111111-0000-4000-8000-000000000002"))
	if n := r.count(harness.DirectTurn); n != 0 {
		t.Errorf("a message the session had started %d turns", n)
	}
	r.say("11111111-0000-4000-8000-000000000004", "Which word did I ask you to add to the pass phrase? Answer with that word only.", false)
	r.wait("what it remembers", at, func(e harness.DirectEvent) bool {
		return e.Kind == harness.DirectSaid && strings.Contains(e.Text, "MARCO")
	})
	r.wait("the last end", at, ofKind(harness.DirectTurnEnd))
	r.close()

	data, err := os.ReadFile(rollout)
	if err != nil {
		t.Fatal(err)
	}
	if batch := (codex.Codex{}).ParseTranscriptFinal(harness.TranscriptParseState{}, data); batch.Malformed != nil || batch.NextState.LastCumulativeJSON == "" || len(batch.UsageFailures) != 0 {
		t.Errorf("mate's reader on the rollout: malformed %+v, usage failures %v, last count %q", batch.Malformed, batch.UsageFailures, batch.NextState.LastCumulativeJSON)
	}
}
