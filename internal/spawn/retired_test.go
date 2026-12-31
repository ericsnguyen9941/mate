package spawn_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// wantRetired checks that err says the harness was removed and names the
// ones there are, after every one of more.
func wantRetired(t *testing.T, what string, err error, more ...string) {
	t.Helper()
	if !errors.Is(err, harness.ErrRetired) {
		t.Errorf("%s: err = %v, want harness.ErrRetired", what, err)
		return
	}
	for _, want := range append(more, "harness pi: removed from mate; use one of: claude, codex, agy") {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %q does not say %q", what, err, want)
		}
	}
}

// Nothing starts on a harness mate has retired, whether a caller names it or
// workspace.yaml does, and a refusal leaves nothing behind.
func TestARetiredHarnessStartsNothing(t *testing.T) {
	w := crewWorkspace(t, "shop")
	rt := runtime.NewFake()
	deps := fakeDeps(t, rt)
	ctx := context.Background()
	spawnCrew := func(kind harness.Kind) error {
		_, err := spawn.SpawnCrew(ctx, w, deps, spawn.SpawnCrewRequest{Project: "shop", Crew: "k3", Harness: kind, BriefText: brieftest.Ship("work")})
		return err
	}
	startMate := func(kind harness.Kind) error {
		_, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Harness: kind})
		return err
	}
	wantRetired(t, "spawn", spawnCrew("pi"))
	wantRetired(t, "start", startMate("pi"))

	raw, err := os.ReadFile(w.WorkspaceFile())
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.NewReplacer(`mate_harness: ""`, "mate_harness: pi", `crew_harness: ""`, "crew_harness: pi").Replace(string(raw))
	if strings.Count(edited, "_harness: pi") != 2 {
		t.Fatalf("workspace.yaml has no empty defaults to replace:\n%s", raw)
	}
	if err := os.WriteFile(w.WorkspaceFile(), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if w, err = store.Open(w.Root()); err != nil {
		t.Fatalf("a workspace.yaml naming a retired harness does not open: %v", err)
	}
	wantRetired(t, "spawn on the default", spawnCrew(""), "workspace.yaml's default crew harness")
	wantRetired(t, "start on the default", startMate(""), "workspace.yaml's default mate harness")
	if rt.LiveAgentCount() != 0 {
		t.Errorf("%d agent(s) run", rt.LiveAgentCount())
	}
	if _, err := os.Stat(w.WorktreeDir("shop", "k3")); !os.IsNotExist(err) {
		t.Errorf("a refused spawn left a worktree: %v", err)
	}
	// The harness a caller names is none of the default's business.
	if err := spawnCrew("codex"); err != nil {
		t.Errorf("a spawn that names its harness: %v", err)
	}
}

// A crew whose meta names a retired harness is still a crew: it is listed,
// a relaunch is refused before its agent is touched, and it can be closed.
func TestACrewOfARetiredHarnessCanBeReadAndClosed(t *testing.T) {
	w := crewWorkspace(t, "shop")
	rt := runtime.NewFake()
	deps := fakeDeps(t, rt)
	ctx := context.Background()
	if _, err := spawn.SpawnCrew(ctx, w, deps, spawn.SpawnCrewRequest{Project: "shop", Crew: "k3", BriefText: brieftest.Ship("work")}); err != nil {
		t.Fatal(err)
	}
	if err := w.UpdateCrewMeta("shop", "k3", map[string]string{spawn.MetaHarness: "pi", spawn.MetaModel: "deepseek/deepseek-flash"}); err != nil {
		t.Fatal(err)
	}
	for _, opt := range []spawn.RelaunchOptions{{}, {Resume: true}} {
		_, err := spawn.RelaunchCrew(ctx, w, deps, "shop", "k3", "", opt)
		wantRetired(t, "relaunch", err)
	}
	if rt.LiveAgentCount() != 1 {
		t.Fatalf("live agents = %d after a refused relaunch, want the crew's own", rt.LiveAgentCount())
	}
	if _, err := spawn.StopCrew(ctx, w, deps, "shop", "k3", false); err != nil {
		t.Fatalf("StopCrew: %v", err)
	}
	if rt.LiveAgentCount() != 0 {
		t.Errorf("live agents = %d after the stop", rt.LiveAgentCount())
	}
	crews, err := spawn.ListCrews(w, "shop")
	if err != nil || len(crews) != 1 {
		t.Fatalf("ListCrews = %+v, %v", crews, err)
	}
	if c := crews[0]; c.Crew != "k3" || c.Harness != "pi" || c.Model != "deepseek/deepseek-flash" {
		t.Errorf("listed as %+v", c)
	}
}

// A Mate recorded on a retired harness has a status, can be stopped, and is
// started again on a harness there is.
func TestAMateOfARetiredHarnessCanBeStopped(t *testing.T) {
	w := newWorkspace(t, "shop")
	rt := runtime.NewFake()
	deps := fakeDeps(t, rt)
	ctx := context.Background()
	if _, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop"}); err != nil {
		t.Fatal(err)
	}
	meta, err := w.ReadMateMeta("shop")
	if err != nil {
		t.Fatal(err)
	}
	meta[spawn.MetaHarness] = "pi"
	if err := w.WriteMateMeta("shop", meta); err != nil {
		t.Fatal(err)
	}
	if st, err := spawn.MateStatus(ctx, w, deps, "shop"); err != nil || st.State != spawn.StateRunning {
		t.Errorf("status = %+v, %v", st, err)
	}
	res, err := spawn.StopMate(ctx, w, deps, "shop")
	if err != nil {
		t.Fatalf("StopMate: %v", err)
	}
	if rt.LiveAgentCount() != 0 || !strings.Contains(res.Forced, "removed from mate") {
		t.Errorf("live agents = %d, forced = %q; want none, and why the pane was closed", rt.LiveAgentCount(), res.Forced)
	}
	// The next start is on the workspace's default again, and does not take
	// the old harness's session for its own.
	again, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Resume: true})
	if err != nil || again.Resumed || again.Harness != claude.KindClaude {
		t.Errorf("start after it = %+v, %v; want a fresh one on claude", again, err)
	}
}
