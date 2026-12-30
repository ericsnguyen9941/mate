package crewhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/harness/codex"
	"github.com/nguyenngocanh94/mate/internal/platform"
)

// The test binary is also every other process of these tests: an agent, a
// command an agent runs, a host to kill -9, and what a login shell prints
// its environment with.
const (
	roleEnv      = "MATE_CREWHOST_TEST"
	roleAgent    = "agent"
	roleHost     = "host"
	roleSleep    = "sleep"
	roleOrphan   = "orphan"
	roleLauncher = "launcher"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == PrintEnvArg {
		fmt.Print(PrintEnv())
		os.Exit(0)
	}
	switch os.Getenv(roleEnv) {
	case roleAgent:
		os.Exit(fakeAgent())
	case roleHost:
		os.Exit(fakeHostProcess(os.Args[1]))
	case roleSleep:
		if len(os.Args) > 1 && os.Args[1] == "tough" {
			signal.Ignore(syscall.SIGTERM, syscall.SIGHUP)
		}
		if f, err := os.OpenFile(os.Getenv("FAKE_PIDS"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(f, os.Getpid())
			f.Close()
		}
		time.Sleep(3 * time.Minute) // a test that fails leaves nothing for long
		os.Exit(0)
	case roleOrphan:
		// Starts a sleeper and leaves it to init.
		_ = startSleeper(os.Args[1], os.Stdout, os.Stderr)
		os.Exit(0)
	case roleLauncher:
		// Starts a sleeper and leaves it to init once the test says so.
		_ = startSleeper(os.Args[1], nil, nil)
		for deadline := time.Now().Add(patience); !exists(filepath.Dir(os.Getenv("FAKE_PIDS")), "ready") && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeDirect is a harness that speaks a line protocol of words.
type fakeDirect struct{ omitted []string }

func (f fakeDirect) Direct(spec harness.DirectSpec) (harness.DirectLaunch, error) {
	if slices.Contains(spec.Launch, "--refuse") {
		return harness.DirectLaunch{}, errors.New("the fake harness cannot carry --refuse")
	}
	conn := &fakeConn{holds: slices.Contains(spec.Launch, "--holds")}
	return harness.DirectLaunch{Args: spec.Launch, Env: []harness.EnvVar{{Key: "FAKE_DIRECT", Value: "yes"}}, Conn: conn, Omitted: f.omitted}, nil
}

// fakeConn writes a message at once, as Claude's conn does, or holds the ones
// said while a turn runs and gives them one at a time after it, as Codex's
// may.
type fakeConn struct {
	turning, stopped, holds bool

	waiting []harness.DirectMessage
}

func (c *fakeConn) Open() [][]byte { return [][]byte{[]byte("open")} }

func (c *fakeConn) Say(m harness.DirectMessage) [][]byte {
	c.waiting = append(c.waiting, m)
	return c.next()
}

func (c *fakeConn) next() [][]byte {
	if c.stopped || len(c.waiting) == 0 || c.holds && c.turning {
		return nil
	}
	m := c.waiting[0]
	c.waiting = c.waiting[1:]
	return [][]byte{fmt.Appendf(nil, "say %s %v %s", m.ID, m.Again, strconv.Quote(m.Text))}
}

func (c *fakeConn) Interrupt() [][]byte {
	if !c.turning {
		return nil
	}
	return [][]byte{[]byte("interrupt")}
}

func (c *fakeConn) Stop() [][]byte {
	c.stopped = true
	return c.Interrupt()
}

func (c *fakeConn) Read(line []byte) ([]harness.DirectEvent, [][]byte) {
	var answer [][]byte
	word, rest, _ := strings.Cut(string(line), " ")
	e := harness.DirectEvent{Kind: harness.DirectEventKind(word), Text: rest}
	switch e.Kind {
	case harness.DirectOpened:
		e.SessionID, e.Model, e.Text = rest, "fake-1", ""
	case harness.DirectTook:
		e.ID, e.Text = rest, ""
	case harness.DirectTurn:
		c.turning = true
		if c.stopped {
			answer = c.Interrupt()
		}
	case harness.DirectTurnEnd:
		c.turning, e.Failed = false, rest != ""
	case harness.DirectStep:
		e.Call, e.Text = harness.ToolCall{ID: rest, Name: "Fake", Detail: "work"}, ""
	case harness.DirectStepEnd:
		e.Result, e.Text = harness.ToolResult{ID: rest}, ""
	case harness.DirectBackground:
		e.Count, _ = strconv.Atoi(rest)
		e.Text = ""
	case harness.DirectNeeds:
		e.Need = harness.NeedQuota
	case harness.DirectRefused:
		e.ID, e.Text, _ = strings.Cut(rest, " ")
	case harness.DirectSaid:
	default:
		return nil, nil
	}
	return []harness.DirectEvent{e}, append(answer, c.next()...)
}

// fakeAgent is the agent's process. Like Claude it keeps each message under
// its id in a session file (its first argument), and one that is there
// already is taken without a turn. FAKE_MODE is a list of words:
//
//	mute      it takes messages into the session and does not say so
//	deaf      it takes only the first message, and lets the others lie
//	stay      it does not exit when its stdin closes
//	tough     it ignores SIGTERM
//	stubborn  it ignores interrupts
//	slow      it opens its session only after half a second
//	late      a turn starts only a while after its message was taken
//	shut      it does not open its session, runs on and refuses every message
//
// It refuses a message that starts with "refuse" until heal was called, and
// "holds" is a word for its conn (fakeConn).
func fakeAgent() int {
	session := os.Args[1]
	if f, err := os.OpenFile(session+".ran", os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.Close() // an agent ran at all, whatever it was told
	}
	mode := func(word string) bool { return slices.Contains(strings.Fields(os.Getenv("FAKE_MODE")), word) }
	if mode("tough") {
		signal.Ignore(syscall.SIGTERM)
	}
	out := func(format string, a ...any) { fmt.Printf(format+"\n", a...) }
	taken := func(id string) bool {
		data, _ := os.ReadFile(session)
		return strings.Contains(string(data), id)
	}
	turning, told := false, 0
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		word, rest, _ := strings.Cut(in.Text(), " ")
		switch word {
		case "open":
			if mode("slow") {
				time.Sleep(500 * time.Millisecond)
			}
			if mode("shut") {
				out("refused  the session is gone")
				continue
			}
			out("opened s1")
		case "interrupt":
			if turning && !mode("stubborn") {
				turning = false
				out("turn_end interrupted")
			}
		case "say":
			id, rest, _ := strings.Cut(rest, " ")
			again, quoted, _ := strings.Cut(rest, " ")
			text, _ := strconv.Unquote(quoted)
			told++
			if told > 1 && mode("deaf") {
				continue
			}
			if mode("shut") {
				out("refused %s no session", id)
				continue
			}
			if _, err := os.Stat(session + ".healed"); err != nil && strings.HasPrefix(text, "refuse") {
				out("refused %s not today", id)
				continue
			}
			if taken(id) {
				out("took %s", id)
				continue
			}
			f, err := os.OpenFile(session, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				return 3
			}
			fmt.Fprintf(f, "%s %s %s\n", id, again, strings.ReplaceAll(text, "\n", " "))
			f.Close()
			if mode("mute") {
				continue
			}
			out("took %s", id)
			if !turning {
				if mode("late") {
					time.Sleep(300 * time.Millisecond)
				}
				out("turn")
			}
			verb, arg, _ := strings.Cut(text, " ")
			switch verb {
			case "work":
				if !turning {
					turning = true
					out("step c1")
				}
				continue
			case "run": // a command in a session of its own; arg is its manner
				out("step c1")
				_ = startSleeper(arg, nil, nil)
			case "orphan": // a command that left the agent's tree with its pipes
				cmd := exec.Command(os.Args[0], arg)
				cmd.Env = append(os.Environ(), roleEnv+"="+roleOrphan)
				cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
				_ = platform.StartNewSession(cmd)
				_ = cmd.Wait()
			case "daemon": // a command that starts another and ends once that is ready
				out("step c1")
				cmd := exec.Command(os.Args[0], arg)
				cmd.Env = append(os.Environ(), roleEnv+"="+roleLauncher)
				_ = platform.StartNewSession(cmd)
				_ = cmd.Wait()
			case "exit":
				code, _ := strconv.Atoi(arg)
				return code
			case "env":
				out("said %s=%s", arg, os.Getenv(arg))
			default:
				out("said echo %s", text)
			}
			if !turning {
				out("turn_end")
			}
		}
	}
	// Like Claude, it works a turn through before it exits.
	for turning || mode("stay") {
		time.Sleep(time.Second)
	}
	return 0
}

func startSleeper(manner string, stdout, stderr *os.File) error {
	cmd := exec.Command(os.Args[0], manner)
	cmd.Env = append(os.Environ(), roleEnv+"="+roleSleep)
	if stdout != nil {
		cmd.Stdout = stdout
	}
	if stderr != nil {
		cmd.Stderr = stderr
	}
	return platform.StartNewSession(cmd)
}

// fakeHostProcess is `mate crew host`, with the fake harness or, for a live
// test, the real one and the login shell's environment.
func fakeHostProcess(crewDir string) int {
	_ = os.Unsetenv(roleEnv)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	l, err := ReadLaunch(crewDir)
	if err == nil {
		var agent harness.DirectAgent = fakeDirect{}
		env := os.Environ()
		if l.Harness != "fake" {
			agent = claude.Claude{}.Capabilities().Direct.Impl
			if l.Harness == string(codex.KindCodex) {
				agent = codex.Codex{}.Capabilities().Direct.Impl
			}
			if env, err = LoginEnv(ctx, env); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
		}
		var h *Host
		if h, err = Start(Options{CrewDir: crewDir, Launch: l, Agent: agent, Env: env, Stderr: os.Stderr}); err == nil {
			err = h.Run(ctx)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// patience outlasts a machine that is busy with something else. A test waits
// this long only when it is about to fail.
const patience = 90 * time.Second

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(patience); !cond(); time.Sleep(15 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still not after %s: %s", patience, what)
		}
	}
}

// within fails a test whose f hangs.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(patience):
		t.Fatalf("hung: %s", what)
	}
}

// crew is one Crew's directory and what its processes left there.
type crew struct {
	t       *testing.T
	dir     string
	session string
}

func newCrew(t *testing.T) *crew {
	t.Helper()
	// t.TempDir's paths do not fit a unix socket.
	dir, err := os.MkdirTemp("", "crewhost")
	if err != nil {
		t.Fatal(err)
	}
	c := &crew{t: t, dir: dir, session: filepath.Join(dir, "session")}
	t.Cleanup(func() {
		if _, err := End(context.Background(), dir, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("clean up: %v", err)
		}
		if t.Failed() {
			for _, name := range []string{OutputName, LogName, MessagesName, agentName} {
				data, _ := os.ReadFile(filepath.Join(dir, name))
				t.Logf("%s:\n%s", name, data)
			}
		}
		os.RemoveAll(dir)
	})
	return c
}

func (c *crew) launch(prompt string, mode ...string) Launch {
	c.t.Helper()
	l := Launch{Project: "p", Crew: "c", Harness: "fake", Program: os.Args[0], Args: []string{c.session}, Dir: c.dir,
		Env: []string{roleEnv + "=" + roleAgent, "FAKE_MODE=" + strings.Join(mode, " "), "FAKE_PIDS=" + filepath.Join(c.dir, "pids")}, Prompt: prompt}
	if slices.Contains(mode, "holds") {
		l.Args = append(l.Args, "--holds")
	}
	return c.written(l)
}

// written is l as WriteLaunch leaves it for the host.
func (c *crew) written(l Launch) Launch {
	c.t.Helper()
	if err := WriteLaunch(c.dir, l); err != nil {
		c.t.Fatal(err)
	}
	l, err := ReadLaunch(c.dir)
	if err != nil {
		c.t.Fatal(err)
	}
	return l
}

// hosted is a host in this process, with its Run.
type hosted struct {
	*Host
	ended chan struct{}
}

// hold starts one. Its output, and its agent's, go to stderr, or to the
// Crew's host.log when that is nil.
func (c *crew) hold(stderr io.Writer, prompt string, mode ...string) hosted {
	c.t.Helper()
	l := c.launch(prompt, mode...)
	if stderr == nil {
		log, err := os.OpenFile(OutputPath(c.dir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			c.t.Fatal(err)
		}
		c.t.Cleanup(func() { log.Close() })
		stderr = log
	}
	h, err := Start(Options{CrewDir: c.dir, Launch: l, Agent: fakeDirect{}, Env: os.Environ(), Stderr: stderr})
	if err != nil {
		c.t.Fatal(err)
	}
	r := hosted{Host: h, ended: make(chan struct{})}
	go func() {
		defer close(r.ended)
		_ = h.Run(context.Background())
	}()
	return r
}

// hostProcess is a host in a process of its own.
type hostProcess struct {
	pid   int
	ended chan struct{}
}

// run starts one and waits until its agent has the first message. Nobody
// but this host has that one: killed earlier, it takes it along.
func (c *crew) run(prompt string, mode ...string) hostProcess {
	c.t.Helper()
	c.launch(prompt, mode...)
	p := c.start(nil)
	eventually(c.t, "the host answers", func() bool {
		s, err := c.state()
		return err == nil && s.PID == p.pid && (s.Briefed || slices.Contains(mode, "mute"))
	})
	return p
}

func (c *crew) start(env []string) hostProcess {
	c.t.Helper()
	log, err := os.OpenFile(OutputPath(c.dir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		c.t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(os.Args[0], c.dir)
	cmd.Env = append(append(os.Environ(), roleEnv+"="+roleHost), env...)
	cmd.Stdout, cmd.Stderr = log, log
	if err := platform.StartNewSession(cmd); err != nil {
		c.t.Fatal(err)
	}
	p := hostProcess{pid: cmd.Process.Pid, ended: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.ended) }()
	c.t.Cleanup(func() { _ = cmd.Process.Kill(); <-p.ended })
	return p
}

func (p hostProcess) kill(t *testing.T) {
	t.Helper()
	if err := platform.Signal(p.pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-p.ended
}

func (c *crew) state() (State, error) {
	d := Dial(c.dir)
	d.Timeout = patience
	return d.State(context.Background())
}

func (c *crew) say(id, text string, wait time.Duration) (Delivery, error) {
	d := Dial(c.dir)
	d.Timeout = patience
	return d.Say(context.Background(), id, text, wait)
}

// told are the messages the agents of the Crew hold in their session, as
// "again text", oldest first.
func (c *crew) told() []string {
	data, _ := os.ReadFile(c.session)
	var out []string
	for line := range strings.Lines(string(data)) {
		_, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		out = append(out, rest)
	}
	return out
}

// heal makes the agents of the Crew take what they refused.
func (c *crew) heal() {
	c.t.Helper()
	if err := os.WriteFile(c.session+".healed", nil, 0o600); err != nil {
		c.t.Fatal(err)
	}
}

// kept is what messages.json holds for the next host.
func (c *crew) kept() []string {
	c.t.Helper()
	data, err := os.ReadFile(filepath.Join(c.dir, MessagesName))
	if os.IsNotExist(err) {
		return nil
	}
	var box messages
	if err == nil {
		err = json.Unmarshal(data, &box)
	}
	if err != nil {
		c.t.Fatal(err)
	}
	var out []string
	for _, m := range box.Unsent {
		out = append(out, m.Text)
	}
	return out
}

// sleeper is the nth command the agents of the Crew started.
func (c *crew) sleeper(n int) proc {
	c.t.Helper()
	var pids []string
	eventually(c.t, "the agent's command runs", func() bool {
		data, _ := os.ReadFile(filepath.Join(c.dir, "pids"))
		pids = strings.Fields(string(data))
		return len(pids) >= n
	})
	pid, err := strconv.Atoi(pids[n-1])
	if err != nil {
		c.t.Fatal(err)
	}
	return c.process(pid)
}

// process is a running pid with its start; the test ends it if nobody did.
func (c *crew) process(pid int) proc {
	c.t.Helper()
	t, err := listProcs()
	if err != nil {
		c.t.Fatal(err)
	}
	p, ok := t[pid]
	if !ok {
		c.t.Fatalf("pid %d does not run", pid)
	}
	c.t.Cleanup(func() {
		if t, err := listProcs(); err == nil && t.runs(p) {
			_ = platform.Signal(p.PID, syscall.SIGKILL)
		}
	})
	return p
}

// recorded waits until agent.json names p, so whoever ends the agent next
// can know of it.
func (c *crew) recorded(p proc) {
	c.t.Helper()
	eventually(c.t, "agent.json names the agent's command", func() bool {
		rec, err := readAgentRecord(c.dir)
		return err == nil && rec != nil && slices.ContainsFunc(rec.Running, func(q proc) bool { return q.PID == p.PID })
	})
}

func running(t *testing.T, p proc) bool {
	t.Helper()
	all, err := listProcs()
	if err != nil {
		t.Fatal(err)
	}
	return all.runs(p)
}

func wantGone(t *testing.T, what string, p proc) {
	t.Helper()
	if running(t, p) {
		t.Errorf("%s (pid %d) still runs", what, p.PID)
	}
}

// syncBuffer is a Stderr that is no file.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
