package spawn_test

import (
	"context"
	"slices"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/config"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/harness/codex"
	"github.com/nguyenngocanh94/mate/internal/outbox"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/spawn"
)

// MATE_CALLER is how `mate merge` tells a Mate, a Crew and the captain
// apart (docs/mvp.md M4 decisions), and what starts the agent - a Mate's host,
// a Crew's pane - is the only place it can come from: a variable missing here
// cannot be recovered later. A Mate that lost it would look like the captain
// and merge while `yolo` is off, which is the one thing the flag exists to
// prevent - hence a test on the injection itself rather than only on
// MergeCrew's reaction to the value.

func paneEnv(t *testing.T, rt *runtime.Fake, pane string) map[string]string {
	t.Helper()
	tab, ok := rt.Tabs[pane]
	if !ok {
		t.Fatalf("the fake runtime has no pane %s", pane)
	}
	out := map[string]string{}
	for _, v := range tab.Env {
		out[v.Key] = v.Value
	}
	return out
}

func TestSpawnCrewInjectsTheCrewCallerIntoItsPane(t *testing.T) {
	w := crewWorkspace(t, "shop")
	rt := runtime.NewFake()
	deps := fakeDeps(t, rt)
	res, err := spawn.SpawnCrew(context.Background(), w, deps, spawn.SpawnCrewRequest{
		Project: "shop", Crew: "k3", BriefText: brieftest.Ship("work"),
	})
	if err != nil {
		t.Fatalf("SpawnCrew: %v", err)
	}
	env := paneEnv(t, rt, res.Pane)
	if got := env[config.EnvCaller]; got != spawn.CallerCrew {
		t.Fatalf("the crew's pane carries %s=%q, want %q", config.EnvCaller, got, spawn.CallerCrew)
	}
	// The status path is injected the same way and through the same
	// allowlist; if one is present and the other is not, the allowlist has
	// silently dropped a key rather than refusing it.
	if env[config.EnvStatusFile] == "" {
		t.Fatalf("the crew's pane lost %s: %v", config.EnvStatusFile, env)
	}
}

// The Mate's identity and CODEX_HOME ride on its host's environment, and on
// that of every turn, at every start: it must record its sends as the Mate's,
// merge under the Mate's rules and launch Codex Crews in the captain's
// CODEX_HOME, whatever the process that restarted it carries.
func TestStartMateCarriesItsEnvironmentOnEveryStart(t *testing.T) {
	home := t.TempDir()
	w, deps, play := mateFixture(t)
	t.Setenv(codex.CodexHomeEnv, home)
	ctx := context.Background()
	for start := range 2 {
		if _, err := spawn.StartMate(ctx, w, deps, spawn.StartRequest{Project: "shop", Resume: true}); err != nil {
			t.Fatalf("StartMate: %v", err)
		}
		t.Setenv(config.EnvCaller, spawn.CallerCrew)
		for key, want := range map[string]string{
			config.EnvCaller:    spawn.CallerMate,
			config.EnvAgentRole: string(harness.RoleMate),
			config.EnvProjectID: "shop",
			codex.CodexHomeEnv:  home,
		} {
			if env := play.starts[start].Env; !slices.Contains(env, key+"="+want) {
				t.Fatalf("start %d gives the host no %s=%s (all: %v)", start, key, want, env)
			}
		}
		if _, err := spawn.StopMate(ctx, w, deps, "shop"); err != nil {
			t.Fatalf("StopMate: %v", err)
		}
	}
}

// The outbox finds the Mate's transcript under the same mate.meta key the
// SessionStart hook writes; it names the key itself to avoid an import cycle.
func TestOutboxReadsTheTranscriptKeySpawnWrites(t *testing.T) {
	if outbox.MateMetaTranscript != spawn.MetaTranscript {
		t.Fatalf("outbox reads mate.meta %q, spawn writes %q", outbox.MateMetaTranscript, spawn.MetaTranscript)
	}
}

// In a live test run the Mate is refused before anything is created when
// CODEX_HOME is the operator's own: its host would hand that home to every
// Crew the Mate spawns.
func TestStartMateRefusesTheOperatorsCodexHomeInALiveRun(t *testing.T) {
	w, deps, play := mateFixture(t)
	t.Setenv(config.EnvLive, "1")
	// Outside the temp directory, as the operator's is.
	t.Setenv(codex.CodexHomeEnv, "/operator/.codex")
	_, err := spawn.StartMate(context.Background(), w, deps, spawn.StartRequest{Project: "shop", Harness: claude.KindClaude})
	if err == nil {
		t.Fatal("a live run started a Mate whose host carries the operator's CODEX_HOME")
	}
	if len(play.starts) != 0 {
		t.Fatalf("the refusal came after the launch: starts %+v", play.starts)
	}
}
