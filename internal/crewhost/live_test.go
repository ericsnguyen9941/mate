package crewhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/platform"
)

func TestEndOfNothing(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	for _, dir := range []string{c.dir, filepath.Join(c.dir, "no-such-crew")} {
		if got, err := End(context.Background(), dir, 0); err != nil || got.Live || got.Forced != "" {
			t.Errorf("End(%s) = %+v, %v", dir, got, err)
		}
	}
	if left, _ := os.ReadDir(c.dir); len(left) != 0 {
		t.Errorf("End left %v in the directory of a crew no host ever held", left)
	}
}

func TestEndStopsAHealthyHost(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	p := c.run("work")
	s, err := c.state()
	if err != nil {
		t.Fatal(err)
	}
	agent := c.process(s.AgentPID)
	got, err := End(context.Background(), c.dir, patience)
	if err != nil || !got.Live || got.Forced != "" {
		t.Errorf("End = %+v, %v", got, err)
	}
	<-p.ended
	wantGone(t, "the agent", agent)
}

// A host that hangs takes the connection, as the kernel does that for it,
// and never answers.
func TestEndKillsAHostThatHangs(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	p := c.run("run soft")
	s, err := c.state()
	if err != nil {
		t.Fatal(err)
	}
	agent, command := c.process(s.AgentPID), c.sleeper(1)
	c.recorded(command)
	if err := platform.Signal(p.pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	if alive, asked := Alive(context.Background(), c.dir); !alive || !asked {
		t.Errorf("Alive = %v, %v for a host that hangs with its lock held", alive, asked)
	}
	got, err := End(context.Background(), c.dir, patience)
	if err != nil || !got.Live || !strings.Contains(got.Forced, "SIGKILL") {
		t.Errorf("End = %+v, %v", got, err)
	}
	<-p.ended
	wantGone(t, "the agent", agent)
	wantGone(t, "its command", command)
}

func TestEndEndsTheAgentOfADeadHost(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	p := c.run("run tough", "stay", "tough")
	s, err := c.state()
	if err != nil {
		t.Fatal(err)
	}
	agent, command := c.process(s.AgentPID), c.sleeper(1)
	c.recorded(command)
	p.kill(t)
	if !running(t, agent) {
		t.Fatal("the agent did not outlive its host; there is nothing to test")
	}
	if alive, asked := Alive(context.Background(), c.dir); alive || !asked {
		t.Errorf("Alive = %v, %v for a dead host", alive, asked)
	}
	got, err := End(context.Background(), c.dir, patience)
	if err != nil || !got.Live || !strings.Contains(got.Forced, "left its agent") {
		t.Errorf("End = %+v, %v", got, err)
	}
	wantGone(t, "the agent", agent)
	wantGone(t, "its command", command)
	if exists(c.dir, agentName) || exists(c.dir, SocketName) {
		t.Error("the dead host's files are left")
	}
}

// The next host does not share the session with the agent the last one left.
func TestAHostEndsTheAgentADeadOneLeft(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	p := c.run("work", "stay")
	s, err := c.state()
	if err != nil {
		t.Fatal(err)
	}
	agent := c.process(s.AgentPID)
	p.kill(t)
	c.run("next")
	wantGone(t, "the agent of the killed host", agent)
}

// askedFor is a harness that says when it is asked for its channel.
type askedFor struct {
	fakeDirect
	asked func()
}

func (a askedFor) Direct(spec harness.DirectSpec) (harness.DirectLaunch, error) {
	a.asked()
	return a.fakeDirect.Direct(spec)
}

// A harness may read what the earlier agent wrote of the session until its
// end (agy's mailbox), so it is asked after that end.
func TestTheHarnessIsAskedOnceTheEarlierAgentHasEnded(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	p := c.run("work", "stay")
	s, err := c.state()
	if err != nil {
		t.Fatal(err)
	}
	agent := c.process(s.AgentPID)
	p.kill(t)
	var asked []bool
	h, err := Start(Options{CrewDir: c.dir, Launch: c.launch("next"), Env: os.Environ(),
		Agent: askedFor{asked: func() { asked = append(asked, running(t, agent)) }}})
	if err != nil {
		t.Fatal(err)
	}
	h.Stop(patience)
	h.release()
	if !slices.Equal(asked, []bool{false}) {
		t.Errorf("asked with the earlier agent running: %v, want once, false", asked)
	}
}

// An agent that ended after its host leaves commands only the record knows.
func TestEndEndsWhatAnEndedAgentOfADeadHostLeft(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	p := c.run("run soft")
	s, err := c.state()
	if err != nil {
		t.Fatal(err)
	}
	agent, command := c.process(s.AgentPID), c.sleeper(1)
	c.recorded(command)
	p.kill(t)
	eventually(t, "the agent exits at the end of its stdin", func() bool { return !running(t, agent) })
	got, err := End(context.Background(), c.dir, 0)
	if err != nil || !got.Live || !strings.Contains(got.Forced, "commands") {
		t.Errorf("End = %+v, %v", got, err)
	}
	wantGone(t, "the command", command)
}

// sleepingHolder is a process of this test's own, to stand for a host that
// holds the lock and must not be signalled.
func sleepingHolder(t *testing.T, c *crew) proc {
	t.Helper()
	cmd := exec.Command(os.Args[0], "soft")
	cmd.Env = append(os.Environ(), roleEnv+"="+roleSleep)
	if err := platform.StartNewSession(cmd); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-ended })
	return c.process(cmd.Process.Pid)
}

// A host takes its lock and then binds its socket. A stop that comes in
// between waits for the socket: it does not signal.
func TestEndWaitsForAHostThatStarts(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	holder := sleepingHolder(t, c)
	unlock, err := takeLock(c.dir, lockHolder{proc: holder, Version: ProtocolVersion})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSocket{version: ProtocolVersion}
	go func() {
		time.Sleep(500 * time.Millisecond) // the start this test is about
		ln := fake.listen(t, c.dir)
		eventually(t, "the stop arrives", func() bool { return fake.got(opStop) })
		_ = ln.Close()
		unlock()
	}()
	got, err := End(context.Background(), c.dir, patience)
	if err != nil || !got.Live || got.Forced != "" {
		t.Errorf("End = %+v, %v", got, err)
	}
	if !running(t, holder) {
		t.Error("the host that was starting was signalled")
	}
}

// A host that is ending by itself hangs up on whoever asks it, and then lets
// the lock go. It is waited for, not signalled, and its end was a clean one.
func TestEndWaitsForAHostThatEnds(t *testing.T) {
	t.Parallel()
	for _, op := range []string{opState, opStop} {
		t.Run("hangs up on "+op, func(t *testing.T) {
			t.Parallel()
			c := newCrew(t)
			holder := sleepingHolder(t, c)
			unlock, err := takeLock(c.dir, lockHolder{proc: holder, Version: ProtocolVersion})
			if err != nil {
				t.Fatal(err)
			}
			fake := &fakeSocket{version: ProtocolVersion, hangsUpOn: op}
			ln := fake.listen(t, c.dir)
			go func() {
				eventually(t, "the stop arrives", func() bool { return fake.got(op) })
				_ = ln.Close()
				time.Sleep(300 * time.Millisecond) // the end this test is about
				unlock()
			}()
			got, err := End(context.Background(), c.dir, patience)
			if err != nil || !got.Live || got.Forced != "" {
				t.Errorf("End = %+v, %v", got, err)
			}
			if !running(t, holder) {
				t.Error("the host that was ending was signalled")
			}
		})
	}
}

// The process under the lock may be the core that ends what a dead host
// left: a second stop waits for it.
func TestTwoEndsDoNotSignalEachOther(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	p := c.run("run tough", "stay", "tough")
	s, err := c.state()
	if err != nil {
		t.Fatal(err)
	}
	agent, command := c.process(s.AgentPID), c.sleeper(1)
	c.recorded(command)
	p.kill(t)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, err := End(context.Background(), c.dir, 0); err != nil {
				t.Errorf("End: %v", err)
			}
		})
	}
	// Whoever reads the lock meanwhile finds nobody in it to signal.
	eventually(t, "a stop holds the lock", func() bool {
		holder, taken, err := held(c.dir)
		if holder.PID == os.Getpid() {
			t.Fatal("the lock names the process of a stop")
		}
		return err == nil && taken && holder.PID == 0
	})
	within(t, "the ends", wg.Wait)
	wantGone(t, "the agent", agent)
	wantGone(t, "its command", command)
}

// A lock whose pid went to another program since is no reason to signal it.
func TestEndDoesNotSignalAPidThatStartedAtAnotherTime(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	stranger := sleepingHolder(t, c)
	old := stranger
	old.Started = old.Started.Add(-time.Hour)
	if old.Start != "" {
		old.Start += "0" // Linux goes by this one
	}
	if err := writeAgentRecord(c.dir, agentRecord{proc: old, Running: []proc{old}}); err != nil {
		t.Fatal(err)
	}
	c.launch("hello")
	if got, err := End(context.Background(), c.dir, 0); err != nil || got.Live {
		t.Errorf("End = %+v, %v", got, err)
	}
	if !running(t, stranger) {
		t.Error("a process that only has the dead agent's pid was signalled")
	}
}

// A host that is slow to start, reading the login shell's environment, does
// not open an agent on a Crew stopped or launched anew meanwhile.
func TestStartRefusesAWithdrawnLaunch(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	start := func(l Launch) error {
		_, err := Start(Options{CrewDir: c.dir, Launch: l, Agent: fakeDirect{}, Env: os.Environ()})
		return err
	}
	first := c.launch("first")
	if _, err := End(context.Background(), c.dir, 0); err != nil {
		t.Fatal(err)
	}
	if err := start(first); !errors.Is(err, errWithdrawn) {
		t.Errorf("Start after the stop: %v", err)
	}
	// Word for word the same, it is another launch: this host is late, and
	// whoever wrote that one waits for its own.
	c.launch("first")
	if err := start(first); !errors.Is(err, errWithdrawn) {
		t.Errorf("Start of the launch before the last: %v", err)
	}
	if c.told() != nil {
		t.Errorf("an agent ran: %q", c.told())
	}
}

// The host is killed after it started the agent's process and before the
// record names it: the process ends without having been an agent. A ps of
// the test's own does the killing, as the host looks the pid up there.
func TestAHostKilledBeforeTheRecordLeavesNoAgent(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	bin := filepath.Join(c.dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	ps, err := exec.LookPath("ps")
	if err != nil {
		t.Fatal(err)
	}
	// The first look is for the lock, the second for the agent.
	script := fmt.Sprintf("#!/bin/sh\nif [ -e %[1]s/once ]; then : > %[1]s/twice; kill -9 $PPID; exit 1; fi\n: > %[1]s/once\nexec %[2]s \"$@\"\n", bin, ps)
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	c.launch("hello")
	p := c.start([]string{"PATH=" + bin + ":" + os.Getenv("PATH")})
	within(t, "the host that is killed", func() { <-p.ended })
	if !exists(bin, "twice") {
		t.Fatal("the host was not killed where this test means to")
	}
	if exists(c.dir, agentName) {
		t.Error("there is a record of an agent")
	}
	eventually(t, "the process behind the gate ends", func() bool {
		out, err := exec.Command(ps, "-A", "-o", "args=").Output()
		return err == nil && !strings.Contains(string(out), c.session)
	})
	if exists(c.dir, filepath.Base(c.session)+".ran") {
		t.Error("an agent ran that no record names")
	}
}

func TestATornRecordCountsOnlyInItsOwnBoot(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	path := filepath.Join(c.dir, agentName)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l := c.launch("hello")
	_, err := Start(Options{CrewDir: c.dir, Launch: l, Agent: fakeDirect{}, Env: os.Environ()})
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("Start = %v, want a refusal that names %s", err, path)
	}
	if _, err := End(context.Background(), c.dir, 0); err == nil {
		t.Error("End proved gone an agent it knows nothing of")
	}
	long := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, long, long); err != nil {
		t.Fatal(err)
	}
	h := c.hold(nil, "hello")
	eventually(t, "the agent runs", func() bool { return h.State().Briefed })
}

func TestDamagedMessagesDoNotKeepACrewClosed(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	if err := os.WriteFile(filepath.Join(c.dir, MessagesName), []byte(`{"unsent": [{"id": "x", "te`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out syncBuffer
	h := c.hold(&out, "hello")
	eventually(t, "the agent runs", func() bool { return h.State().Briefed })
	if !exists(c.dir, MessagesName+".bad") || !strings.Contains(out.String(), MessagesName+".bad") {
		t.Errorf("the damaged file was not set aside and named:\n%s", out.String())
	}
	if got, err := h.Say(NewID(), "more", patience); err != nil || got != Took {
		t.Errorf("Say = %q, %v", got, err)
	}
}

// fakeSocket is a host written by hand, of any version.
type fakeSocket struct {
	version int
	// hangsUpOn is an op it closes the connection on, without an answer.
	hangsUpOn string
	mu        sync.Mutex
	ops       []string
}

func (f *fakeSocket) got(op string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.ops {
		if o == op {
			return true
		}
	}
	return false
}

func (f *fakeSocket) listen(t *testing.T, crewDir string) net.Listener {
	ln, err := net.Listen("unix", SocketPath(crewDir))
	if err != nil {
		t.Error(err)
		return ln
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var req struct{ Op string }
			_ = json.NewDecoder(conn).Decode(&req)
			f.mu.Lock()
			f.ops = append(f.ops, req.Op)
			f.mu.Unlock()
			switch req.Op {
			case f.hangsUpOn:
			case opState:
				fmt.Fprintf(conn, `{"ok":true,"state":{"version":%d,"pid":1,"agent_pid":2,"status":"pondering","mood":["new",1]},"extra":{}}`+"\n", f.version)
			case opStop:
				fmt.Fprintln(conn, `{"ok":true}`)
			default:
				fmt.Fprintf(conn, `{"ok":true,"delivery":"took","interrupted":true}`+"\n")
			}
			conn.Close()
		}
	}()
	return ln
}

func TestAClientAsksAHostOfAnotherVersionOnlyForStateAndStop(t *testing.T) {
	t.Parallel()
	for _, version := range []int{ProtocolVersion - 1, ProtocolVersion + 1} {
		c := newCrew(t)
		fake := &fakeSocket{version: version}
		ln := fake.listen(t, c.dir)
		ctx, d := context.Background(), Dial(c.dir)
		d.Timeout = patience
		if s, err := d.State(ctx); err != nil || s.Version != version || s.Status != "pondering" {
			t.Errorf("State = %+v, %v", s, err)
		}
		if alive, asked := Alive(ctx, c.dir); !alive || !asked {
			t.Errorf("Alive = %v, %v", alive, asked)
		}
		if _, err := d.Say(ctx, NewID(), "hi", 0); !Refused(err) || !strings.Contains(err.Error(), fmt.Sprint(version)) {
			t.Errorf("Say = %v, want a refusal that names version %d", err, version)
		}
		if _, err := d.Interrupt(ctx); !Refused(err) {
			t.Errorf("Interrupt = %v, want a refusal", err)
		}
		if fake.got(opSay) || fake.got(opInterrupt) {
			t.Errorf("the host was asked %v", fake.ops)
		}
		if _, err := d.Stop(ctx, 0); err != nil {
			t.Errorf("Stop = %v", err)
		}
		ln.Close()
	}
}

func TestAHostAnswersAClientOfAnotherVersion(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "hello")
	ask := func(line string) response {
		t.Helper()
		conn, err := net.Dial("unix", SocketPath(c.dir))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		fmt.Fprintln(conn, line)
		var resp response
		if err := json.NewDecoder(conn).Decode(&resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if r := ask(`{"op":"state","version":99,"new":true}`); !r.OK || r.State == nil {
		t.Errorf("state = %+v", r)
	}
	if r := ask(`{"op":"say","version":99,"id":"x","text":"hi"}`); r.OK || !strings.Contains(r.Error, "99") {
		t.Errorf("say = %+v, want a refusal that names version 99", r)
	}
	if r := ask(`{"op":"rewind","version":99}`); r.OK || !strings.Contains(r.Error, `"rewind"`) {
		t.Errorf("an unknown op = %+v, want a refusal that names it", r)
	}
	if r := ask(`not json`); r.OK || r.Error == "" {
		t.Errorf("noise = %+v", r)
	}
	if r := ask(`{"op":"stop","wait_ms":60000}`); !r.OK || r.Forced != "" {
		t.Errorf("stop = %+v", r)
	}
	<-h.ended
}

// Somebody connects and says nothing: that keeps no ended host alive.
func TestASilentConnectionDoesNotHoldTheCrew(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	h := c.hold(nil, "hello")
	conn, err := net.Dial("unix", SocketPath(c.dir))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	eventually(t, "the agent runs", func() bool { return h.State().Briefed })
	if got, err := End(context.Background(), c.dir, patience); err != nil || got.Forced != "" {
		t.Errorf("End = %+v, %v", got, err)
	}
}

func TestTheSocketIsItsOwnersAlone(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	c.hold(nil, "hello")
	info, err := os.Stat(SocketPath(c.dir))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Type() != os.ModeSocket || info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode())
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	// The dashboard listens on the LAN with no login: nothing that reaches an
	// agent may ever be there.
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range []string{"net.Listen(", "DialContext(ctx, ", "net.Dial("} {
			for _, rest := range strings.Split(string(src), call)[1:] {
				if !strings.HasPrefix(rest, `"unix"`) {
					t.Errorf("%s: %s%.20s... is no unix socket", name, call, rest)
				}
			}
		}
		if strings.Contains(string(src), `"net/http"`) {
			t.Errorf("%s imports net/http", name)
		}
	}
}

func TestCheckSocketPathRefusesWhatTheKernelWould(t *testing.T) {
	t.Parallel()
	if err := CheckSocketPath("/" + strings.Repeat("a", maxSocketPath)); err == nil {
		t.Error("a path too long was taken")
	}
	if err := CheckSocketPath("/tmp/crew"); err != nil {
		t.Error(err)
	}
}

func TestForgetLeavesOnlyWhatPeopleRead(t *testing.T) {
	t.Parallel()
	c := newCrew(t)
	if err := Forget(c.dir); err != nil || exists(c.dir, LockName) {
		t.Errorf("Forget of a crew no host ever held: %v, or it left a lock", err)
	}
	p := c.run("run soft", "deaf")
	command := c.sleeper(1)
	c.recorded(command)
	if got, err := c.say(NewID(), "never taken", 0); err != nil || got != Kept {
		t.Fatalf("Say = %q, %v, want kept", got, err)
	}
	whole := []string{LaunchName, MessagesName, agentName, SocketName, LogName, OutputName}
	want := func(when string, names ...string) {
		t.Helper()
		for _, name := range whole {
			if there := exists(c.dir, name); there != slices.Contains(names, name) {
				t.Errorf("%s: %s is there: %v", when, name, there)
			}
		}
	}
	if err := Forget(c.dir); !errors.Is(err, ErrHeld) {
		t.Errorf("Forget of a held crew: %v, want ErrHeld", err)
	}
	want("held", whole...)

	p.kill(t)
	if err := Forget(c.dir); err == nil || !strings.Contains(err.Error(), strconv.Itoa(command.PID)) {
		t.Errorf("Forget while the agent's command runs: %v, want its pid", err)
	}
	want("with a command left", whole...)

	if _, err := End(context.Background(), c.dir, 0); err != nil {
		t.Fatal(err)
	}
	want("stopped", MessagesName, LogName, OutputName)
	if err := os.WriteFile(filepath.Join(c.dir, MessagesName+".tmp"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Forget(c.dir); err != nil {
			t.Fatal(err)
		}
		want("forgotten", LogName, OutputName)
	}
	if exists(c.dir, MessagesName+".tmp") {
		t.Error("a half-written file is left")
	}
}
