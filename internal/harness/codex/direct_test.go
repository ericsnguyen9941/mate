package codex

import (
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

// directResumeID is a session id a launch resumes.
const directResumeID = "11111111-2222-3333-4444-555555555555"

func newDirect(t *testing.T, launch ...string) ([]string, harness.DirectConn) {
	t.Helper()
	c := Codex{}.Capabilities().Direct
	if !c.Verified() {
		t.Fatalf("Direct is %s", c.Status)
	}
	l, err := c.Impl.Direct(harness.DirectSpec{Launch: append([]string{directBypass}, launch...), Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	return l.Args, l.Conn
}

// directWords names each event, one word or two, in order.
func directWords(events []harness.DirectEvent) []string {
	var words []string
	for _, e := range events {
		word := string(e.Kind)
		switch e.Kind {
		case harness.DirectTook:
			word += " " + strings.TrimLeft(e.ID[strings.LastIndex(e.ID, "-")+1:], "0")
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
		case harness.DirectRefused:
			if e.ID != "" {
				word += " " + strings.TrimLeft(e.ID[strings.LastIndex(e.ID, "-")+1:], "0")
			}
		}
		words = append(words, word)
	}
	return words
}

// replayDirect repeats a recording: what the conn was asked, what Codex
// answered, and, when the recording has them, the lines the conn wrote, which
// it must write again. The recordings are of codex-cli 0.180.0, trimmed to
// the fields read here, with the paths replaced. Those named service and
// signed-out talked to a real model service. The others are the same
// app-server behind a scripted model, which is what their messages are for:
// `FG c` calls the shell with c, `SAY x` answers x.
func replayDirect(t *testing.T, conn harness.DirectConn, file string, writes bool) []harness.DirectEvent {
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
			Read      json.RawMessage
			Write     json.RawMessage
		}
		if err := json.Unmarshal([]byte(line), &step); err != nil {
			t.Fatal(err)
		}
		switch {
		case step.Write != nil:
			if len(wrote) == 0 {
				t.Fatalf("%s:%d: the conn did not write %s", file, i+1, step.Write)
			}
			if !sameJSON(t, wrote[0], step.Write) {
				t.Fatalf("%s:%d: wrote %s\nwant %s", file, i+1, wrote[0], step.Write)
			}
			wrote = wrote[1:]
			continue
		case writes && len(wrote) != 0:
			t.Fatalf("%s:%d: the conn also wrote %s", file, i+1, wrote)
		}
		var lines [][]byte
		switch {
		case step.Say != nil:
			lines = conn.Say(*step.Say)
		case step.Interrupt:
			lines = conn.Interrupt()
		case step.Read != nil:
			var got []harness.DirectEvent
			got, lines = conn.Read(step.Read)
			events = append(events, got...)
		default:
			lines = conn.Open()
		}
		wrote = append(wrote, lines...)
	}
	checkDirectTurns(t, events)
	return events
}

// checkDirectTurns is what the contract says of every conversation: a turn
// has one end, and nothing begins before the last one ended.
func checkDirectTurns(t *testing.T, events []harness.DirectEvent) {
	t.Helper()
	turning := false
	for _, e := range events {
		switch e.Kind {
		case harness.DirectTurn, harness.DirectTurnEnd:
			if turning == (e.Kind == harness.DirectTurn) {
				t.Errorf("a %s out of place in %v", e.Kind, directWords(events))
			}
			turning = !turning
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

func TestDirectArgs(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(CodexInstructionPath(cwd), []byte("the brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	launch, err := Codex{}.Build(t.Context(), harness.AgentSpec{Role: harness.RoleCrew, Cwd: cwd, Model: "m1", Effort: harness.EffortLow, ResumeSessionID: directResumeID})
	if err != nil {
		t.Fatal(err)
	}
	l, err := codexDirect{}.Direct(harness.DirectSpec{Launch: launch.Args(), Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"app-server", "-c", "check_for_update_on_startup=false", "-c", "project_doc_max_bytes=131072",
		"-c", `projects={"` + cwd + `"={trust_level="trusted"}}`,
	}
	if !slices.Equal(l.Args, want) || len(l.Omitted) != 0 || len(l.Env) != 0 {
		t.Errorf("args = %q, omitted %v, env %v; want %q", l.Args, l.Omitted, l.Env, want)
	}
	// The rest of the launch belongs to the thread.
	l.Conn.Open()
	_, lines := l.Conn.Read([]byte(`{"id":1,"result":{}}`))
	thread := []byte(`{"id":2,"method":"thread/resume","params":{"threadId":"` + directResumeID + `","excludeTurns":true,"cwd":"` + cwd + `",
		"approvalPolicy":"never","sandbox":"danger-full-access","model":"m1","config":{"model_reasoning_effort":"low"}}}`)
	if len(lines) != 2 || !sameJSON(t, lines[1], thread) {
		t.Errorf("opened the thread with %s", lines)
	}
}

func TestDirectRefusesALaunchItCannotCarry(t *testing.T) {
	for name, launch := range map[string][]string{
		"no bypass":         {"-m", "m1"},
		"an unknown flag":   {directBypass, "--search"},
		"a prompt":          {directBypass, "do this"},
		"a flag's value":    {directBypass, "-c"},
		"not key=value":     {directBypass, "-c", "model"},
		"an ignored model":  {directBypass, "-c", "model=m1"},
		"resume without id": {"resume", directBypass},
		"resume --last":     {"resume", directBypass, "--last"},
		"an id, not resume": {directBypass, directResumeID},
	} {
		if l, err := (codexDirect{}).Direct(harness.DirectSpec{Launch: launch, Cwd: "/repo"}); err == nil {
			t.Errorf("%s: %q became %q", name, launch, l.Args)
		}
	}
	if _, err := (codexDirect{}).Direct(harness.DirectSpec{Launch: []string{directBypass}, Cwd: "repo"}); err == nil {
		t.Error("a relative directory was accepted")
	}
}

// One process: three messages in one turn, a turn interrupted in a command
// while a message waits to join it, the calls Codex reports as items of their
// own, and an interrupt that comes before its turn has started.
func TestDirectReadsARecordedSession(t *testing.T) {
	_, conn := newDirect(t, "-m", "gpt-6.3-astra", "-c", `model_reasoning_effort="low"`)
	events := replayDirect(t, conn, "direct-0.180.0.jsonl", true)
	wantDirect(t, events,
		"opened",
		"turn", "took 1", "took 2", "took 3", "step exec_command echo 'it is' $HOME | cat", "step_end error=false", "said three", "turn_end failed=false",
		// The fifth message was accepted into the fourth's turn, which
		// dropped it.
		"turn", "took 4", "step exec_command sleep 4917", "step_end error=true", "turn_end failed=true",
		"turn", "took 5", "said five", "turn_end failed=false",
		"turn", "took 6", "step mcp__labmcp__bad ", "step_end error=true", "step apply_patch /repo/new.txt", "step_end error=false",
		"step web_search golang", "step_end error=false", "said searched", "turn_end failed=false",
		"turn", "took 7", "turn_end failed=true",
	)
	if e := events[0]; e.SessionID != "01a2c6d2-1813-7ee1-8401-2ce53b49d3f6" || e.Model != "gpt-6.3-astra" {
		t.Errorf("opened %+v", e)
	}
	if e := events[len(events)-1]; e.Text != "the turn was interrupted" {
		t.Errorf("ended with %q", e.Text)
	}
}

// A real model: it takes the second message in the middle of its command, and
// the turn that is interrupted ends when the command has.
func TestDirectReadsARealModelsSession(t *testing.T) {
	_, conn := newDirect(t, "-c", `model_reasoning_effort="low"`)
	wantDirect(t, replayDirect(t, conn, "direct-0.180.0-service.jsonl", true),
		"opened",
		"turn", "took 1", "said I’ll run `sleep 12` and wait for it to finish.", "step exec_command sleep 12", "took 2", "step_end error=false", "said HERON-42 MARCO", "turn_end failed=false",
		"turn", "took 3", "said I’ll run `sleep 4917` and wait for it to finish.", "step exec_command sleep 4917", "step_end error=true", "turn_end failed=true")

	_, conn = newDirect(t, "-c", `model_reasoning_effort="low"`)
	conn.(*directConn).launch.resume = recordedThread(t, "direct-0.180.0-service-resumed.jsonl")
	wantDirect(t, replayDirect(t, conn, "direct-0.180.0-service-resumed.jsonl", true),
		"opened", "took 2", "turn", "took 4", "said MARCO", "turn_end failed=false")
}

// The process before was killed while message 2's command ran and message 3
// waited to join. All three are given again, and only 3 is said again.
func TestDirectDoesNotRepeatWhatTheSessionHas(t *testing.T) {
	_, conn := newDirect(t, "-m", "gpt-6.3-astra", "-c", `model_reasoning_effort="low"`)
	conn.(*directConn).launch.resume = recordedThread(t, "direct-0.180.0-resumed.jsonl")
	wantDirect(t, replayDirect(t, conn, "direct-0.180.0-resumed.jsonl", true),
		"opened", "took 2", "turn", "took 1", "took 3", "took 4", "said 2 of SAY three", "turn_end failed=false")
}

// recordedThread is the thread a recording opened.
func recordedThread(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(data), `"excludeTurns":true`)
	_, rest, _ = strings.Cut(rest, `"threadId":"`)
	id, _, _ := strings.Cut(rest, `"`)
	return id
}

// The sub-agent's steps are not the Crew's, but its command ends with the
// interrupt as the Crew's own does.
func TestDirectInterruptsSubAgents(t *testing.T) {
	_, conn := newDirect(t, "-m", "gpt-6.3-astra", "-c", `model_reasoning_effort="low"`)
	wantDirect(t, replayDirect(t, conn, "direct-0.180.0-subagent.jsonl", true),
		"opened",
		"turn", "took 1", "step spawn_agent /root/sub_1", "step_end error=false", "step exec_command sleep 4921", "step_end error=true", "turn_end failed=true",
		"turn", "took 2", "said two", "turn_end failed=false")
}

func TestDirectSaysWhyASessionDidNotOpen(t *testing.T) {
	_, conn := newDirect(t, "-m", "gpt-6.3-astra", "-c", `model_reasoning_effort="low"`)
	conn.(*directConn).launch.resume = recordedThread(t, "direct-0.180.0-refused.jsonl")
	events := replayDirect(t, conn, "direct-0.180.0-refused.jsonl", true)
	wantDirect(t, events, "refused", "refused 1", "refused 2")
	for _, e := range events {
		if !strings.Contains(e.Text, "no rollout found for thread id") {
			t.Errorf("%+v does not say why", e)
		}
	}
}

// A used-up limit fails at once; a server error is retried twice first, and
// those errors end nothing.
func TestDirectTurnsThatFail(t *testing.T) {
	_, conn := newDirect(t, "-m", "gpt-6.3-astra", "-c", `model_reasoning_effort="low"`)
	events := replayDirect(t, conn, "direct-0.180.0-errors.jsonl", true)
	wantDirect(t, events,
		"opened", "turn", "took 1", "needs quota", "turn_end failed=true", "turn", "took 2", "turn_end failed=true")
	if e := events[3]; !strings.Contains(e.Text, "usage limit") {
		t.Errorf("needs %+v", e)
	}
	if e := events[len(events)-1]; !strings.Contains(e.Text, "high demand") {
		t.Errorf("ended with %q", e.Text)
	}
}

// Recorded from the real service with a login it had revoked.
func TestDirectSignedOutNeedsAPerson(t *testing.T) {
	_, conn := newDirect(t)
	conn.Open()
	conn.Say(harness.DirectMessage{ID: "dead-1", Text: "hello"})
	events := replayDirect(t, conn, "direct-0.180.0-signed-out.jsonl", false)
	wantDirect(t, events, "opened", "turn", "took 1", "needs sign_in", "turn_end failed=true")
}

// directTalk drives a conn by hand on a thread named T.
type directTalk struct {
	t      *testing.T
	conn   *directConn
	wrote  []string
	events []harness.DirectEvent
}

func openDirect(t *testing.T) *directTalk {
	t.Helper()
	_, conn := newDirect(t)
	d := &directTalk{t: t, conn: conn.(*directConn)}
	d.conn.Open()
	d.read(`{"id":1,"result":{}}`)
	d.read(`{"id":2,"result":{"model":"m1","thread":{"id":"T"}}}`)
	d.wrote, d.events = nil, nil
	return d
}

// keep names each line written by its method and what it is about.
func (d *directTalk) keep(lines [][]byte) {
	d.t.Helper()
	for _, line := range lines {
		var r struct {
			ID     int
			Method string
			Params struct {
				ThreadID, TurnID, ExpectedTurnID, ClientUserMessageID, Cursor string
			}
		}
		if err := json.Unmarshal(line, &r); err != nil {
			d.t.Fatal(err)
		}
		p := r.Params
		d.wrote = append(d.wrote, strings.Join(strings.Fields(fmt.Sprintf("%d %s %s %s", r.ID, r.Method, p.TurnID+p.ExpectedTurnID+p.Cursor, p.ClientUserMessageID)), " "))
	}
}

func (d *directTalk) read(lines ...string) {
	d.t.Helper()
	for _, line := range lines {
		events, answer := d.conn.Read([]byte(line))
		d.events = append(d.events, events...)
		d.keep(answer)
	}
}

func (d *directTalk) say(id string) {
	d.keep(d.conn.Say(harness.DirectMessage{ID: id, Text: "text of " + id}))
}
func (d *directTalk) interrupt() int { lines := d.conn.Interrupt(); d.keep(lines); return len(lines) }

func turnLine(thread, method, turn, rest string) string {
	return fmt.Sprintf(`{"method":"turn/%s","params":{"threadId":%q,"turn":{"id":%q%s}}}`, method, thread, turn, rest)
}

func started(turn string) string { return turnLine("T", "started", turn, "") }
func ended(turn, status string) string {
	return turnLine("T", "completed", turn, `,"status":"`+status+`"`)
}

func hasMessage(id string) string {
	return fmt.Sprintf(`{"method":"item/completed","params":{"threadId":"T","item":{"type":"userMessage","clientId":%q}}}`, id)
}

func command(when, id string) string {
	return fmt.Sprintf(`{"method":"item/%s","params":{"threadId":"T","item":{"type":"commandExecution","id":%q,"command":"/bin/zsh -lc 'sleep 300'","status":"failed"}}}`, when, id)
}

// want checks and forgets what was written and reported since the last one.
func (d *directTalk) want(when string, wrote, events []string) {
	d.t.Helper()
	if !slices.Equal(d.wrote, wrote) {
		d.t.Errorf("%s: wrote %q, want %q", when, d.wrote, wrote)
	}
	if got := directWords(d.events); !slices.Equal(got, events) {
		d.t.Errorf("%s: events %q, want %q", when, got, events)
	}
	d.wrote, d.events = nil, nil
}

func TestDirectAnAnswerIsNoProofOfAMessage(t *testing.T) {
	d := openDirect(t)
	d.say("m-1")
	d.read(`{"id":3,"result":{"turn":{"id":"A"}}}`, started("A"))
	d.want("answered", []string{"3 turn/start m-1"}, []string{"turn"})
	d.read(hasMessage("m-1"), hasMessage("m-1"))
	d.want("recorded", nil, []string{"took 1"})
}

func TestDirectGivesOneMessageAtATime(t *testing.T) {
	d := openDirect(t)
	d.say("m-1")
	d.say("m-2")
	d.say("m-3")
	d.want("before the answer", []string{"3 turn/start m-1"}, nil)
	d.read(`{"id":3,"result":{"turn":{"id":"A"}}}`)
	d.want("the turn is known", []string{"4 turn/steer A m-2"}, nil)
	d.read(`{"id":4,"result":{"turnId":"A"}}`)
	d.want("the second is accepted", []string{"5 turn/steer A m-3"}, nil)
}

// Either line may come first when a message is steered into a turn that ends.
func TestDirectAMessageTooLateForItsTurnStartsTheNext(t *testing.T) {
	refusal := `{"id":4,"error":{"code":-32600,"message":"no active turn to steer"}}`
	for name, lines := range map[string][]string{
		"the refusal first": {refusal, ended("A", "completed")},
		"the end first":     {ended("A", "completed"), refusal},
	} {
		d := openDirect(t)
		d.say("m-1")
		d.read(`{"id":3,"result":{"turn":{"id":"A"}}}`, started("A"), hasMessage("m-1"))
		d.say("m-2")
		d.say("m-3")
		d.want(name, []string{"3 turn/start m-1", "4 turn/steer A m-2"}, []string{"turn", "took 1"})
		d.read(lines...)
		d.want(name, []string{"5 turn/start m-2"}, []string{"turn_end failed=false"})
		d.read(`{"id":5,"result":{"turn":{"id":"B"}}}`)
		d.want(name, []string{"6 turn/steer B m-3"}, nil)
	}
}

// Accepted into a turn is not in it: Codex drops a message it did not reach.
func TestDirectAMessageItsTurnNeverReachedIsGivenAgain(t *testing.T) {
	d := openDirect(t)
	d.say("m-1")
	d.read(`{"id":3,"result":{"turn":{"id":"A"}}}`, started("A"), hasMessage("m-1"))
	d.say("m-2")
	d.read(`{"id":4,"result":{"turnId":"A"}}`)
	d.want("steered", []string{"3 turn/start m-1", "4 turn/steer A m-2"}, []string{"turn", "took 1"})
	d.read(ended("A", "failed"))
	d.want("ended", []string{"5 turn/start m-2"}, []string{"turn_end failed=true"})
}

// The answer to a steer can name a turn whose end was read before it.
func TestDirectAnAnswerAfterTheTurnsEnd(t *testing.T) {
	d := openDirect(t)
	d.say("m-1")
	d.read(`{"id":3,"result":{"turn":{"id":"A"}}}`, started("A"), hasMessage("m-1"))
	d.say("m-2")
	d.read(ended("A", "completed"), `{"id":4,"result":{"turnId":"A"}}`)
	d.want("answered late", []string{"3 turn/start m-1", "4 turn/steer A m-2", "5 turn/start m-2"}, []string{"turn", "took 1", "turn_end failed=false"})
}

// A turn that ends before its own message was in it would do so again.
func TestDirectAMessageItsOwnTurnRefusedIsNotRepeated(t *testing.T) {
	d := openDirect(t)
	d.say("m-1")
	d.read(`{"id":3,"result":{"turn":{"id":"A"}}}`, started("A"), ended("A", "completed"))
	d.want("ended", []string{"3 turn/start m-1"}, []string{"turn", "refused 1", "turn_end failed=false"})
	d.say("m-2")
	d.read(`{"id":4,"error":{"code":-32600,"message":"no"}}`)
	d.want("refused", []string{"4 turn/start m-2"}, []string{"refused 2"})
}

// Codex refuses an interrupt until the turn has started, and then runs the
// turn to its end.
func TestDirectAnInterruptWaitsForTheTurnToStart(t *testing.T) {
	d := openDirect(t)
	if n := d.interrupt(); n != 0 {
		t.Errorf("an interrupt with nothing running wrote %d lines", n)
	}
	d.say("m-1")
	d.interrupt()
	d.say("m-2")
	d.read(`{"id":3,"result":{"turn":{"id":"A"}}}`)
	d.want("not started", []string{"3 turn/start m-1"}, nil)
	d.read(started("A"))
	d.want("started", []string{"4 turn/interrupt A"}, []string{"turn"})
	d.read(hasMessage("m-1"), `{"id":4,"result":{}}`, ended("A", "interrupted"))
	d.want("interrupted", []string{"5 thread/backgroundTerminals/clean"}, []string{"took 1"})
	d.read(`{"id":5,"result":{}}`)
	d.want("cleaned", []string{"6 turn/start m-2"}, []string{"turn_end failed=true"})
}

// startCommand is a turn A with a command c running in it.
func startCommand(t *testing.T) *directTalk {
	d := openDirect(t)
	d.say("m-1")
	d.read(`{"id":3,"result":{"turn":{"id":"A"}}}`, started("A"), hasMessage("m-1"), command("started", "c"))
	d.want("started", []string{"3 turn/start m-1"}, []string{"turn", "took 1", "step exec_command sleep 300"})
	return d
}

// The clean is answered while the commands still run.
func TestDirectATurnEndsWhenItsCommandsHave(t *testing.T) {
	d := startCommand(t)
	d.interrupt()
	d.read(ended("A", "interrupted"), `{"id":4,"result":{}}`, `{"id":5,"result":{}}`)
	d.want("cleaned", []string{"4 turn/interrupt A", "5 thread/backgroundTerminals/clean"}, nil)
	d.interrupt()
	d.want("asked again", []string{"6 thread/backgroundTerminals/clean"}, nil)
	d.read(command("completed", "c"))
	d.want("gone, the second clean unanswered", nil, []string{"step_end error=true"})
	d.read(`{"id":6,"result":{}}`)
	d.want("answered", nil, []string{"turn_end failed=true"})
}

func TestDirectACommandThatStartsAfterTheClean(t *testing.T) {
	d := startCommand(t)
	d.interrupt()
	d.read(ended("A", "interrupted"), `{"id":4,"result":{}}`, `{"id":5,"result":{}}`, command("started", "late"), command("completed", "c"))
	d.want("another command", []string{"4 turn/interrupt A", "5 thread/backgroundTerminals/clean", "6 thread/backgroundTerminals/clean"},
		[]string{"step exec_command sleep 300", "step_end error=true"})
	d.read(`{"id":6,"result":{}}`, command("completed", "late"))
	d.want("gone", nil, []string{"step_end error=true", "turn_end failed=true"})
}

func TestDirectACleanThatFailsStillEndsTheTurn(t *testing.T) {
	d := startCommand(t)
	d.interrupt()
	d.read(ended("A", "interrupted"), `{"id":5,"error":{"code":-32601,"message":"no such method"}}`)
	end := d.events[len(d.events)-1]
	if want := "the turn was interrupted; Codex did not end the commands it left running: no such method"; end.Text != want {
		t.Errorf("ended with %q, want %q", end.Text, want)
	}
	d.want("ended", []string{"4 turn/interrupt A", "5 thread/backgroundTerminals/clean"}, []string{"turn_end failed=true"})
}

func TestDirectAnInterruptCodexRefuses(t *testing.T) {
	d := startCommand(t)
	d.interrupt()
	d.read(`{"id":4,"error":{"code":-32603,"message":"internal error"}}`)
	d.want("refused", []string{"4 turn/interrupt A"}, []string{"refused"})
	d.say("m-2")
	d.want("goes on", []string{"5 turn/steer A m-2"}, nil)

	// A turn that ended by itself is no refusal.
	d = startCommand(t)
	d.interrupt()
	d.read(`{"id":4,"error":{"code":-32600,"message":"no active turn to interrupt"}}`, ended("A", "completed"), command("completed", "c"), `{"id":5,"result":{}}`)
	d.want("ended by itself", []string{"4 turn/interrupt A", "5 thread/backgroundTerminals/clean"}, []string{"step_end error=true", "turn_end failed=false"})
}

// A stopped conn keeps what Codex has not taken, and a turn Codex starts by
// itself does not go on.
func TestDirectStopGivesNothingMore(t *testing.T) {
	d := startCommand(t)
	d.say("m-2")
	d.say("m-3")
	d.keep(d.conn.Stop())
	d.want("stopped", []string{"4 turn/steer A m-2", "5 turn/interrupt A"}, nil)
	d.read(`{"id":4,"result":{"turnId":"A"}}`, `{"id":5,"result":{}}`, ended("A", "interrupted"), `{"id":6,"result":{}}`, command("completed", "c"))
	d.want("ended", []string{"6 thread/backgroundTerminals/clean"}, []string{"step_end error=true", "turn_end failed=true"})
	d.say("m-4")
	d.read(started("B"))
	d.want("a turn of its own", []string{"7 turn/interrupt B"}, []string{"turn"})
}

// With a goal set, Codex starts the next turn itself.
func TestDirectATurnCodexStartsWhileStopping(t *testing.T) {
	d := startCommand(t)
	d.interrupt()
	d.read(ended("A", "interrupted"), started("B"), `{"id":5,"result":{}}`, command("completed", "c"))
	d.want("another turn", []string{"4 turn/interrupt A", "5 thread/backgroundTerminals/clean", "6 turn/interrupt B"}, []string{"step_end error=true"})
	d.read(ended("B", "interrupted"), `{"id":7,"result":{}}`)
	d.want("ended", []string{"7 thread/backgroundTerminals/clean"}, []string{"turn_end failed=true"})

	d.read(started("C"), ended("C", "completed"))
	d.want("one of its own", nil, []string{"turn", "turn_end failed=false"})
}

// A command that outlives a turn that ended by itself wakes nothing when it
// ends, so it is not background work a caller may wait for.
func TestDirectACommandLeftRunning(t *testing.T) {
	d := startCommand(t)
	d.read(ended("A", "completed"))
	d.want("ended", nil, []string{"turn_end failed=false"})
	if n := d.interrupt(); n != 0 {
		t.Errorf("an interrupt with no turn wrote %d lines", n)
	}
	d.say("m-2")
	d.read(`{"id":4,"result":{"turn":{"id":"B"}}}`, started("B"), hasMessage("m-2"))
	d.interrupt()
	d.read(ended("B", "interrupted"), `{"id":6,"result":{}}`)
	d.want("the next turn's interrupt waits for it", []string{"4 turn/start m-2", "5 turn/interrupt B", "6 thread/backgroundTerminals/clean"}, []string{"turn", "took 2"})
	d.read(command("completed", "c"))
	d.want("gone", nil, []string{"step_end error=true", "turn_end failed=true"})
}

func TestDirectLooksThroughTheHistory(t *testing.T) {
	_, conn := newDirect(t)
	d := &directTalk{t: t, conn: conn.(*directConn)}
	d.conn.launch.resume = "T"
	d.conn.Open()
	d.keep(d.conn.Say(harness.DirectMessage{ID: "m-1", Text: "x", Again: true}))
	d.say("m-2")
	d.read(`{"id":1,"result":{}}`, `{"id":2,"result":{"model":"m1","thread":{"id":"T"}}}`)
	d.want("opened", []string{"0 initialized", "2 thread/resume", "3 thread/turns/list"}, []string{"opened"})
	d.read(`{"id":3,"result":{"data":[{"items":[{"type":"userMessage","clientId":"other"}]}],"nextCursor":"p2"}}`)
	d.want("not on the first page", []string{"4 thread/turns/list p2"}, nil)
	d.read(`{"id":4,"error":{"code":-32603,"message":"cannot read"}}`)
	d.want("a message said twice is the lesser harm", []string{"5 turn/start m-1"}, nil)

	// A new session has nothing to look through.
	d = openDirect(t)
	d.keep(d.conn.Say(harness.DirectMessage{ID: "m-1", Text: "x", Again: true}))
	d.want("a new session", []string{"3 turn/start m-1"}, nil)
}

func TestDirectNeeds(t *testing.T) {
	for info, want := range map[string]harness.DirectNeed{
		`"unauthorized"`:              harness.NeedSignIn,
		`"usageLimitExceeded"`:        harness.NeedQuota,
		`"rateLimitExceeded"`:         harness.NeedQuota,
		`"contextWindowExceeded"`:     "",
		`"serverOverloaded"`:          "",
		`"internalServerError"`:       "",
		`"other"`:                     "",
		`null`:                        "",
		`"projectSpendLimitExceeded"`: harness.NeedQuota,
		`{"httpConnectionFailed":{"httpStatusCode":401}}`:          harness.NeedSignIn,
		`{"httpConnectionFailed":{"httpStatusCode":402}}`:          harness.NeedQuota,
		`{"httpConnectionFailed":{"httpStatusCode":403}}`:          "",
		`{"httpConnectionFailed":{"httpStatusCode":null}}`:         "",
		`{"responseTooManyFailedAttempts":{"httpStatusCode":429}}`: harness.NeedQuota,
		`{"responseStreamDisconnected":{"httpStatusCode":500}}`:    "",
		`{"activeTurnNotSteerable":{"turnKind":"review"}}`:         "",
	} {
		d := openDirect(t)
		d.read(started("A"),
			`{"method":"error","params":{"threadId":"T","willRetry":true,"error":{"message":"Reconnecting... 1/5","codexErrorInfo":`+info+`}}}`,
			turnLine("T", "completed", "A", `,"status":"failed","error":{"message":"words","codexErrorInfo":`+info+`}`))
		words := []string{"turn", "turn_end failed=true"}
		if want != "" {
			words = []string{"turn", "needs " + string(want), "turn_end failed=true"}
		}
		if end := d.events[len(d.events)-1]; end.Text != "words" {
			t.Errorf("%s: ended with %q", info, end.Text)
		}
		d.want(info, nil, words)
	}
}

func TestDirectAnswersEveryRequest(t *testing.T) {
	for method, c := range map[string]struct{ params, answer, text string }{
		// Recorded with the feature default_mode_request_user_input on: the
		// model read the answer and the turn went on.
		"item/tool/requestUserInput": {
			`{"questions":[{"id":"q1","question":"Which color?"}]}`,
			`{"answers":{"q1":{"answers":["` + directNobody + `"]}}}`, "Which color?",
		},
		// The rest never came under the bypass; the shapes are the schema's.
		"mcpServer/elicitation/request":         {`{"serverName":"s","message":"Which?"}`, `{"action":"decline","content":null,"_meta":null}`, "s: Which?"},
		"item/commandExecution/requestApproval": {`{"command":"/bin/zsh -lc 'rm x'","reason":"why"}`, `{"decision":"decline"}`, "item/commandExecution/requestApproval: rm x: why"},
		"item/fileChange/requestApproval":       {`{}`, `{"decision":"decline"}`, "item/fileChange/requestApproval"},
		"item/permissions/requestApproval":      {`{"reason":"why"}`, `{"permissions":{},"scope":"turn"}`, "item/permissions/requestApproval: why"},
		"execCommandApproval":                   {`{"command":["rm","x"]}`, `{"decision":{"denied":{"rejection":"` + directNobody + `"}}}`, "execCommandApproval: rm x"},
		"applyPatchApproval":                    {`{}`, `{"decision":{"denied":{"rejection":"` + directNobody + `"}}}`, "applyPatchApproval"},
	} {
		d := openDirect(t)
		events, answer := d.conn.Read([]byte(`{"id":0,"method":"` + method + `","params":` + c.params + `}`))
		if len(answer) != 1 || !sameJSON(t, answer[0], []byte(`{"id":0,"result":`+c.answer+`}`)) {
			t.Errorf("%s: answered %s", method, answer)
		}
		if len(events) != 1 || events[0].Need != harness.NeedAnswer || events[0].Text != c.text {
			t.Errorf("%s: events %+v, want text %q", method, events, c.text)
		}
	}
	d := openDirect(t)
	events, answer := d.conn.Read([]byte(`{"id":"r1","method":"currentTime/read","params":{}}`))
	if len(events) != 0 || len(answer) != 1 || !strings.Contains(string(answer[0]), `"error"`) || !strings.Contains(string(answer[0]), `"id":"r1"`) {
		t.Errorf("an unknown request: events %+v, answered %s", events, answer)
	}
}

// request_user_input_async is a message with questions in it, and the turn
// goes on.
func TestDirectAQuestionThatWaitsForNobody(t *testing.T) {
	d := openDirect(t)
	d.read(`{"method":"item/completed","params":{"threadId":"T","item":{"type":"agentMessage","id":"m","text":"I have a question.","questions":[{"title":"Which color?"}]}}}`)
	if len(d.events) != 2 || d.events[1].Text != "Which color?" {
		t.Errorf("events %+v", d.events)
	}
	d.want("asked", nil, []string{"said I have a question.", "needs answer"})
}

func TestDirectIgnoresWhatIsNotTheCrews(t *testing.T) {
	d := openDirect(t)
	d.read(
		`not json`, `[]`, `{}`, `{"id":99,"result":{}}`, `{"id":"x","result":{}}`,
		turnLine("SUB", "started", "S", ""),
		`{"method":"item/completed","params":{"threadId":"SUB","item":{"type":"agentMessage","text":"mine"}}}`,
		turnLine("SUB", "completed", "S", `,"status":"completed"`),
		`{"method":"item/agentMessage/delta","params":{"threadId":"T","delta":"par"}}`,
		`{"method":"item/completed","params":{"threadId":"T","item":{"type":"reasoning","id":"r"}}}`,
	)
	d.want("noise", nil, nil)
}

func TestShellScript(t *testing.T) {
	for command, want := range map[string]string{
		// As recorded.
		`/bin/zsh -lc "echo 'it is' "'$HOME | cat'`: `echo 'it is' $HOME | cat`,
		`/bin/zsh -lc 'sleep 300'`:                  `sleep 300`,
		`/bin/zsh -lc ls`:                           `ls`,
		`/bin/bash -c "a \"b\" \\ \$c"`:             `a "b" \ $c`,
		"/bin/zsh -lc 'one\ntwo'":                   "one\ntwo",
		`git status`:                                `git status`,
		`/bin/zsh -lc 'open`:                        `/bin/zsh -lc 'open`,
		`python3 -c a b`:                            `python3 -c a b`,
		``:                                          ``,
	} {
		if got := shellScript(command); got != want {
			t.Errorf("shellScript(%s) = %q, want %q", command, got, want)
		}
	}
}
