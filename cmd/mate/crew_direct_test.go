package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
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
	t.Parallel()
	w, deps, hosts, rt := directCrew(t)
	crewtest.Say(t, w.CrewDir("shop", "k3"), "work on", crewhost.StatusWorking)
	said, err := sendToCrew(context.Background(), w, "shop", "k3", "use blue", store.SourceMate, true)
	if err != nil || said.Delivery != crewhost.Took {
		t.Fatalf("said = %+v, %v", said, err)
	}
	if got := sendSummaryLine(said); got != "sent to crew-k3 (the agent has it)" {
		t.Errorf("summary = %q", got)
	}
	at := time.Date(2026, 9, 24, 9, 30, 0, 0, time.UTC)
	res, err := briefAppend(context.Background(), w, deps, "shop", "k3", "Cả trang liên hệ nữa.\n", store.SourceMate, at, false)
	if err != nil || !res.Appended || res.Said.Delivery != crewhost.Took {
		t.Fatalf("brief append = %+v, %v", res, err)
	}
	if told := hosts.Told(); told[len(told)-2] != send.Marker+"use blue" || told[len(told)-1] != res.Line {
		t.Errorf("told = %q, want the marked line and %q", told, res.Line)
	}
	// The words are the last of the captain's, in the app's own copy of the
	// brief, and the crew is told where to read them.
	if data, err := os.ReadFile(w.CrewBrief("shop", "k3")); err != nil || !strings.Contains(string(data), "work\n\n(added 2026-09-24 09:30 UTC)\nCả trang liên hệ nữa.\n\n## What we already know") {
		t.Errorf("words not appended under ## Captain's words: %v\n%s", err, data)
	}
	if !strings.Contains(res.Line, w.CrewBrief("shop", "k3")) || strings.Contains(res.Line, "\n") {
		t.Errorf("line = %q, want one that names the brief", res.Line)
	}
	entries, _, err := w.ReadSent("shop", 0)
	if err != nil || len(entries) != 2 || entries[0].Text != "use blue" || entries[1].Text != res.Line {
		t.Errorf("sent.log = %+v, %v; want both lines, without the marker", entries, err)
	}
	for _, e := range entries {
		if e.Source != store.SourceMate || e.Target != store.CrewTarget("k3") {
			t.Errorf("sent.log entry = %+v, want mate -> crew:k3", e)
		}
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

func TestStateAndPeekOfADirectCrew(t *testing.T) {
	t.Parallel()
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
	// It asked, and that it works again does not answer the question: how
	// its agent is never overrides the record.
	if err := w.AppendStatus("shop", "k3", "needs-decision: pick a db"); err != nil {
		t.Fatal(err)
	}
	if got := line(); !strings.HasPrefix(got, "state: needs-decision · health: busy (a turn runs") {
		t.Errorf("busy with a question: %q", got)
	}
	if err := w.AppendStatus("shop", "k3", "working: on it"); err != nil {
		t.Fatal(err)
	}
	hosts.Kill(dir)
	if got := line(); got != "state: working · health: agent-gone (the crew's host is gone)" {
		t.Errorf("gone: %q", got)
	}
	if got := peek(); !strings.HasPrefix(got, "agent absent; its last lines:\n") || !strings.Contains(got, "> work on") || !strings.HasSuffix(got, "last status:\nneeds-decision: pick a db\nworking: on it\n") {
		t.Errorf("peek of a dead host = %q", got)
	}
	noHerdrCalls(t, rt)
}

// screenLog is what a follow view wrote, safe to read while it writes.
type screenLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *screenLog) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *screenLog) await(t *testing.T, want string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		got := s.buf.String()
		s.mu.Unlock()
		if strings.Contains(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the view never showed %q; it showed %q", want, got)
		}
	}
}

func TestFollowShowsADirectCrewAsItWorksUntilItIsClosed(t *testing.T) {
	t.Parallel()
	w, deps, hosts, rt := directCrew(t)
	dir := w.CrewDir("shop", "k3")
	crewtest.AwaitStatus(t, dir, crewhost.StatusIdle)
	var view screenLog
	ended := make(chan error, 1)
	go func() {
		ended <- followCrew(context.Background(), w, "shop", "k3", 40, &view, func() int { return 200 })
	}()
	view.await(t, "now: idle (its last turn ended)")
	crewtest.Say(t, dir, "work on", crewhost.StatusWorking)
	view.await(t, "> work on\nnow: busy (a turn runs")

	hosts.Kill(dir)
	view.await(t, "now: its agent does not run")
	if _, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", ""); err != nil {
		t.Fatal(err)
	}
	crewtest.Say(t, dir, "quota", crewhost.StatusNeeds)
	view.await(t, "now: needs (quota")

	if _, err := stopFakeCrew(t, w, deps, "shop", "k3"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the view of a closed crew goes on")
	}
	if got := view.buf.String(); !strings.HasSuffix(got, "now: the crew is stopped\n") || strings.Count(got, "> work on\n") != 1 {
		t.Errorf("view = %q", got)
	}
	noHerdrCalls(t, rt)
}

func TestFollowRefusesWhatItCannotShow(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	for want, meta := range map[string]map[string]string{
		"runs on node box":               {"runner": "direct", "node": "box", spawn.MetaAgent: "crew-k3"},
		"was started in a Herdr pane by": {spawn.MetaAgent: "crew-k3", spawn.MetaPane: "p1"},
		"is stopped":                     {spawn.MetaHarness: "claude"},
	} {
		if err := w.WriteCrewMeta("shop", "k3", meta); err != nil {
			t.Fatal(err)
		}
		if err := followCrew(context.Background(), w, "shop", "k3", 40, io.Discard, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	if err := followCrew(context.Background(), w, "shop", "k9", 40, io.Discard, nil); err == nil || !strings.Contains(err.Error(), "no crew k9") {
		t.Errorf("err = %v", err)
	}
	// Not a terminal: a Mate's shell must not wait for a view without an end.
	if err := cmdPeek([]string{"shop", "k3", "--follow", "--workspace", w.Root()}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "needs a terminal") {
		t.Errorf("err = %v", err)
	}
}

func TestTheConsoleShowsADirectCrewByItsLog(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	recordCrew(t, w, "shop", "k3", nil)
	rec := newRecordingColumns(t)
	rec.env = []string{"PATH=/console/bin"}
	target := console.StageTarget{Kind: console.StageCrew, ProjectID: "shop", ID: "k3"}
	if err := consoleStage(w, rec.consoleColumns)(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	want := []string{"/opt/mate", "peek", "shop", "k3", "--follow", "--lines", "200", "--workspace", w.Root()}
	if stage := rec.of(roleStage); len(stage) != 1 || !slices.Equal(stage[0].Argv, want) || !slices.Equal(stage[0].Env, rec.env) {
		t.Fatalf("stage shown %+v, want %q", stage, want)
	}
}

func TestTheConsoleSaysWhyItCannotShowACrew(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	rec := newRecordingColumns(t)
	stage := consoleStage(w, rec.consoleColumns)
	refused := func(want string, target console.StageTarget) {
		t.Helper()
		if err := stage(context.Background(), target); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	k3 := console.StageTarget{Kind: console.StageCrew, ProjectID: "shop", ID: "k3"}
	recordCrew(t, w, "shop", "k3", map[string]string{spawn.MetaAgent: ""})
	refused("crew k3 of shop is stopped", k3)
	recordPaneCrew(t, w, "shop", "k3")
	refused("crew k3 of shop was started in a Herdr pane by an older mate, and nothing here can show it; `mate crew relaunch shop k3`", k3)
	recordCrew(t, w, "shop", "k3", map[string]string{store.MetaNode: "box"})
	refused("runs on node box", k3)
	refused("names no crew", console.StageTarget{Kind: console.StageCrew, ProjectID: "shop"})
	refused("names no Project", console.StageTarget{Kind: console.StageCrew, ID: "k3"})
	if rec.layouts != 0 || len(rec.of(roleStage)) != 0 {
		t.Errorf("laid out %d times, stage shown %+v; want the stage left alone", rec.layouts, rec.of(roleStage))
	}
}
