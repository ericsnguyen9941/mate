package spawn_test

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/harness/codex"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// lostCrew is Crew k3 whose host died.
func lostCrew(t *testing.T, w *store.Workspace, deps spawn.Deps, hosts *crewtest.Hosts, kind harness.Kind) spawn.CrewResult {
	t.Helper()
	res := crewtest.Spawn(t, w, deps, "shop", "k3", kind)
	hosts.Kill(w.CrewDir("shop", "k3"))
	return res
}

func TestRelaunchCrewStartsAFreshAgentInTheSameWorktree(t *testing.T) {
	t.Parallel()
	w := crewWorkspace(t, "shop")
	deps, hosts := crewDeps(t)
	res := lostCrew(t, w, deps, hosts, codex.KindCodex)
	// The crew had reported progress before its host died; that line is the
	// one record the replacement reads, so it must survive untouched.
	if err := os.WriteFile(w.CrewStatus("shop", "k3"), []byte("working: reading the repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	again, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", "")
	if err != nil {
		t.Fatalf("RelaunchCrew: %v", err)
	}
	if again.Stopped || !again.AlreadyGone {
		t.Fatalf("relaunch = %+v; the agent was gone, and none was stopped", again)
	}
	if again.Agent != "crew-k3" || again.Worktree != res.Worktree || again.BriefPath != res.BriefPath {
		t.Fatalf("relaunch moved the crew: %+v, want worktree %q and brief %q", again, res.Worktree, res.BriefPath)
	}
	if !again.BriefDelivered {
		t.Fatalf("the brief was not confirmed delivered: %s", again.DeliveryWarning)
	}
	// The worktree is still the crew's own branch, untouched by the restart.
	if got := strings.TrimSpace(git(t, again.Worktree, "rev-parse", "--abbrev-ref", "HEAD")); got != "mate/k3" {
		t.Fatalf("worktree branch = %q, want mate/k3", got)
	}
	if status, err := os.ReadFile(w.CrewStatus("shop", "k3")); err != nil || string(status) != "working: reading the repo\n" {
		t.Fatalf("status file = %q, %v; relaunch must not rewrite it", status, err)
	}
	// One prompt reached the new agent, and it is the brief pointer.
	if told := hosts.Told(); len(told) != 2 || !strings.Contains(told[1], res.BriefPath) {
		t.Fatalf("told = %q, want one more that names the brief at %s", told, res.BriefPath)
	}
	meta, err := w.ReadCrewMeta("shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	if meta[spawn.MetaAgent] != again.Agent || meta[spawn.MetaSessionID] == res.SessionID || meta[spawn.MetaSessionID] != again.SessionID {
		t.Fatalf("meta = %v, want the new agent and its session %s", meta, again.SessionID)
	}
	if meta[spawn.MetaState] != spawn.CrewStateSpawned {
		t.Fatalf("meta state = %q, want spawned (the crew has no terminal state)", meta[spawn.MetaState])
	}
	if meta[spawn.MetaBranch] != "mate/k3" || meta[spawn.MetaTask] == "" {
		t.Fatalf("relaunch dropped the crew's own record: %+v", meta)
	}
}

func TestRelaunchCrewCarriesTheNoteIntoThePrompt(t *testing.T) {
	t.Parallel()
	w := crewWorkspace(t, "shop")
	deps, hosts := crewDeps(t)
	lostCrew(t, w, deps, hosts, codex.KindCodex)
	if _, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", "  pushed  two\ncommits  "); err != nil {
		t.Fatalf("RelaunchCrew: %v", err)
	}
	if told := hosts.Told(); len(told) != 2 || !strings.Contains(told[1], "pushed two commits") {
		t.Fatalf("told = %q, want one line with the flattened note", told)
	}
}

func TestRelaunchCrewStopsALiveAgentFirst(t *testing.T) {
	t.Parallel()
	w := crewWorkspace(t, "shop")
	deps, hosts := crewDeps(t)
	crewtest.Spawn(t, w, deps, "shop", "k3", codex.KindCodex)
	beside := false
	hosts.OnStart(func(string) { beside = beside || crewAlive(t, w, "shop", "k3") })
	again, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", "")
	if err != nil {
		t.Fatalf("RelaunchCrew: %v", err)
	}
	if !again.Stopped || again.AlreadyGone || again.FromPane {
		t.Fatalf("relaunch = %+v; a live agent was running, in a host", again)
	}
	if n := len(hosts.Starts()); n != 2 || beside || !crewAlive(t, w, "shop", "k3") {
		t.Fatalf("%d hosts, the second beside the first: %v; want the new one alone", n, beside)
	}
}

func TestRelaunchCrewRefusesAClosedCrew(t *testing.T) {
	t.Parallel()
	w := crewWorkspace(t, "shop")
	deps, hosts := crewDeps(t)
	crewtest.Spawn(t, w, deps, "shop", "k3", codex.KindCodex)
	if _, err := spawn.StopCrew(context.Background(), w, deps, "shop", "k3", false); err != nil {
		t.Fatalf("StopCrew: %v", err)
	}
	if _, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", ""); err == nil || !strings.Contains(err.Error(), "finished") {
		t.Fatalf("refusal = %v, want it to name the closed state", err)
	}
	if n := len(hosts.Starts()); n != 1 {
		t.Fatalf("%d hosts: a refused relaunch must not start an agent", n)
	}
}

func TestRelaunchCrewRefusesWhenTheWorktreeIsGone(t *testing.T) {
	t.Parallel()
	w := crewWorkspace(t, "shop")
	deps, hosts := crewDeps(t)
	res := lostCrew(t, w, deps, hosts, codex.KindCodex)
	if err := os.RemoveAll(res.Worktree); err != nil {
		t.Fatal(err)
	}
	if _, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", ""); err == nil || len(hosts.Starts()) != 1 {
		t.Fatalf("err = %v, %d hosts: relaunching a crew whose worktree is gone must be refused", err, len(hosts.Starts()))
	}
}

func TestRelaunchCrewReportsTheRecordedModelAndEffort(t *testing.T) {
	t.Parallel()
	w := crewWorkspace(t, "shop")
	deps, _ := crewDeps(t)
	if _, err := spawn.SpawnCrew(context.Background(), w, deps, spawn.SpawnCrewRequest{
		Project: "shop", Crew: "k3", Harness: claude.KindClaude, Model: "haiku", Effort: harness.EffortLow,
		BriefText: brieftest.Ship("work"),
	}); err != nil {
		t.Fatalf("SpawnCrew: %v", err)
	}
	again, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", "")
	if err != nil {
		t.Fatalf("RelaunchCrew: %v", err)
	}
	if again.Harness != claude.KindClaude || again.Model != "haiku" || again.Effort != harness.EffortLow {
		t.Fatalf("relaunch reports harness %q model %q effort %q, want claude, haiku, low",
			again.Harness, again.Model, again.Effort)
	}
}

// A relaunch that cannot prepare its launch must leave a live crew running:
// the old agent is stopped only once nothing but the start can still fail.
func TestRelaunchCrewThatCannotPrepareLeavesALiveAgentRunning(t *testing.T) {
	t.Parallel()
	w := crewWorkspace(t, "shop")
	deps, hosts := crewDeps(t)
	res := crewtest.Spawn(t, w, deps, "shop", "k3", codex.KindCodex)
	before := readCrewMeta(t, w, "k3")
	// Codex's discovery file can no longer be written.
	override := codex.CodexInstructionPath(res.Worktree)
	if err := os.Remove(override); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(override, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", ""); err == nil {
		t.Fatal("RelaunchCrew succeeded with an unwritable discovery file")
	}
	if !crewAlive(t, w, "shop", "k3") || len(hosts.Starts()) != 1 {
		t.Fatalf("%d hosts; want the original one still running", len(hosts.Starts()))
	}
	if after := readCrewMeta(t, w, "k3"); !maps.Equal(before, after) {
		t.Fatalf("meta = %v, had %v", after, before)
	}
}

// A launch whose host never came up leaves no harness profile: a profile says
// what an agent ran under.
func TestRelaunchCrewThatGetsNoHostLeavesNoProfile(t *testing.T) {
	t.Parallel()
	w := crewWorkspace(t, "shop")
	deps, hosts := crewDeps(t)
	lostCrew(t, w, deps, hosts, claude.KindClaude)
	profiles := func(want int) {
		t.Helper()
		if got, err := w.ReadCrewHarnessProfiles("shop", "k3"); err != nil || len(got) != want {
			t.Errorf("%d profiles, %v; want %d", len(got), err, want)
		}
	}
	profiles(1)
	deps.Now = func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) } // a profile is named by its time
	// Its launch cannot be written.
	launch := filepath.Join(w.CrewDir("shop", "k3"), crewhost.LaunchName)
	if err := os.Remove(launch); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(launch, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", ""); err == nil || len(hosts.Starts()) != 1 {
		t.Errorf("err = %v, %d hosts; want no second one", err, len(hosts.Starts()))
	}
	profiles(1)
	if err := os.RemoveAll(launch); err != nil {
		t.Fatal(err)
	}
	if _, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", ""); err != nil {
		t.Fatal(err)
	}
	profiles(2)
}

// Codex names its session itself; the relaunch goes on with the one that its
// host recorded, as long as Codex still has it.
func TestRelaunchCrewResumesTheCodexSession(t *testing.T) {
	t.Parallel()
	w := crewWorkspace(t, "shop")
	deps, hosts, sessions := codexDeps(t)
	res := lostCrew(t, w, deps, hosts, codex.KindCodex)
	cwd, err := filepath.EvalSymlinks(res.Worktree)
	if err != nil {
		t.Fatal(err)
	}
	writeCodexRollout(t, sessions, res.SessionID, cwd, deps.Now().Add(2*time.Second))

	again, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", "", spawn.RelaunchOptions{Resume: true})
	if err != nil {
		t.Fatalf("RelaunchCrew: %v", err)
	}
	argv := lastLaunch(t, w, "shop", "k3").Args
	if !slices.Contains(argv, "resume") || argv[len(argv)-1] != res.SessionID {
		t.Fatalf("argv %v is not `codex resume ... %s`", argv, res.SessionID)
	}
	if !again.Resumed || again.ResumedFrom != res.SessionID || again.SessionID != res.SessionID {
		t.Fatalf("result = %+v, want resumed from %s", again, res.SessionID)
	}
}

// A conversation that is not on this machine is not asked for, and the crew is
// told that it starts a new one.
func TestRelaunchCrewGoesFreshWhenTheCodexRolloutIsGone(t *testing.T) {
	t.Parallel()
	w := crewWorkspace(t, "shop")
	deps, hosts, _ := codexDeps(t)
	res := lostCrew(t, w, deps, hosts, codex.KindCodex)
	again, err := spawn.RelaunchCrew(context.Background(), w, deps, "shop", "k3", "", spawn.RelaunchOptions{Resume: true})
	if err != nil {
		t.Fatalf("RelaunchCrew: %v", err)
	}
	if again.Resumed || again.ResumeNote == "" || len(hosts.Starts()) != 2 {
		t.Errorf("result = %+v after %d starts, want one fresh start with a note", again, len(hosts.Starts()))
	}
	if argv := lastLaunch(t, w, "shop", "k3").Args; slices.Contains(argv, "resume") {
		t.Errorf("argv %v must not resume", argv)
	}
	told := hosts.Told()
	if last := told[len(told)-1]; !strings.Contains(last, res.BriefPath) || !strings.Contains(last, "earlier conversation is not available") {
		t.Errorf("told = %q, want the brief pointer with the note", last)
	}
}
