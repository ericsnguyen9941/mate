package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/send"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/ui/console"
)

func TestReportsOfADirectCrewNameItsHostAndNoPane(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	writeCrewSpawnReport(&out, &errw, nil, spawn.CrewResult{Project: "shop", Crew: "k3", Agent: "crew-k3", PID: "4242", Harness: "claude",
		Omitted: []string{"--x: it needs a terminal"}, DeliveryWarning: "not taken", PaneTail: "tail"})
	if got := out.String(); !strings.Contains(got, "spawned shop/k3: agent crew-k3 with no terminal, host pid 4242 (") || strings.Contains(got, "pane") {
		t.Errorf("stdout = %q", got)
	}
	if got := errw.String(); !strings.Contains(got, "without --x: it needs a terminal\n") || strings.Contains(got, "pane") {
		t.Errorf("stderr = %q", got)
	}
	out.Reset()
	writeCrewRelaunchReport(&out, spawn.RelaunchResult{Project: "shop", Crew: "k3", Agent: "crew-k3", PID: "4243", Harness: "claude"})
	if got := out.String(); !strings.Contains(got, "relaunched shop/k3: agent crew-k3 with no terminal, host pid 4243 (") {
		t.Errorf("relaunch = %q", got)
	}
}

func TestSpawnReportSaysWhyADirectProjectGotAPane(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	writeCrewSpawnReport(&out, &errw, nil, spawn.CrewResult{Project: "shop", Crew: "k3", Agent: "crew-k3", Pane: "p1", Harness: "lab",
		RunnerNote: "runs in a Herdr pane: no channel"})
	if !strings.Contains(out.String(), "in pane p1") || !strings.Contains(errw.String(), "note: the crew runs in a Herdr pane: no channel\n") {
		t.Errorf("stdout = %q, stderr = %q", out.String(), errw.String())
	}
}

// directCrew is crew k3 of project shop, running without a terminal beside a
// Herdr that must not be asked about it.
func directCrew(t *testing.T) (*store.Workspace, spawn.Deps, *crewtest.Hosts, *runtime.Fake) {
	t.Helper()
	t.Setenv(claude.ClaudeConfigDirEnv, "")
	w := crewtest.Workspace(t, "shop")
	rt := runtime.NewFake()
	deps := fakeSpawnDeps(t, rt)
	hosts := crewtest.Play(t, &deps, claude.KindClaude)
	crewtest.Spawn(t, w, deps, "shop", "k3", claude.KindClaude)
	return w, deps, hosts, rt
}

func noHerdrCalls(t *testing.T, rt *runtime.Fake) {
	t.Helper()
	if len(rt.Calls) != 0 {
		t.Errorf("Herdr was asked: %q", rt.Calls)
	}
}

func TestSendAndBriefAppendReachABusyDirectCrew(t *testing.T) {
	w, deps, hosts, rt := directCrew(t)
	crewtest.Say(t, w.CrewDir("shop", "k3"), "work on", crewhost.StatusWorking)
	report, err := sendToCrew(context.Background(), w, deps, "shop", "k3", "use blue", store.SourceMate, send.Options{Marker: true})
	if err != nil || !report.Delivered() {
		t.Fatalf("report = %+v, %v", report, err)
	}
	if got := sendSummaryLine(report); got != "sent to crew-k3 (the agent has it)" {
		t.Errorf("summary = %q", got)
	}
	res, err := briefAppend(context.Background(), w, deps, "shop", "k3", "Make it red.", store.SourceMate, time.Now(), false)
	if err != nil || !res.Appended || !res.Report.Delivered() {
		t.Fatalf("brief append = %+v, %v", res, err)
	}
	if told := hosts.Told(); !strings.HasSuffix(told[len(told)-2], "use blue") || told[len(told)-1] != res.Line {
		t.Errorf("told = %q, want the line and %q", told, res.Line)
	}
	noHerdrCalls(t, rt)

	hosts.Kill(w.CrewDir("shop", "k3"))
	before, err := os.ReadFile(w.CrewBrief("shop", "k3"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := briefAppend(context.Background(), w, deps, "shop", "k3", "Or green.", store.SourceMate, time.Now(), false); err == nil || !strings.Contains(err.Error(), "no live agent") {
		t.Errorf("append to a crew whose host died: %v", err)
	}
	if after, _ := os.ReadFile(w.CrewBrief("shop", "k3")); !bytes.Equal(before, after) {
		t.Error("the brief changed though nobody could be told")
	}
}

// A message to a crew that handed back opens a fresh session, as in a pane.
func TestAMessageToARestingDirectCrewOpensAFreshSession(t *testing.T) {
	w, deps, hosts, rt := directCrew(t)
	if err := w.AppendStatus("shop", "k3", "wait-mate: ready in branch mate/k3"); err != nil {
		t.Fatal(err)
	}
	meta, err := w.ReadCrewMeta("shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	resting, verb, err := restingCrew(w, "shop", "k3", meta)
	if err != nil || !resting {
		t.Fatalf("resting = %v, %v", resting, err)
	}
	res, err := freshSession(context.Background(), w, deps, "shop", "k3", "fix F1", store.SourceMate)
	if err != nil || res.Ordinal != 2 || res.PID == "" {
		t.Fatalf("fresh session = %+v, %v", res, err)
	}
	var out bytes.Buffer
	writeFreshSessionReport(&out, "shop", "k3", verb, store.SourceMate, res)
	if !strings.Contains(out.String(), "with no terminal, host pid") {
		t.Errorf("report = %q", out.String())
	}
	if len(hosts.Ran()) != 2 {
		t.Errorf("agents = %q", hosts.Ran())
	}
	noHerdrCalls(t, rt)
}

func TestStateAndPeekOfADirectCrew(t *testing.T) {
	w, deps, hosts, rt := directCrew(t)
	dir := w.CrewDir("shop", "k3")
	line := func() string {
		t.Helper()
		got, err := stateOfCrew(context.Background(), w, deps, "shop", "k3")
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		writeStateReport(&out, w, "shop", "k3", got)
		first, _, _ := strings.Cut(out.String(), "\n")
		return first
	}
	peek := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := peekCrew(context.Background(), w, deps, "shop", "k3", 40, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	crewtest.AwaitStatus(t, dir, crewhost.StatusIdle)
	if got := line(); got != "state: spawned · health: idle (its last turn ended) · via host" {
		t.Errorf("idle: %q", got)
	}
	crewtest.Say(t, dir, "quota", crewhost.StatusNeeds)
	if got := line(); got != "state: spawned · health: needs (quota: You have hit your limit) · via host" {
		t.Errorf("needs: %q", got)
	}
	crewtest.Say(t, dir, "work on", crewhost.StatusWorking)
	if got := line(); !strings.HasPrefix(got, "state: spawned · health: busy (a turn runs") {
		t.Errorf("busy: %q", got)
	}
	if got := peek(); !strings.Contains(got, "> work on") || !strings.Contains(got, "now: busy") {
		t.Errorf("peek = %q", got)
	}
	if err := w.AppendStatus("shop", "k3", "working: on it"); err != nil {
		t.Fatal(err)
	}
	hosts.Kill(dir)
	if got := line(); got != "state: working · health: agent-gone (the crew's host is gone)" {
		t.Errorf("gone: %q", got)
	}
	if got := peek(); !strings.HasPrefix(got, "agent absent; its last lines:\n") || !strings.Contains(got, "> work on") || !strings.HasSuffix(got, "last status:\nworking: on it\n") {
		t.Errorf("peek of a dead host = %q", got)
	}
	noHerdrCalls(t, rt)
}

func TestTheConsoleCannotAttachToADirectCrewAndSaysHowToReadIt(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	target := console.StageTarget{Kind: console.StageCrew, ProjectID: "shop", ID: "k3"}
	for want, meta := range map[string]map[string]string{
		"read it with mate peek shop k3": {"runner": "direct", spawn.MetaAgent: "crew-k3", "pid": "4242"},
		"is stopped":                     {"runner": "direct"},
	} {
		if err := w.WriteCrewMeta("shop", "k3", meta); err != nil {
			t.Fatal(err)
		}
		if _, _, err := stageRef(w, target); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}
