package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

func writeTemp(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "brief.md")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBriefCheckAcceptsAGoodBrief(t *testing.T) {
	t.Parallel()
	path := writeTemp(t, brieftest.Ship("work"))
	var out, errw bytes.Buffer
	if code := testCLI().mainRun([]string{"brief", "check", path}, &out, &errw); code != 0 {
		t.Fatalf("exit %d, stderr:\n%s", code, errw.String())
	}
	if !strings.HasPrefix(out.String(), "brief ok: "+path+" has every section of a ship brief") {
		t.Fatalf("stdout = %q", out.String())
	}
}

// TestBriefCheckRefusesTheOldBuyesp32Brief runs the CLI on the brief the
// Mate actually wrote, and on the report's rewrite of it.
func TestBriefCheckRefusesTheOldBuyesp32Brief(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	code := testCLI().mainRun([]string{"brief", "check", "../../internal/brief/testdata/buyesp32-old-task.md"}, &out, &errw)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	lines := strings.Split(strings.TrimRight(errw.String(), "\n"), "\n")
	want := []string{
		`# Task: text before the first section belongs in one ("Implement the requested ESP32 landing-page purchase flow....")`,
		"## Captain's words: missing; every brief has one",
		"## What we already know: missing; every brief has one",
		"## Build: missing; every brief has one",
		"## Acceptance: missing; every brief has one",
		"## Open decisions: missing; every brief has one",
		"mate: brief check: 6 shape problem(s) in ../../internal/brief/testdata/buyesp32-old-task.md as a ship brief",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("stderr:\n%s\nwant:\n%s", errw.String(), strings.Join(want, "\n"))
	}

	out.Reset()
	errw.Reset()
	if code := testCLI().mainRun([]string{"brief", "check", "../../internal/brief/testdata/buyesp32-rewrite-task.md"}, &out, &errw); code != 0 {
		t.Fatalf("the report's rewrite: exit %d\n%s", code, errw.String())
	}
}

func TestBriefCheckScoutFlag(t *testing.T) {
	t.Parallel()
	path := writeTemp(t, brieftest.Ship("work"))
	var out, errw bytes.Buffer
	if code := testCLI().mainRun([]string{"brief", "check", "--scout", path}, &out, &errw); code != 1 {
		t.Fatalf("a ship brief checked as a scout: exit %d", code)
	}
	if !strings.Contains(errw.String(), "## Deliverable: missing") {
		t.Fatalf("stderr = %q", errw.String())
	}
	scout := writeTemp(t, brieftest.Scout("work", "what?"))
	out.Reset()
	errw.Reset()
	if code := testCLI().mainRun([]string{"brief", "check", scout, "--scout"}, &out, &errw); code != 0 {
		t.Fatalf("scout brief: exit %d\n%s", code, errw.String())
	}
}

func TestBriefCheckUsage(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	if code := testCLI().mainRun([]string{"brief", "check"}, &out, &errw); code != 2 {
		t.Fatalf("no file: exit %d, want 2", code)
	}
}

// TestBriefAppendRefusesACrewNobodyCanTell: there is nobody to tell, so the
// brief must not start disagreeing with the work.
func TestBriefAppendRefusesACrewNobodyCanTell(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	recordCrew(t, w, "shop", "gone", nil)
	recordCrew(t, w, "shop", "stopped", map[string]string{spawn.MetaAgent: ""})
	recordPaneCrew(t, w, "shop", "pane")
	text := []byte(brieftest.Ship("do the thing"))
	for crew, want := range map[string]string{
		"gone":    "crew shop/gone has no live agent to tell",
		"stopped": "crew shop/stopped has no live agent to tell",
		"pane":    "`mate crew relaunch shop pane` ends it there and goes on without a terminal",
	} {
		if err := os.WriteFile(w.CrewBrief("shop", crew), text, 0o644); err != nil {
			t.Fatal(err)
		}
		// --fresh opens no session past the refusal.
		for _, fresh := range []bool{false, true} {
			got, err := briefAppend(context.Background(), w, spawn.Deps{}, "shop", crew, "more", store.SourceMate, time.Now(), fresh)
			if err == nil || got.Appended || !strings.Contains(err.Error(), want) || !strings.HasSuffix(err.Error(), "; the brief was not changed") {
				t.Errorf("%s: %+v, %v; want %q", crew, got, err, want)
			}
		}
		if after, _ := os.ReadFile(w.CrewBrief("shop", crew)); !bytes.Equal(text, after) {
			t.Errorf("%s: the brief changed although the crew could not be told", crew)
		}
	}
}

func TestBriefAppendUsage(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	for _, args := range [][]string{{"brief", "append", "shop"}, {"brief", "append", "shop", "k3", "words"}} {
		if code := testCLI().mainRun(args, &out, &errw); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}

func TestProjectFactsCLI(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	empty := filepath.Join(ws, "shop", "shop")
	full := filepath.Join(ws, "blog", "blog")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitOrFatal(t, empty, "init", "-b", "main")
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, full)
	if err := os.WriteFile(filepath.Join(full, "go.mod"), []byte("module secret-module-name\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitOrFatal(t, full, "add", "go.mod")
	runGitOrFatal(t, full, "commit", "-m", "mod")

	var out, errw bytes.Buffer
	if code := testCLI().mainRun([]string{"init", ws}, &out, &errw); code != 0 {
		t.Fatalf("init: %s", errw.String())
	}
	for _, name := range []string{"shop", "blog"} {
		if code := testCLI().mainRun([]string{"project", "add", "--workspace", ws, name, filepath.Join(ws, name, name)}, &out, &errw); code != 0 {
			t.Fatalf("add %s: %s", name, errw.String())
		}
	}
	out.Reset()
	if code := testCLI().mainRun([]string{"project", "facts", "shop", "--workspace", ws}, &out, &errw); code != 0 {
		t.Fatalf("facts shop: %s", errw.String())
	}
	if !strings.Contains(out.String(), "commits: 0 (main has no commit yet)\nhead: none (anchor shop:main@none)\ntree: empty\n") {
		t.Fatalf("empty repo facts:\n%s", out.String())
	}
	out.Reset()
	if code := testCLI().mainRun([]string{"project", "facts", "blog", "--workspace", ws}, &out, &errw); code != 0 {
		t.Fatalf("facts blog: %s", errw.String())
	}
	got := out.String()
	head := strings.TrimSpace(gitOut(t, full, "rev-parse", "--short", "main"))
	if !strings.Contains(got, "commits: 2 on main\nhead: "+head+" (anchor blog:main@"+head+")\ntree: 1 file(s)\ntop level: go.mod\nbuild/test files: go.mod\n") {
		t.Fatalf("populated repo facts:\n%s", got)
	}
	if strings.Contains(got, "secret-module-name") {
		t.Fatalf("facts printed a file's content:\n%s", got)
	}
}

// A crew that has handed back gets its appended words through a fresh
// session (CON-73): the brief is appended, the resting agent is told nothing,
// and the session input's third part is the words. --fresh does the same for a
// crew still working.
func TestBriefAppendOpensAFreshSession(t *testing.T) {
	t.Parallel()
	w, deps, hosts := restingShip(t, "pr-open: https://github.com/x/shop/pull/7")
	heard := len(hosts.Told())

	at := time.Date(2026, 10, 15, 9, 30, 0, 0, time.UTC)
	got, err := briefAppend(context.Background(), w, deps, "shop", "k3", "Also the contact page.\n", store.SourceMate, at, false)
	if err != nil {
		t.Fatalf("briefAppend: %v", err)
	}
	if !got.Appended || got.Fresh == nil || got.Verb != "pr-open" {
		t.Fatalf("result = %+v, want appended with a fresh session for a pr-open crew", got)
	}
	brief, _ := os.ReadFile(w.CrewBrief("shop", "k3"))
	if !strings.Contains(string(brief), "Also the contact page.") {
		t.Fatalf("brief was not appended:\n%s", brief)
	}
	input, err := os.ReadFile(got.Fresh.InputPath)
	if err != nil {
		t.Fatal(err)
	}
	if i, j := strings.Index(string(input), "# Part 3: the Mate's message\n\nAlso the contact page."), strings.Index(string(input), "# Part 4"); i < 0 || j < i {
		t.Fatalf("session input's third part is not the appended words:\n%s", input)
	}
	// The appended brief is the first part, words included.
	if i, j := strings.Index(string(input), "Also the contact page."), strings.Index(string(input), "# Part 2"); i < 0 || i > j {
		t.Fatalf("session input's first part is not the appended brief:\n%s", input)
	}
	if prompts := hosts.Told()[heard:]; len(hosts.Ran()) != 2 || len(prompts) != 1 || !strings.Contains(prompts[0], got.Fresh.InputPath) {
		t.Fatalf("agents %q, prompts %q; want a second one told of the input alone", hosts.Ran(), prompts)
	}

	if err := w.AppendStatus("shop", "k3", "working: on it"); err != nil {
		t.Fatal(err)
	}
	got, err = briefAppend(context.Background(), w, deps, "shop", "k3", "Change of plan: ship it as a draft.", store.SourceMate, time.Now(), true)
	if err != nil {
		t.Fatalf("briefAppend --fresh: %v", err)
	}
	if got.Fresh == nil || got.Verb != "spec change" || len(hosts.Ran()) != 3 {
		t.Fatalf("result = %+v, want a fresh session for a spec change", got)
	}
	var out bytes.Buffer
	writeFreshSessionReport(&out, "shop", "k3", got.Verb, store.SourceUser, *got.Fresh)
	if first := strings.SplitN(out.String(), "\n", 2)[0]; first != "fresh session 3 for shop/k3: it had handed back (spec change), so the message opens a new session instead of going on in the old one" {
		t.Fatalf("first line = %q", first)
	}
}
