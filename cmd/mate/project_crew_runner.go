package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/nguyenngocanh94/mate/internal/store"
)

// cmdProjectCrewRunner implements `mate project crew-runner <project>
// [herdr|direct]`: where a crew spawned from now on runs its agent. Without
// a value it prints the setting; with one it records the captain's choice in
// project.yaml.
func cmdProjectCrewRunner(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("project crew-runner", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mate project crew-runner <project> [herdr|direct] [--workspace <dir>]")
	}
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fs.Usage()
		return newUsageError("mate project crew-runner: want <project> and optionally herdr or direct")
	}
	name := fs.Arg(0)
	w, err := resolveWorkspace(*workspaceFlag)
	if err != nil {
		return err
	}
	if _, ok := w.Project(name); !ok {
		return fmt.Errorf("%w: %s", store.ErrNoProject, name)
	}
	cfg, err := w.LoadProject(name)
	if err != nil {
		return err
	}
	if fs.NArg() == 2 {
		value := fs.Arg(1)
		if !store.ValidCrewRunner(value) {
			fs.Usage()
			return newUsageErrorf("mate project crew-runner: want herdr or direct, not %q", value)
		}
		cfg.CrewRunner = value
		if err := w.SaveProject(name, cfg); err != nil {
			return err
		}
	}
	if cfg.CrewRunner != "" && !store.ValidCrewRunner(cfg.CrewRunner) {
		fmt.Fprintf(stderr, "mate: project.yaml's crew_runner is %q, which is neither herdr nor direct; herdr is used\n", cfg.CrewRunner)
	}
	fmt.Fprintln(stdout, crewRunnerLine(cfg))
	return nil
}

// crewRunnerLine says what the setting means for the next spawn.
func crewRunnerLine(cfg store.ProjectConfig) string {
	if cfg.CrewRunnerMode() == store.CrewRunnerDirect {
		return "crew runner: direct - a new crew runs in a background host of its own, without a terminal; one whose harness cannot, or that runs on a node, gets a Herdr pane; crews already there keep theirs"
	}
	return "crew runner: herdr - a new crew runs in a Herdr pane; crews already there keep theirs"
}
