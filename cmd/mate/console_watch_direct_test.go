package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/core"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/send"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/watch"
)

func kindsOf(t *testing.T, w *store.Workspace) []string {
	t.Helper()
	entries, _, err := w.ReadIncidents("shop", 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Crew+" "+e.Kind+" "+e.State)
	}
	return out
}

// Every observer the binary builds asks a crew's host, and Herdr nothing. What
// it saw is in the snapshot the Console draws, and an agent it lost in the box
// (mvp.md section 4b).
func TestTheObserversWatchADirectCrewWithNoHerdr(t *testing.T) {
	t.Parallel()
	w, deps, hosts, rt := directCrew(t)
	dir := w.CrewDir("shop", "k3")
	crewtest.Say(t, dir, "work on", crewhost.StatusWorking)

	engine, handle, _, err := consoleWatcherWithTimeline(w.Root(), deps)
	if err != nil {
		t.Fatal(err)
	}
	locked, none, _, err := consoleWatcherWithTimeline(w.Root(), deps)
	if err != nil || none != nil {
		t.Fatalf("a second writer opened the database: %v", err)
	}
	for name, watcher := range map[string]*watch.Watcher{"engine": engine, "engine without a database": locked} {
		if err := watcher.Poll(context.Background()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if h, ok := watcher.Health("shop", "k3"); !ok || !h.AgentPresent || h.Composer != send.StateBusy || h.Source != "host" {
			t.Errorf("%s: health = %+v (ok=%v), want the busy agent of the host", name, h, ok)
		}
	}
	var composer string
	if err := handle.SQL().QueryRow(`SELECT json_extract(payload, '$.to') FROM event WHERE kind = 'health.changed'`).Scan(&composer); err != nil || composer != "busy" {
		t.Errorf("the timeline has composer %q, %v; want busy", composer, err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := consoleWatcherWithTimeline(t.TempDir(), deps); err == nil {
		t.Error("an observer was built over a directory that is no workspace")
	}

	files, err := query.Load(context.Background(), w, consoleHarnesses(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := files.Projects[0].Crews[0].Health; got.State != query.Absent {
		t.Errorf("health straight out of query.Load = %+v, want Absent: query reads files only", got)
	}
	e := testEngine(t, core.Options{Workspace: w, Watcher: core.WatchLoop(locked), Spawn: deps, Harnesses: consoleHarnesses()})
	defer e.Stop()
	snap, err := e.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if h := snap.Projects[0].Crews[0].Health; !h.IsKnown() || !h.Value.AgentPresent || h.Value.Composer != query.ComposerBusy {
		t.Errorf("crew health = %+v, want the observation filled in", h)
	}

	hosts.Kill(dir)
	if err := locked.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := kindsOf(t, w); !slices.Contains(got, "k3 runtime_lost open") {
		t.Errorf("incidents = %q, want runtime_lost", got)
	}
	lost := false
	for _, item := range query.LoadBox(w, "shop").Value.Inbox {
		lost = lost || item.Kind == query.BoxIncident && item.Verb == "runtime_lost" && item.Crew == "k3" && strings.Contains(item.Resolve, "runtime_lost")
	}
	if !lost {
		t.Errorf("inbox = %+v, want the runtime_lost of k3", query.LoadBox(w, "shop").Value.Inbox)
	}
	noHerdrCalls(t, rt)
}

// A direct crew's turns are in the ledger like another's, so no_turn is
// about one that took none.
func TestNoTurnOfADirectCrewFollowsItsTranscript(t *testing.T) {
	config := t.TempDir()
	w, deps, _, _ := directCrew(t)
	t.Setenv(claude.ClaudeConfigDirEnv, config)
	watcher, handle, _, err := consoleWatcherWithTimeline(w.Root(), deps)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	poll := func(want ...string) {
		t.Helper()
		if err := watcher.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := kindsOf(t, w); !slices.Equal(got, want) {
			t.Errorf("incidents = %q, want %q", got, want)
		}
	}
	poll("k3 no_turn open") // fakeSpawnDeps launched it long ago

	meta, err := w.ReadCrewMeta("shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(w.Root(), filepath.FromSlash(meta[spawn.MetaWorktree]))
	path := claude.ClaudeTranscriptPath(filepath.Join(config, "projects"), worktree, meta[spawn.MetaSessionID])
	transcript, err := os.ReadFile(filepath.Join("..", "..", "internal", "timeline", "testdata", "claude-2.1.278-transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, transcript, 0o600); err != nil {
		t.Fatal(err)
	}
	poll("k3 no_turn open", "k3 no_turn resolved")
}

// The host names the session of a direct crew whose meta was written before
// its agent had opened one.
func TestTheSessionRefOfADirectCrewIsItsHosts(t *testing.T) {
	t.Parallel()
	w, _, _, rt := directCrew(t)
	meta, err := w.ReadCrewMeta("shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	want := meta[spawn.MetaSessionID]
	meta[spawn.MetaSessionID] = ""
	if err := w.WriteCrewMeta("shop", "k3", meta); err != nil {
		t.Fatal(err)
	}
	if got, err := consoleSessionRef(w)(context.Background(), "shop", "k3"); err != nil || got == "" || got != want {
		t.Errorf("session = %q, %v; want %q", got, err, want)
	}
	// Of one an older mate left in a pane there is nobody to ask.
	recordPaneCrew(t, w, "shop", "k4")
	if got, err := consoleSessionRef(w)(context.Background(), "shop", "k4"); err != nil || got != "" {
		t.Errorf("session of a crew in a pane = %q, %v; want none", got, err)
	}
	noHerdrCalls(t, rt)
}
