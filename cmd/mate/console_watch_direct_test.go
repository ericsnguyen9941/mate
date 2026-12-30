package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/runtime"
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

// Every observer the binary builds asks a direct crew's host, and Herdr
// nothing but whether its session is up.
func TestTheObserversWatchADirectCrewWithNoHerdr(t *testing.T) {
	w, deps, hosts, rt := directCrew(t)
	rt.SessionLookupErr = runtime.NewHerdrError(runtime.HerdrServerNotRunning, "no server")
	dir := w.CrewDir("shop", "k3")
	crewtest.Say(t, dir, "work on", crewhost.StatusWorking)

	console, err := consoleWatcher(w.Root(), deps)
	if err != nil {
		t.Fatal(err)
	}
	engine, handle, _, err := consoleWatcherWithTimeline(w.Root(), deps)
	if err != nil {
		t.Fatal(err)
	}
	locked, none, _, err := consoleWatcherWithTimeline(w.Root(), deps)
	if err != nil || none != nil {
		t.Fatalf("a second writer opened the database: %v", err)
	}
	for name, watcher := range map[string]*watch.Watcher{"console": console, "engine": engine, "engine without a database": locked} {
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

	hosts.Kill(dir)
	if err := console.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := kindsOf(t, w); !slices.Contains(got, "k3 runtime_lost open") {
		t.Errorf("incidents = %q, want runtime_lost", got)
	}
	for _, call := range rt.Calls {
		if call != "LookupSession" {
			t.Errorf("Herdr was asked %s", call)
		}
	}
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
	w, deps, _, rt := directCrew(t)
	meta, err := w.ReadCrewMeta("shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	want := meta[spawn.MetaSessionID]
	meta[spawn.MetaSessionID] = ""
	if err := w.WriteCrewMeta("shop", "k3", meta); err != nil {
		t.Fatal(err)
	}
	if got, err := consoleSessionRef(w, deps)(context.Background(), "shop", "k3"); err != nil || got == "" || got != want {
		t.Errorf("session = %q, %v; want %q", got, err, want)
	}
	noHerdrCalls(t, rt)
}
