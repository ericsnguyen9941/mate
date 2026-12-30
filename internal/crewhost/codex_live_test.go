package crewhost

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/codex"
	"github.com/nguyenngocanh94/mate/internal/harness/harnesstest"
	"github.com/nguyenngocanh94/mate/internal/platform"
)

// stubModel is a model service on this machine that has Codex run command,
// or, once signedOut, refuses it as a service does a login it does not know.
type stubModel struct {
	command   string
	signedOut atomic.Bool
}

func (m *stubModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	switch {
	case !strings.HasSuffix(r.URL.Path, "/responses"):
		http.NotFound(w, r)
		return
	case m.signedOut.Load():
		http.Error(w, `{"error":{"message":"no such login","type":"invalid_request_error","code":"invalid_api_key"}}`, http.StatusUnauthorized)
		return
	}
	var asked struct {
		Input []struct{ Type string }
	}
	_ = json.Unmarshal(body, &asked)
	if n := len(asked.Input); n > 0 && asked.Input[n-1].Type == "custom_tool_call_output" {
		// The command outlasted Codex's own wait for it, and still runs.
		<-r.Context().Done()
		return
	}
	// The one tool codex-cli 0.180.0 offers its default model runs a script,
	// which calls the others.
	call := map[string]any{"type": "custom_tool_call", "call_id": NewID(), "name": "exec",
		"input": fmt.Sprintf("text(await tools.exec_command({cmd: %q, yield_time_ms: 30000}))", m.command)}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": "r"}},
		{"type": "response.output_item.done", "output_index": 0, "item": call},
		{"type": "response.completed", "response": map[string]any{"id": "r", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}},
	} {
		data, _ := json.Marshal(e)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], data)
	}
}

// TestLiveCodexCrewLeavesNothing runs the real Codex behind a host. Codex
// gives each command a process group of its own, out of reach of a signal to
// its own group, and runs on when its session did not open. The model is a
// stub: what is tested is Codex's processes, which need no login and no
// allowance. Opt in with MATE_LIVE=1.
func TestLiveCodexCrewLeavesNothing(t *testing.T) {
	harnesstest.RequireLive(t)
	leaveSession(t)
	model := &stubModel{command: "sleep 4917"}
	service := httptest.NewServer(model)
	t.Cleanup(func() { service.CloseClientConnections(); service.Close() })
	home := t.TempDir()
	t.Setenv(codex.CodexHomeEnv, home)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), fmt.Appendf(nil, `model_provider = "stub"
[model_providers.stub]
name = "stub"
base_url = "%s/v1"
wire_api = "responses"
request_max_retries = 0
stream_max_retries = 0
`, service.URL), 0o600); err != nil {
		t.Fatal(err)
	}
	program, err := exec.LookPath("codex")
	if err != nil {
		t.Fatalf("MATE_LIVE=1 but no codex CLI on PATH: %v", err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codex.CodexInstructionPath(dir), []byte("You are under test.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := newCrew(t)
	t.Cleanup(func() {
		items, _ := Tail(c.dir, 10000)
		out, _ := os.ReadFile(OutputPath(c.dir))
		t.Logf("the crew's log:\n%s\nhost.log:\n%s", Text(items, 0), out)
	})
	launch := func(prompt, session string) hostProcess {
		t.Helper()
		spec, err := codex.Codex{}.Build(context.Background(), harness.AgentSpec{Role: harness.RoleCrew, Cwd: dir, Effort: harness.EffortLow, ResumeSessionID: session})
		if err != nil {
			t.Fatal(err)
		}
		l := Launch{Project: "p", Crew: "c", Harness: string(codex.KindCodex), Program: program, Args: spec.Args(), Dir: dir, Prompt: prompt,
			Env: []string{"NO_PROXY=127.0.0.1"}}
		for _, v := range spec.Env() {
			l.Env = append(l.Env, v.Key+"="+v.Value)
		}
		if err := WriteLaunch(c.dir, l); err != nil {
			t.Fatal(err)
		}
		return c.start(nil)
	}
	// command waits for the agent's shell command and for the record of it.
	command := func(p hostProcess) (agent, command proc, session string) {
		t.Helper()
		for deadline := time.Now().Add(patience); ; time.Sleep(50 * time.Millisecond) {
			s, err := c.state()
			rec, _ := readAgentRecord(c.dir)
			if err == nil && s.PID == p.pid && rec != nil && rec.PID == s.AgentPID && strings.Contains(s.Step, model.command) {
				all, err := listProcs()
				if err != nil {
					t.Fatal(err)
				}
				out, _ := exec.Command("pgrep", "-f", "^"+model.command+"$").Output()
				for _, r := range rec.Running {
					q := all[r.PID]
					if !slices.Contains(strings.Fields(string(out)), strconv.Itoa(r.PID)) || q.PID == 0 {
						continue
					}
					if q.pgid == rec.PID {
						t.Fatalf("Codex runs %+v in its own group now", q)
					}
					return rec.proc, r, s.SessionID
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("the command does not run; state %+v, %v, record %+v", s, err, rec)
			}
		}
	}
	signal := func(sig syscall.Signal, pid int) {
		t.Helper()
		if err := platform.Signal(pid, sig); err != nil {
			t.Fatalf("signal %d: %v", pid, err)
		}
	}
	const sleep = "Run the command."

	// Codex dies with a command running, and its host lives.
	p := launch(sleep, "")
	agent, cmd, session := command(p)
	signal(syscall.SIGKILL, agent.PID)
	within(t, "the host of a killed Codex", func() { <-p.ended })
	wantGone(t, "the command of a killed Codex", cmd)

	// Both die at once: the command is left to init, and a stop finds it.
	p = launch(sleep, session)
	agent, cmd, _ = command(p)
	signal(syscall.SIGSTOP, p.pid)
	signal(syscall.SIGKILL, agent.PID)
	p.kill(t)
	time.Sleep(time.Second) // long enough for a command that would end by itself
	if !running(t, cmd) {
		t.Error("the command of a killed Codex ended by itself; nothing was left to end")
	}
	got, err := End(context.Background(), c.dir, time.Minute)
	if err != nil || !got.Live {
		t.Errorf("End = %+v, %v", got, err)
	}
	wantGone(t, "the command of a Codex killed with its host", cmd)

	// The host alone dies: Codex sees its stdin close.
	p = launch(sleep, session)
	agent, cmd, _ = command(p)
	p.kill(t)
	began := time.Now()
	eventually(t, "Codex ends with its command", func() bool { return !running(t, agent) && !running(t, cmd) })
	t.Logf("Codex and its command ended %s after their host", time.Since(began).Round(10*time.Millisecond))

	// A stop in the middle of a command.
	p = launch(sleep, session)
	agent, cmd, _ = command(p)
	began = time.Now()
	if got, err = End(context.Background(), c.dir, time.Minute); err != nil || got.Forced != "" {
		t.Errorf("End = %+v, %v", got, err)
	}
	t.Logf("the stop took %s", time.Since(began).Round(10*time.Millisecond))
	<-p.ended
	wantGone(t, "the stopped Codex", agent)
	wantGone(t, "its command", cmd)

	// A session that is not there. What an earlier host left is not lost by
	// it, and the next one gives it.
	id := NewID()
	box := messages{Unsent: []*message{{ID: id, Text: "left over", At: time.Now()}}}
	if err := writeJSON(filepath.Join(c.dir, MessagesName), box); err != nil {
		t.Fatal(err)
	}
	p = launch("hello", "00000000-0000-4000-8000-000000000000")
	within(t, "the host of a session that is not there", func() { <-p.ended })
	items, err := Tail(c.dir, 10)
	if err != nil || !strings.Contains(Text(items, 0), "refused: thread/resume") {
		t.Errorf("the log does not say why: %+v, %v", items, err)
	}
	if got := c.kept(); !slices.Equal(got, []string{"left over"}) {
		t.Errorf("on disk: %q", got)
	}

	// Signed out, Codex takes a message and fails its turn.
	model.signedOut.Store(true)
	p = launch("Reply READY.", session)
	eventually(t, "the host answers", func() bool { _, err := c.state(); return err == nil })
	if got, err := c.say(id, "left over", patience); err != nil || got != Took {
		t.Errorf("Say again = %q, %v", got, err)
	}
	var s State
	eventually(t, "Codex needs a login", func() bool { s, err = c.state(); return err == nil && s.Status == StatusNeeds })
	if s.Need != harness.NeedSignIn || s.Unsent != 0 || len(c.kept()) != 0 {
		t.Errorf("state = %+v, on disk %q", s, c.kept())
	}
	if got, err := End(context.Background(), c.dir, time.Minute); err != nil || got.Forced != "" {
		t.Errorf("End = %+v, %v", got, err)
	}
	<-p.ended
	if err := Forget(c.dir); err != nil || c.kept() != nil {
		t.Errorf("Forget: %v, on disk %q", err, c.kept())
	}
}
