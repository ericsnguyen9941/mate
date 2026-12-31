package spawn_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// mateFixture is a workspace whose Mate a test starts, and the host play that
// stands in for its host. No captain settings.json is there: the Mate's
// settings are mate's alone.
func mateFixture(t *testing.T) (*store.Workspace, spawn.Deps, *hostPlay) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(claude.ClaudeConfigDirEnv, "")
	w := shortWorkspace(t, "shop")
	deps := fakeDeps(t, nil)
	play := playHost(t, w, &deps, "shop")
	return w, deps, play
}

// launchArgv is the launch shop's host was last given.
func launchArgv(t *testing.T, w *store.Workspace) []string {
	t.Helper()
	l, err := matehost.ReadLaunch(w.MateDir("shop"))
	if err != nil {
		t.Fatal(err)
	}
	return append([]string{l.Program}, l.Args...)
}

func TestStartMateWritesManualAndMeta(t *testing.T) {
	w, deps, play := mateFixture(t)

	res, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"})
	if err != nil {
		t.Fatalf("StartMate: %v", err)
	}
	if res.Agent != "mate-shop" {
		t.Fatalf("agent = %q, want mate-shop", res.Agent)
	}
	if res.Harness != claude.KindClaude {
		t.Fatalf("harness = %q, want claude (the workspace default)", res.Harness)
	}
	if res.StaleMeta {
		t.Fatal("a first start must not report a stale meta")
	}

	mateDir := w.MateDir("shop")
	manual, err := os.ReadFile(filepath.Join(mateDir, "AGENTS.md"))
	if err != nil {
		t.Fatalf("AGENTS.md: %v", err)
	}
	if !strings.Contains(string(manual), w.Root()) {
		t.Fatal("the rendered manual does not carry the absolute workspace root")
	}
	if _, err := os.Stat(filepath.Join(mateDir, "CLAUDE.md")); err != nil {
		t.Fatalf("CLAUDE.md: %v", err)
	}
	settings, err := os.ReadFile(filepath.Join(mateDir, ".claude", "settings.json"))
	if err != nil {
		t.Fatalf("settings.json: %v", err)
	}
	wantSettings, err := claude.ClaudeSettings(deps.Binary)
	if err != nil {
		t.Fatal(err)
	}
	if string(settings) != string(wantSettings) {
		t.Fatalf("settings.json = %s, want %s", settings, wantSettings)
	}
	if !strings.Contains(string(settings), "hook mate-prompt") || !strings.Contains(string(settings), "hook mate-stop") {
		t.Fatalf("settings.json %s does not wire both hooks", settings)
	}

	meta := readMeta(t, w, "shop")
	want := map[string]string{
		spawn.MetaHarness:    "claude",
		spawn.MetaAgent:      "mate-shop",
		spawn.MetaPID:        strconv.Itoa(res.PID),
		spawn.MetaSocket:     matehost.SocketPath(mateDir),
		spawn.MetaSession:    w.Session(),
		spawn.MetaSessionID:  "11111111-2222-3333-4444-555555555555",
		spawn.MetaStartedAt:  "2026-09-17T10:00:00Z",
		spawn.MetaLaunchedAt: "2026-09-17T10:00:00Z",
		spawn.MetaModel:      "opus",
		spawn.MetaEffort:     "medium",
		spawn.MetaMode:       spawn.ModeHeadless,
	}
	for k, v := range want {
		if meta[k] != v {
			t.Errorf("meta[%s] = %q, want %q", k, meta[k], v)
		}
		if v == "" {
			t.Errorf("meta[%s] is empty", k)
		}
	}
	if len(meta) != len(want) {
		t.Errorf("meta has %d keys (%v), want exactly %d", len(meta), meta, len(want))
	}

	// The launch carries the session id task 10 resumes from, and the host
	// runs in the Mate's own directory.
	if len(play.starts) != 1 || play.starts[0].Dir != mateDir {
		t.Fatalf("host starts = %+v, want one in %s", play.starts, mateDir)
	}
	argv := launchArgv(t, w)
	if !slices.Contains(argv, "--session-id") || !slices.Contains(argv, "11111111-2222-3333-4444-555555555555") {
		t.Fatalf("argv %v carries no --session-id", argv)
	}
	// The manual reaches the Mate exactly once, through the CLAUDE.md its
	// cwd already loads, so no context flag is passed (docs/mvp.md task 17).
	if slices.Contains(argv, "--append-system-prompt-file") || slices.Contains(argv, "--append-system-prompt") {
		t.Fatalf("argv %v carries a context flag; the cwd's CLAUDE.md already loads the manual", argv)
	}
	// The `tui` script opens the session in the harness's own TUI, from any
	// terminal: the start says where it is.
	if res.TUIScript != filepath.Join(mateDir, matehost.TUIName) || res.TUINote != "" {
		t.Fatalf("tui script = %q, note %q", res.TUIScript, res.TUINote)
	}
	script, err := os.ReadFile(res.TUIScript)
	if err != nil {
		t.Fatal(err)
	}
	if want := matehost.TUIScript(spawn.TUIArgv(deps.Binary, w.Root(), "shop")); string(script) != want {
		t.Fatalf("tui script = %q, want %q", script, want)
	}
	if st, err := os.Stat(res.TUIScript); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("tui script = %v, %v, want it executable", st, err)
	}
}

// A Mate whose `tui` script cannot be written runs all the same; the start
// says what does the same.
func TestStartMateRunsWithoutItsTUIScript(t *testing.T) {
	w, deps, _ := mateFixture(t)
	if err := os.MkdirAll(filepath.Join(w.MateDir("shop"), matehost.TUIName, "taken"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"})
	if err != nil {
		t.Fatalf("StartMate: %v", err)
	}
	if res.TUIScript != "" || !strings.Contains(res.TUINote, "mate mate-agent tui shop") || !w.MateHeadless("shop") {
		t.Fatalf("result = %+v, want a running Mate and the command that opens its TUI", res)
	}
}

func TestStartMateRefusesWhileTheHostRuns(t *testing.T) {
	w, deps, play := mateFixture(t)
	if _, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"}); err != nil {
		t.Fatalf("first StartMate: %v", err)
	}
	for _, req := range []spawn.StartRequest{{Project: "shop"}, {Project: "shop", Fresh: true}} {
		_, err := spawn.StartMate(context.Background(), w, deps, req)
		if err == nil || !strings.Contains(err.Error(), "already running") {
			t.Fatalf("start over a running Mate = %v, want it to say the Mate is already running", err)
		}
	}
	if got := len(play.starts); got != 1 {
		t.Fatalf("%d starts, want the refusal to have launched nothing", got)
	}
}

// deafHost makes every host start from now on one that runs but never answers,
// and calls started once it is there.
func deafHost(play *hostPlay, deps *spawn.Deps, started func()) {
	deps.Hosts = spawn.HostFuncs{Signal: play.signal, Start: func(spec spawn.HostSpec) (int, <-chan struct{}, error) {
		release, ok, err := play.w.TryMateLock(play.project, matehost.HostLock)
		if err != nil || !ok {
			return 0, nil, fmt.Errorf("the host lock is held (%v)", err)
		}
		exited := make(chan struct{})
		play.mu.Lock()
		play.next++
		pid := play.next
		play.hosts[pid] = &playedHost{end: sync.OnceFunc(func() { release(); close(exited) }), exited: exited}
		play.mu.Unlock()
		started()
		return pid, exited, nil
	}}
}

// A start that fails after its host was started ends that host and leaves no
// mate.meta, the stale one it found included: it names a host nobody owns.
func TestStartMateCompensatesAfterItsHostStarted(t *testing.T) {
	w, deps, play := mateFixture(t)
	deps.ReadinessTimeout = 50 * time.Millisecond
	first, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"})
	if err != nil {
		t.Fatalf("first StartMate: %v", err)
	}
	play.kill(t, first.PID)
	deafHost(play, &deps, func() {})

	if _, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"}); err == nil {
		t.Fatal("StartMate must fail when its host never answers")
	}
	assertNothingLeft(t, w, play, first.PID+1)
}

// Quitting the Console mid-start cancels the start's context. The
// compensation must still end the host: with the cancelled context it would
// fail at once and leave the Mate running unrecorded.
func TestStartMateCleansUpAfterItsContextIsCancelled(t *testing.T) {
	w, deps, play := mateFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deafHost(play, &deps, cancel)
	if _, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop"}); err == nil {
		t.Fatal("StartMate succeeded although its context was cancelled mid-start")
	}
	assertNothingLeft(t, w, play, 4101)
}

// assertNothingLeft fails unless a failed start signalled its host pid, which
// is then gone, and left no mate.meta.
func assertNothingLeft(t *testing.T, w *store.Workspace, play *hostPlay, pid int) {
	t.Helper()
	if want := fmt.Sprintf("%s %d", syscall.SIGTERM, pid); !slices.Contains(play.signals, want) {
		t.Fatalf("signals = %q, want %q", play.signals, want)
	}
	release, ok, err := w.TryMateLock("shop", matehost.HostLock)
	if err != nil || !ok {
		t.Fatalf("the host of a failed start still runs (%v)", err)
	}
	release()
	if _, err := os.Stat(w.MateMeta("shop")); !os.IsNotExist(err) {
		t.Fatalf("a failed start left a mate.meta: %v", err)
	}
}

// TestStartMateResumesRecordedSessionID covers task 10: a start after a
// stop must resume the harness session mate.meta kept, passing --resume
// (never --session-id) and keeping session_id= unchanged.
func TestStartMateResumesRecordedSessionID(t *testing.T) {
	w, deps, _ := mateFixture(t)

	first, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop", Resume: true})
	if err != nil {
		t.Fatalf("first StartMate: %v", err)
	}
	if first.Resumed {
		t.Fatal("a first start has nothing to resume")
	}
	if _, err := spawn.StopMate(context.Background(), w, deps, "shop"); err != nil {
		t.Fatalf("StopMate: %v", err)
	}

	second, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop", Resume: true})
	if err != nil {
		t.Fatalf("second StartMate: %v", err)
	}
	if !second.Resumed {
		t.Fatal("a start after stop must resume the recorded session")
	}
	if second.ResumedFrom != first.SessionID {
		t.Fatalf("resumed from %q, want %q", second.ResumedFrom, first.SessionID)
	}
	if second.SessionID != first.SessionID {
		t.Fatalf("session_id changed on resume: %q -> %q", first.SessionID, second.SessionID)
	}

	argv := launchArgv(t, w)
	if !slices.Contains(argv, "--resume") || !slices.Contains(argv, first.SessionID) {
		t.Fatalf("resumed argv %v carries no --resume %s", argv, first.SessionID)
	}
	if slices.Contains(argv, "--session-id") {
		t.Fatalf("resumed argv %v must never carry --session-id", argv)
	}

	meta := readMeta(t, w, "shop")
	if meta[spawn.MetaSessionID] != first.SessionID {
		t.Fatalf("meta session_id = %q, want %q", meta[spawn.MetaSessionID], first.SessionID)
	}
	if meta[spawn.MetaResumed] != "true" || meta[spawn.MetaResumedFrom] != first.SessionID {
		t.Fatalf("meta resumed/resumed_from = %q/%q", meta[spawn.MetaResumed], meta[spawn.MetaResumedFrom])
	}
}

// TestStartMateFreshMintsANewSessionID covers `mate mate-agent start --fresh`:
// it must overwrite the recorded session_id with a brand new one rather
// than resuming, even though mate.meta still carries one to resume.
func TestStartMateFreshMintsANewSessionID(t *testing.T) {
	w, deps, _ := mateFixture(t)
	deps.NewSessionID = idSequence(t, "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222")

	first, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop", Resume: true})
	if err != nil {
		t.Fatalf("first StartMate: %v", err)
	}
	if _, err := spawn.StopMate(context.Background(), w, deps, "shop"); err != nil {
		t.Fatalf("StopMate: %v", err)
	}

	second, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop", Fresh: true})
	if err != nil {
		t.Fatalf("fresh StartMate: %v", err)
	}
	if second.Resumed {
		t.Fatal("--fresh must never resume")
	}
	if second.SessionID == first.SessionID {
		t.Fatal("--fresh must mint a session id different from the recorded one")
	}

	argv := launchArgv(t, w)
	if !slices.Contains(argv, "--session-id") || !slices.Contains(argv, second.SessionID) {
		t.Fatalf("fresh argv %v carries no --session-id %s", argv, second.SessionID)
	}
	if slices.Contains(argv, "--resume") {
		t.Fatalf("fresh argv %v must never carry --resume", argv)
	}

	meta := readMeta(t, w, "shop")
	if meta[spawn.MetaSessionID] != second.SessionID {
		t.Fatalf("meta session_id = %q, want the fresh id %q", meta[spawn.MetaSessionID], second.SessionID)
	}
	if meta[spawn.MetaResumed] != "" || meta[spawn.MetaResumedFrom] != "" {
		t.Fatalf("a fresh start must not leave resumed=/resumed_from=, got %q/%q", meta[spawn.MetaResumed], meta[spawn.MetaResumedFrom])
	}
}

// TestStartMateHarnessMismatchFallsBackToFresh covers task 10's rule that a
// recorded session_id from one harness is never handed to a different one:
// mate.meta's harness disagreeing with the requested start must start fresh
// and say so, not silently resume (or fail).
func TestStartMateHarnessMismatchFallsBackToFresh(t *testing.T) {
	w, deps, _ := mateFixture(t)
	if err := w.WriteMateMeta("shop", map[string]string{spawn.MetaHarness: "codex", spawn.MetaSession: w.Session(), spawn.MetaSessionID: "codex-session", spawn.MetaMode: spawn.ModeHeadless}); err != nil {
		t.Fatal(err)
	}
	res, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop", Resume: true})
	if err != nil {
		t.Fatalf("StartMate with a different harness: %v", err)
	}
	if res.Resumed || res.SessionID == "codex-session" || slices.Contains(launchArgv(t, w), "codex-session") {
		t.Fatalf("result = %+v: a harness mismatch must never resume", res)
	}
	if !strings.Contains(res.ResumeNote, `mate.meta recorded harness "codex"`) {
		t.Fatalf("resume note = %q, want it to say why this start went fresh", res.ResumeNote)
	}
}

func idSequence(t *testing.T, ids ...string) func() string {
	t.Helper()
	i := 0
	return func() string {
		if i >= len(ids) {
			t.Fatalf("idSequence exhausted after %d ids", len(ids))
		}
		v := ids[i]
		i++
		return v
	}
}

func TestStartMateRefusesAnUnregisteredProject(t *testing.T) {
	w, deps, play := mateFixture(t)
	if _, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "ghost"}); err == nil {
		t.Fatal("an unregistered project must be refused")
	}
	if len(play.starts) != 0 {
		t.Fatalf("host starts = %+v, want none", play.starts)
	}
}

// startedManual starts a Mate for shop and returns the manual it was given.
func startedManual(t *testing.T, w *store.Workspace, deps spawn.Deps) string {
	t.Helper()
	if _, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"}); err != nil {
		t.Fatalf("StartMate: %v", err)
	}
	manual, err := os.ReadFile(filepath.Join(w.MateDir("shop"), "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(manual)
}

// TestStartMateForAProjectWithNoRepo: a project with no repo still gets a
// Mate (docs/mvp.md M9); its manual says no Crew can be spawned yet.
func TestStartMateForAProjectWithNoRepo(t *testing.T) {
	w, deps, _ := mateFixture(t)
	if err := w.SaveProject("shop", store.ProjectConfig{}); err != nil {
		t.Fatal(err)
	}
	manual := startedManual(t, w, deps)
	if !strings.Contains(manual, "no repo yet") || !strings.Contains(manual, "mate project repo add shop <git-url|repo-path>") {
		t.Fatal("the manual of a project with no repo does not say so, or how one is added")
	}
}

// TestStartMateForAProjectWithTwoRepos: the manual lists every repo with
// its absolute path and its own default branch.
func TestStartMateForAProjectWithTwoRepos(t *testing.T) {
	w, deps, _ := mateFixture(t)
	api := filepath.Join(w.ProjectHome("shop"), "api")
	if err := os.MkdirAll(api, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInit(t, api)
	if _, err := w.AddRepo("shop", store.RepoConfig{Name: "api", Path: api, DefaultBranch: "develop"}); err != nil {
		t.Fatal(err)
	}
	manual := startedManual(t, w, deps)
	for _, row := range []string{
		"| `shop` | `" + w.RepoDir("shop/shop") + "` | `main` |",
		"| `api` | `" + api + "` | `develop` |",
	} {
		if !strings.Contains(manual, row) {
			t.Errorf("the manual does not list the repo row %s", row)
		}
	}
}

// TestStartMateAdoptsAnInterruptedStart: a start interrupted after the host
// came up (the Console quit mid-start) leaves the Mate running with no
// mate.meta. The next start adopts it - no second host, which would not get
// the host lock, and no stop, which would lose its conversation - and keeps
// the harness it runs, whatever the start asked for.
func TestStartMateAdoptsAnInterruptedStart(t *testing.T) {
	w, deps, play := mateFixture(t)
	first, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"})
	if err != nil {
		t.Fatalf("first StartMate: %v", err)
	}
	if err := os.Remove(w.MateMeta("shop")); err != nil {
		t.Fatal(err)
	}
	deps.NewSessionID = func() string { return "22222222-2222-2222-2222-222222222222" }

	second, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"})
	if err != nil {
		t.Fatalf("StartMate over an interrupted start: %v", err)
	}
	if len(play.starts) != 1 || len(play.signals) != 0 {
		t.Fatalf("starts %+v, signals %q; want the running host adopted", play.starts, play.signals)
	}
	if !second.Adopted || !strings.Contains(second.ResumeNote, fmt.Sprintf("adopted the headless host (pid %d)", first.PID)) {
		t.Fatalf("result = %+v, want it to say the host was adopted", second)
	}
	meta := readMeta(t, w, "shop")
	if second.PID != first.PID || second.Harness != first.Harness || second.SessionID != first.SessionID ||
		meta[spawn.MetaPID] != strconv.Itoa(first.PID) || meta[spawn.MetaAgent] != first.Agent || meta[spawn.MetaSessionID] != first.SessionID {
		t.Fatalf("meta %v / result %+v, want host %d and its session %s recorded", meta, second, first.PID, first.SessionID)
	}
}

func TestMateProfileComesFromProjectConfig(t *testing.T) {
	w, deps, _ := mateFixture(t)
	cfg, err := w.LoadProject("shop")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mate = store.MateConfig{Model: "sonnet", Effort: "high", RefreshContext: 170000}
	if err := w.SaveProject("shop", cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop"}); err != nil {
		t.Fatal(err)
	}
	meta := readMeta(t, w, "shop")
	if meta[spawn.MetaModel] != "sonnet" || meta[spawn.MetaEffort] != "high" {
		t.Fatal(meta)
	}
	argv := launchArgv(t, w)
	for flag, want := range map[string]string{"--model": "sonnet", "--effort": "high"} {
		i := slices.Index(argv, flag)
		if i < 0 || i+1 >= len(argv) || argv[i+1] != want {
			t.Fatal(argv)
		}
	}
}
