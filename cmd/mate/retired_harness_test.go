package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/dispatch"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// retiredTable is a table written when mate still ran pi: one entry of it
// between two that hold, one in the rotation, and one that is all its rule
// has.
const retiredTable = `{
  "rules": [
    {"when": "a small change", "use": [
      {"harness": "claude", "model": "sonnet", "effort": "medium"},
      {"harness": "pi", "model": "deepseek/deepseek-flash", "effort": "high"},
      {"harness": "codex", "model": "gpt-6-luna", "effort": "medium"}
    ]},
    {"when": "a light scout", "use": {"harness": "pi"}, "budget": 2000000}
  ],
  "default": {"harness": "codex", "effort": "medium"},
  "rotate": ["claude", "pi", "codex"]
}`

func retiredLine(w *store.Workspace) string {
	return "passed over rule 1 profile 2 (pi), rule 2 (pi), rotate entry 2 (pi): their harnesses were removed from mate; you can delete the entries from " + dispatch.Path(w.StateDir())
}

// reviewable gives crew k3 the brief and the hand-back a review reads.
func reviewable(t *testing.T, w *store.Workspace) {
	t.Helper()
	dir := w.CrewDir("shop", "k3")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"brief.md", "handback.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(brieftest.Ship("work")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// `mate crew dispatch` prints what a table naming a retired harness still
// says, and once, what it passed over.
func TestCrewDispatchSaysWhatItPassedOver(t *testing.T) {
	t.Parallel()
	w := rotationWorkspace(t, retiredTable)
	var out, errw bytes.Buffer
	// A lesson may still say to skip the harness that is gone.
	if err := testCLI().run([]string{"crew", "dispatch", "shop", "--skip", "pi", "--workspace", w.Root()}, &out, &errw); err != nil {
		t.Fatalf("crew dispatch: %v\n%s", err, errw.String())
	}
	got := out.String()
	for _, want := range []string{
		"\n" + retiredLine(w) + "\n",
		"use --harness claude --model sonnet --effort medium\n",
		"or  --harness codex --model gpt-6-luna --effort medium\n",
		"rule 2: a light scout\n  no profile left (every one was passed over): spawn with no --harness, and --budget 2000000, and the default applies\n",
		"default: --harness codex --effort medium",
		"claude, codex\n",
		"next in rotation: claude (",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "passed over ") != 1 || strings.Contains(got, "--harness pi") {
		t.Errorf("the retired harness is offered, or said more than once:\n%s", got)
	}
}

// A spawn and a review go on under such a table, and say in one line what
// it passed over, whatever profile they use. Both are stopped here by an
// argument that is judged after the table is.
func TestASpawnSaysWhatTheTablePassedOver(t *testing.T) {
	t.Parallel()
	f := newDiffFixture(t)
	if err := os.WriteFile(dispatch.Path(f.w.StateDir()), []byte(retiredTable), 0o644); err != nil {
		t.Fatal(err)
	}
	briefFile := filepath.Join(t.TempDir(), "brief.md")
	if err := os.WriteFile(briefFile, []byte(brieftest.Ship("work")), 0o644); err != nil {
		t.Fatal(err)
	}
	reviewable(t, f.w)
	// The review's record cannot be written: a directory is in its place.
	if err := os.MkdirAll(f.w.CrewReviewMeta("shop", "r1"), 0o755); err != nil {
		t.Fatal(err)
	}
	spawnArgs := []string{"crew", "spawn", "shop", "k9", "--brief", briefFile, "--repo", "nope"}
	for _, tc := range []struct {
		args    []string
		refusal string
	}{
		{spawnArgs, `no repo "nope"`},
		{append(spawnArgs, "--harness", "claude"), `no repo "nope"`},
		{[]string{"review", "shop", "k3", "--id", "r1"}, f.w.CrewReviewMeta("shop", "r1")},
	} {
		var out, errw bytes.Buffer
		if code := testCLI().mainRun(append(tc.args, "--workspace", f.w.Root()), &out, &errw); code == 0 {
			t.Fatalf("%v: exit 0", tc.args)
		}
		got := errw.String()
		if !strings.Contains(got, tc.refusal) {
			t.Errorf("%v: refused by something else than %s:\n%s", tc.args, tc.refusal, got)
		}
		if want := "note: crew dispatch " + retiredLine(f.w) + "\n"; strings.Count(got, want) != 1 {
			t.Errorf("%v: stderr says %d times %q:\n%s", tc.args, strings.Count(got, want), want, got)
		}
	}
}

// Asking for a retired harness by name is refused before anything is
// touched, with what happened to it and what there is instead.
func TestARetiredHarnessIsRefusedByEveryFlag(t *testing.T) {
	t.Parallel()
	f := newDiffFixture(t)
	reviewable(t, f.w)
	for _, args := range [][]string{
		{"crew", "spawn", "shop", "k9", "--brief", "b", "--harness", "pi"},
		{"mate-agent", "start", "shop", "--harness", "grok"},
		{"review", "shop", "k3", "--id", "r1", "--harness", "pi"},
	} {
		var out, errw bytes.Buffer
		err := testCLI().run(append(args, "--workspace", f.w.Root()), &out, &errw)
		if !errors.Is(err, harness.ErrRetired) || !strings.Contains(err.Error(), "removed from mate; use one of: claude, codex, agy") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
	for _, path := range []string{f.w.CrewDir("shop", "k9"), f.w.CrewReviewMeta("shop", "r1")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("a refusal left %s: %v", path, err)
		}
	}
}

// The dashboard says of a Mate recorded on a retired harness what a start
// would, not that the name is unknown.
func TestPluginsOfAMateOnARetiredHarness(t *testing.T) {
	t.Parallel()
	if err := pluginHarness("pi"); !errors.Is(err, harness.ErrRetired) {
		t.Errorf("pluginHarness(pi) = %v", err)
	}
	if err := pluginHarness("gemini"); err == nil || errors.Is(err, harness.ErrRetired) || !strings.Contains(err.Error(), "no such harness") {
		t.Errorf("pluginHarness(gemini) = %v", err)
	}
}

// A closed crew of a retired harness is still listed and still has a state.
func TestAClosedCrewOfARetiredHarnessIsStillListed(t *testing.T) {
	t.Parallel()
	w := rotationWorkspace(t, "")
	if err := w.WriteCrewMeta("shop", "old", map[string]string{
		"harness": "pi", "model": "deepseek/deepseek-flash", "effort": "high", "branch": "mate/old", "task": "an old task",
		"state": "finished", "teardown": "clean", "stopped_at": "2026-10-18T10:00:00Z", spawn.MetaTranscript: filepath.Join(t.TempDir(), "gone.jsonl"),
	}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"crew", "list", "shop", "--all"},
		{"state", "shop", "old"},
	} {
		var out, errw bytes.Buffer
		if code := testCLI().mainRun(append(args, "--workspace", w.Root()), &out, &errw); code != 0 {
			t.Errorf("%v: exit %d\n%s%s", args, code, out.String(), errw.String())
			continue
		}
		if !strings.Contains(out.String(), "finished") {
			t.Errorf("%v does not show the crew closed:\n%s", args, out.String())
		}
	}
}
