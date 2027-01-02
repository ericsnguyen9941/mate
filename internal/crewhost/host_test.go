package crewhost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/platform"
)

func TestHostHoldsAnAgentFromItsFirstMessageToItsStop(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "hello")
	eventually(t, "the first turn ends", func() bool {
		s := h.State()
		return s.Briefed && s.Status == StatusIdle
	})
	if s := h.State(); s.SessionID != "s1" || s.Model != "fake-1" || s.Unsent != 0 || s.PID != os.Getpid() || s.AgentPID <= 0 || s.Version != ProtocolVersion {
		t.Errorf("state = %+v", s)
	}
	if got, err := h.Say(NewID(), "work", patience); err != nil || got != Took {
		t.Fatalf("Say = %q, %v", got, err)
	}
	eventually(t, "the turn shows its step", func() bool {
		s := h.State()
		return s.Status == StatusWorking && s.Step == "Fake work"
	})
	if got, err := h.Say(NewID(), "one more thing", patience); err != nil || got != Took {
		t.Fatalf("Say into a running turn = %q, %v", got, err)
	}
	if !h.Interrupt() {
		t.Error("Interrupt found no turn")
	}
	eventually(t, "the interrupted turn ends", func() bool {
		s := h.State()
		return s.Status == StatusIdle && s.Failed == "interrupted" && s.Step == ""
	})
	if h.Interrupt() {
		t.Error("Interrupt found a turn in an idle agent")
	}
	if alive, asked := Alive(context.Background(), c.dir); !alive || !asked {
		t.Errorf("Alive = %v, %v while the host runs", alive, asked)
	}
	if _, err := Start(Options{CrewDir: c.dir, Launch: h.opts.Launch, Agent: fakeDirect{}, Env: os.Environ()}); err != ErrHeld {
		t.Errorf("a second host: %v, want ErrHeld", err)
	}

	if forced := h.Stop(patience); forced != "" {
		t.Errorf("Stop forced: %s", forced)
	}
	<-h.ended
	if alive, asked := Alive(context.Background(), c.dir); alive || !asked {
		t.Errorf("Alive = %v, %v after the stop", alive, asked)
	}
	for _, name := range []string{SocketName, agentName} {
		if exists(c.dir, name) {
			t.Errorf("%s is left after a clean stop", name)
		}
	}
	items, err := Tail(c.dir, 100)
	if err != nil {
		t.Fatal(err)
	}
	if last := items[len(items)-1]; last.Kind != ItemExit || last.Text != "code 0" || last.Failed {
		t.Errorf("the log ends with %+v", last)
	}
	text := Text(items, 0)
	for _, want := range []string{"> hello", "echo hello", "$ Fake: work", "turn ended: interrupted", "agent exited: code 0"} {
		if !strings.Contains(text, want) {
			t.Errorf("the log lacks %q:\n%s", want, text)
		}
	}
	out, _ := os.ReadFile(OutputPath(c.dir))
	if !strings.Contains(string(out), "holds "+os.Args[0]) || !strings.Contains(string(out), "ends: the agent's end: code 0") {
		t.Errorf("host.log does not say when it started and why it ended:\n%s", out)
	}
}

func TestStartNamesWhatTheChannelCannotCarry(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	var out syncBuffer
	h, err := Start(Options{CrewDir: c.dir, Launch: c.launch("env FAKE_DIRECT"), Agent: fakeDirect{omitted: []string{"--effort high"}}, Env: os.Environ(), Stderr: &out})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = h.Run(context.Background()) }()
	eventually(t, "the agent runs with the channel's environment", func() bool {
		items, _ := Tail(c.dir, 100)
		return strings.Contains(Text(items, 0), "FAKE_DIRECT=yes")
	})
	if !strings.Contains(out.String(), "--effort high") {
		t.Errorf("host.log does not name what was omitted:\n%s", out.String())
	}
}

func TestStartRefusesWhatItCannotRunBeforeAnyAgentDoes(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(c *crew, l *Launch){
		"a launch the channel cannot carry": func(_ *crew, l *Launch) { l.Args = append(l.Args, "--refuse") },
		"a program that is not there":       func(c *crew, l *Launch) { l.Program = filepath.Join(c.dir, "nothing") },
		"a program not on the PATH":         func(_ *crew, l *Launch) { l.Program = "mate-test-no-such-program" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCrew(t)
			l := c.launch("hello")
			change(c, &l)
			l = c.written(l)
			if _, err := Start(Options{CrewDir: c.dir, Launch: l, Agent: fakeDirect{}, Env: os.Environ()}); err == nil {
				t.Fatal("it started")
			}
			if exists(c.dir, agentName) || exists(c.dir, SocketName) || c.told() != nil {
				t.Error("something of a host is left")
			}
			if alive, _ := Alive(context.Background(), c.dir); alive {
				t.Error("the crew is still held")
			}
		})
	}
}

func TestAMessageSaidTwiceReachesTheAgentOnce(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "hello", "slow")
	id := NewID()
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if got, err := h.Say(id, "once", patience); err != nil || got != Took {
				t.Errorf("Say = %q, %v", got, err)
			}
		})
	}
	wg.Wait()
	if got, err := h.Say(id, "once", 0); err != nil || got != Took {
		t.Errorf("Say again after it was taken = %q, %v", got, err)
	}
	if got, want := c.told(), []string{"false hello", "false once"}; !slices.Equal(got, want) {
		t.Errorf("the agent has %q, want %q", got, want)
	}
}

// The host is killed with the message on its disk and not taken. The caller
// says it again, to nobody and then to the next host.
func TestAMessageOutlivesAKilledHost(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	p := c.run("hello", "deaf")
	id := NewID()
	if got, err := c.say(id, "do not lose me", 0); err != nil || got != Kept {
		t.Fatalf("Say = %q, %v, want kept", got, err)
	}
	if got := c.kept(); !slices.Equal(got, []string{"do not lose me"}) {
		t.Fatalf("on disk: %q", got)
	}
	p.kill(t)
	if _, err := c.say(id, "do not lose me", 0); err == nil || Refused(err) {
		t.Errorf("Say to a dead host: %v, want an error that is no refusal", err)
	}
	c.run("and again")
	if got, err := c.say(id, "do not lose me", patience); err != nil || got != Took {
		t.Errorf("Say again to the next host = %q, %v", got, err)
	}
	if got, want := c.told(), []string{"false hello", "false and again", "true do not lose me"}; !slices.Equal(got, want) {
		t.Errorf("the agents have %q, want %q", got, want)
	}
	if got := c.kept(); len(got) != 0 {
		t.Errorf("still on disk: %q", got)
	}
}

// The host is killed after the agent took the message and before it could
// say so: the next one gives it again, marked, and the session has it once.
func TestAMessageTakenUnheardIsMarkedAgain(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	p := c.run("hello", "mute")
	id := NewID()
	if got, err := c.say(id, "heard", 0); err != nil || got != Kept {
		t.Fatalf("Say = %q, %v, want kept", got, err)
	}
	eventually(t, "the agent has it", func() bool { return len(c.told()) == 2 })
	p.kill(t)
	c.run("next")
	if got, err := c.say(id, "heard", patience); err != nil || got != Took {
		t.Errorf("Say again = %q, %v", got, err)
	}
	if got, want := c.told(), []string{"false hello", "false heard", "false next"}; !slices.Equal(got, want) {
		t.Errorf("the session has %q, want %q", got, want)
	}
}

func TestAMessageIsKeptWhenTheAgentEndsFirst(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "hello", "deaf")
	said := make(chan Delivery, 1)
	go func() {
		got, err := h.Say(NewID(), "wait for me", patience)
		if err != nil {
			t.Error(err)
		}
		said <- got
	}()
	eventually(t, "the message is on disk", func() bool { return len(c.kept()) == 1 })
	if err := platform.Signal(h.State().AgentPID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if got := <-said; got != Kept {
		t.Errorf("Say = %q, want kept", got)
	}
	<-h.ended
	if got := c.kept(); !slices.Equal(got, []string{"wait for me"}) {
		t.Errorf("on disk: %q", got)
	}
	if _, err := h.Say(NewID(), "too late", patience); err == nil {
		t.Error("an ended host took a message")
	}
	if got := c.kept(); len(got) != 1 {
		t.Errorf("on disk after a refusal: %q", got)
	}
}

func TestARefusedMessageIsNotKept(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "hello")
	if _, err := h.Say(NewID(), "refuse", patience); err == nil || !strings.Contains(err.Error(), "not today") {
		t.Errorf("Say = %v, want the agent's own words", err)
	}
	if got := c.kept(); len(got) != 0 {
		t.Errorf("on disk: %q", got)
	}
	for _, bad := range [][2]string{{"", "text"}, {NewID(), " \n"}} {
		if _, err := h.Say(bad[0], bad[1], 0); err == nil {
			t.Errorf("Say(%q, %q) was taken", bad[0], bad[1])
		}
	}
	// A disk that does not take the message: the agent must not get what the
	// caller was told is nowhere.
	if err := os.Mkdir(filepath.Join(c.dir, MessagesName+".tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Say(NewID(), "unkept", patience); err == nil {
		t.Error("a message that could not be kept was taken")
	}
	_ = os.Remove(filepath.Join(c.dir, MessagesName+".tmp"))
	if got, err := h.Say(NewID(), "kept", patience); err != nil || got != Took {
		t.Errorf("Say = %q, %v", got, err)
	}
	if got := c.told(); slices.Contains(got, "false unkept") {
		t.Errorf("the agent has %q", got)
	}
}

// refusedUnheard is a Crew whose agent refused a message after its sender
// was told Kept, and then ended the turn the message had waited for.
func refusedUnheard(t *testing.T) (c *crew, h hosted, id string) {
	t.Helper()
	c = newCrew(t)
	h = c.hold(nil, "work", "holds")
	eventually(t, "the turn runs", func() bool { return h.State().Status == StatusWorking })
	id = NewID()
	if got, err := h.Say(id, "refuse this\nat first", 0); err != nil || got != Kept {
		t.Fatalf("Say = %q, %v, want kept", got, err)
	}
	h.Interrupt()
	eventually(t, "the refusal shows", func() bool { return len(h.State().RefusedMessages) > 0 })
	return c, h, id
}

func TestAMessageRefusedUnheardStaysUntilItIsTaken(t *testing.T) {
	t.Parallel()
	c, h, id := refusedUnheard(t)
	// A later turn clears the reason, not the message.
	if _, err := h.Say(NewID(), "another", patience); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the other turn has begun and ended", func() bool {
		s := h.State()
		return s.Refused == "" && s.Status == StatusIdle
	})
	s, err := c.state()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.RefusedMessages) != 1 || s.Unsent != 1 || s.Refused != "" {
		t.Fatalf("state = %+v", s)
	}
	if m := s.RefusedMessages[0]; m.ID != id || m.Text != "refuse this\nat first" || m.Sum != Sum(m.Text) || m.Why != "not today" || m.At.IsZero() {
		t.Errorf("refused message = %+v", m)
	}
	if got, want := c.kept(), []string{"refuse this\nat first"}; !slices.Equal(got, want) {
		t.Errorf("on disk: %q, want %q", got, want)
	}
	items, err := Tail(c.dir, 100)
	if err != nil {
		t.Fatal(err)
	}
	if text := Text(items[len(items)-5:], 0); !strings.Contains(text, "!! refused: not today\n") || !strings.Contains(text, "the message: refuse this\n") || !strings.Contains(text, "at first\n") {
		t.Errorf("the log does not say what was refused:\n%s", text)
	}

	// Said again with somebody listening, it is given again. A refusal that
	// is heard is the end of it.
	if _, err := c.say(id, "", patience); err == nil {
		t.Error("an empty message was taken")
	}
	c.heal()
	if got, err := c.say(id, "refuse this\nat first", patience); err != nil || got != Took {
		t.Errorf("Say again = %q, %v", got, err)
	}
	if s := h.State(); len(s.RefusedMessages) != 0 || s.Unsent != 0 {
		t.Errorf("state after it was taken = %+v", s)
	}
	if got := c.kept(); len(got) != 0 {
		t.Errorf("still on disk: %q", got)
	}
	if got, want := c.told(), []string{"false work", "false another", "false refuse this at first"}; !slices.Equal(got, want) {
		t.Errorf("the agent has %q, want %q", got, want)
	}
}

func TestARefusalThatIsHeardAtLastDropsTheMessage(t *testing.T) {
	t.Parallel()
	c, h, id := refusedUnheard(t)
	if _, err := h.Say(id, "refuse this\nat first", patience); err == nil || !strings.Contains(err.Error(), "not today") {
		t.Errorf("Say again = %v, want the agent's own words", err)
	}
	if s := h.State(); len(s.RefusedMessages) != 0 || s.Unsent != 0 || len(c.kept()) != 0 {
		t.Errorf("state = %+v, on disk %q", s, c.kept())
	}
}

// A refusal that races the sender's patience: who was told Kept has the
// message on disk, who heard the refusal has not.
func TestARefusalIsHeardOrTheMessageKept(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "hello")
	var wg sync.WaitGroup
	var mu sync.Mutex
	kept, heard := []string{}, 0
	for i := range 40 {
		wg.Go(func() {
			text := fmt.Sprintf("refuse %d", i)
			got, err := h.Say(NewID(), text, time.Duration(i)*2*time.Millisecond)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				heard++
			case got == Kept:
				kept = append(kept, text)
			default:
				t.Errorf("Say = %q for a message the agent refuses", got)
			}
		})
	}
	wg.Wait()
	eventually(t, "every message is refused", func() bool { return len(h.State().RefusedMessages) == h.State().Unsent })
	got := c.kept()
	slices.Sort(got)
	slices.Sort(kept)
	if !slices.Equal(got, kept) {
		t.Errorf("on disk: %q, want what was said to be kept: %q (%d refusals heard)", got, kept, heard)
	}
}

func TestTheNextHostGivesARefusedMessage(t *testing.T) {
	t.Parallel()
	c, h, id := refusedUnheard(t)
	within(t, "Stop", func() {
		if forced := h.Stop(patience); forced != "" {
			t.Errorf("Stop forced: %s", forced)
		}
	})
	<-h.ended
	c.heal()
	h = c.hold(nil, "back", "holds")
	eventually(t, "nothing is unsent", func() bool { return h.State().Unsent == 0 })
	if got, err := h.Say(id, "refuse this\nat first", patience); err != nil || got != Took {
		t.Errorf("Say again = %q, %v", got, err)
	}
	if got, want := c.told(), []string{"false work", "false back", "true refuse this at first"}; !slices.Equal(got, want) || len(c.kept()) != 0 {
		t.Errorf("the agents have %q, want %q; on disk %q", got, want, c.kept())
	}
}

// The launch's first message has no sender to hear that it was refused.
func TestARefusedFirstMessageShows(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "refuse the brief")
	eventually(t, "the refusal shows", func() bool { return len(h.State().RefusedMessages) > 0 })
	s := h.State()
	if s.Briefed || s.RefusedMessages[0].Text != "refuse the brief" {
		t.Errorf("state = %+v", s)
	}
	c.heal()
	if got, err := h.Say(s.RefusedMessages[0].ID, "refuse the brief", patience); err != nil || got != Took || !h.State().Briefed {
		t.Errorf("Say again = %q, %v; state %+v", got, err, h.State())
	}
}

// An agent that could not open its session runs on, as Codex does, and is of
// no use: it is ended, and the messages it had no session for are not lost
// as refused.
func TestASessionThatDoesNotOpenEndsTheHostAndKeepsTheMessages(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	id := NewID()
	if err := writeJSON(filepath.Join(c.dir, MessagesName), messages{Unsent: []*message{{ID: id, Text: "left over"}}}); err != nil {
		t.Fatal(err)
	}
	h := c.hold(nil, "hello", "shut")
	agent := h.agent
	within(t, "the host of an agent with no session", func() { <-h.ended })
	wantGone(t, "the agent", agent)
	if got, want := c.kept(), []string{"left over"}; !slices.Equal(got, want) {
		t.Errorf("on disk: %q, want %q", got, want)
	}
	items, _ := Tail(c.dir, 100)
	if last := items[len(items)-1]; last.Kind != ItemExit || !last.Failed || !strings.Contains(Text(items, 0), "refused: the session is gone") {
		t.Errorf("the log does not say why:\n%s", Text(items, 0))
	}
	out, _ := os.ReadFile(OutputPath(c.dir))
	if !strings.Contains(string(out), "did not open: the session is gone") {
		t.Errorf("host.log does not say why:\n%s", out)
	}

	h = c.hold(nil, "once more")
	if got, err := h.Say(id, "left over", patience); err != nil || got != Took {
		t.Errorf("Say again = %q, %v", got, err)
	}
	if got, want := c.told(), []string{"false once more", "true left over"}; !slices.Equal(got, want) {
		t.Errorf("the agents have %q, want %q", got, want)
	}
}

// The agent exits by itself while a command of its runs: the command goes
// too, and a process that left the agent's tree with its pipes open does
// not make the host believe the agent lives.
func TestAnAgentThatExitsTakesItsCommandsAndFreesTheHost(t *testing.T) {
	t.Parallel()
	for name, stderr := range map[string]*syncBuffer{"a file for stderr": nil, "a pipe for stderr": {}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCrew(t)
			var h hosted
			if stderr == nil {
				h = c.hold(nil, "run soft")
			} else {
				h = c.hold(stderr, "run soft")
			}
			command := c.sleeper(1)
			c.recorded(command)
			if got, err := h.Say(NewID(), "orphan tough", patience); err != nil || got != Took {
				t.Fatalf("Say = %q, %v", got, err)
			}
			c.sleeper(2)
			if _, err := h.Say(NewID(), "exit 7", patience); err != nil {
				t.Fatal(err)
			}
			within(t, "the host of an agent whose pipes are still held", func() { <-h.ended })
			wantGone(t, "the agent's command", command)
			if exists(c.dir, agentName) {
				t.Error("agent.json is left")
			}
			items, _ := Tail(c.dir, 1)
			if len(items) != 1 || items[0].Text != "exit status 7" || !items[0].Failed {
				t.Errorf("the log ends with %+v", items)
			}
		})
	}
}

func TestStopEndsWhatTheAgentRunsInASessionOfItsOwn(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "run soft")
	soft := c.sleeper(1)
	if _, err := h.Say(NewID(), "run tough", patience); err != nil {
		t.Fatal(err)
	}
	tough := c.sleeper(2)
	within(t, "Stop", func() {
		if forced := h.Stop(patience); forced != "" {
			t.Errorf("Stop forced: %s", forced)
		}
	})
	wantGone(t, "a command", soft)
	wantGone(t, "a command that ignores SIGTERM", tough)
}

// A daemon the agent's command started and left to init is nobody's by the
// time the agent ends, whatever an earlier look saw below the command: it may
// be a build server, or the captain's core.
func TestADaemonOutlivesTheCrew(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(c *crew, h hosted, daemon proc){
		"a stop right after its command ended": func(_ *crew, h hosted, _ proc) { h.Stop(patience) },
		"the agent exits later": func(c *crew, h hosted, daemon proc) {
			eventually(c.t, "agent.json has let the daemon go", func() bool {
				rec, err := readAgentRecord(c.dir)
				return err == nil && rec != nil && !slices.ContainsFunc(rec.Running, func(p proc) bool { return p.PID == daemon.PID })
			})
			if _, err := h.Say(NewID(), "exit 0", patience); err != nil {
				c.t.Error(err)
			}
		},
		"the agent is killed before the next look": func(c *crew, h hosted, daemon proc) {
			_ = platform.Signal(h.State().AgentPID, syscall.SIGKILL)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCrew(t)
			h := c.hold(nil, "daemon soft")
			daemon := c.sleeper(1)
			c.recorded(daemon)
			if err := os.WriteFile(filepath.Join(c.dir, "ready"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the command ends", func() bool { return h.State().Status == StatusIdle })
			within(t, "the end", func() {
				end(c, h, daemon)
				<-h.ended
			})
			if !running(t, daemon) {
				t.Error("the daemon was ended with the crew")
			}
		})
	}
}

// The same with a host that was killed: the next stop, or host, goes by a note
// that names the daemon.
func TestADaemonOutlivesAKilledHost(t *testing.T) {
	t.Parallel()
	for name, agentEnds := range map[string]bool{"and an agent that runs on": false, "and its agent": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newCrew(t)
			c.launch("daemon soft", "stay")
			p := c.start(nil)
			daemon := c.sleeper(1)
			c.recorded(daemon)
			s, err := c.state()
			if err != nil {
				t.Fatal(err)
			}
			agent := c.process(s.AgentPID)
			p.kill(t)
			launcher := daemonParent(t, daemon)
			if err := os.WriteFile(filepath.Join(c.dir, "ready"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the launcher ends", func() bool { return !running(t, launcher) })
			if agentEnds {
				_ = platform.Signal(agent.PID, syscall.SIGKILL)
				eventually(t, "the agent ends", func() bool { return !running(t, agent) })
			}
			if _, err := End(context.Background(), c.dir, 0); err != nil {
				t.Fatal(err)
			}
			wantGone(t, "the agent", agent)
			if !running(t, daemon) {
				t.Error("the daemon was ended with the crew")
			}
		})
	}
}

func daemonParent(t *testing.T, p proc) proc {
	t.Helper()
	all, err := listProcs()
	if err != nil {
		t.Fatal(err)
	}
	return all[all[p.PID].PPID]
}

func TestStopEndsAnAgentThatWillNot(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "work", "stubborn", "stay", "tough")
	eventually(t, "the turn runs", func() bool { return h.State().Status == StatusWorking })
	agent := c.process(h.State().AgentPID)
	within(t, "Stop", func() {
		if forced := h.Stop(100 * time.Millisecond); !strings.Contains(forced, "SIGKILL") {
			t.Errorf("forced = %q, want it to name SIGKILL", forced)
		}
	})
	wantGone(t, "the agent", agent)
	<-h.ended
}

// A stop that comes before the first message's turn has started: the turn is
// interrupted when it does, not worked through to its end.
func TestStopInterruptsATurnThatIsOnItsWay(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"slow", "late"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			c := newCrew(t)
			h := c.hold(nil, "work", when)
			if when == "late" {
				eventually(t, "the message is taken", func() bool { return h.State().Briefed })
			}
			within(t, "Stop", func() {
				if forced := h.Stop(patience / 2); forced != "" {
					t.Errorf("Stop forced: %s", forced)
				}
			})
		})
	}
}

// A stop with messages waiting for the turn to end: none is taken only to be
// cut off, and the next host gives each once.
func TestStopLeavesWaitingMessagesToTheNextHost(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "work", "holds")
	eventually(t, "the turn runs", func() bool { return h.State().Status == StatusWorking })
	ids := []string{NewID(), NewID()}
	for i, text := range []string{"one", "two"} {
		if got, err := h.Say(ids[i], text, 0); err != nil || got != Kept {
			t.Fatalf("Say = %q, %v, want kept", got, err)
		}
	}
	within(t, "Stop", func() {
		if forced := h.Stop(patience / 2); forced != "" {
			t.Errorf("Stop forced: %s", forced)
		}
	})
	<-h.ended
	if got, want := c.told(), []string{"false work"}; !slices.Equal(got, want) {
		t.Errorf("the stopped agent has %q, want %q", got, want)
	}
	if got, want := c.kept(), []string{"one", "two"}; !slices.Equal(got, want) {
		t.Fatalf("on disk: %q, want %q", got, want)
	}

	h = c.hold(nil, "back", "holds")
	for i, text := range []string{"one", "two"} {
		if got, err := h.Say(ids[i], text, patience); err != nil || got != Took {
			t.Errorf("Say %s again = %q, %v", text, got, err)
		}
	}
	if got, want := c.told(), []string{"false work", "false back", "true one", "true two"}; !slices.Equal(got, want) {
		t.Errorf("the agents have %q, want %q", got, want)
	}
	if got := c.kept(); len(got) != 0 {
		t.Errorf("still on disk: %q", got)
	}
}

func TestEveryStopIsAnswered(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	c.run("work", "stubborn")
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			d := Dial(c.dir)
			forced, err := d.Stop(context.Background(), 200*time.Millisecond)
			if err != nil || !strings.Contains(forced, "SIGTERM") {
				t.Errorf("Stop = %q, %v", forced, err)
			}
		})
	}
	within(t, "the stops", wg.Wait)
}

// Everything that ends a host, at once and with messages coming in: it ends,
// nothing of it runs on, and each message is with the agent or on disk or
// was refused.
func TestEndingsRace(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"signal the host", "kill the agent", "stop only"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			c := newCrew(t)
			p := c.run("run soft")
			s, err := c.state()
			if err != nil {
				t.Fatal(err)
			}
			agent, command := c.process(s.AgentPID), c.sleeper(1)
			c.recorded(command)
			var wg sync.WaitGroup
			var mu sync.Mutex
			var accepted []string
			for _, text := range []string{"a", "b", "c", "d"} {
				wg.Go(func() {
					if _, err := c.say(NewID(), text, time.Second); err == nil {
						mu.Lock()
						accepted = append(accepted, text)
						mu.Unlock()
					}
				})
			}
			for range 2 {
				wg.Go(func() { _, _ = Dial(c.dir).Stop(context.Background(), time.Second) })
			}
			wg.Go(func() {
				switch how {
				case "signal the host":
					_ = platform.Signal(p.pid, syscall.SIGTERM)
				case "kill the agent":
					_ = platform.Signal(agent.PID, syscall.SIGKILL)
				}
			})
			within(t, "the endings", func() { wg.Wait(); <-p.ended })
			wantGone(t, "the agent", agent)
			wantGone(t, "its command", command)
			have := append(c.told(), c.kept()...)
			for _, text := range accepted {
				if !slices.ContainsFunc(have, func(h string) bool { return h == text || strings.HasSuffix(h, " "+text) }) {
					t.Errorf("message %q was accepted and is nowhere: %q", text, have)
				}
			}
		})
	}
}

func TestTheHostEndsItsAgentOnASignal(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	p := c.run("work")
	s, err := c.state()
	if err != nil {
		t.Fatal(err)
	}
	agent := c.process(s.AgentPID)
	if err := platform.Signal(p.pid, syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	within(t, "the signalled host", func() { <-p.ended })
	wantGone(t, "the agent", agent)
	out, _ := os.ReadFile(OutputPath(c.dir))
	if !strings.Contains(string(out), "ends: it was told to end") {
		t.Errorf("host.log does not say why it ended:\n%s", out)
	}
}

func TestStatusFollowsTheEvents(t *testing.T) {
	t.Parallel()
	h := &Host{looks: make(chan struct{}, 1), outReady: make(chan struct{}, 1), conn: &fakeConn{}}
	for _, step := range []struct {
		line string
		want Status
	}{
		{"noise", StatusStarting}, {"opened s", StatusIdle}, {"turn", StatusWorking}, {"background 2", StatusWorking},
		{"turn_end", StatusBackground}, {"background 0", StatusIdle}, {"turn", StatusWorking}, {"needs the allowance is used up", StatusWorking},
		{"turn_end limit", StatusNeeds}, {"turn", StatusWorking}, {"turn_end", StatusIdle},
	} {
		h.read([]byte(step.line))
		if got := h.State().Status; got != step.want {
			t.Errorf("after %q: %s, want %s", step.line, got, step.want)
		}
	}
	h.apply(time.Now(), harness.DirectEvent{Kind: harness.DirectNeeds, Need: harness.NeedAnswer, Text: "red or blue?"})
	if got := h.State().Need; got != "" {
		t.Errorf("a question already answered leaves the need %q", got)
	}
}

// What spawn asks before it says a line again: whether this conversation has
// it, whether a host still owes it, or neither.
func TestFindTellsWhoHasAMessage(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	in := func(conversation, prompt string, mode ...string) hosted {
		l := c.launch(prompt, mode...)
		l.Conversation = conversation
		h, err := Start(Options{CrewDir: c.dir, Launch: c.written(l), Agent: fakeDirect{}, Env: os.Environ()})
		if err != nil {
			t.Fatal(err)
		}
		r := hosted{Host: h, ended: make(chan struct{})}
		go func() { defer close(r.ended); _ = h.Run(context.Background()) }()
		return r
	}
	client := Dial(c.dir)
	find := func(when, id string, want Delivery) {
		t.Helper()
		if got, err := client.Find(context.Background(), id); err != nil || got != want {
			t.Errorf("%s: Find = %q, %v, want %q", when, got, err, want)
		}
	}
	stop := func(h hosted) {
		t.Helper()
		within(t, "Stop", func() { h.Stop(patience); <-h.ended })
	}
	took, kept := NewID(), NewID()

	h := in("one", "work", "holds")
	eventually(t, "the turn runs", func() bool { return h.State().Status == StatusWorking })
	if got, err := client.Say(context.Background(), kept, "later", 0); err != nil || got != Kept {
		t.Fatalf("Say = %q, %v", got, err)
	}
	find("unsent", kept, Kept)
	find("never said", took, "")
	stop(h)
	if got, err := Unsent(c.dir); err != nil || !slices.Equal(got, []string{"later"}) {
		t.Errorf("Unsent = %q, %v", got, err)
	}

	h = in("one", "hello")
	if got, err := client.Say(context.Background(), took, "more", patience); err != nil || got != Took {
		t.Fatalf("Say = %q, %v", got, err)
	}
	eventually(t, "nothing is unsent", func() bool { return h.State().Unsent == 0 })
	stop(h)
	h = in("one", "resumed")
	find("taken from an earlier host of the conversation", took, Took)
	stop(h)
	h = in("two", "fresh")
	find("taken in another conversation", took, "")
	stop(h)
	if got, err := Unsent(c.dir); err != nil || got != nil {
		t.Errorf("Unsent = %q, %v, want none", got, err)
	}
}

func TestAnUntakenPromptIsToldUntilAnAgentTakesOne(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	want := func(when, prompt string) {
		t.Helper()
		if got, err := UntakenPrompt(c.dir); err != nil || got != prompt {
			t.Errorf("%s: UntakenPrompt = %q, %v, want %q", when, got, err, prompt)
		}
	}
	end := func() {
		t.Helper()
		if _, err := End(context.Background(), c.dir, 0); err != nil {
			t.Fatal(err)
		}
	}
	want("no launch", "")
	c.launch("one")
	want("a launch no host held", "one")
	end()
	want("after its stop", "one")
	h := c.hold(nil, "two", "mute")
	want("while the agent does not take it", "two")
	end()
	<-h.ended
	want("after its host", "two")
	h = c.hold(nil, "three")
	eventually(t, "the agent has it", func() bool { return h.State().Briefed })
	want("taken", "")
	end()
	<-h.ended
	want("after the stop of an agent that had it", "")
}
