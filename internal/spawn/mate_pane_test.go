package spawn_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

const paneSession = "99999999-2222-3333-4444-555555555555"

// paneMate is a project whose Mate an older mate started in a Herdr pane and
// never stopped, and the meta it left.
func paneMate(t *testing.T) (*store.Workspace, spawn.Deps, *hostPlay, map[string]string) {
	t.Helper()
	w, deps, play := mateFixture(t)
	if err := os.MkdirAll(w.MateDir("shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	meta := map[string]string{
		spawn.MetaHarness: "claude", spawn.MetaMode: spawn.ModePane, spawn.MetaAgent: "mate-shop", spawn.MetaSession: w.Session(),
		spawn.MetaPane: "w1:p1", spawn.MetaTab: "w1:t1", spawn.MetaWorkspace: "w1", spawn.MetaSessionID: paneSession,
	}
	if err := w.WriteMateMeta("shop", meta); err != nil {
		t.Fatal(err)
	}
	return w, deps, play, meta
}

// inMateDir is the process list while the agent of shop's Mate still runs, in
// a directory below the Mate's own, beside the captain's shell and editor
// there, Herdr's own processes and an agent of another project.
func inMateDir(t *testing.T, w *store.Workspace) *process.FakeRunner {
	t.Helper()
	// lsof resolves symlinks; /tmp is one on macOS.
	dir, err := filepath.EvalSymlinks(w.MateDir("shop"))
	if err != nil {
		t.Fatal(err)
	}
	return processes(inDir{50, "zsh", dir}, inDir{51, "nvim", dir}, inDir{52, "herdr", dir}, inDir{53, "mate", dir},
		inDir{54, "claude", dir + "-other"}, inDir{4242, "claude", filepath.Join(dir, "briefs")})
}

// withoutTheAgent is that list once the agent ended.
func withoutTheAgent(t *testing.T, w *store.Workspace) *process.FakeRunner {
	t.Helper()
	run := inMateDir(t, w)
	list, _, _ := strings.Cut(string(run.Default.Stdout), "p4242\n")
	run.Default.Stdout = []byte(list)
	return run
}

// blindLists are the process lists that cannot tell whether an agent runs.
func blindLists() map[string]process.Runner {
	return map[string]process.Runner{
		"no lsof":             &process.FakeRunner{Failures: map[string]error{"lsof -n -w -d cwd -F pcn": exec.ErrNotFound}},
		"lsof without itself": &process.FakeRunner{Default: process.Result{Stdout: []byte("p1\nclaunchd\nfcwd\nn/\n")}},
	}
}

func codeOf(err error) observability.Code {
	var coded *observability.Error
	errors.As(err, &coded)
	if coded == nil {
		return ""
	}
	return coded.Code
}

func assertMetaUntouched(t *testing.T, w *store.Workspace, want map[string]string) {
	t.Helper()
	if got := readMeta(t, w, "shop"); !maps.Equal(got, want) {
		t.Fatalf("meta = %v, want the older mate's record kept: %v", got, want)
	}
}

// Two agents never share a session: while the agent of a Mate in a pane runs,
// no start goes ahead, a fresh one included, and the refusal says which
// process it is and how to end it. A stop ends nothing either.
func TestAPaneMateThatStillRunsIsNeitherStartedOverNorStopped(t *testing.T) {
	w, deps, play, meta := paneMate(t)
	deps.Processes = inMateDir(t, w)
	ctx := context.Background()
	for _, req := range []spawn.StartRequest{{Project: "shop", Resume: true}, {Project: "shop", Fresh: true}} {
		_, err := spawn.StartMate(ctx, w, deps, req)
		if err == nil || !strings.Contains(err.Error(), spawn.ErrMateRunning.Error()) {
			t.Fatalf("StartMate(%+v) = %v, want the Mate already running", req, err)
		}
		if codeOf(err) != observability.CodeAlreadyExists || !strings.Contains(err.Error(), "claude, pid 4242") || !strings.Contains(err.Error(), "`kill 4242`") {
			t.Fatalf("StartMate(%+v) = %v, want the agent's process named and how to end it", req, err)
		}
	}
	_, err := spawn.StopMate(ctx, w, deps, "shop")
	if codeOf(err) != observability.CodeStateConflict || !strings.Contains(err.Error(), "`kill 4242`") {
		t.Fatalf("StopMate = %v, want it refused with how to end the agent", err)
	}
	if st, err := spawn.MateStatus(ctx, w, deps, "shop"); err != nil || st.State != spawn.StateRunning || !strings.Contains(st.Line(), "pid 4242") {
		t.Fatalf("status = %+v, %v; want running, with its process", st, err)
	}
	if len(play.starts) != 0 || len(play.signals) != 0 {
		t.Fatalf("starts %+v, signals %q; want nothing started and nothing signalled", play.starts, play.signals)
	}
	assertMetaUntouched(t, w, meta)
}

// The agent gone, the Mate starts headless on the session the pane left, and
// says once that it no longer runs there.
func TestAPaneMateThatEndedIsResumedHeadless(t *testing.T) {
	w, deps, play, _ := paneMate(t)
	deps.Processes = withoutTheAgent(t, w)
	ctx := context.Background()
	if st, err := spawn.MateStatus(ctx, w, deps, "shop"); err != nil || st.State != spawn.StateStale || !strings.Contains(st.Line(), "a start runs it headless") {
		t.Fatalf("status = %+v, %v; want a stale Mate and what a start does", st, err)
	}
	res, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Resume: true})
	if err != nil {
		t.Fatalf("StartMate: %v", err)
	}
	if !res.StaleMeta || !res.Resumed || res.SessionID != paneSession || len(play.starts) != 1 {
		t.Fatalf("start = %+v, want session %s resumed in a host", res, paneSession)
	}
	if !strings.Contains(res.ModeNote, "it last ran in a pane") {
		t.Fatalf("mode note = %q", res.ModeNote)
	}
	if meta := readMeta(t, w, "shop"); !store.MateHosted(meta) || meta[spawn.MetaPane] != "" || meta[spawn.MetaTab] != "" || meta[spawn.MetaWorkspace] != "" {
		t.Fatalf("meta = %v, want a host and nothing of the pane", meta)
	}
	if _, err := spawn.StopMate(ctx, w, deps, "shop"); err != nil {
		t.Fatal(err)
	}
	if again, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Resume: true}); err != nil || again.ModeNote != "" {
		t.Fatalf("the start after = %+v, %v; want no word of the pane any more", again, err)
	}
}

// When nobody can tell whether the agent ended, its session is not resumed: a
// start is refused with what to do, and a fresh one, which shares no session
// with it, goes ahead. A stop is not confirmed.
func TestAPaneMateNobodyCanTellOfIsOnlyStartedFresh(t *testing.T) {
	for name, run := range blindLists() {
		t.Run(name, func(t *testing.T) {
			w, deps, play, meta := paneMate(t)
			deps.Processes = run
			ctx := context.Background()
			_, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Resume: true})
			if codeOf(err) != observability.CodeStateConflict || !strings.Contains(err.Error(), "mate mate-agent start shop --fresh") {
				t.Fatalf("StartMate = %v, want a refusal that names the fresh start", err)
			}
			if _, err := spawn.StopMate(ctx, w, deps, "shop"); err == nil || !strings.Contains(err.Error(), "stop is not confirmed") {
				t.Fatalf("StopMate = %v, want an unconfirmed stop", err)
			}
			if st, err := spawn.MateStatus(ctx, w, deps, "shop"); err != nil || st.State != spawn.StateStale || !strings.Contains(st.Line(), "nobody can tell") {
				t.Fatalf("status = %+v, %v; want it to say that nobody can tell", st, err)
			}
			assertMetaUntouched(t, w, meta)

			res, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Fresh: true})
			if err != nil {
				t.Fatalf("fresh StartMate: %v", err)
			}
			if res.Resumed || res.StaleMeta || res.SessionID == paneSession || slices.Contains(launchArgv(t, w), paneSession) || len(play.starts) != 1 {
				t.Fatalf("start = %+v, argv %q; want a conversation of its own", res, launchArgv(t, w))
			}
		})
	}
}

// The stop of a Mate whose pane ended clears its record and keeps its
// session; the next start is headless, resumes it and says so.
func TestAStopClearsWhatAPaneMateLeft(t *testing.T) {
	w, deps, _, _ := paneMate(t)
	deps.Processes = withoutTheAgent(t, w)
	ctx := context.Background()
	res, err := spawn.StopMate(ctx, w, deps, "shop")
	if err != nil {
		t.Fatalf("StopMate: %v", err)
	}
	if !res.AlreadyGone || !res.Confirmed || res.SessionID != paneSession {
		t.Fatalf("stop = %+v, want the Mate already gone and its session kept", res)
	}
	if meta := readMeta(t, w, "shop"); meta[spawn.MetaAgent] != "" || meta[spawn.MetaPane] != "" || meta[spawn.MetaTab] != "" || meta[spawn.MetaSessionID] != paneSession {
		t.Fatalf("meta = %v, want the pane dropped and the session kept", meta)
	}
	if st, err := spawn.MateStatus(ctx, w, deps, "shop"); err != nil || st.State != spawn.StateStopped {
		t.Fatalf("status = %+v, %v; want stopped", st, err)
	}
	// Nothing runs by its record, so nothing has to be asked.
	deps.Processes = blindLists()["no lsof"]
	started, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Resume: true})
	if err != nil {
		t.Fatalf("StartMate: %v", err)
	}
	if !started.Resumed || started.SessionID != paneSession || !strings.Contains(started.ModeNote, "it last ran in a pane") {
		t.Fatalf("start = %+v, want the session resumed and a word of the pane", started)
	}
}

// project.yaml's `mate.mode: pane` starts headless and says so at every
// start; a mode that never was is refused.
func TestStartMateRunsHeadlessWhateverModeProjectYamlNames(t *testing.T) {
	w, deps, _ := mateFixture(t)
	ctx := context.Background()
	setMode := func(mode string) {
		t.Helper()
		cfg, err := w.LoadProject("shop")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Mate.Mode = mode
		if err := w.SaveProject("shop", cfg); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ mode, note string }{
		{spawn.ModePane, "project.yaml's mate.mode is pane"}, {spawn.ModePane, "project.yaml's mate.mode is pane"},
		{spawn.ModeHeadless, ""}, {"", ""},
	} {
		setMode(tc.mode)
		res, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Resume: true})
		if err != nil {
			t.Fatalf("StartMate under mate.mode %q: %v", tc.mode, err)
		}
		if !w.MateHeadless("shop") || (tc.note == "") != (res.ModeNote == "") || !strings.Contains(res.ModeNote, tc.note) {
			t.Fatalf("under mate.mode %q the note is %q, want %q", tc.mode, res.ModeNote, tc.note)
		}
		if _, err := spawn.StopMate(ctx, w, deps, "shop"); err != nil {
			t.Fatal(err)
		}
	}
	setMode("window")
	if _, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop"}); observability.ExitCode(err) != observability.ExitUsage || !strings.Contains(err.Error(), `mate.mode "window"`) {
		t.Fatalf("StartMate under an unknown mode = %v, want it refused", err)
	}
}

// Removing a project asks a Mate in a pane to stow nothing - nothing reaches
// it - and stops at the same rules: refused while its agent runs, its record
// cleared once it ended.
func TestRemoveProjectWithAPaneMate(t *testing.T) {
	w, deps, _, _ := paneMate(t)
	deps.Runtime = runtime.NewFake()
	deps.Processes = inMateDir(t, w)
	ctx := context.Background()
	stow := spawn.RemoveProjectOptions{Stow: func(context.Context, string) error {
		t.Fatal("a Mate in a pane was asked to stow")
		return nil
	}}
	if _, err := spawn.RemoveProject(ctx, w, deps, "shop", stow); err == nil || !strings.Contains(err.Error(), "pid 4242") {
		t.Fatalf("RemoveProject = %v, want the running agent named", err)
	}
	if _, ok := w.Project("shop"); !ok {
		t.Fatal("the project was unregistered while its Mate still runs")
	}
	deps.Processes = withoutTheAgent(t, w)
	if res, err := spawn.RemoveProject(ctx, w, deps, "shop", stow); err != nil || !res.Removed {
		t.Fatalf("RemoveProject = %+v, %v; want the project removed", res, err)
	}
}
