package spawn_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/harness/codex"
	"github.com/nguyenngocanh94/mate/internal/mateassets"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// claudeWithout is Claude's profile with one capability declared unknown,
// so a test can show the core asks the capability, not the kind.
type claudeWithout struct {
	claude.Claude
	capability string
}

// claudeUnmeasured is the reason claudeWithout declares.
const claudeUnmeasured = "a test harness that never measured it"

func (c claudeWithout) Capabilities() harness.Capabilities {
	caps := c.Claude.Capabilities()
	switch c.capability {
	case "GracefulStop":
		caps.GracefulStop = harness.Cap[harness.GracefulStopper]{Status: harness.CapUnknown, Reason: claudeUnmeasured}
	case "Session":
		caps.Session = harness.Cap[harness.SessionIdentity]{Status: harness.CapUnknown, Reason: claudeUnmeasured}
	case "Hooks":
		caps.Hooks = harness.Cap[harness.HookInstaller]{Status: harness.CapUnsupported, Reason: claudeUnmeasured}
	case "TurnEnd":
		caps.TurnEnd = harness.Cap[harness.TurnEndEvidence]{Status: harness.CapUnknown, Reason: claudeUnmeasured}
	case "Direct":
		caps.Direct = harness.Cap[harness.DirectAgent]{Status: harness.CapUnknown, Reason: claudeUnmeasured}
	default:
		panic("claudeWithout: no capability " + c.capability)
	}
	return caps
}

// onlyClaudeWithout is a registry whose one harness is Claude lacking
// capability, default for both roles.
func onlyClaudeWithout(t *testing.T, capability string) harness.Registry {
	t.Helper()
	reg, err := harness.NewRegistry(map[harness.AgentRole]harness.Kind{
		harness.RoleMate: claude.KindClaude, harness.RoleCrew: claude.KindClaude,
	}, claudeWithout{capability: capability})
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// deliveredCrew spawns Crew k3 on kind in a pane.
func deliveredCrew(t *testing.T, w *store.Workspace, deps spawn.Deps, kind harness.Kind) spawn.CrewResult {
	t.Helper()
	res, err := spawn.SpawnCrew(context.Background(), w, deps, spawn.SpawnCrewRequest{
		Project: "shop", Crew: "k3", Harness: kind, BriefText: brieftest.Ship("work"),
	})
	if err != nil {
		t.Fatalf("SpawnCrew: %v", err)
	}
	return res
}

// The stop of a Crew in a pane asks the profile, not the kind: the same
// Claude Crew is forced when the registered profile declares no verified
// graceful stop, and the result says why.
func TestStopCrewForcesWhenGracefulStopIsNotVerified(t *testing.T) {
	w := crewWorkspace(t, "shop")
	rt := runtime.NewFake()
	deps := fakeDeps(t, rt)
	deliveredCrew(t, w, deps, claude.KindClaude)
	deps.Harnesses = onlyClaudeWithout(t, "GracefulStop")
	res, err := spawn.StopCrew(context.Background(), w, deps, "shop", "k3", false)
	if err != nil {
		t.Fatalf("StopCrew: %v", err)
	}
	if slices.Contains(rt.Calls, "StopAgent:graceful") || !slices.Contains(rt.Calls, "StopAgent:force") {
		t.Fatalf("calls %v: a harness without a verified graceful stop is forced, and only forced", rt.Calls)
	}
	if len(rt.Agents) != 0 {
		t.Fatalf("agents left behind: %v", rt.Agents)
	}
	if !strings.Contains(res.Forced, "no verified graceful stop") || !strings.Contains(res.Forced, claudeUnmeasured) {
		t.Fatalf("Forced = %q, want the missing capability and its reason", res.Forced)
	}
}

// A verified graceful stop types the exit Claude declares. When that does not
// end the agent it is followed by a force, and the result names the exit
// prompt that failed.
func TestStopCrewForcesWhenTheExitPromptLeavesTheAgent(t *testing.T) {
	for _, stays := range []bool{false, true} {
		w := crewWorkspace(t, "shop")
		rt := runtime.NewFake()
		deps := fakeDeps(t, rt)
		deliveredCrew(t, w, deps, claude.KindClaude)
		rt.GracefulStopLeavesAgent = stays
		res, err := spawn.StopCrew(context.Background(), w, deps, "shop", "k3", false)
		if err != nil {
			t.Fatalf("StopCrew: %v", err)
		}
		graceful := slices.Index(rt.Calls, "StopAgent:graceful")
		force := slices.Index(rt.Calls, "StopAgent:force")
		if graceful < 0 || stays != (force > graceful) || !slices.Equal(rt.ExitPrompts, []string{"/exit"}) {
			t.Fatalf("calls %v, exit prompts %q: want the graceful stop, then a force only when it left the agent (%v)", rt.Calls, rt.ExitPrompts, stays)
		}
		if len(rt.Agents) != 0 || !res.Confirmed {
			t.Fatalf("agents %v, confirmed %v: the stop must end the agent", rt.Agents, res.Confirmed)
		}
		if stays != strings.Contains(res.Forced, `exit prompt "/exit" did not end the agent`) {
			t.Fatalf("Forced = %q, want the exit prompt when it did not end the agent (%v)", res.Forced, stays)
		}
	}
}

// A harness without verified hooks cannot run a Mate: the start is refused
// before anything is written or launched, naming the capability.
func TestStartMateRefusesAHarnessWithoutHooks(t *testing.T) {
	w, deps, play := mateFixture(t)
	deps.Harnesses = onlyClaudeWithout(t, "Hooks")
	_, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"})
	if err == nil || !strings.Contains(err.Error(), "Hooks") || !strings.Contains(err.Error(), claudeUnmeasured) {
		t.Fatalf("StartMate = %v, want a refusal naming Hooks and its reason", err)
	}
	refusedBeforeAnything(t, w, play)
}

// A Mate on a harness without headless turns is refused before anything is
// written or launched (CON-236); the same harness still runs a Crew.
func TestStartMateRefusesAHarnessWithoutHeadlessTurns(t *testing.T) {
	w, deps, play := mateFixture(t)
	_, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop", Harness: codex.KindCodex})
	if err == nil || !strings.Contains(err.Error(), "the codex harness cannot run a Mate: a Mate runs only on a harness with headless turns; it can still run a Crew") {
		t.Fatalf("StartMate = %v, want a refusal naming headless turns", err)
	}
	refusedBeforeAnything(t, w, play)
}

// refusedBeforeAnything fails when a refused start rendered the manual,
// recorded a Mate or launched a host.
func refusedBeforeAnything(t *testing.T, w *store.Workspace, play *hostPlay) {
	t.Helper()
	for _, path := range []string{filepath.Join(w.MateDir("shop"), mateassets.ManualName), w.MateMeta("shop")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("a refused Mate start wrote %s (%v)", path, err)
		}
	}
	if len(play.starts) != 0 {
		t.Fatalf("a refused Mate start launched %+v", play.starts)
	}
}

// The same harness still runs a Crew: hooks are a Mate's need only.
func TestSpawnCrewNeedsNoHooks(t *testing.T) {
	w := crewWorkspace(t, "shop")
	rt := runtime.NewFake()
	deps := fakeDeps(t, rt)
	deps.Harnesses = onlyClaudeWithout(t, "Hooks")
	if _, err := spawn.SpawnCrew(context.Background(), w, deps, spawn.SpawnCrewRequest{
		Project: "shop", Crew: "k3", Harness: claude.KindClaude,
		BriefFile: briefFile(t, w, brieftest.Ship("Add a healthcheck endpoint.\n")),
	}); err != nil {
		t.Fatalf("SpawnCrew on a harness without hooks: %v", err)
	}
	if len(rt.StartArgv) != 1 {
		t.Fatalf("started %d agents, want 1", len(rt.StartArgv))
	}
}

// A harness without a verified session identity never resumes: the start
// goes fresh and says why, instead of launching a resume nobody measured.
func TestStartMateGoesFreshWithoutASessionIdentity(t *testing.T) {
	w, deps, _ := mateFixture(t)
	ctx := context.Background()
	first, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Resume: true})
	if err != nil {
		t.Fatalf("StartMate: %v", err)
	}
	if _, err := spawn.StopMate(ctx, w, deps, "shop"); err != nil {
		t.Fatalf("StopMate: %v", err)
	}
	deps.Harnesses = onlyClaudeWithout(t, "Session")
	second, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Resume: true})
	if err != nil {
		t.Fatalf("second StartMate: %v", err)
	}
	if second.Resumed || slices.Contains(launchArgv(t, w), "--resume") {
		t.Fatalf("resumed %v, argv %v: a harness without a session identity must not resume", second.Resumed, launchArgv(t, w))
	}
	if !strings.Contains(second.ResumeNote, "no verified session identity") || !strings.Contains(second.ResumeNote, first.SessionID) {
		t.Fatalf("ResumeNote = %q, want the missing capability and the session it could not resume", second.ResumeNote)
	}
}

// A host that outlives its stop, SIGTERM and SIGKILL is an unconfirmed stop:
// its record stays, so nothing takes the Mate for gone.
func TestStopMateFailsWhenTheHostSurvives(t *testing.T) {
	w, deps, play := mateFixture(t)
	play.stays = true
	if _, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"}); err != nil {
		t.Fatalf("StartMate: %v", err)
	}
	deps.Hosts = spawn.HostFuncs{Start: play.start, Signal: func(int, syscall.Signal) error { return nil }}

	res, err := spawn.StopMate(context.Background(), w, deps, "shop")
	if err == nil || !strings.Contains(err.Error(), "stop is not confirmed") {
		t.Fatalf("StopMate = %v, want it to say the stop is not confirmed", err)
	}
	if meta := readMeta(t, w, "shop"); res.Confirmed || meta[spawn.MetaAgent] == "" || meta[spawn.MetaStoppedAt] != "" {
		t.Fatalf("res = %+v, meta = %v: an unconfirmed stop must not clear the Mate's record", res, meta)
	}
}

func TestStopMateClearsAStaleRecord(t *testing.T) {
	w, deps, play := mateFixture(t)
	started, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"})
	if err != nil {
		t.Fatalf("StartMate: %v", err)
	}
	play.kill(t, started.PID)

	res, err := spawn.StopMate(context.Background(), w, deps, "shop")
	if err != nil {
		t.Fatalf("StopMate over a stale record: %v", err)
	}
	if !res.AlreadyGone || !res.Confirmed || len(play.signals) != 0 {
		t.Fatalf("stop = %+v, signals %q; want the Mate already gone, and its pid left alone", res, play.signals)
	}
	if meta := readMeta(t, w, "shop"); meta[spawn.MetaAgent] != "" || meta[spawn.MetaPID] != "" || meta[spawn.MetaSessionID] != started.SessionID ||
		meta[spawn.MetaHarness] != "claude" || meta[spawn.MetaStoppedAt] != "2026-09-17T10:00:00Z" {
		t.Fatalf("meta = %v, want the agent cleared and what a restart needs kept", meta)
	}
}

func TestStopMateWithoutARecordedAgent(t *testing.T) {
	w := newWorkspace(t, "shop")
	if _, err := spawn.StopMate(context.Background(), w, fakeDeps(t, nil), "shop"); err == nil || !strings.Contains(err.Error(), "no Mate is recorded") {
		t.Fatalf("StopMate = %v, want a project with no recorded Mate refused", err)
	}
}

func TestMateStatusReportsWhatTheHostSays(t *testing.T) {
	w, deps, play := mateFixture(t)
	state := func() spawn.Status {
		t.Helper()
		st, err := spawn.MateStatus(context.Background(), w, deps, "shop")
		if err != nil {
			t.Fatalf("MateStatus: %v", err)
		}
		return st
	}
	if st := state(); st.State != spawn.StateStopped {
		t.Fatalf("state = %q, want stopped", st.State)
	}
	started, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"})
	if err != nil {
		t.Fatalf("StartMate: %v", err)
	}
	if st := state(); st.State != spawn.StateRunning || !strings.Contains(st.Line(), started.SessionID) || !strings.Contains(st.Line(), "running") {
		t.Fatalf("status = %+v, line %q; want running", st, st.Line())
	}
	play.kill(t, started.PID)
	if st := state(); st.State != spawn.StateStale || !strings.Contains(st.Line(), "stale") || st.Detail == "" {
		t.Fatalf("status = %+v, line %q; want a stale Mate and why", st, st.Line())
	}
}
