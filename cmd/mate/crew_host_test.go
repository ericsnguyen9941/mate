package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// crewHostWorkspace is a workspace with a directory for the crew p/c, on a
// path short enough for its socket.
func crewHostWorkspace(t *testing.T) (ws, crewDir string) {
	t.Helper()
	ws, err := os.MkdirTemp("/tmp", "ch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(ws) })
	var out, errw bytes.Buffer
	if err := cmdInit([]string{ws}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	w, err := store.Open(ws)
	if err != nil {
		t.Fatal(err)
	}
	crewDir = w.CrewDir("p", "c")
	if err := os.MkdirAll(crewDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return ws, crewDir
}

// claudeStandIn answers every message with a turn, in Claude's own lines.
const claudeStandIn = `#!/bin/sh
while read -r line; do
  id=$(printf '%s' "$line" | sed 's/.*"uuid":"\([^"]*\)".*/\1/')
  echo '{"type":"system","subtype":"init","session_id":"s1","model":"stand-in"}'
  echo '{"type":"user","uuid":"'"$id"'","isReplay":true,"message":{"role":"user","content":"x"}}'
  echo '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"s1"}'
done
`

// Not parallel: it takes SHELL away, so the captain's own profile stays out
// of the test.
func TestCrewHostRunsTheLaunchInTheCrewsDirectory(t *testing.T) {
	t.Setenv("SHELL", "")
	ws, crewDir := crewHostWorkspace(t)
	program := filepath.Join(ws, "stand-in")
	if err := os.WriteFile(program, []byte(claudeStandIn), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := crewhost.WriteLaunch(crewDir, crewhost.Launch{Project: "p", Crew: "c", Harness: string(claude.KindClaude), Program: program, Dir: ws, Prompt: "hello"}); err != nil {
		t.Fatal(err)
	}
	var out, errw bytes.Buffer
	ended := make(chan error, 1)
	go func() { ended <- testCLI().run([]string{"crew", "host", "p", "c", "--workspace", ws}, &out, &errw) }()

	client, ctx := crewhost.Dial(crewDir), context.Background()
	deadline := time.Now().Add(time.Minute)
	for {
		s, err := client.State(ctx)
		if err == nil && s.Status == crewhost.StatusIdle && s.Briefed {
			if s.SessionID != "s1" || s.Model != "stand-in" {
				t.Errorf("state = %+v", s)
			}
			break
		}
		select {
		case err := <-ended:
			t.Fatalf("the host ended: %v\n%s", err, errw.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the host's agent is not idle: %+v, %v", s, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if forced, err := client.Stop(ctx, time.Minute); err != nil || forced != "" {
		t.Errorf("Stop = %q, %v", forced, err)
	}
	if err := <-ended; err != nil {
		t.Errorf("the command: %v", err)
	}
	for _, want := range []string{"SHELL is not set", "holds " + program, "the agent's end: code 0"} {
		if !strings.Contains(errw.String(), want) {
			t.Errorf("host.log lacks %q:\n%s", want, errw.String())
		}
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestCrewHostRefusesWhatIsNotItsLaunch(t *testing.T) {
	t.Parallel()
	run := func(args ...string) error {
		var out, errw bytes.Buffer
		return testCLI().run(append([]string{"crew", "host"}, args...), &out, &errw)
	}
	var ue *usageError
	if err := run("p"); !errors.As(err, &ue) {
		t.Errorf("one argument: %v, want a usage error", err)
	}
	ws, crewDir := crewHostWorkspace(t)
	if err := run("p", "c", "--workspace", ws); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no launch: %v", err)
	}
	launch := crewhost.Launch{Project: "p", Crew: "other", Harness: string(claude.KindClaude), Program: "true", Dir: ws, Prompt: "hello"}
	write := func() {
		t.Helper()
		if err := crewhost.WriteLaunch(crewDir, launch); err != nil {
			t.Fatal(err)
		}
	}
	write()
	if err := run("p", "c", "--workspace", ws); err == nil || !strings.Contains(err.Error(), "p/other") {
		t.Errorf("another crew's launch: %v", err)
	}
	for _, kind := range harnesses.Kinds() {
		profile, err := harnesses.Lookup(kind)
		if err != nil {
			t.Fatal(err)
		}
		if direct := profile.Capabilities().Direct; !direct.Verified() {
			launch.Crew, launch.Harness = "c", string(kind)
			write()
			if err := run("p", "c", "--workspace", ws); err == nil || !strings.Contains(err.Error(), direct.Reason) {
				t.Errorf("%s: %v, want why it has no data channel", kind, err)
			}
		}
	}
}

func TestCrewUsageDoesNotNameTheHost(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	for _, args := range [][]string{{"crew"}, {"crew", "host"}} {
		err := testCLI().run(args, &out, &errw)
		if err == nil {
			t.Fatalf("%v ran", args)
		}
		if len(args) == 1 && strings.Contains(err.Error(), "host") {
			t.Errorf("usage = %v", err)
		}
	}
}

func TestPrintEnvPrintsOnlyTheEnvironment(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	if err := testCLI().run([]string{crewhost.PrintEnvArg}, &out, &errw); err != nil {
		t.Fatal(err)
	}
	if out.String() != crewhost.PrintEnv() || errw.Len() != 0 {
		t.Errorf("stdout = %q, stderr = %q", out.String(), errw.String())
	}
}
