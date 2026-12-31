package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/nguyenngocanh94/mate/internal/store"
)

// cmdCrewRunner implements `mate crew runner [herdr|direct]`: where a crew
// spawned from now on runs its agent, in every project of the workspace that
// names no runner of its own. Without a value it prints the setting; with one
// it records the captain's choice in workspace.yaml.
func cmdCrewRunner(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("crew runner", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mate crew runner [herdr|direct] [--workspace <dir>]")
	}
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() > 1 || fs.NArg() == 1 && !store.ValidCrewRunner(fs.Arg(0)) {
		fs.Usage()
		return newUsageErrorf("mate crew runner: want herdr or direct, not %q (one project's own is `mate project crew-runner <project>`)", fs.Args())
	}
	w, err := resolveWorkspace(*workspaceFlag)
	if err != nil {
		return err
	}
	if fs.NArg() == 1 {
		if err := w.SetCrewRunner(fs.Arg(0)); err != nil {
			return err
		}
	}
	warnCrewRunner(stderr, "workspace.yaml's crew.runner", w.CrewRunner())
	fmt.Fprintln(stdout, crewRunnerLine(w.CrewRunner()))
	for _, p := range w.Projects() {
		cfg, err := w.LoadProject(p.Name)
		if err != nil {
			fmt.Fprintf(stderr, "mate: project %s: %v\n", p.Name, err)
			continue
		}
		if cfg.CrewRunner != "" {
			fmt.Fprintf(stdout, "  %s has its own: %s (`mate project crew-runner %s workspace` drops it)\n", p.Name, store.CrewRunnerMode(cfg.CrewRunner), p.Name)
		}
	}
	return nil
}

// warnCrewRunner says that key holds a value nobody knows.
func warnCrewRunner(stderr io.Writer, key, value string) {
	if value != "" && !store.ValidCrewRunner(value) {
		fmt.Fprintf(stderr, "mate: %s is %q, which is neither herdr nor direct; herdr is used\n", key, value)
	}
}

// crewRunnerLine says what a setting means for the next spawn.
func crewRunnerLine(value string) string {
	if store.CrewRunnerMode(value) == store.CrewRunnerDirect {
		return "crew runner: direct - a new crew runs in a background host of its own, without a terminal; one whose harness cannot gets a Herdr pane; crews already there keep theirs"
	}
	return "crew runner: herdr - a new crew runs in a Herdr pane, and one on a node in a background host there; crews already there keep theirs"
}
