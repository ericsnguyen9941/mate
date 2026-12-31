package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

// replayDirect feeds a recorded process's stdout to a fresh conn and names
// each event, one word or two, in order.
func replayDirect(t *testing.T, conn harness.DirectConn, file string) (words []string, events []harness.DirectEvent) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		got, answer := conn.Read([]byte(line))
		if len(answer) != 0 {
			t.Fatalf("%s: answered %s", line, answer)
		}
		for _, e := range got {
			word := string(e.Kind)
			switch e.Kind {
			case harness.DirectBackground:
				word = fmt.Sprintf("%s %d", word, e.Count)
			case harness.DirectNeeds:
				word += " " + string(e.Need)
			case harness.DirectTurnEnd:
				word = fmt.Sprintf("%s failed=%v", word, e.Failed)
			}
			words, events = append(words, word), append(events, e)
		}
	}
	return words, events
}

func newDirect(t *testing.T, launch ...string) ([]string, harness.DirectConn) {
	t.Helper()
	c := Claude{}.Capabilities().Direct
	if !c.Verified() {
		t.Fatalf("Direct is %s", c.Status)
	}
	l, err := c.Impl.Direct(harness.DirectSpec{Launch: launch, Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	return l.Args, l.Conn
}

func TestDirectKeepsTheCrewsLaunch(t *testing.T) {
	launch := []string{"--dangerously-skip-permissions", "--session-id", "s1", "--model", "opus"}
	args, conn := newDirect(t, launch...)
	if !slices.Equal(args[:len(launch)], launch) {
		t.Errorf("args = %v, want the launch first", args)
	}
	for _, flag := range []string{"-p", "--input-format", "--output-format", "--replay-user-messages"} {
		if !slices.Contains(args, flag) {
			t.Errorf("args = %v, want %s", args, flag)
		}
	}
	if got := conn.Open(); len(got) != 0 {
		t.Errorf("Open wrote %s; Claude waits for the first message", got)
	}
}

// The recording is one process: a message, one that joins its turn, a turn
// interrupted in a command, and one after it.
func TestDirectReadsARecordedSession(t *testing.T) {
	_, conn := newDirect(t)
	words, events := replayDirect(t, conn, "direct-2.1.352.jsonl")

	count := func(w string) (n int) {
		for _, got := range words {
			if got == w {
				n++
			}
		}
		return n
	}
	if words[0] != "opened" || words[1] != "turn" {
		t.Errorf("began %v, want opened then turn", words[:2])
	}
	// Five messages, four turns: the second message joined the first turn.
	for word, want := range map[string]int{"opened": 1, "took": 5, "turn": 4, "turn_end failed=false": 3, "turn_end failed=true": 1} {
		if got := count(word); got != want {
			t.Errorf("%s: %d times, want %d\n%v", word, got, want, words)
		}
	}
	steps, ends := map[string]bool{}, 0
	for _, e := range events {
		switch e.Kind {
		case harness.DirectStep:
			steps[e.Call.ID] = true
		case harness.DirectStepEnd:
			if !steps[e.Result.ID] {
				t.Errorf("step_end of %s, which never began", e.Result.ID)
			}
			ends++
		}
	}
	if len(steps) == 0 || ends != len(steps) {
		t.Errorf("%d steps, %d ends", len(steps), ends)
	}
	if last := events[len(events)-2]; last.Kind != harness.DirectSaid || last.Text != "ALIVE-9" {
		t.Errorf("said %+v before the last turn ended, want ALIVE-9", last)
	}
}

func TestDirectSignedOutNeedsAPerson(t *testing.T) {
	_, conn := newDirect(t)
	words, _ := replayDirect(t, conn, "direct-2.1.352-signed-out.jsonl")
	tail := []string{"said", "needs sign_in", "turn_end failed=true"}
	if len(words) < 3 || !slices.Equal(words[len(words)-3:], tail) {
		t.Errorf("events = %v, want to end %v", words, tail)
	}
}

func TestDirectCountsBackgroundWork(t *testing.T) {
	_, conn := newDirect(t)
	words, _ := replayDirect(t, conn, "direct-2.1.352-background.jsonl")
	if want := []string{"background 1", "background 0"}; !slices.Equal(words, want) {
		t.Errorf("events = %v, want %v", words, want)
	}
}

func TestDirectSayCarriesTheID(t *testing.T) {
	_, conn := newDirect(t)
	lines := conn.Say(harness.DirectMessage{ID: "m1", Text: "xin chào\nhai dòng"})
	if len(lines) != 1 || strings.Contains(string(lines[0]), "\n") {
		t.Fatalf("Say wrote %q, want one line", lines)
	}
	var m struct {
		Type, UUID string
		Message    struct{ Role, Content string }
	}
	if err := json.Unmarshal(lines[0], &m); err != nil {
		t.Fatal(err)
	}
	if m.Type != "user" || m.UUID != "m1" || m.Message.Role != "user" || m.Message.Content != "xin chào\nhai dòng" {
		t.Errorf("Say wrote %+v", m)
	}
}

func TestDirectInterruptsOnlyARunningTurn(t *testing.T) {
	_, conn := newDirect(t)
	if got := conn.Interrupt(); len(got) != 0 {
		t.Errorf("interrupted no turn: %s", got)
	}
	conn.Read([]byte(`{"type":"system","subtype":"init","session_id":"s"}`))
	if got := conn.Interrupt(); len(got) != 1 || !strings.Contains(string(got[0]), `"interrupt"`) {
		t.Errorf("Interrupt = %s", got)
	}
	failed := []byte(`{"type":"result","subtype":"error_during_execution","is_error":true}`)
	if ends, _ := conn.Read(failed); len(ends) != 1 || !ends[0].Failed || ends[0].Text != harness.DirectInterrupted {
		t.Errorf("the interrupted turn ended %+v, want %q", ends, harness.DirectInterrupted)
	}
	conn.Read([]byte(`{"type":"system","subtype":"init","session_id":"s"}`))
	if ends, _ := conn.Read(failed); len(ends) != 1 || ends[0].Text != "error_during_execution" {
		t.Errorf("a turn that failed by itself ended %+v", ends)
	}
}

// A stopped agent is said nothing more, and the turn Claude starts with what
// it had queued does not go on.
func TestDirectStopEndsEveryTurn(t *testing.T) {
	_, conn := newDirect(t)
	init := []byte(`{"type":"system","subtype":"init","session_id":"s"}`)
	conn.Read(init)
	if got := conn.Stop(); len(got) != 1 || !strings.Contains(string(got[0]), `"interrupt"`) {
		t.Errorf("Stop = %s", got)
	}
	if got := conn.Say(harness.DirectMessage{ID: "m", Text: "more"}); len(got) != 0 {
		t.Errorf("said after Stop: %s", got)
	}
	conn.Read([]byte(`{"type":"result","subtype":"success"}`))
	if _, answer := conn.Read(init); len(answer) != 1 || !strings.Contains(string(answer[0]), `"interrupt"`) {
		t.Errorf("the queued turn was answered %s", answer)
	}
}

// Nobody sits behind a host: whatever Claude asks is answered at once.
func TestDirectAnswersWhatClaudeAsks(t *testing.T) {
	_, conn := newDirect(t)
	events, answer := conn.Read([]byte(`{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"query":"red or blue?"}}}`))
	if len(events) != 1 || events[0].Kind != harness.DirectNeeds || events[0].Need != harness.NeedAnswer || !strings.Contains(events[0].Text, "red or blue?") {
		t.Errorf("events = %+v", events)
	}
	if len(answer) != 1 || !strings.Contains(string(answer[0]), `"deny"`) || !strings.Contains(string(answer[0]), `"r1"`) {
		t.Errorf("answer = %s", answer)
	}
	events, answer = conn.Read([]byte(`{"type":"control_request","request_id":"r2","request":{"subtype":"something_new"}}`))
	if len(events) != 0 || len(answer) != 1 || !strings.Contains(string(answer[0]), `"error"`) {
		t.Errorf("events = %+v, answer = %s", events, answer)
	}
}

func TestDirectNamesTheNeedOfAnAPIError(t *testing.T) {
	for _, c := range []struct {
		word   string
		status int
		want   harness.DirectNeed
	}{{"rate_limit", 0, harness.NeedQuota}, {"", 429, harness.NeedQuota}, {"", 401, harness.NeedSignIn}, {"server_error", 529, ""}, {"", 0, ""}} {
		if got := errorNeed(c.word, c.status); got != c.want {
			t.Errorf("errorNeed(%q, %d) = %q, want %q", c.word, c.status, got, c.want)
		}
	}
}
