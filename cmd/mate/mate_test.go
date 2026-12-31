package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

func TestRunUnknownMateSubcommandIsUsageError(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	err := testCLI().run([]string{"mate-agent", "bogus"}, &out, &errw)
	var ue *usageError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want *usageError", err)
	}
}

func TestMateSubcommandsRequireExactlyOneProject(t *testing.T) {
	t.Parallel()
	for _, sub := range []string{"start", "stop", "status"} {
		var out, errw bytes.Buffer
		err := testCLI().run([]string{"mate-agent", sub}, &out, &errw)
		var ue *usageError
		if !errors.As(err, &ue) {
			t.Fatalf("mate-agent %s with no project: err = %v, want *usageError", sub, err)
		}
	}
}

func TestMateStartRejectsAnUnknownHarness(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	err := testCLI().run([]string{"mate-agent", "start", "shop", "--harness", "gemini"}, &out, &errw)
	var ue *usageError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want *usageError", err)
	}
}

// A harness that is registered but cannot run a Mate is a usage error that
// names the capability it lacks, before any workspace is looked for.
func TestMateStartRefusesACrewOnlyHarness(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	err := testCLI().run([]string{"mate-agent", "start", "shop", "--harness", "grok"}, &out, &errw)
	var ue *usageError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "Hooks") {
		t.Fatalf("err = %v, want a *usageError naming Hooks", err)
	}
}

// mate status answers without a host: a
// project whose meta names no agent is stopped, and it says so in one line.
func TestMateStatusPrintsOneLineForAStoppedProject(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w, err := store.Init(root, workspaceDefaults())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(w.ProjectHome("shop"), "shop")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	if err := w.AddProject("shop", store.ProjectConfig{Repos: []store.RepoConfig{{Path: repo}}}); err != nil {
		t.Fatal(err)
	}

	var out, errw bytes.Buffer
	if err := testCLI().run([]string{"mate-agent", "status", "shop", "--workspace", w.Root()}, &out, &errw); err != nil {
		t.Fatalf("mate mate-agent status: %v", err)
	}
	line := strings.TrimSpace(out.String())
	if strings.Count(line, "\n") != 0 {
		t.Fatalf("out = %q, want a single line", out.String())
	}
	if !strings.HasPrefix(line, "shop: "+string(spawn.StateStopped)) {
		t.Fatalf("out = %q, want the project and its state", line)
	}
	if !strings.Contains(line, "session_id=none") {
		t.Fatalf("out = %q, want session_id=none for a project that never started", line)
	}
	if !strings.Contains(line, "last start: fresh") {
		t.Fatalf("out = %q, want the last-start resume state", line)
	}

	// The old name `mate mate`, which `tui` scripts and hosts from before
	// CON-251 still run, answers the same (CON-251).
	var oldOut, oldErr bytes.Buffer
	if err := testCLI().run([]string{"mate", "status", "shop", "--workspace", w.Root()}, &oldOut, &oldErr); err != nil {
		t.Fatalf("mate mate status: %v", err)
	}
	if oldOut.String() != out.String() {
		t.Fatalf("mate mate status = %q, mate mate-agent status = %q; want the same", oldOut.String(), out.String())
	}
}

// A Mate runs one way: --mode headless changes nothing, and pane is refused in
// one sentence that says what opens a terminal on the Mate.
func TestMateStartMode(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]string{
		"pane":  "a Mate no longer runs in a pane, only headless; `mate mate-agent tui <project>` opens",
		"attic": `--mode "attic" is not a Mate mode (want headless)`,
	} {
		var out, errw bytes.Buffer
		err := testCLI().run([]string{"mate-agent", "start", "shop", "--mode", mode, "--workspace", t.TempDir()}, &out, &errw)
		var ue *usageError
		if !errors.As(err, &ue) || !strings.Contains(err.Error(), want) {
			t.Errorf("--mode %s = %v, want a *usageError saying %q", mode, err, want)
		}
	}
	var out, errw bytes.Buffer
	err := testCLI().run([]string{"mate-agent", "start", "shop", "--mode", "headless", "--workspace", t.TempDir()}, &out, &errw)
	var ue *usageError
	if err == nil || errors.As(err, &ue) {
		t.Errorf("--mode headless = %v, want only the missing workspace refused", err)
	}
}

// mate start accepts --fresh alongside the project argument; this only
// checks flag parsing, consistent with
// TestMateStartRejectsAnUnknownHarness below.
func TestMateStartAcceptsFreshFlag(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	err := testCLI().run([]string{"mate-agent", "start", "shop", "--fresh", "--workspace", t.TempDir()}, &out, &errw)
	var ue *usageError
	if errors.As(err, &ue) {
		t.Fatalf("--fresh must be a recognised flag, got usage error: %v", err)
	}
}
