package crewhost

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
)

// leaveSession keeps the session this test may run in from the real agents
// it starts.
func leaveSession(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if harness.IsNestedSessionEnv(key) || strings.HasPrefix(key, "CLAUDE") || strings.HasPrefix(key, "ANTHROPIC") || key == "AI_AGENT" {
			t.Setenv(key, "")
			os.Unsetenv(key)
		}
	}
}

// TestLiveClaudeCrewOutlivesItsHost runs the real Claude Code behind a host
// that is killed in the middle of a command (docs/plans/native-app-2026-12-30.md,
// section 6). Opt in with MATE_LIVE=1; it takes a few turns of haiku on the
// captain's own login, in a directory it makes in MATE_LIVE_DIR, or in the
// home: Claude Code reads no CLAUDE.md in a temporary one.
func TestLiveClaudeCrewOutlivesItsHost(t *testing.T) {
	if os.Getenv("MATE_LIVE") != "1" {
		t.Skip("set MATE_LIVE=1 to run a real Claude Code behind a crew's host")
	}
	program, err := exec.LookPath("claude")
	if err != nil {
		t.Fatalf("MATE_LIVE=1 but no claude CLI on PATH: %v", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	parent := os.Getenv("MATE_LIVE_DIR")
	if parent == "" {
		parent = home
	}
	dir, err := os.MkdirTemp(parent, "mate-crewhost-live-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	leaveSession(t)

	c := newCrew(t)
	session := NewID()
	launch := func(prompt string, flags ...string) hostProcess {
		t.Helper()
		l := Launch{Project: "p", Crew: "c", Harness: string(claude.KindClaude), Program: program, Dir: dir, Prompt: prompt,
			Args: append([]string{"--dangerously-skip-permissions", "--model", "haiku"}, flags...)}
		if err := WriteLaunch(c.dir, l); err != nil {
			t.Fatal(err)
		}
		p := c.start(nil)
		eventually(t, "the host answers", func() bool {
			s, err := c.state()
			return err == nil && s.PID == p.pid
		})
		return p
	}
	const turn = 4 * time.Minute
	until := func(what string, cond func(s State) bool) State {
		t.Helper()
		var s State
		for deadline := time.Now().Add(turn); ; time.Sleep(100 * time.Millisecond) {
			var err error
			if s, err = c.state(); err == nil && cond(s) {
				return s
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: still not; state %+v, %v", what, s, err)
			}
		}
	}
	idle := func(s State) bool { return s.Status == StatusIdle && s.Unsent == 0 && s.Briefed }
	inCommand := func(s State) bool { return s.Status == StatusWorking && strings.HasPrefix(s.Step, "Bash") }
	say := func(id, text string) {
		t.Helper()
		if got, err := c.say(id, text, turn); err != nil || got != Took {
			t.Fatalf("Say(%q) = %q, %v", text, got, err)
		}
	}
	count := func(kind string) (n int) {
		items, err := Tail(c.dir, 10000)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if it.Kind == kind {
				n++
			}
		}
		return n
	}
	log := func() string {
		items, _ := Tail(c.dir, 10000)
		return Text(items, 0)
	}
	t.Cleanup(func() { t.Logf("the crew's log:\n%s", log()) })

	host1 := launch("Each message here is one small instruction. Do exactly what it says and answer in one short line. Reply READY.", "--session-id", session)
	s := until("the first turn", idle)
	if s.SessionID != session {
		t.Errorf("session = %q, want %q", s.SessionID, session)
	}

	// A message that joins a running turn.
	say(NewID(), "Run this exact command with the Bash tool, in the foreground: sleep 10 && touch one.txt")
	until("the first command", inCommand)
	turns := count(string(harness.DirectTurn))
	say(NewID(), "Remember the word PINEAPPLE, and say it once the command has ended.")
	until("the first command's turn", idle)
	if got := count(string(harness.DirectTurn)); got != turns {
		t.Errorf("%d turns after a message that was to join one, %d before", got, turns)
	}
	if items, _ := Tail(c.dir, 5); !slices.ContainsFunc(items, func(it Item) bool {
		return it.Kind == string(harness.DirectSaid) && strings.Contains(it.Text, "PINEAPPLE")
	}) {
		t.Errorf("the agent did not say the word: %+v", items)
	}
	if _, err := os.Stat(filepath.Join(dir, "one.txt")); err != nil {
		t.Errorf("the command did not run to its end: %v", err)
	}

	// The host dies in the middle of a command.
	cut := NewID()
	cutText := "Run this exact command with the Bash tool, in the foreground: sleep 45 && touch two.txt"
	say(cut, cutText)
	until("the second command", inCommand)
	var rec *agentRecord
	eventually(t, "the record names the command", func() bool {
		rec, err = readAgentRecord(c.dir)
		return err == nil && rec != nil && len(rec.Running) > 0
	})
	left := append([]proc{rec.proc}, rec.Running...)
	t.Logf("the agent and what it ran when the host was killed: %+v", left)
	host1.kill(t)
	if !running(t, rec.proc) {
		t.Error("the agent ended with its host; the next one had nothing to end")
	}
	// As if the host had died an instant before it heard that the message was
	// taken: the next one must give it again, and the session decides.
	box := messages{Unsent: []*message{{ID: cut, Text: cutText, At: time.Now()}}}
	if err := writeJSON(filepath.Join(c.dir, MessagesName), box); err != nil {
		t.Fatal(err)
	}

	host2 := launch("Your process was restarted. Reply BACK.", "--resume", session)
	for _, p := range left {
		wantGone(t, "a process of the killed host's agent", p)
	}
	say(cut, cutText)
	until("the resumed session", func(s State) bool { return s.Briefed && (idle(s) || inCommand(s)) })
	d := Dial(c.dir)
	if _, err := d.Interrupt(context.Background()); err != nil {
		t.Errorf("Interrupt: %v", err)
	}
	until("the turns that were left", idle)
	say(NewID(), "Which word did I ask you to remember? Reply with that word alone.")
	until("the last turn", idle)
	if items, _ := Tail(c.dir, 5); !slices.ContainsFunc(items, func(it Item) bool {
		return it.Kind == string(harness.DirectSaid) && strings.Contains(it.Text, "PINEAPPLE")
	}) {
		t.Errorf("the resumed session does not remember: %+v", items)
	}

	transcripts, _ := filepath.Glob(filepath.Join(home, ".claude*", "projects", "*", session+".jsonl"))
	if len(transcripts) != 1 {
		t.Fatalf("transcripts of the session: %v", transcripts)
	}
	t.Cleanup(func() { os.RemoveAll(filepath.Dir(transcripts[0])) })
	data, err := os.ReadFile(transcripts[0])
	if err != nil {
		t.Fatal(err)
	}
	var said int
	for line := range strings.Lines(string(data)) {
		var m struct {
			Type, UUID string
			Message    struct{ Content json.RawMessage }
		}
		if json.Unmarshal([]byte(line), &m) == nil && m.Type == "user" && (m.UUID == cut || strings.Contains(string(m.Message.Content), "touch two.txt")) {
			said++
		}
	}
	if said != 1 {
		t.Errorf("the session holds the message %d times, want once", said)
	}

	rec, err = readAgentRecord(c.dir)
	if err != nil || rec == nil {
		t.Fatalf("no record of the second agent: %v", err)
	}
	left = append(slices.Clone(rec.Running), rec.proc)
	got, err := End(context.Background(), c.dir, time.Minute)
	if err != nil || got.Forced != "" {
		t.Errorf("End = %+v, %v", got, err)
	}
	<-host2.ended
	for _, p := range left {
		wantGone(t, "a process of the last agent", p)
	}
	out, _ := os.ReadFile(OutputPath(c.dir))
	t.Logf("host.log:\n%s", out)
}
