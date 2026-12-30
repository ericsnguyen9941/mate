package core

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// directCrew is crew k3 of project shop, running without a terminal.
func directCrew(t *testing.T) (*store.Workspace, spawn.Deps, *crewtest.Hosts, *runtime.Fake) {
	t.Helper()
	t.Setenv(claude.ClaudeConfigDirEnv, "")
	w := crewtest.Workspace(t, "shop")
	rt := runtime.NewFake()
	deps := spawn.Deps{Harnesses: catalog.Default(), Runtime: rt, Names: rt.Names, ConfigHome: t.TempDir(), Binary: filepath.Join(t.TempDir(), "mate")}
	hosts := crewtest.Play(t, &deps, claude.KindClaude)
	crewtest.Spawn(t, w, deps, "shop", "k3", claude.KindClaude)
	return w, deps, hosts, rt
}

func TestReplyAndPeekReachADirectCrew(t *testing.T) {
	w, deps, hosts, rt := directCrew(t)
	e := New(Options{Workspace: w, Spawn: deps, Harnesses: testHarnesses})
	t.Cleanup(e.Stop)
	act := func(action coreapi.Action, input string) string {
		t.Helper()
		got, err := e.Act(context.Background(), coreapi.ActionRequest{Action: action, Target: "shop", TargetKind: "crew", Crew: "k3", Input: input})
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return got
	}
	crewtest.Say(t, w.CrewDir("shop", "k3"), "work on", crewhost.StatusWorking)
	if got := act(coreapi.ActionReply, "use blue"); got != "replied to crew-k3 (the agent has it)" {
		t.Errorf("reply = %q", got)
	}
	if told := hosts.Told(); told[len(told)-1] != "use blue" {
		t.Errorf("told = %q", told)
	}
	entries, _, err := w.ReadSent("shop", 0)
	if err != nil || len(entries) != 1 || entries[0].Source != store.SourceUser || entries[0].Target != store.CrewTarget("k3") {
		t.Errorf("sent.log = %+v, %v", entries, err)
	}
	if got := act(coreapi.ActionPeek, ""); !strings.Contains(got, "> use blue") || !strings.Contains(got, "now: busy") {
		t.Errorf("peek = %q", got)
	}
	hosts.Kill(w.CrewDir("shop", "k3"))
	if got := act(coreapi.ActionPeek, ""); !strings.HasPrefix(got, "agent absent;") {
		t.Errorf("peek of a dead host = %q", got)
	}
	if got := act(coreapi.ActionRestartCrew, ""); !strings.Contains(got, "with no terminal, host pid") {
		t.Errorf("relaunch = %q", got)
	}
	if len(rt.Calls) != 0 {
		t.Errorf("Herdr was asked: %q", rt.Calls)
	}
}
