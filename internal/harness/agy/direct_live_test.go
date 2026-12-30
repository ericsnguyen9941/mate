package agy

import (
	"bufio"
	"bytes"
	"database/sql"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/harnesstest"
	"github.com/nguyenngocanh94/mate/internal/platform"
)

// directLiveModel is the cheapest model agy 1.6.6 offers.
const directLiveModel = "gemini-4-hydrogen-low"

// directRun is one real `agy acp` with its conn, driven as internal/crewhost
// drives it.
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

// startDirect runs what Agy.Build makes for the Crew req is about.
func startDirect(t *testing.T, req harness.PrepareRequest) *directRun {
	t.Helper()
	launch := build(t, req, directLiveModel, harness.EffortLow)
	direct, err := Agy{}.Capabilities().Direct.Impl.Direct(harness.DirectSpec{Launch: launch.Args(), Cwd: req.Cwd})
	if err != nil {
		t.Fatal(err)
	}
	if len(direct.Omitted) != 0 {
		t.Errorf("omitted %q", direct.Omitted)
	}
	r := &directRun{t: t, conn: direct.Conn, exited: make(chan struct{})}
	r.cmd = exec.Command("agy", direct.Args...)
	r.cmd.Dir, r.cmd.Env = req.Cwd, os.Environ()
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
	t.Cleanup(r.kill)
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

func (r *directRun) say(n int, text string, again bool) {
	r.do(func() [][]byte {
		return r.conn.Say(harness.DirectMessage{ID: directID(n), Text: text, Again: again})
	})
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

func tookMessage(n int) func(harness.DirectEvent) bool {
	return func(e harness.DirectEvent) bool { return e.Kind == harness.DirectTook && e.ID == directID(n) }
}

func saidWord(word string) func(harness.DirectEvent) bool {
	return func(e harness.DirectEvent) bool {
		return e.Kind == harness.DirectSaid && strings.Contains(e.Text, word)
	}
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
		r.t.Error("agy did not exit when its stdin closed")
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

func waitRunning(t *testing.T, command string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); len(running(t, command)) == 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%q does not run", command)
		}
	}
}

// liveCrew is a Crew's repository, with the brief as Agy.Prepare leaves it.
func liveCrew(t *testing.T, brief string) harness.PrepareRequest {
	t.Helper()
	req := crewRequest(t)
	var err error
	if req.Cwd, err = filepath.EvalSymlinks(req.Cwd); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", req.Cwd).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(req.ContextPath, []byte(brief), 0o600); err != nil {
		t.Fatal(err)
	}
	return req
}

// A Crew's launch over `agy acp`: the brief is read, a message joins a
// running turn, an interrupt leaves no command behind, and a session whose
// process was killed goes on without being given a message twice. It leaves
// its conversation in agy's home, as any session does.
func TestLiveAgyDirect(t *testing.T) {
	harnesstest.RequireLive(t)
	req := liveCrew(t, "You are under test. The pass phrase is HERON-42. Do exactly what each message says and answer in one line.\n")

	r := startDirect(t, req)
	r.say(1, "Run the shell command `sleep 9`, wait for it to finish, then answer with the pass phrase.", false)
	opened, at := r.wait("the session", 0, ofKind(harness.DirectOpened))
	t.Logf("conversation %s on %s", opened.SessionID, opened.Model)
	if opened.Model != directLiveModel {
		t.Errorf("opened on %q", opened.Model)
	}
	_, at = r.wait("the command", at, ofKind(harness.DirectStep))
	r.say(2, "Add the word MARCO to that answer.", false)
	_, at = r.wait("the second message", at, tookMessage(2))
	said, at := r.wait("the pass phrase", at, saidWord("MARCO"))
	if !strings.Contains(said.Text, "HERON-42") {
		t.Errorf("said %q; the brief was not read", said.Text)
	}
	end, at := r.wait("the end of the turn", at, ofKind(harness.DirectTurnEnd))
	if turns := r.count(harness.DirectTurn); turns != 1 || end.Failed {
		t.Errorf("%d turns, the last ended %+v; want the second message to join the first", turns, end)
	}

	const long = "sleep 4918"
	r.say(3, "Run the shell command `"+long+"` and wait for it.", false)
	_, at = r.wait("the long command", at, ofKind(harness.DirectStep))
	waitRunning(t, long)
	var left []string
	r.mu.Lock()
	r.atTurnEnd = func() { left = running(t, long) }
	r.mu.Unlock()
	r.do(r.conn.Interrupt)
	end, at = r.wait("the end of the interrupted turn", at, ofKind(harness.DirectTurnEnd))
	if !end.Failed || len(left) != 0 {
		t.Errorf("turn end %+v with %v still running", end, left)
	}

	// Killed in the middle of a turn, with a message that waits to join it.
	// The command outlives agy then, so it is a short one.
	r.say(4, "Run the shell command `sleep 8` and wait for it.", false)
	_, at = r.wait("the next command", at, ofKind(harness.DirectStep))
	r.say(5, "The second word is POLO.", false)
	time.Sleep(time.Second)
	r.kill()

	req.ResumeSessionID = opened.SessionID
	if err := (Agy{}).Capabilities().Session.Impl.Resumable(opened.SessionID); err != nil {
		t.Error(err)
	}
	r = startDirect(t, req)
	r.say(6, "Which two words did I give you, after the pass phrase and after that? Answer with those two words only, and run nothing.", false)
	r.say(2, "Add the word MARCO to that answer.", true)
	r.say(5, "The second word is POLO.", true)
	again, at := r.wait("the reopened session", 0, ofKind(harness.DirectOpened))
	if again.SessionID != opened.SessionID || again.Model != directLiveModel {
		t.Errorf("resumed %s on %s, want %s", again.SessionID, again.Model, opened.SessionID)
	}
	r.wait("the message it already had", at, tookMessage(2))
	r.wait("the message left waiting", at, tookMessage(5))
	r.wait("the second word it remembers", at, saidWord("POLO"))
	_, at = r.wait("the first word it remembers", at, saidWord("MARCO"))
	r.wait("the last end", at, ofKind(harness.DirectTurnEnd))
	r.close()

	home, err := dataHome("")
	if err != nil {
		t.Fatal(err)
	}
	path := ConversationPath(home, opened.SessionID)
	batch, err := agyTranscripts{}.Read(harness.TranscriptReadRequest{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if batch.Malformed != nil || len(batch.UsageTurns) == 0 || len(batch.UsageFailures) != 0 {
		t.Errorf("mate's reader on the conversation: malformed %+v, %d usage turns, usage failures %v", batch.Malformed, len(batch.UsageTurns), batch.UsageFailures)
	}
	for n := 1; n <= 6; n++ {
		if got := timesGiven(t, path, n); got != 1 {
			t.Errorf("message %d is in the conversation %d times", n, got)
		}
	}
}

// timesGiven counts the steps of a conversation that hold message n.
func timesGiven(t *testing.T, path string, n int) (count int) {
	t.Helper()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT count(*) FROM steps WHERE step_type = ? AND instr(step_payload, CAST(? AS BLOB))`, stepUserInput, directMark(directID(n))).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
