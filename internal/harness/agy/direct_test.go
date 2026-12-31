package agy

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

// directSession is the session of the recordings.
const directSession = "22222222-3333-4444-5555-666666666666"

func directID(n int) string { return fmt.Sprintf("11111111-0000-4000-8000-%012d", n) }

func newDirect(t *testing.T, home string, launch ...string) harness.DirectLaunch {
	t.Helper()
	c := Agy{Home: home}.Capabilities().Direct
	if !c.Verified() {
		t.Fatalf("Direct is %s", c.Status)
	}
	l, err := c.Impl.Direct(harness.DirectSpec{Launch: append([]string{directBypass}, launch...), Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// directWords names each event, one word or two, in order.
func directWords(events []harness.DirectEvent) []string {
	var words []string
	for _, e := range events {
		word := string(e.Kind)
		id := ""
		if e.ID != "" {
			id = " " + strings.TrimLeft(e.ID[strings.LastIndex(e.ID, "-")+1:], "0")
		}
		switch e.Kind {
		case harness.DirectOpened:
			word += " " + e.Model
		case harness.DirectTook, harness.DirectRefused:
			word += id
		case harness.DirectNeeds:
			word += " " + string(e.Need)
		case harness.DirectSaid:
			word += " " + e.Text
		case harness.DirectStep:
			word += " " + e.Call.Name + " " + e.Call.Detail
		case harness.DirectStepEnd:
			word += fmt.Sprintf(" error=%v", e.Result.IsError)
		case harness.DirectTurnEnd:
			word += fmt.Sprintf(" failed=%v", e.Failed)
		case harness.DirectBackground:
			word += fmt.Sprintf(" %d", e.Count)
		}
		words = append(words, word)
	}
	return words
}

// replayDirect repeats a recording: what the conn was asked, what agy
// answered, and the lines the conn wrote, which it must write again. The
// recordings are of agy 1.6.6 on 2026-12-30, trimmed to the fields read here,
// with the paths, the session and the calls renamed and the list of sessions
// emptied. Those named unauthorized and quota had a local mock for the model
// service, and signed-out an empty home.
func replayDirect(t *testing.T, conn harness.DirectConn, file string) []harness.DirectEvent {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	var events []harness.DirectEvent
	var wrote [][]byte
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var step struct {
			Say       *harness.DirectMessage
			Interrupt bool
			Stop      bool
			Read      json.RawMessage
			Write     json.RawMessage
		}
		if err := json.Unmarshal([]byte(line), &step); err != nil {
			t.Fatal(err)
		}
		if step.Write != nil {
			if len(wrote) == 0 {
				t.Fatalf("%s:%d: the conn did not write %s", file, i+1, step.Write)
			}
			if !sameJSON(t, wrote[0], step.Write) {
				t.Fatalf("%s:%d: wrote %s\nwant %s", file, i+1, wrote[0], step.Write)
			}
			wrote = wrote[1:]
			continue
		}
		if len(wrote) != 0 {
			t.Fatalf("%s:%d: the conn also wrote %s", file, i+1, wrote)
		}
		switch {
		case step.Say != nil:
			wrote = conn.Say(*step.Say)
		case step.Interrupt:
			wrote = conn.Interrupt()
		case step.Stop:
			wrote = conn.Stop()
		case step.Read != nil:
			var got []harness.DirectEvent
			got, wrote = conn.Read(step.Read)
			events = append(events, got...)
		default:
			wrote = conn.Open()
		}
	}
	checkDirectTurns(t, events)
	return events
}

// checkDirectTurns is what the contract says of every conversation: a turn
// has one end, nothing begins before the last one ended, and a message is
// settled once.
func checkDirectTurns(t *testing.T, events []harness.DirectEvent) {
	t.Helper()
	turning, settled := false, map[string]bool{}
	for _, e := range events {
		switch e.Kind {
		case harness.DirectTurn, harness.DirectTurnEnd:
			if turning == (e.Kind == harness.DirectTurn) {
				t.Errorf("a %s out of place in %v", e.Kind, directWords(events))
			}
			turning = !turning
		case harness.DirectTook, harness.DirectRefused:
			if e.ID != "" && settled[e.ID] {
				t.Errorf("%s settled twice in %v", e.ID, directWords(events))
			}
			settled[e.ID] = true
		}
	}
}

func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(x, y)
}

func wantDirect(t *testing.T, events []harness.DirectEvent, want ...string) {
	t.Helper()
	if got := directWords(events); !slices.Equal(got, want) {
		t.Errorf("events:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func recorded(t *testing.T) harness.DirectConn {
	t.Helper()
	return newDirect(t, "", "--model", "gemini-4-hydrogen-low", "--effort", "low").Conn
}

const directOpened = "opened gemini-4-hydrogen-low"

func TestDirectConversation(t *testing.T) {
	events := replayDirect(t, recorded(t), "direct-1.6.6.jsonl")
	if events[0].SessionID != directSession {
		t.Errorf("opened %q", events[0].SessionID)
	}
	wantDirect(t, events,
		directOpened,
		// Two messages join the turn during its command.
		"turn", "took 1", "step run_command sleep 4", "step_end error=false", "took 2", "took 3", "said DONE MARCO POLO", "turn_end failed=false",
		// A question ends agy's turn, not this one.
		"turn", "took 4", "step ask_question ", "needs answer", "step_end error=false", "said needs-decision: Do you want red or blue?", "turn_end failed=false",
		// Work left behind holds the turn open, and a message is answered meanwhile.
		"turn", "took 5", "step run_command sleep 6", "background 1", "said WAITING", "took 6", "said HELLO", "step_end error=false", "background 0", "said ENDED", "turn_end failed=false",
		// A daemon does not, and wakes the agent when it ends.
		"turn", "took 7", "step run_command sleep 3", "background 1", "said UP", "turn_end failed=false",
		"step_end error=false", "background 0",
		"turn", "step run_command echo WOKE", "step_end error=false", "said AWAKE", "turn_end failed=false",
		// One that ends before its turn does.
		"turn", "took 8", "step run_command sleep 2", "step_end error=false", "said UP", "step run_command sleep 5", "step_end error=false", "took 9", "took 10", "said AWAKE LION TIGER", "turn_end failed=false",
	)
}

func TestDirectMessagesJoinATurnAgyStarted(t *testing.T) {
	wantDirect(t, replayDirect(t, recorded(t), "direct-1.6.6-woken.jsonl"),
		directOpened,
		"turn", "took 1", "step run_command sleep 6", "background 1", "said UP", "turn_end failed=false",
		"step_end error=false", "background 0",
		"turn", "step run_command sleep 5", "step_end error=false", "took 2", "took 3", "said AWAKE LION TIGER", "turn_end failed=false",
	)
}

func TestDirectInterrupted(t *testing.T) {
	cancelled := "turn_end failed=true"
	wantDirect(t, replayDirect(t, recorded(t), "direct-1.6.6-cancel.jsonl"),
		directOpened,
		// Before agy had begun the turn.
		"turn", "took 1", cancelled,
		// 3 waited for the command to end and 4 was said after the interrupt.
		"turn", "took 2", "step run_command sleep 313", "step_end error=true", cancelled,
		"turn", "took 3", "took 4", "said TIGER LION", "turn_end failed=false",
		// 6 crossed the interrupt, and agy refused it.
		"turn", "took 5", "step run_command sleep 314", "step_end error=true", cancelled,
		"turn", "took 6", "said ZEBRA", "turn_end failed=false",
		// A turn agy started itself has no answer to wait for.
		"turn", "took 7", "step run_command sleep 8", "background 1", "said UP", "turn_end failed=false",
		"step_end error=false", "background 0",
		"turn", "step run_command sleep 315", "step_end error=true", cancelled,
		// Stop: 9, said after it, is not given.
		"turn", "took 8", "step run_command sleep 316", "step_end error=true", cancelled,
	)
}

// waitingMessage leaves message n where agy leaves one that has not joined
// the conversation.
func waitingMessage(t *testing.T, home string, n int) {
	t.Helper()
	dir := filepath.Join(home, "brain", directSession, ".system_generated", "messages")
	if err := os.MkdirAll(filepath.Join(dir, "undelivered"), 0o700); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("33333333-0000-4000-8000-%012d", n)
	step := base64.StdEncoding.EncodeToString([]byte("\x08\x0e\x12\x05hello\x12" + directMark(directID(n)) + "\x18\x01"))
	for path, data := range map[string]string{
		filepath.Join(dir, name+".json"):        `{"id":"` + name + `","stepPayload":"` + step + `"}`,
		filepath.Join(dir, "undelivered", name): "",
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDirectResumed(t *testing.T) {
	home := t.TempDir()
	waitingMessage(t, home, 3)
	l := newDirect(t, home, "--conversation", directSession, "--model", "gemini-4-hydrogen-low", "--effort", "low")
	events := replayDirect(t, l.Conn, "direct-1.6.6-resumed.jsonl")
	if events[0].SessionID != directSession {
		t.Errorf("opened %q", events[0].SessionID)
	}
	// Neither message is given again: 2 is in the conversation, and 3 gets
	// there with a prompt of the conn's own.
	wantDirect(t, events, directOpened, "took 2", "turn", "took 3", "said TIGER", "turn_end failed=false")
}

func TestDirectFailures(t *testing.T) {
	events := replayDirect(t, recorded(t), "direct-1.6.6-signed-out.jsonl")
	wantDirect(t, events, "needs sign_in", "refused", "refused 1", "refused 2")
	if want := "session/new: Authentication required"; events[2].Text != want {
		t.Errorf("message 1 refused with %q, want %q", events[2].Text, want)
	}
	for file, want := range map[string]struct{ need, text string }{
		"unauthorized": {"sign_in", "agent executor error: generating and executing: Error 401, Message: Request had invalid authentication credentials., Status: UNAUTHENTICATED, Details: []"},
		"quota":        {"quota", "You have exhausted your quota on this model."},
	} {
		events := replayDirect(t, recorded(t), "direct-1.6.6-"+file+".jsonl")
		// 2 joined the turn that failed: the next one will show that agy
		// has it.
		wantDirect(t, events, directOpened, "turn", "took 1", "needs "+want.need, "turn_end failed=true")
		if end := events[len(events)-1]; end.Text != want.text {
			t.Errorf("%s: failed with %q", file, end.Text)
		}
	}
}

func TestDirectArgs(t *testing.T) {
	req := crewRequest(t)
	req.ResumeSessionID = testConversation
	launch := build(t, req, "gemini-4-hydrogen-low", harness.EffortLow)
	l, err := agyDirect{home: t.TempDir()}.Direct(harness.DirectSpec{Launch: launch.Args(), Cwd: req.Cwd})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"acp", directBypass}; !slices.Equal(l.Args, want) || len(l.Omitted) != 0 || len(l.Env) != 0 {
		t.Errorf("args = %q, omitted %v, env %v; want %q", l.Args, l.Omitted, l.Env, want)
	}
	l.Conn.Open()
	_, lines := l.Conn.Read([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	load := []byte(`{"jsonrpc":"2.0","id":2,"method":"session/load","params":{"sessionId":"` + testConversation + `","cwd":"` + req.Cwd + `","mcpServers":[]}}`)
	if len(lines) != 1 || !sameJSON(t, lines[0], load) {
		t.Errorf("opened the session with %s", lines)
	}
}

func TestDirectNamesTheSettingsItLoses(t *testing.T) {
	l := newDirect(t, "", "--settings", `{"trustedWorkspaces":["/repo"],"theme":"dark","autoUpdate":false}`)
	if want := []string{"--settings autoUpdate=false", `--settings theme="dark"`}; !slices.Equal(l.Omitted, want) {
		t.Errorf("omitted %q, want %q", l.Omitted, want)
	}
}

func TestDirectRefusesALaunchItCannotCarry(t *testing.T) {
	for name, launch := range map[string][]string{
		"no bypass":          {"--model", "m"},
		"an unknown flag":    {directBypass, "--sandbox"},
		"a prompt":           {directBypass, "do this"},
		"a flag's value":     {directBypass, "--model"},
		"an empty value":     {directBypass, "--effort", ""},
		"settings, a path":   {directBypass, "--settings", "/tmp/settings.json"},
		"a conversation, no": {directBypass, "--conversation", "latest"},
	} {
		if l, err := (agyDirect{}).Direct(harness.DirectSpec{Launch: launch, Cwd: "/repo"}); err == nil {
			t.Errorf("%s: %q became %q", name, launch, l.Args)
		}
	}
	if _, err := (agyDirect{}).Direct(harness.DirectSpec{Launch: []string{directBypass}, Cwd: "repo"}); err == nil {
		t.Error("a relative directory was accepted")
	}
}

// directTalk is a conn whose agy is the test.
type directTalk struct {
	t      *testing.T
	conn   harness.DirectConn
	events []harness.DirectEvent
	// wrote are the lines since the last look, sent the last request's id
	// by method.
	wrote []string
	sent  map[string]int
}

func talkDirect(t *testing.T, l harness.DirectLaunch) *directTalk {
	d := &directTalk{t: t, conn: l.Conn, sent: map[string]int{}}
	d.write(d.conn.Open())
	return d
}

// openDirect is a talk in an open session.
func openDirect(t *testing.T, launch ...string) *directTalk {
	d := talkDirect(t, newDirect(t, "", launch...))
	d.answer("initialize", `{}`)
	d.answer("session/new", `{"sessionId":"`+directSession+`","models":{"currentModelId":"m0"}}`)
	d.want("opened m0")
	d.lines("initialize", "session/new")
	return d
}

// write notes the lines the conn wrote, a prompt by its text.
func (d *directTalk) write(lines [][]byte) {
	for _, line := range lines {
		var l struct {
			ID     int
			Method string
			Params struct {
				Prompt []struct{ Text string }
			}
		}
		if err := json.Unmarshal(line, &l); err != nil {
			d.t.Fatal(err)
		}
		d.sent[l.Method] = l.ID
		word := l.Method
		if len(l.Params.Prompt) > 0 {
			word = l.Params.Prompt[0].Text
		}
		d.wrote = append(d.wrote, word)
	}
}

func (d *directTalk) read(line string) {
	d.t.Helper()
	if !json.Valid([]byte(line)) {
		d.t.Fatalf("the test wrote %s", line)
	}
	events, answer := d.conn.Read([]byte(line))
	d.events = append(d.events, events...)
	d.write(answer)
}

func (d *directTalk) answerID(id int, result string) {
	d.t.Helper()
	d.read(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, id, result))
}

// answer answers the last request of a method.
func (d *directTalk) answer(method, result string) {
	d.t.Helper()
	d.answerID(d.sent[method], result)
}

func (d *directTalk) fail(id int, why string) {
	d.t.Helper()
	d.read(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"error":{"code":-32603,"message":%q}}`, id, why))
}

func (d *directTalk) update(fields string) {
	d.t.Helper()
	d.read(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + directSession + `","update":{` + fields + `}}}`)
}

func (d *directTalk) text(step int, text string) {
	d.t.Helper()
	d.update(fmt.Sprintf(`"sessionUpdate":"agent_message_chunk","messageId":"step-%d","content":{"type":"text","text":%q}`, step, text))
}

// responded is the end of a response, in a turn a prompt started.
func (d *directTalk) responded() {
	d.t.Helper()
	d.update(`"sessionUpdate":"usage_update","used":9,"_meta":{"antigravity":{"turnUsage":{}}}`)
}

func (d *directTalk) call(id, command, status string) {
	d.t.Helper()
	d.update(fmt.Sprintf(`"sessionUpdate":"tool_call","toolCallId":%q,"name":"run_command","args":{"CommandLine":%q},"status":%q`, id, command, status))
}

func (d *directTalk) called(id, status string) {
	d.t.Helper()
	d.update(fmt.Sprintf(`"sessionUpdate":"tool_call_update","toolCallId":%q,"name":"run_command","status":%q`, id, status))
}

func (d *directTalk) say(n int, text string) int {
	d.t.Helper()
	d.write(d.conn.Say(harness.DirectMessage{ID: directID(n), Text: text}))
	return d.sent["session/prompt"]
}

// turn says a message and has agy begin its turn; it returns the prompt's id.
func (d *directTalk) turn(n int, text string) int {
	d.t.Helper()
	id := d.say(n, text)
	d.answer("session/list", `{}`)
	d.want("turn")
	d.lines(text, "session/list")
	return id
}

// want is the events since the last look.
func (d *directTalk) want(want ...string) {
	d.t.Helper()
	wantDirect(d.t, d.events, want...)
	d.events = nil
}

// lines is what was written since the last look.
func (d *directTalk) lines(want ...string) {
	d.t.Helper()
	if !slices.Equal(d.wrote, want) {
		d.t.Errorf("wrote %q, want %q", d.wrote, want)
	}
	d.wrote = nil
}

const (
	endTurn       = `{"stopReason":"end_turn"}`
	cancelledTurn = `{"stopReason":"cancelled"}`
)

// agy takes prompts written together in any order, so one waits for the one
// before.
func TestDirectGivesOneMessageAtATime(t *testing.T) {
	d := openDirect(t)
	one := d.say(1, "one")
	d.say(2, "two")
	d.say(3, "three")
	d.lines("one", "session/list")
	d.answer("session/list", `{}`)
	d.lines("two")
	two := d.sent["session/prompt"]
	d.answerID(one, endTurn)
	d.lines("three")
	three := d.sent["session/prompt"]
	d.answerID(two, endTurn)
	d.want("turn")
	// The response that comes may have been asked for before two and three
	// were there, so it is no proof of them.
	d.text(4, "all three")
	d.want("took 1")
	d.responded()
	d.answerID(three, endTurn)
	d.want("said all three", "took 2", "took 3", "turn_end failed=false")
	d.lines()
}

// The first turn has ended on its own when the second message arrives, and
// agy answers both prompts the same way as when it joined.
func TestDirectMessageAsTheTurnEnds(t *testing.T) {
	d := openDirect(t)
	one := d.turn(1, "one")
	d.text(1, "done")
	d.responded()
	two := d.say(2, "two")
	d.answerID(one, endTurn)
	d.want("took 1", "said done")
	d.text(3, "again")
	d.want("took 2")
	d.responded()
	d.answerID(two, endTurn)
	d.want("said again", "turn_end failed=false")
	d.lines("two")

	// After the end was read it starts a turn of its own.
	d.turn(3, "three")
}

// A response that had begun when agy got a message does not answer to it.
func TestDirectMessageDuringAResponse(t *testing.T) {
	d := openDirect(t)
	one := d.turn(1, "one")
	d.text(1, "half ")
	two := d.say(2, "two")
	d.answerID(one, endTurn)
	d.text(1, "said")
	d.responded()
	d.want("took 1", "said half said")
	d.call("c", "sleep 9", "in_progress")
	d.want("step run_command sleep 9")
	d.called("c", "completed")
	d.text(4, "yes")
	d.want("step_end error=false", "took 2")
	d.responded()
	d.answerID(two, endTurn)
	d.want("said yes", "turn_end failed=false")
}

// With a message waiting agy asks the model again as soon as a response has
// ended, so one that comes after that end is too late for the next response.
// The same holds for one that comes as a daemon's end wakes the agent.
func TestDirectMessageAfterTheModelWasAsked(t *testing.T) {
	d := openDirect(t)
	one := d.turn(1, "one")
	two := d.say(2, "two")
	d.answerID(one, endTurn)
	d.text(1, "first")
	d.responded()
	three := d.say(3, "three")
	d.answerID(two, endTurn)
	d.text(3, "second")
	d.want("took 1", "said first", "took 2")
	d.responded()
	d.text(5, "third")
	d.want("said second", "took 3")
	d.update(`"sessionUpdate":"tool_call","toolCallId":"d","name":"run_command","args":{"CommandLine":"serve","IsDaemon":true},"status":"in_progress"`)
	d.text(7, "up")
	d.responded()
	d.answerID(three, endTurn)
	d.want("said third", "step run_command serve", "background 1", "said up", "turn_end failed=false")

	d.say(4, "four")
	d.called("d", "completed")
	d.answer("session/list", `{}`)
	d.text(9, "it ended")
	d.want("step_end error=false", "background 0", "turn")
	d.responded()
	d.text(11, "four it is")
	d.want("said it ended", "took 4")
}

// A repeated cancel can come too late for its turn and hit the next, which
// agy started itself. Then nothing follows the end of its command.
func TestDirectLateCancelHitsATurnAgyStarted(t *testing.T) {
	d := openDirect(t)
	one := d.turn(1, "one")
	d.text(1, "almost ")
	d.write(d.conn.Interrupt())
	d.text(1, "done")
	d.responded()
	d.answerID(one, endTurn)
	d.lines("session/cancel", "session/cancel", "session/cancel")
	d.call("c", "sleep 9", "in_progress")
	d.lines()
	d.called("c", "failed")
	d.lines("session/list")
	d.answer("session/list", `{}`)
	d.want("took 1", "said almost done", "turn_end failed=false", "turn", "step run_command sleep 9", "step_end error=true", "turn_end failed=false")
	d.turn(2, "two")
}

// agy loses a cancel that comes before it has begun the turn.
func TestDirectInterruptBeforeTheTurn(t *testing.T) {
	d := openDirect(t)
	d.write(d.conn.Interrupt())
	d.lines()
	one := d.say(1, "one")
	d.write(d.conn.Interrupt())
	d.say(2, "two")
	d.lines("one", "session/list")
	d.answer("session/list", `{}`)
	d.lines("session/cancel")
	// That one was lost as well: the next update shows the turn goes on.
	d.update(`"sessionUpdate":"usage_update","used":0`)
	d.lines("session/cancel")
	d.want("turn")
	d.answerID(one, cancelledTurn)
	d.want("took 1", "turn_end failed=true")
	d.lines("two", "session/list")
}

// A message that waited for the interrupted command starts the next turn.
func TestDirectInterruptLeavesAMessageWaiting(t *testing.T) {
	d := openDirect(t)
	one := d.turn(1, "one")
	d.call("c", "sleep 9", "in_progress")
	two := d.say(2, "two")
	d.answerID(one, endTurn)
	d.write(d.conn.Interrupt())
	d.lines("two", "session/cancel")
	d.called("c", "failed")
	d.want("step run_command sleep 9", "step_end error=true")
	d.answerID(two, cancelledTurn)
	d.want("took 1", "turn_end failed=true")
	d.lines(directGoOn, "session/list")
	d.called("c", "failed") // agy says it twice.
	d.answer("session/list", `{}`)
	d.text(5, "two it is")
	d.responded()
	d.answer("session/prompt", endTurn)
	d.want("turn", "took 2", "said two it is", "turn_end failed=false")
	d.lines()
}

// The cancel ends the first prompt, and the second, written just before it,
// is refused after that.
func TestDirectMessageCrossesAnInterrupt(t *testing.T) {
	d := openDirect(t)
	one := d.turn(1, "one")
	d.text(1, "hm")
	two := d.say(2, "two")
	d.write(d.conn.Interrupt())
	d.lines("two", "session/cancel")
	d.answerID(one, cancelledTurn)
	d.fail(two, "the running prompt is being cancelled")
	d.lines("session/list")
	d.answer("session/list", `{}`)
	d.want("took 1", "said hm", "turn_end failed=true")
	d.lines("two", "session/list")
}

// agy may still be ending the last turn when the next message comes.
func TestDirectMessageWhileAgyCancels(t *testing.T) {
	d := openDirect(t)
	one := d.say(1, "one")
	d.fail(one, "Can't add this prompt: the running prompt is being cancelled; wait for it to finish")
	d.lines("one", "session/list", "session/list")
	d.answer("session/list", `{}`)
	d.lines("one", "session/list")
	d.answer("session/list", `{}`)
	d.text(1, "yes")
	d.want("turn", "took 1")
}

// A failed turn is not begun again for a message that had joined it.
func TestDirectMessageInAFailedTurn(t *testing.T) {
	d := openDirect(t)
	one := d.turn(1, "one")
	d.call("c", "true", "completed")
	two := d.say(2, "two")
	d.answerID(one, endTurn)
	d.update(`"sessionUpdate":"agent_message_chunk","messageId":"step-3","content":{"type":"text","text":"\n⚠ agent executor error: Error 403, Status: PERMISSION_DENIED\n"}`)
	d.answerID(two, endTurn)
	d.want("step run_command true", "step_end error=false", "took 1", "turn_end failed=true")
	d.lines("two")
	d.turn(3, "three")
	d.text(5, "both")
	d.want("took 2", "took 3")
}

// A failure agy gets over is only something it said.
func TestDirectTroubleThatPasses(t *testing.T) {
	d := openDirect(t)
	one := d.turn(1, "one")
	d.text(1, "\n⚠ Retrying.\n")
	d.text(2, "fine")
	d.responded()
	d.answerID(one, endTurn)
	d.want("took 1", "said Retrying.", "said fine", "turn_end failed=false")
}

// Nothing says that a turn agy started itself has ended, so it is asked.
func TestDirectEndOfATurnAgyStarted(t *testing.T) {
	d := openDirect(t)
	// The usage of a session at rest is no turn.
	d.update(`"sessionUpdate":"usage_update","used":5`)
	d.want()
	d.lines()
	d.text(1, "It ended.")
	d.update(`"sessionUpdate":"usage_update","used":6`)
	d.want("turn", "said It ended.")
	d.lines("session/list")
	first := d.sent["session/list"]
	d.call("c", "true", "in_progress")
	d.answerID(first, `{}`)
	d.want("step run_command true")
	d.called("c", "completed")
	d.text(3, "Done.")
	d.update(`"sessionUpdate":"usage_update","used":7`)
	d.answer("session/list", `{}`)
	d.want("step_end error=false", "said Done.", "turn_end failed=false")
	d.lines("session/list")
}

func TestDirectStop(t *testing.T) {
	d := openDirect(t)
	d.write(d.conn.Stop())
	d.say(1, "one")
	d.lines()
	// Work an earlier turn left wakes the agent all the same.
	d.text(1, "It ended.")
	d.lines("session/cancel", "session/list")
	d.answer("session/list", `{}`)
	d.want("turn", "said It ended.", "turn_end failed=true")
	d.lines()

	// Before the turn: it is interrupted once it has begun, and the message
	// behind it is never written.
	d = openDirect(t)
	one := d.say(1, "one")
	d.say(2, "two")
	d.write(d.conn.Stop())
	d.lines("one", "session/list")
	d.answer("session/list", `{}`)
	d.lines("session/cancel")
	d.answerID(one, cancelledTurn)
	d.want("turn", "took 1", "turn_end failed=true")
	d.lines()

	// With a message that waits for a command: no turn is begun for it, and
	// agy keeps it.
	d = openDirect(t)
	one = d.turn(1, "one")
	d.call("c", "sleep 9", "in_progress")
	two := d.say(2, "two")
	d.answerID(one, endTurn)
	d.write(d.conn.Stop())
	d.called("c", "failed")
	d.answerID(two, cancelledTurn)
	d.want("step run_command sleep 9", "step_end error=true", "took 1", "turn_end failed=true")
	d.lines("two", "session/cancel")

	// Before the session is open.
	d = talkDirect(t, newDirect(t, ""))
	d.say(1, "one")
	d.write(d.conn.Stop())
	d.answer("initialize", `{}`)
	d.answer("session/new", `{"sessionId":"`+directSession+`"}`)
	d.want("opened ")
	d.lines("initialize", "session/new")
}

// A question is not answered once the agent is being stopped.
func TestDirectStopAtAQuestion(t *testing.T) {
	d := openDirect(t)
	one := d.turn(1, "one")
	d.update(`"sessionUpdate":"tool_call","toolCallId":"q","name":"ask_question","args":{"questions":[{"question":"Which?"}]},"status":"in_progress"`)
	d.update(`"sessionUpdate":"tool_call_update","toolCallId":"q","name":"ask_question","args":{"questions":[{"question":"Which?"}]},"status":"pending"`)
	d.write(d.conn.Stop())
	d.answerID(one, endTurn)
	d.want("step ask_question ", "needs answer", "took 1", "turn_end failed=false")
	d.lines("session/cancel")
}

// resumeDirect is a talk whose conversation holds messages 1 and 2, both
// "continue", with 3 still in agy's mailbox.
func resumeDirect(t *testing.T, launch ...string) *directTalk {
	home := t.TempDir()
	waitingMessage(t, home, 3)
	d := talkDirect(t, newDirect(t, home, append([]string{"--conversation", directSession}, launch...)...))
	d.answer("initialize", `{}`)
	for n := 1; n <= 2; n++ {
		for _, text := range []string{"continue", directMark(directID(n))} {
			d.update(fmt.Sprintf(`"sessionUpdate":"user_message_chunk","content":{"type":"text","text":%q}`, text))
		}
		d.text(n, "continued")
	}
	d.want()
	d.lines("initialize", "session/load")
	return d
}

func (d *directTalk) again(n int, text string) {
	d.write(d.conn.Say(harness.DirectMessage{ID: directID(n), Text: text, Again: true}))
}

// A message is known by its id: the same words may be said twice.
func TestDirectAgain(t *testing.T) {
	d := resumeDirect(t)
	d.again(2, "continue")
	d.again(4, "continue")
	d.answer("session/load", `{}`)
	d.want("opened ", "took 2")
	d.lines("continue", "session/list")
	four := d.sent["session/list"]

	// Said once the session is open, it is settled at the next line, and
	// there must be one.
	d.again(1, "continue")
	d.lines("session/list")
	d.answer("session/list", `{}`)
	d.want("took 1")

	// One in the mailbox comes with the turn that is on its way.
	d.again(3, "the waiting one")
	d.answerID(four, `{}`)
	d.want("turn")
	d.text(8, "both")
	d.want("took 4", "took 3")
	d.lines("session/list")
	d.responded()
	d.answer("session/prompt", endTurn)
	d.want("said both", "turn_end failed=false")
	d.lines()
}

func TestDirectAgainWithNothingElseToSay(t *testing.T) {
	d := resumeDirect(t)
	d.again(3, "the waiting one")
	d.answer("session/load", `{}`)
	d.lines(directGoOn, "session/list")
	d.answer("session/list", `{}`)
	d.want("opened ", "turn")
	d.text(8, "here")
	d.want("took 3")
}

const directModels = `{"sessionId":"` + directSession + `","models":{"availableModels":[{"modelId":"fast-low","name":"Fast (Low)"},{"modelId":"fast-high","name":"Fast (High)"}],"currentModelId":"slow-high"},
	"configOptions":[{"id":"model","currentValue":"slow","options":[{"value":"fast","name":"Fast"},{"value":"slow","name":"Slow"}]}]}`

func TestDirectModel(t *testing.T) {
	configured := `{"configOptions":[{"id":"model","currentValue":"fast"},{"id":"thought_level","currentValue":"high"}]}`
	for _, tc := range []struct {
		model  string
		method string
	}{
		{"fast-high", "session/set_model"},
		{"Fast (High)", "session/set_model"},
		{"fast", "session/set_config_option"},
	} {
		d := talkDirect(t, newDirect(t, "", "--model", tc.model))
		d.answer("initialize", `{}`)
		d.answer("session/new", directModels)
		d.want()
		d.lines("initialize", "session/new", tc.method)
		d.answer(tc.method, configured)
		d.want("opened fast-high")
	}

	// A Crew does not run on another model than the one asked for.
	d := talkDirect(t, newDirect(t, "", "--model", "nope"))
	d.say(1, "one")
	d.answer("initialize", `{}`)
	d.answer("session/new", directModels)
	d.fail(d.sent["session/set_model"], "Unknown model ID: nope")
	d.lines("initialize", "session/new", "session/set_model", "one")
	d.fail(d.sent["session/prompt"], "Session not found: ")
	for _, e := range d.events {
		if e.Text != "--model nope: Unknown model ID: nope" {
			t.Errorf("refused with %q", e.Text)
		}
	}
	d.want("refused", "refused 1")

	// It does on another effort, and that is said.
	d = talkDirect(t, newDirect(t, "", "--model", "fast-high", "--effort", "max"))
	d.answer("initialize", `{}`)
	d.answer("session/new", directModels)
	d.answer("session/set_model", `{}`)
	d.fail(d.sent["session/set_config_option"], `Thinking level "max" is not offered`)
	if e := d.events[1]; e.Text != `--effort max: Thinking level "max" is not offered` {
		t.Errorf("refused with %q", e.Text)
	}
	d.want("opened fast-high", "refused")
}

// A session that cannot be opened settles each message: one it has is taken.
func TestDirectUnopenedWithAMessageItHas(t *testing.T) {
	d := resumeDirect(t, "--model", "nope")
	d.again(1, "continue")
	d.again(4, "more")
	d.answer("session/load", `{}`)
	d.fail(d.sent["session/set_model"], "Unknown model ID: nope")
	d.fail(d.sent["session/prompt"], "Session not found: ")
	d.want("refused", "took 1", "refused 4")
}

func TestDirectAnswersEveryRequest(t *testing.T) {
	for _, tc := range []struct{ request, answer, want string }{
		{`{"id":7,"method":"session/request_permission","params":{"toolCall":{"title":"rm"},"options":[{"optionId":"y","kind":"allow_once"},{"optionId":"n","kind":"reject_once"}]}}`,
			`{"jsonrpc":"2.0","id":7,"result":{"outcome":{"outcome":"selected","optionId":"n"}}}`, "needs answer"},
		{`{"id":"p","method":"session/request_permission","params":{}}`,
			`{"jsonrpc":"2.0","id":"p","result":{"outcome":{"outcome":"cancelled"}}}`, "needs answer"},
		{`{"id":8,"method":"elicitation/create","params":{"message":"Which?"}}`,
			`{"jsonrpc":"2.0","id":8,"result":{"action":"decline"}}`, "needs answer"},
		{`{"id":9,"method":"fs/read_text_file","params":{"path":"/x"}}`,
			`{"jsonrpc":"2.0","id":9,"error":{"code":-32601,"message":"mate does not serve fs/read_text_file"}}`, ""},
		{`{"id":0,"method":"terminal/create"}`,
			`{"jsonrpc":"2.0","id":0,"error":{"code":-32601,"message":"mate does not serve terminal/create"}}`, ""},
	} {
		d := openDirect(t)
		events, answer := d.conn.Read([]byte(tc.request))
		if len(answer) != 1 || !sameJSON(t, answer[0], []byte(tc.answer)) {
			t.Errorf("%s answered with %s", tc.request, answer)
		}
		if got := strings.Join(directWords(events), " "); got != tc.want {
			t.Errorf("%s gave %q, want %q", tc.request, got, tc.want)
		}
	}
}

func TestDirectReadsPastWhatItDoesNotKnow(t *testing.T) {
	d := openDirect(t)
	for _, line := range []string{
		"", "Warning: something", "[]", "7", "{}", `{"id":null,"result":{}}`, `{"id":99,"result":{}}`, `{"id":"x","result":{}}`,
		`{"method":"session/update","params":{"sessionId":"another","update":{"sessionUpdate":"agent_message_chunk","messageId":"step-1","content":{"type":"text","text":"x"}}}}`,
		`{"method":"session/update","params":{"sessionId":"` + directSession + `","update":{"sessionUpdate":"plan","entries":[]}}}`,
		`{"method":"_antigravity/news","params":{}}`,
	} {
		if events, answer := d.conn.Read([]byte(line)); len(events) != 0 || len(answer) != 0 {
			t.Errorf("%q gave %v and %s", line, directWords(events), answer)
		}
	}
}

func TestDirectNeedOf(t *testing.T) {
	for why, want := range map[string]harness.DirectNeed{
		"Authentication required":                                          harness.NeedSignIn,
		"agent executor error: Error 401, Status: UNAUTHENTICATED":         harness.NeedSignIn,
		"Error 400, Message: API key not valid":                            harness.NeedSignIn,
		"Error 429, Message: slow down, Status: RESOURCE_EXHAUSTED":        harness.NeedQuota,
		"individual quota reached":                                         harness.NeedQuota,
		"5-hour usage limit reached":                                       harness.NeedQuota,
		"Error 403, Message: no permission, Status: PERMISSION_DENIED":     "",
		"Error 503, Message: The model is overloaded, Status: UNAVAILABLE": "",
		"the turn was interrupted":                                           "",
		"":                                                                 "",
	} {
		var got harness.DirectNeed
		if events := needOf(why); len(events) > 0 {
			got = events[0].Need
		}
		if got != want {
			t.Errorf("%q needs %q, want %q", why, got, want)
		}
	}
}
