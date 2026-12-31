package spawn_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/harness/codex"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// directCrews is a workspace with a project shop, and its crews' hosts in this
// process.
type directCrews struct {
	*crewtest.Hosts
	w    *store.Workspace
	deps spawn.Deps
	dir  string // of crew k3
}

func newDirectCrews(t *testing.T) *directCrews {
	t.Helper()
	w := crewtest.Workspace(t, "shop")
	deps, hosts := crewDeps(t)
	return &directCrews{Hosts: hosts, w: w, deps: deps, dir: w.CrewDir("shop", "k3")}
}

func (d *directCrews) trySpawn(kind harness.Kind) (spawn.CrewResult, error) {
	return spawn.SpawnCrew(context.Background(), d.w, d.deps, spawn.SpawnCrewRequest{
		Project: "shop", Crew: "k3", Harness: kind, BriefText: brieftest.Ship("work"),
	})
}

func (d *directCrews) spawn(t *testing.T) spawn.CrewResult {
	t.Helper()
	res, err := d.trySpawn(claude.KindClaude)
	if err != nil {
		t.Fatalf("SpawnCrew: %v", err)
	}
	return res
}

func (d *directCrews) relaunch(t *testing.T, opt spawn.RelaunchOptions) spawn.RelaunchResult {
	t.Helper()
	res, err := spawn.RelaunchCrew(context.Background(), d.w, d.deps, "shop", "k3", "", opt)
	if err != nil {
		t.Fatalf("RelaunchCrew: %v", err)
	}
	return res
}

func (d *directCrews) meta(t *testing.T) map[string]string {
	t.Helper()
	meta, err := d.w.ReadCrewMeta("shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	return meta
}

func (d *directCrews) alive(t *testing.T) bool {
	t.Helper()
	alive, asked := crewhost.Alive(context.Background(), d.dir)
	if !asked {
		t.Fatal("the host could not be asked")
	}
	return alive
}

func (d *directCrews) state(t *testing.T) crewhost.State {
	t.Helper()
	s, err := crewhost.Dial(d.dir).State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSpawnDirectCrewRunsInAHostOfItsOwnAndRecordsIt(t *testing.T) {
	t.Setenv("MATE_CALLER", "mate")
	d := newDirectCrews(t)
	res := d.spawn(t)
	if res.Agent != "crew-k3" || res.PID != strconv.Itoa(os.Getpid()) || res.SessionID != session(1) ||
		res.SettingNote != "" || !res.BriefDelivered || res.DeliveryWarning != "" {
		t.Errorf("result = %+v", res)
	}
	meta := d.meta(t)
	for key, want := range map[string]string{
		"runner": "direct", "agent": "crew-k3", "pid": strconv.Itoa(os.Getpid()), "socket": filepath.Join(d.dir, "host.sock"),
		spawn.MetaSessionID: session(1), spawn.MetaState: spawn.CrewStateSpawned, spawn.MetaHarness: "claude",
	} {
		if meta[key] != want {
			t.Errorf("meta %s = %q, want %q", key, meta[key], want)
		}
	}
	for _, key := range paneKeys {
		if v, ok := meta[key]; ok {
			t.Errorf("meta has %s=%q", key, v)
		}
	}
	if got, want := d.Told(), []string{spawn.BriefPrompt(res.BriefPath)}; !slices.Equal(got, want) {
		t.Errorf("the agent was told %q, want %q", got, want)
	}

	starts := d.Starts()
	if len(starts) != 1 {
		t.Fatalf("%d hosts were started", len(starts))
	}
	if want := spawn.CrewHostArgv(d.deps.Binary, d.w.Root(), "shop", "k3"); !slices.Equal(starts[0].Argv, want) {
		t.Errorf("argv = %q, want %q", starts[0].Argv, want)
	}
	if starts[0].Dir != d.dir {
		t.Errorf("the host runs in %s, want %s: a teardown sweeps the worktree", starts[0].Dir, d.dir)
	}
	if slices.ContainsFunc(starts[0].Env, func(kv string) bool { return strings.HasPrefix(kv, "MATE_CALLER=") }) {
		t.Error("the host has its starter's MATE_CALLER")
	}
	if info, err := os.Stat(crewhost.OutputPath(d.dir)); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("host.log: %v, %v; want it 0600", info, err)
	}
	launch, err := crewhost.ReadLaunch(d.dir)
	if err != nil {
		t.Fatal(err)
	}
	if launch.Dir != res.Worktree || launch.Harness != "claude" || launch.Program != "claude" {
		t.Errorf("launch = %+v", launch)
	}
	for _, want := range []string{"MATE_CALLER=crew", "MATE_CREW_ID=k3", "MATE_STATUS=" + res.StatusPath} {
		if !slices.Contains(launch.Env, want) {
			t.Errorf("the agent's environment lacks %s: %q", want, launch.Env)
		}
	}
	for _, want := range []string{"--settings", "--dangerously-skip-permissions", "--session-id"} {
		if !slices.Contains(launch.Args, want) {
			t.Errorf("the launch lacks %s: %q", want, launch.Args)
		}
	}
	if _, err := d.trySpawn(claude.KindClaude); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("a second spawn of the live crew: %v", err)
	}
}

// The agent behind a host gets the captain's CODEX_HOME.
func TestSpawnDirectCodexCrewPinsItsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv(codex.CodexHomeEnv, home)
	d := newDirectCrews(t)
	if _, err := d.trySpawn(codex.KindCodex); err != nil {
		t.Fatal(err)
	}
	launch := lastLaunch(t, d.w, "shop", "k3")
	if !slices.Contains(launch.Env, "CODEX_HOME="+home) || launch.Program != "codex" {
		t.Errorf("launch = %+v", launch)
	}
}

// What an older mate's settings say of where a crew runs loads and chooses
// nothing: the spawn says so once, of the project's word or the workspace's.
func TestSpawnRunsInAHostWhateverTheSettingsSay(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ project, workspace, note string }{
		"nobody chose":          {"", "", ""},
		"direct":                {"direct", "direct", ""},
		"the project's herdr":   {"herdr", "herdr", `project.yaml's crew_runner is "herdr", which chooses nothing any more: every Crew runs without a terminal (` + "`mate project crew-runner shop workspace`" + ` ends this note)`},
		"the workspace's herdr": {"", "herdr", `workspace.yaml's crew.runner is "herdr", which chooses nothing any more: every Crew runs without a terminal (` + "`mate crew runner direct`" + ` ends this note)`},
		"nobody's word":         {"tmux", "", `project.yaml's crew_runner is "tmux", which chooses nothing any more: every Crew runs without a terminal (` + "`mate project crew-runner shop workspace`" + ` ends this note)`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDirectCrews(t)
			leaveRunnerSettings(t, d.w, tc.project, tc.workspace)
			if res := d.spawn(t); res.PID == "" || res.SettingNote != tc.note || !store.CrewDirect(d.meta(t)) {
				t.Errorf("result = %+v, meta = %v; want the note %q", res, d.meta(t), tc.note)
			}
		})
	}
}

// leaveRunnerSettings writes the settings an older mate may have left.
func leaveRunnerSettings(t *testing.T, w *store.Workspace, project, workspace string) {
	t.Helper()
	cfg, err := w.LoadProject("shop")
	if err != nil {
		t.Fatal(err)
	}
	cfg.CrewRunner = project
	if err := w.SaveProject("shop", cfg); err != nil {
		t.Fatal(err)
	}
	if err := w.SetCrewRunner(workspace); err != nil {
		t.Fatal(err)
	}
}

// A harness that needs a terminal is refused before there is anything to clean
// up or anybody is stopped. For a crew on a node the hub says it before it
// looks for the node.
func TestAHarnessThatNeedsATerminalIsRefused(t *testing.T) {
	t.Parallel()
	for name, node := range map[string]string{"here": "", "on a node": "", "from the hub": "mini"} {
		t.Run("spawn "+name, func(t *testing.T) {
			t.Parallel()
			d := newDirectCrews(t)
			if name == "on a node" {
				becomeNode(t, d.w)
			}
			d.deps.Harnesses = terminalOnlyHarnesses(t, d.deps.Harnesses)
			_, err := spawn.SpawnCrew(context.Background(), d.w, d.deps, spawn.SpawnCrewRequest{
				Project: "shop", Crew: "k3", Harness: claude.KindClaude, BriefText: brieftest.Ship("work"), Node: node,
			})
			if err == nil || !strings.Contains(err.Error(), "nothing was created") || !strings.Contains(err.Error(), "a crew runs without a terminal, which the claude harness cannot (nobody measured it)") {
				t.Errorf("err = %v", err)
			}
			for _, path := range []string{d.dir, d.w.CrewMeta("shop", "k3"), d.w.WorktreeDir("shop", "k3")} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s is there: %v", path, err)
				}
			}
		})
	}
	t.Run("relaunch", func(t *testing.T) {
		t.Parallel()
		d := newDirectCrews(t)
		d.spawn(t)
		before := d.meta(t)
		d.deps.Harnesses = terminalOnlyHarnesses(t, d.deps.Harnesses)
		for _, opt := range []spawn.RelaunchOptions{{}, {Resume: true}, {Fresh: &spawn.FreshSession{Message: "fix F1"}}} {
			_, err := spawn.RelaunchCrew(context.Background(), d.w, d.deps, "shop", "k3", "", opt)
			if err == nil || !strings.Contains(err.Error(), "nothing was started or stopped") || !strings.Contains(err.Error(), "(nobody measured it)") {
				t.Errorf("%+v: err = %v", opt, err)
			}
		}
		if _, err := os.Stat(d.w.CrewSessionInput("shop", "k3", 2)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("an input for a session nobody started is there: %v", err)
		}
		if !d.alive(t) || !maps.Equal(before, d.meta(t)) {
			t.Errorf("alive %v, meta = %v, had %v", d.alive(t), d.meta(t), before)
		}
	})
}

func TestRelaunchDirectCrewResumesItsSessionOrStartsAFreshOne(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	crewtest.Say(t, d.dir, "work on", crewhost.StatusWorking)

	res := d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	if !res.Resumed || !res.Stopped || res.SessionID != session(1) || res.Ordinal != 1 {
		t.Errorf("resumed: %+v", res)
	}
	if res = d.relaunch(t, spawn.RelaunchOptions{}); res.Resumed || res.SessionID != session(2) || res.Ordinal != 2 {
		t.Errorf("by hand: %+v", res)
	}
	if res = d.relaunch(t, spawn.RelaunchOptions{Fresh: &spawn.FreshSession{Message: "fix F1"}}); res.SessionID != session(3) || res.Ordinal != 3 {
		t.Errorf("fresh: %+v", res)
	}
	if told := d.Told(); !strings.Contains(told[len(told)-1], res.InputPath) {
		t.Errorf("the fresh session was told %q, want its input %s", told[len(told)-1], res.InputPath)
	}
	if want := []string{session(1), session(1) + " resumed", session(2), session(3)}; !slices.Equal(d.Ran(), want) {
		t.Errorf("agents ran as %q, want %q", d.Ran(), want)
	}
	if meta := d.meta(t); meta[spawn.MetaSessionID] != session(3) || !store.CrewDirect(meta) || !d.alive(t) {
		t.Errorf("meta = %v", meta)
	}
}

// A start that did not see its agent open a session leaves none in the meta.
// The next one asks the host, or its log when the host is gone, and goes on
// with that conversation, not with another one.
func TestRelaunchDirectCrewFindsASessionTheMetaLacks(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	for _, killed := range []bool{false, true} {
		if err := d.w.UpdateCrewMeta("shop", "k3", map[string]string{spawn.MetaSessionID: ""}); err != nil {
			t.Fatal(err)
		}
		if killed {
			d.Kill(d.dir)
		}
		res := d.relaunch(t, spawn.RelaunchOptions{Resume: true})
		if !res.Resumed || res.SessionID != session(1) || d.meta(t)[spawn.MetaSessionID] != session(1) {
			t.Errorf("host killed %v: %+v", killed, res)
		}
	}
	if want := []string{session(1), session(1) + " resumed", session(1) + " resumed"}; !slices.Equal(d.Ran(), want) {
		t.Errorf("agents ran as %q, want %q", d.Ran(), want)
	}
}

// The log's end no longer says which session opened, once an agent has worked
// for a while. The id the core kept in the meta does (KeepCrewSession).
func TestRelaunchDirectCrewGoesOnWithASessionTheLogNoLongerNames(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	if err := d.w.UpdateCrewMeta("shop", "k3", map[string]string{spawn.MetaSessionID: ""}); err != nil {
		t.Fatal(err)
	}
	if err := spawn.KeepCrewSession(context.Background(), d.w, "shop", "k3"); err != nil {
		t.Fatal(err)
	}
	d.Kill(d.dir)
	log := filepath.Join(d.dir, crewhost.LogName)
	line, err := json.Marshal(crewhost.Item{At: time.Now(), Kind: string(harness.DirectSaid), Text: strings.Repeat("much work ", 100)})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(strings.Repeat(string(line)+"\n", 1000)); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if res := d.relaunch(t, spawn.RelaunchOptions{Resume: true}); !res.Resumed || res.SessionID != session(1) {
		t.Errorf("result = %+v", res)
	}
	if want := []string{session(1), session(1) + " resumed"}; !slices.Equal(d.Ran(), want) {
		t.Errorf("agents ran as %q, want %q", d.Ran(), want)
	}
}

// The input of a fresh session that no agent read is named again by each
// start until one does: the Mate's message is nowhere else.
func TestRelaunchDirectCrewStillNamesAnInputNoAgentRead(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	d.Set(crewtest.Deaf)
	patient := d.deps.CrewHostTimeout
	d.deps.CrewHostTimeout = 2 * time.Second
	res := d.relaunch(t, spawn.RelaunchOptions{Fresh: &spawn.FreshSession{Message: "fix the header"}})
	if res.BriefDelivered || res.InputPath == "" {
		t.Fatalf("the deaf agent read it: %+v", res)
	}
	d.Kill(d.dir)
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	d.Kill(d.dir)
	d.Unset(crewtest.Deaf)
	d.deps.CrewHostTimeout = patient
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	last := func() string { told := d.Told(); return told[len(told)-1] }
	if !strings.Contains(last(), res.InputPath) || !strings.Contains(last(), d.w.CrewBrief("shop", "k3")) {
		t.Errorf("told %q, which does not name %s", last(), res.InputPath)
	}
	// Read, it is the session's own and not named again.
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	if strings.Contains(last(), res.InputPath) {
		t.Errorf("told again: %q", last())
	}
}

// Whoever asked for a fresh session that did not come up asks again: no other
// start gives the crew that request too.
func TestAFailedFreshRelaunchTakesItsRequestBack(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	input := d.w.CrewSessionInput("shop", "k3", 2)
	fresh := spawn.RelaunchOptions{Fresh: &spawn.FreshSession{Message: "fix the header"}}
	d.Set(crewtest.NoStart)
	if res, err := spawn.RelaunchCrew(context.Background(), d.w, d.deps, "shop", "k3", "", fresh); err == nil {
		t.Fatalf("RelaunchCrew = %+v, with an agent that does not start", res)
	}
	if _, err := os.Stat(input); !os.IsNotExist(err) {
		t.Errorf("%s stays: %v", input, err)
	}
	d.Unset(crewtest.NoStart)
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	d.relaunch(t, fresh)
	named := 0
	for _, line := range d.Told() {
		if strings.Contains(line, input) {
			named++
		}
	}
	if named != 1 {
		t.Errorf("the request was given %d times: %q", named, d.Told())
	}
}

// An agent that runs may still take the request, though mate could not write
// down that it does.
func TestAFreshRelaunchThatIsNotRecordedLeavesItsRequest(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	d.Set(crewtest.Deaf)
	d.deps.CrewHostTimeout = 2 * time.Second
	d.OnStart(func(string) {
		if err := errors.Join(os.Remove(d.w.CrewMeta("shop", "k3")), os.Mkdir(d.w.CrewMeta("shop", "k3"), 0o700)); err != nil {
			t.Error(err)
		}
	})
	_, err := spawn.RelaunchCrew(context.Background(), d.w, d.deps, "shop", "k3", "", spawn.RelaunchOptions{Fresh: &spawn.FreshSession{Message: "fix the header"}})
	if err == nil || !d.alive(t) {
		t.Fatalf("err = %v, alive = %v", err, d.alive(t))
	}
	if _, err := os.Stat(d.w.CrewSessionInput("shop", "k3", 2)); err != nil {
		t.Error(err)
	}
}

// A conversation that is gone shows as a host that ends. The crew gets one
// fresh session and is told.
func TestRelaunchDirectCrewGoesFreshWhenTheSessionIsGone(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	d.Set(crewtest.NoResume)
	res := d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	if res.Resumed || res.SessionID != session(2) || !strings.Contains(res.ResumeNote, "resuming the claude session "+session(1)+" failed") {
		t.Errorf("result = %+v", res)
	}
	if told := d.Told(); !strings.Contains(told[len(told)-1], "your earlier conversation is not available") {
		t.Errorf("told = %q", told)
	}
	if n := d.meta(t)[spawn.MetaSessions]; res.Ordinal != 2 || n != "2" {
		t.Errorf("session %d, meta says %s; it is the second", res.Ordinal, n)
	}
}

// What the last host left is no reason to keep a crew down.
func TestRelaunchDirectCrewOverDamagedMessages(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	d.Kill(d.dir)
	if err := os.WriteFile(filepath.Join(d.dir, crewhost.MessagesName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := d.relaunch(t, spawn.RelaunchOptions{Resume: true}); !res.Resumed || !strings.Contains(res.Note, "may have missed the first line of its last start") {
		t.Errorf("result = %+v", res)
	}
}

// A failed spawn holds the crew until it has taken everything back: the core
// would start an agent in the worktree that is being removed.
func TestAFailedSpawnHoldsTheCrewUntilItIsRecordedAsOne(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.Set(crewtest.NoStart)
	next := make(chan map[string]string, 1)
	d.OnStart(func(string) {
		if held, err := d.w.CrewStopping("shop", "k3"); err != nil || !held {
			t.Errorf("held = %v, %v", held, err)
		}
		go func() {
			var meta map[string]string
			if unlock, err := d.w.LockCrewStop(context.Background(), "shop", "k3"); err == nil {
				meta, _ = d.w.ReadCrewMeta("shop", "k3")
				unlock()
			}
			next <- meta
		}()
	})
	if _, err := d.trySpawn(claude.KindClaude); err == nil {
		t.Fatal("the agent did not start and the spawn did not fail")
	}
	if meta := <-next; meta[spawn.MetaState] != spawn.CrewStateFailed || meta[spawn.MetaAgent] != "" {
		t.Errorf("whoever came next found %v", meta)
	}
}

func TestSpawnDirectCrewWhoseHostEndsSaysWhyAndLeavesNothing(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.Set(crewtest.NoStart)
	_, err := d.trySpawn(claude.KindClaude)
	if err == nil || !strings.Contains(err.Error(), "No conversation found") {
		t.Fatalf("err = %v, want the agent's own words", err)
	}
	if meta := d.meta(t); meta[spawn.MetaState] != spawn.CrewStateFailed || store.CrewRecorded(meta) {
		t.Errorf("meta = %v", meta)
	}
	if _, err := os.Stat(d.w.WorktreeDir("shop", "k3")); !os.IsNotExist(err) {
		t.Errorf("the worktree is left: %v", err)
	}
	if _, err := crewhost.ReadLaunch(d.dir); !errors.Is(err, os.ErrNotExist) || d.alive(t) {
		t.Errorf("a host may still start: %v", err)
	}
	d.Unset(crewtest.NoStart)
	d.spawn(t)
}

// An agent that is only slow is left alone, as a pane that stays idle is.
func TestSpawnDirectCrewWarnsWhenTheBriefIsNotTaken(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.Set(crewtest.Deaf)
	d.deps.CrewHostTimeout = 2 * time.Second
	res := d.spawn(t)
	if res.BriefDelivered || !strings.Contains(res.DeliveryWarning, "had not taken it") || res.PaneTail == "" || !d.alive(t) {
		t.Errorf("result = %+v", res)
	}
	if res.SessionID != session(1) {
		t.Errorf("session = %q, want the one the launch named", res.SessionID)
	}
}

// A mate that died after it started a host and before it wrote the meta left
// an agent nobody knows of. The next start ends it.
func TestAStartEndsTheHostAnInterruptedOneLeft(t *testing.T) {
	t.Parallel()
	orphan := func(t *testing.T, d *directCrews, launch crewhost.Launch) {
		t.Helper()
		if err := crewhost.WriteLaunch(d.dir, launch); err != nil {
			t.Fatal(err)
		}
		if _, _, err := d.deps.Hosts.StartHost(spawn.HostSpec{Argv: []string{"mate", "crew", "host"}, Dir: d.dir, Env: os.Environ(), Log: crewhost.OutputPath(d.dir)}); err != nil {
			t.Fatal(err)
		}
		crewtest.AwaitStatus(t, d.dir, crewhost.StatusIdle)
		if _, err := crewhost.Dial(d.dir).Say(context.Background(), crewhost.NewID(), "work for nobody", crewtest.Patience); err != nil {
			t.Fatal(err)
		}
	}
	launch := func(d *directCrews, session string) crewhost.Launch {
		return crewhost.Launch{Project: "shop", Crew: "k3", Harness: "claude", Program: "claude",
			Args: []string{"--session-id", session}, Dir: d.w.Root(), Prompt: "orphan"}
	}
	t.Run("relaunch", func(t *testing.T) {
		d := newDirectCrews(t)
		d.spawn(t)
		if _, err := spawn.HaltCrew(context.Background(), d.w, d.deps, "shop", "k3"); err != nil {
			t.Fatal(err)
		}
		orphan(t, d, launch(d, session(9)))
		before := d.state(t).AgentPID
		res := d.relaunch(t, spawn.RelaunchOptions{Resume: true})
		if !res.Stopped || d.state(t).AgentPID == before {
			t.Errorf("result = %+v, state = %+v", res, d.state(t))
		}
		if res.SessionID != session(9) {
			t.Errorf("it resumed %s, want the session the agent was in last", res.SessionID)
		}
	})
	t.Run("a stop of a halted crew", func(t *testing.T) {
		d := newDirectCrews(t)
		d.spawn(t)
		if _, err := spawn.HaltCrew(context.Background(), d.w, d.deps, "shop", "k3"); err != nil {
			t.Fatal(err)
		}
		orphan(t, d, launch(d, session(9)))
		if _, err := spawn.StopCrew(context.Background(), d.w, d.deps, "shop", "k3", false); err != nil {
			t.Fatal(err)
		}
		if d.alive(t) {
			t.Error("the host still runs")
		}
	})
}

// killedWaiting runs start as a mate that dies while it waits for the agent
// to take its first line. The host lives on.
func (d *directCrews) killedWaiting(t *testing.T, start func(spawn.Deps)) {
	t.Helper()
	d.Set(crewtest.Deaf)
	deps := d.deps
	died := false
	deps.Sleep = func(context.Context, time.Duration) error {
		if s, err := crewhost.Dial(d.dir).State(context.Background()); err == nil && s.AgentPID > 0 {
			died = true
			goruntime.Goexit()
		}
		time.Sleep(10 * time.Millisecond)
		return nil
	}
	over := make(chan struct{})
	go func() {
		defer close(over)
		start(deps)
	}()
	<-over
	if !died || !d.alive(t) {
		t.Fatal("the start was not cut short with its host alive")
	}
	d.Unset(crewtest.Deaf)
}

func killedInASpawn(t *testing.T) *directCrews {
	t.Helper()
	d := newDirectCrews(t)
	d.killedWaiting(t, func(deps spawn.Deps) {
		_, _ = spawn.SpawnCrew(context.Background(), d.w, deps, spawn.SpawnCrewRequest{
			Project: "shop", Crew: "k3", Harness: claude.KindClaude, BriefText: brieftest.Ship("work")})
	})
	return d
}

// So does one that is killed in a relaunch: what runs is the session that it
// opened, not the one before.
func TestACrewWhoseRelaunchWasKilledIsRecordedInItsNewSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := newDirectCrews(t)
	d.spawn(t)
	d.killedWaiting(t, func(deps spawn.Deps) {
		_, _ = spawn.RelaunchCrew(ctx, d.w, deps, "shop", "k3", "")
	})
	if err := spawn.KeepCrewSession(ctx, d.w, "shop", "k3"); err != nil {
		t.Fatal(err)
	}
	if meta := d.meta(t); meta[spawn.MetaSessionID] != session(2) || meta[spawn.MetaSessions] != "2" || meta["pid"] != strconv.Itoa(d.state(t).PID) {
		t.Errorf("meta = %v", meta)
	}
	// What the host of that very pid says is so, whatever the start expected.
	crewtest.Say(t, d.dir, "hello", crewhost.StatusIdle) // it names its session when it takes a line
	for pid, want := range map[string]string{d.meta(t)["pid"]: session(2), "1": session(1)} {
		if err := d.w.UpdateCrewMeta("shop", "k3", map[string]string{spawn.MetaSessionID: session(1), "pid": pid}); err != nil {
			t.Fatal(err)
		}
		if err := spawn.KeepCrewSession(ctx, d.w, "shop", "k3"); err != nil {
			t.Fatal(err)
		}
		if got := d.meta(t)[spawn.MetaSessionID]; got != want {
			t.Errorf("with pid %s recorded the session is %s, want %s", pid, got, want)
		}
	}
	d.Kill(d.dir)
	if err := d.w.UpdateCrewMeta("shop", "k3", map[string]string{spawn.MetaSessionID: session(2)}); err != nil {
		t.Fatal(err)
	}
	if res := d.relaunch(t, spawn.RelaunchOptions{Resume: true}); res.SessionID != session(2) || res.Ordinal != 2 {
		t.Errorf("result = %+v", res)
	}
}

// A mate that is killed in the middle of a spawn leaves a crew that is on
// record with its worktree and branch, so everything that ends a crew or
// starts it again finds the agent.
func TestACrewWhoseSpawnWasKilledCanBeDealtWith(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("record", func(t *testing.T) {
		d := killedInASpawn(t)
		meta := d.meta(t)
		for key, want := range map[string]string{"runner": "direct", "agent": "crew-k3", "pid": "", spawn.MetaState: spawn.CrewStateSpawned,
			spawn.MetaHarness: "claude", spawn.MetaBranch: "mate/k3", spawn.MetaWorktree: ".worktrees/shop-k3", store.MetaRepo: "shop", spawn.MetaSessions: "1"} {
			if meta[key] != want {
				t.Errorf("meta %s = %q, want %q", key, meta[key], want)
			}
		}
		if live := spawn.CrewHostLiveness(ctx, d.w); !live[query.CrewKey{Project: "shop", Crew: "k3"}] {
			t.Errorf("liveness = %v", live)
		}
		if _, err := d.trySpawn(claude.KindClaude); err == nil || !strings.Contains(err.Error(), "already running") {
			t.Errorf("a second spawn: %v", err)
		}
		if err := spawn.KeepCrewSession(ctx, d.w, "shop", "k3"); err != nil {
			t.Fatal(err)
		}
		if meta = d.meta(t); meta["pid"] != strconv.Itoa(d.state(t).PID) || meta[spawn.MetaSessionID] != session(1) {
			t.Errorf("the record was not completed: %v", meta)
		}
	})
	t.Run("stop", func(t *testing.T) {
		d := killedInASpawn(t)
		res, err := spawn.StopCrew(ctx, d.w, d.deps, "shop", "k3", false)
		if err != nil || res.AlreadyGone || res.State != spawn.CrewStateFinished || !res.WorktreeRemoved || !res.BranchRemoved || d.alive(t) {
			t.Errorf("result = %+v, %v; alive %v", res, err, d.alive(t))
		}
	})
	t.Run("halt", func(t *testing.T) {
		d := killedInASpawn(t)
		if live, err := spawn.HaltCrew(ctx, d.w, d.deps, "shop", "k3"); err != nil || !live || d.alive(t) || store.CrewRecorded(d.meta(t)) {
			t.Errorf("live = %v, %v; alive %v", live, err, d.alive(t))
		}
	})
	t.Run("relaunch", func(t *testing.T) {
		d := killedInASpawn(t)
		before := d.state(t).AgentPID
		res := d.relaunch(t, spawn.RelaunchOptions{})
		if !res.Stopped || d.state(t).AgentPID == before || d.meta(t)["pid"] != res.PID || res.PID == "" {
			t.Errorf("result = %+v, meta = %v", res, d.meta(t))
		}
	})
	t.Run("project remove", func(t *testing.T) {
		d := killedInASpawn(t)
		res, err := spawn.RemoveProject(ctx, d.w, d.deps, "shop", spawn.RemoveProjectOptions{})
		if err != nil || !res.Removed || len(res.Stopped) != 1 || d.alive(t) {
			t.Errorf("result = %+v, %v; alive %v", res, err, d.alive(t))
		}
	})
}

// While a spawn waits, whoever stops the crew waits too, and the core reads
// the crew as somebody's.
func TestASpawnHoldsTheCrewUntilItsRecordIsWhole(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	var stopping bool
	var early map[string]string
	d.OnStart(func(string) {
		stopping, _ = d.w.CrewStopping("shop", "k3")
		early = d.meta(t)
	})
	d.spawn(t)
	if !stopping || early[spawn.MetaAgent] != "crew-k3" || early["pid"] != "" {
		t.Errorf("held = %v, meta before the host = %v", stopping, early)
	}
	if early[spawn.MetaStartedAt] != d.meta(t)[spawn.MetaStartedAt] {
		t.Errorf("started_at moved from %s to %s", early[spawn.MetaStartedAt], d.meta(t)[spawn.MetaStartedAt])
	}
	if held, _ := d.w.CrewStopping("shop", "k3"); held {
		t.Error("the crew is still held")
	}
}

func TestTwoRelaunchesAtOnceLeaveOneHost(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := spawn.RelaunchCrew(context.Background(), d.w, d.deps, "shop", "k3", ""); err != nil {
				t.Errorf("RelaunchCrew: %v", err)
			}
		}()
	}
	wg.Wait()
	meta := d.meta(t)
	if !d.alive(t) || meta[spawn.MetaSessionID] != d.state(t).SessionID || meta[spawn.MetaSessions] != "3" {
		t.Errorf("meta = %v, state = %+v", meta, d.state(t))
	}
}

// Recovery's relaunch finds the crew restarted, or stopped, by somebody
// faster and leaves it so.
func TestRelaunchOfALostCrewLeavesOneThatIsNot(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	lost := func() error {
		_, err := spawn.RelaunchCrew(context.Background(), d.w, d.deps, "shop", "k3", "", spawn.RelaunchOptions{Resume: true, Lost: true})
		return err
	}
	if err := lost(); !errors.Is(err, spawn.ErrCrewNotLost) || len(d.Starts()) != 1 {
		t.Fatalf("over a live crew: %v, %d hosts", err, len(d.Starts()))
	}
	d.Kill(d.dir)
	if err := lost(); err != nil || !d.alive(t) || d.state(t).SessionID != session(1) {
		t.Fatalf("over a dead one: %v", err)
	}
	if live, err := spawn.HaltCrew(context.Background(), d.w, d.deps, "shop", "k3"); err != nil || !live {
		t.Fatalf("HaltCrew = %v, %v", live, err)
	}
	if err := lost(); !errors.Is(err, spawn.ErrCrewNotLost) || d.alive(t) {
		t.Fatalf("over a halted one: %v", err)
	}
	unlock, err := d.w.LockCrewStop(context.Background(), "shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	if err := lost(); !errors.Is(err, spawn.ErrCrewNotLost) {
		t.Fatalf("over one that is being stopped: %v", err)
	}
	unlock()
	if _, err := spawn.StopCrew(context.Background(), d.w, d.deps, "shop", "k3", false); err != nil {
		t.Fatal(err)
	}
	if err := lost(); !errors.Is(err, spawn.ErrCrewNotLost) {
		t.Fatalf("over a closed one: %v", err)
	}
}

// A relaunch that waited while another process removed the project starts
// nothing.
func TestRelaunchThatWaitedLooksForItsProjectAgain(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	d.Kill(d.dir)
	unlock, err := d.w.LockCrewStop(context.Background(), "shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	here, err := store.Open(d.w.Root())
	if err != nil {
		t.Fatal(err)
	}
	over := make(chan error, 1)
	go func() {
		_, err := spawn.RelaunchCrew(context.Background(), here, d.deps, "shop", "k3", "")
		over <- err
	}()
	time.Sleep(200 * time.Millisecond) // it has looked once and waits
	if err := d.w.RemoveProject("shop"); err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := <-over; !errors.Is(err, store.ErrNoProject) || len(d.Starts()) != 1 {
		t.Errorf("err = %v, %d hosts", err, len(d.Starts()))
	}
}

// What others write to the meta while a start runs stays.
func TestAStartKeepsWhatOthersWroteToTheMeta(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	note := func(value string) {
		d.OnStart(func(string) {
			if err := d.w.UpdateCrewMeta("shop", "k3", map[string]string{"pr_state": value}); err != nil {
				t.Error(err)
			}
		})
	}
	note("open")
	d.spawn(t)
	if got := d.meta(t)["pr_state"]; got != "open" {
		t.Errorf("pr_state = %q after the spawn", got)
	}
	note("merged")
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	if got := d.meta(t)["pr_state"]; got != "merged" {
		t.Errorf("pr_state = %q after the relaunch", got)
	}
	note("closed")
	d.Set(crewtest.NoStart)
	if _, err := spawn.RelaunchCrew(context.Background(), d.w, d.deps, "shop", "k3", ""); err == nil {
		t.Fatal("the agent did not start and the relaunch did not fail")
	}
	if meta := d.meta(t); meta["pr_state"] != "closed" || meta[spawn.MetaSessionID] != session(1) || meta[spawn.MetaSessions] != "1" {
		t.Errorf("meta after a relaunch that failed = %v", meta)
	}
}

// A crew that asked and has no answer is not told to start when mate brings
// it back.
func TestALostCrewThatWaitsGoesOnWaiting(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	status := func(lines string) {
		t.Helper()
		if err := os.WriteFile(d.w.CrewStatus("shop", "k3"), []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reopened := func() string {
		t.Helper()
		d.Kill(d.dir)
		d.relaunch(t, spawn.RelaunchOptions{Resume: true, Lost: true})
		told := d.Told()
		return told[len(told)-1]
	}
	const wait = "Keep waiting for the answer"
	status("working: x\nneeds-decision: A or B\n")
	if got := reopened(); !strings.Contains(got, wait) || !strings.Contains(got, "needs-decision: A or B") || strings.Contains(got, "Start now") {
		t.Errorf("told %q", got)
	}
	// Its conversation is lost, its question is not.
	d.Set(crewtest.NoResume)
	if got := reopened(); !strings.Contains(got, wait) || !strings.Contains(got, d.w.CrewBrief("shop", "k3")) {
		t.Errorf("in a new session: %q", got)
	}
	d.Unset(crewtest.NoResume)
	if got := reopened(); !strings.Contains(got, wait) {
		t.Errorf("once more: %q", got)
	}
	// By hand it is to go on.
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	if told := d.Told(); strings.Contains(told[len(told)-1], wait) {
		t.Errorf("by hand: %q", told[len(told)-1])
	}
	status("pr-open: https://example.com/1\n")
	if got := reopened(); !strings.Contains(got, wait) {
		t.Errorf("with a pull request: %q", got)
	}
	if _, err := d.say(context.Background(), "A"); err != nil {
		t.Fatal(err)
	}
	if got := reopened(); strings.Contains(got, wait) || !strings.Contains(got, "Go on where you were") {
		t.Errorf("answered: %q", got)
	}
	status("needs-decision: A or B\nworking: A\n")
	if got := reopened(); strings.Contains(got, wait) {
		t.Errorf("at work: %q", got)
	}
}

// A crew in its second session was asked something the brief does not say.
// Codex took the brief, named as an order in that same conversation, for one
// that replaces the Mate's message, and reported the work done.
func TestALostCrewGoesOnWithWhatItWasAskedLast(t *testing.T) {
	t.Parallel()
	const same, gone, unseen = "This is the same conversation", "your earlier conversation is not available", "no session of yours has seen it"
	setup := func(t *testing.T) (d *directCrews, input, brief string, reopened func() string) {
		d = newDirectCrews(t)
		d.spawn(t)
		return d, d.w.CrewSessionInput("shop", "k3", 2), d.w.CrewBrief("shop", "k3"), func() string {
			t.Helper()
			d.Kill(d.dir)
			d.relaunch(t, spawn.RelaunchOptions{Resume: true, Lost: true})
			told := d.Told()
			return told[len(told)-1]
		}
	}
	fresh := spawn.RelaunchOptions{Fresh: &spawn.FreshSession{Message: "fix the header"}}
	t.Run("the same conversation", func(t *testing.T) {
		d, _, brief, reopened := setup(t)
		d.relaunch(t, fresh)
		got := reopened()
		if !strings.Contains(got, same) || !strings.Contains(got, "the last message included") || !strings.Contains(got, brief) {
			t.Errorf("told %q", got)
		}
		if strings.Contains(got, "follow") || strings.Contains(got, "Start now") {
			t.Errorf("an order: %q", got)
		}
	})
	t.Run("the input not read", func(t *testing.T) {
		d, input, _, reopened := setup(t)
		d.Set(crewtest.Deaf)
		patient := d.deps.CrewHostTimeout
		d.deps.CrewHostTimeout = 2 * time.Second
		d.relaunch(t, fresh)
		d.Unset(crewtest.Deaf)
		d.deps.CrewHostTimeout = patient
		got := reopened()
		if !strings.Contains(got, same) || !strings.Contains(got, "Read and follow "+input) || !strings.Contains(got, unseen) || strings.Contains(got, "follow the brief") {
			t.Errorf("told %q", got)
		}
	})
	t.Run("the brief not read", func(t *testing.T) {
		d := newDirectCrews(t)
		d.Set(crewtest.Deaf)
		patient := d.deps.CrewHostTimeout
		d.deps.CrewHostTimeout = 2 * time.Second
		d.spawn(t)
		d.Unset(crewtest.Deaf)
		d.deps.CrewHostTimeout = patient
		d.Kill(d.dir)
		d.relaunch(t, spawn.RelaunchOptions{Resume: true, Lost: true})
		if told := d.Told(); len(told) != 1 || told[0] != spawn.BriefPrompt(d.w.CrewBrief("shop", "k3")) {
			t.Errorf("told %q", told)
		}
	})
	t.Run("the conversation gone", func(t *testing.T) {
		d, input, brief, reopened := setup(t)
		d.relaunch(t, fresh)
		d.Set(crewtest.NoResume)
		got := reopened()
		if !strings.Contains(got, gone) || !strings.Contains(got, "follow the brief at "+brief) || !strings.Contains(got, "Read and follow "+input) || strings.Contains(got, same) || strings.Contains(got, unseen) {
			t.Errorf("told %q", got)
		}
		// The one that stood in for it is gone as well.
		if got := reopened(); !strings.Contains(got, gone) || !strings.Contains(got, "Read and follow "+input) {
			t.Errorf("then told %q", got)
		}
	})
	t.Run("the conversation gone of one that waits", func(t *testing.T) {
		d, input, _, reopened := setup(t)
		d.relaunch(t, fresh)
		if err := os.WriteFile(d.w.CrewStatus("shop", "k3"), []byte("needs-decision: A or B\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		d.Set(crewtest.NoResume)
		if got := reopened(); !strings.Contains(got, gone) || !strings.Contains(got, input) || !strings.Contains(got, "Keep waiting") || strings.Contains(got, "Start now") {
			t.Errorf("told %q", got)
		}
	})
	t.Run("an earlier crew's input", func(t *testing.T) {
		d, input, _, reopened := setup(t)
		if err := os.WriteFile(input, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		before := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(input, before, before); err != nil {
			t.Fatal(err)
		}
		d.relaunch(t, spawn.RelaunchOptions{})
		d.Set(crewtest.NoResume)
		if got := reopened(); !strings.Contains(got, gone) || strings.Contains(got, input) {
			t.Errorf("told %q", got)
		}
	})
}

// The agent took the answer, and the mate that gave it died before it wrote
// that down.
func TestALostCrewWhoseAnswerWasNotLoggedDoesNotWait(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	crewtest.AwaitStatus(t, d.dir, crewhost.StatusIdle)
	if err := os.WriteFile(d.w.CrewStatus("shop", "k3"), []byte("needs-decision: A or B\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := crewhost.NewID()
	unlogged := func(at time.Time) {
		t.Helper()
		if err := d.w.WithCrewSay("shop", "k3", func(_ []store.CrewSayAttempt, save func([]store.CrewSayAttempt) error) error {
			return save([]store.CrewSayAttempt{{ID: id, Text: "take A", Source: store.SourceMate, At: at}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	reopened := func() string {
		t.Helper()
		d.Kill(d.dir)
		d.relaunch(t, spawn.RelaunchOptions{Resume: true, Lost: true})
		told := d.Told()
		return told[len(told)-1]
	}
	const wait = "Keep waiting for the answer"
	// One from before the question answers nothing.
	unlogged(time.Now().Add(-time.Hour))
	if got := reopened(); !strings.Contains(got, wait) {
		t.Errorf("told %q", got)
	}
	unlogged(time.Now())
	if _, err := crewhost.Dial(d.dir).Say(context.Background(), id, "take A", crewtest.Patience); err != nil {
		t.Fatal(err)
	}
	if got := reopened(); strings.Contains(got, wait) || !strings.Contains(got, "Go on where you were") {
		t.Errorf("answered: %q", got)
	}
	if said, err := d.say(context.Background(), "take A"); err != nil || !said.Again || d.told("take A") != 1 {
		t.Errorf("sent again: %+v, %v; told %q", said, err, d.Told())
	}
}

func TestHaltDirectCrewKeepsWhatARelaunchNeeds(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	d.Set(crewtest.Hold)
	crewtest.Say(t, d.dir, "work on", crewhost.StatusWorking)
	if got, err := crewhost.Dial(d.dir).Say(context.Background(), crewhost.NewID(), "for later", 0); err != nil || got != crewhost.Kept {
		t.Fatalf("Say = %q, %v", got, err)
	}
	if live, err := spawn.HaltCrew(context.Background(), d.w, d.deps, "shop", "k3"); err != nil || !live {
		t.Fatalf("HaltCrew = %v, %v", live, err)
	}
	meta := d.meta(t)
	if d.alive(t) || store.CrewRecorded(meta) || !store.CrewDirect(meta) || meta["pid"] != "" || meta["socket"] != "" || meta[spawn.MetaSessionID] != session(1) {
		t.Errorf("meta = %v", meta)
	}
	if res := d.relaunch(t, spawn.RelaunchOptions{Resume: true}); !res.Resumed || res.Stopped {
		t.Errorf("result = %+v", res)
	}
	crewtest.Eventually(t, "the next agent has the message the last one did not take", func() bool {
		return slices.Contains(d.Told(), "for later")
	})
}

// owe leaves the crew with a line its agent does not take.
func (d *directCrews) owe(t *testing.T, text string) {
	t.Helper()
	d.Set(crewtest.Hold)
	crewtest.Say(t, d.dir, "work on", crewhost.StatusWorking)
	if _, err := crewhost.Dial(d.dir).Say(context.Background(), crewhost.NewID(), text, 0); err != nil {
		t.Fatal(err)
	}
}

// A stop whose teardown fails has ended the agent and not the crew.
func TestStopDirectCrewWhoseWorktreeStaysKeepsItsMessages(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	worktree := d.spawn(t).Worktree
	d.owe(t, "for later")
	git(t, worktree, "worktree", "lock", worktree)
	if _, err := spawn.StopCrew(context.Background(), d.w, d.deps, "shop", "k3", false); err == nil {
		t.Fatal("a locked worktree was removed")
	}
	if meta := d.meta(t); store.CrewRecorded(meta) || meta[spawn.MetaState] != spawn.CrewStateSpawned {
		t.Errorf("meta = %v; the core would start this crew again", meta)
	}
	git(t, worktree, "worktree", "unlock", worktree)
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	crewtest.Eventually(t, "the agent has the line", func() bool { return d.told("for later") == 1 })
}

func TestStopDirectCrewEndsItsHostAndDropsItsMessages(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	d.owe(t, "too late")
	res, err := spawn.StopCrew(context.Background(), d.w, d.deps, "shop", "k3", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.AlreadyGone || !res.Confirmed || res.State != spawn.CrewStateFinished || !res.WorktreeRemoved || res.SessionID != session(1) {
		t.Errorf("result = %+v", res)
	}
	if !slices.Equal(res.Untaken, []string{"too late"}) || !strings.HasPrefix(res.CrewLine("shop", "k3"), "shop/k3: agent crew-k3 (stopped); worktree") || !strings.Contains(res.CrewLine("shop", "k3"), `1 line(s) its agent never took: "too late"`) {
		t.Errorf("untaken = %q: %s", res.Untaken, res.CrewLine("shop", "k3"))
	}
	meta := d.meta(t)
	if d.alive(t) || store.CrewRecorded(meta) || !store.CrewDirect(meta) || meta["pid"] != "" || meta["socket"] != "" {
		t.Errorf("meta = %v", meta)
	}
	if _, err := os.Stat(filepath.Join(d.dir, crewhost.MessagesName)); !os.IsNotExist(err) {
		t.Errorf("messages.json is left: %v", err)
	}

	d.spawn(t)
	if slices.Contains(d.Told(), "too late") {
		t.Error("the id's next crew was told what the last one was not")
	}
}

func TestStopDirectCrewWhoseHostDied(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	d.Kill(d.dir)
	res, err := spawn.StopCrew(context.Background(), d.w, d.deps, "shop", "k3", false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.AlreadyGone || res.State != spawn.CrewStateFinished {
		t.Errorf("result = %+v", res)
	}
}

func TestStopDirectCrewRefusesUnlandedWorkAndLeavesItRunning(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	res := d.spawn(t)
	commitInWorktree(t, res.Worktree, "a.txt", "a")
	if _, err := spawn.StopCrew(context.Background(), d.w, d.deps, "shop", "k3", false); !errors.Is(err, spawn.ErrUnlandedWork) || !d.alive(t) {
		t.Fatalf("err = %v, alive = %v", err, d.alive(t))
	}
}

func TestRemoveProjectEndsItsDirectCrews(t *testing.T) {
	t.Parallel()
	remove := func(t *testing.T, d *directCrews) spawn.RemoveProjectResult {
		t.Helper()
		res, err := spawn.RemoveProject(context.Background(), d.w, d.deps, "shop", spawn.RemoveProjectOptions{})
		if err != nil || !res.Removed {
			t.Fatalf("RemoveProject = %+v, %v", res, err)
		}
		if d.alive(t) {
			t.Error("a host still runs")
		}
		return res
	}
	t.Run("running", func(t *testing.T) {
		d := newDirectCrews(t)
		d.spawn(t)
		if res := remove(t, d); len(res.Stopped) != 1 || res.Stopped[0].Cleared || res.Stopped[0].Stop.AlreadyGone {
			t.Errorf("stopped = %+v", res.Stopped)
		}
	})
	t.Run("host dead, work not landed", func(t *testing.T) {
		d := newDirectCrews(t)
		commitInWorktree(t, d.spawn(t).Worktree, "a.txt", "a")
		d.owe(t, "for later")
		d.Kill(d.dir)
		if res := remove(t, d); len(res.Stopped) != 1 || !res.Stopped[0].Cleared || !slices.Equal(res.Stopped[0].Stop.Untaken, []string{"for later"}) {
			t.Errorf("stopped = %+v", res.Stopped)
		}
		if meta := d.meta(t); store.CrewRecorded(meta) || meta[spawn.MetaState] != spawn.CrewStateSpawned {
			t.Errorf("meta = %v", meta)
		}
		// The crew is still open, and so is what it was promised.
		if owed, err := crewhost.Unsent(d.dir); err != nil || !slices.Equal(owed, []string{"for later"}) {
			t.Errorf("owed = %q, %v", owed, err)
		}
	})
	t.Run("in the middle of a relaunch", func(t *testing.T) {
		d := newDirectCrews(t)
		d.spawn(t)
		d.Kill(d.dir)
		begun, goOn, over := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		d.OnStart(func(string) { close(begun); <-goOn })
		go func() {
			_, err := spawn.RelaunchCrew(context.Background(), d.w, d.deps, "shop", "k3", "", spawn.RelaunchOptions{Resume: true})
			over <- err
		}()
		<-begun
		proceed := sync.OnceFunc(func() { close(goOn) })
		res, err := spawn.RemoveProject(context.Background(), d.w, d.deps, "shop", spawn.RemoveProjectOptions{
			Progress: func(string) { proceed() }, // the crew's host was dead when it looked
		})
		if rerr := <-over; rerr != nil {
			t.Errorf("RelaunchCrew: %v", rerr)
		}
		if err != nil || !res.Removed || d.alive(t) || len(res.Stopped) != 1 || res.Stopped[0].Cleared {
			t.Errorf("RemoveProject = %+v, %v; alive %v", res, err, d.alive(t))
		}
	})
	t.Run("started again by hand since", func(t *testing.T) {
		d := newDirectCrews(t)
		d.spawn(t)
		d.Kill(d.dir)
		res, err := spawn.RemoveProject(context.Background(), d.w, d.deps, "shop", spawn.RemoveProjectOptions{
			Progress: func(step string) {
				if step == "unregistering shop" {
					d.relaunch(t, spawn.RelaunchOptions{Resume: true})
					d.owe(t, "for later")
				}
			},
		})
		if err != nil || !res.Removed || d.alive(t) || len(res.Stopped) != 2 || !res.Stopped[0].Cleared || res.Stopped[1].Cleared {
			t.Fatalf("RemoveProject = %+v, %v; alive %v", res, err, d.alive(t))
		}
		if line := res.Stopped[1].Stop.CrewLine("shop", "k3"); !strings.Contains(line, `(stopped); worktree and branch kept; state spawned; 1 line(s) its agent never took: "for later"`) {
			t.Errorf("said %q", line)
		}
		if meta := d.meta(t); store.CrewRecorded(meta) || meta[spawn.MetaState] != spawn.CrewStateSpawned || meta[spawn.MetaSessionID] != session(1) {
			t.Errorf("meta = %v", meta)
		}
	})
	t.Run("a relaunch waits for its end", func(t *testing.T) {
		d := newDirectCrews(t)
		d.spawn(t)
		crewtest.Spawn(t, d.w, d.deps, "shop", "k4", claude.KindClaude)
		d.Kill(d.dir)
		d.Kill(d.w.CrewDir("shop", "k4"))
		here, err := store.Open(d.w.Root())
		if err != nil {
			t.Fatal(err)
		}
		// k4 holds the removal up once it is done with k3.
		var unlock func()
		looks, over := make(chan struct{}), make(chan error, 1)
		go func() {
			_, err := spawn.RemoveProject(context.Background(), d.w, d.deps, "shop", spawn.RemoveProjectOptions{
				Progress: func(step string) {
					if step == "unregistering shop" {
						var err error
						if unlock, err = d.w.LockCrewStop(context.Background(), "shop", "k4"); err != nil {
							t.Error(err)
						}
						close(looks)
					}
				},
			})
			over <- err
		}()
		<-looks
		crewtest.Eventually(t, "the removal holds k3", func() bool {
			held, err := d.w.CrewStopping("shop", "k3")
			return err == nil && held
		})
		relaunched := make(chan error, 1)
		go func() {
			_, err := spawn.RelaunchCrew(context.Background(), here, d.deps, "shop", "k3", "")
			relaunched <- err
		}()
		time.Sleep(200 * time.Millisecond) // it waits by now
		unlock()
		if err := <-over; err != nil {
			t.Errorf("RemoveProject: %v", err)
		}
		if err := <-relaunched; !errors.Is(err, store.ErrNoProject) || d.alive(t) || len(d.Starts()) != 2 {
			t.Errorf("RelaunchCrew: %v; %d hosts", err, len(d.Starts()))
		}
	})
	t.Run("halted with a line owed", func(t *testing.T) {
		d := newDirectCrews(t)
		d.spawn(t)
		d.owe(t, "for later")
		if _, err := spawn.HaltCrew(context.Background(), d.w, d.deps, "shop", "k3"); err != nil {
			t.Fatal(err)
		}
		if res := remove(t, d); len(res.Stopped) != 1 || !slices.Equal(res.Stopped[0].Stop.Untaken, []string{"for later"}) {
			t.Errorf("stopped = %+v", res.Stopped)
		}
	})
}

func TestCrewHostLivenessAsksOpenDirectCrewsOnly(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	key := spawn.CrewHostLiveness(context.Background(), d.w)
	if len(key) != 1 {
		t.Fatalf("liveness = %v", key)
	}
	for k, alive := range key {
		if k.Project != "shop" || k.Crew != "k3" || !alive {
			t.Errorf("%+v = %v", k, alive)
		}
	}
	d.Kill(d.dir)
	for k, alive := range spawn.CrewHostLiveness(context.Background(), d.w) {
		if alive {
			t.Errorf("%+v is alive after its host died", k)
		}
	}
	if _, err := spawn.HaltCrew(context.Background(), d.w, d.deps, "shop", "k3"); err != nil {
		t.Fatal(err)
	}
	if got := spawn.CrewHostLiveness(context.Background(), d.w); len(got) != 0 {
		t.Errorf("a halted crew was asked: %v", got)
	}
}

func TestACrewGivesNoPaneAway(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	if _, _, err := spawn.CrewHandle(context.Background(), d.w, d.deps, "shop", "k3"); err == nil || !strings.Contains(err.Error(), "runs without a terminal") {
		t.Errorf("CrewHandle: %v", err)
	}
}
