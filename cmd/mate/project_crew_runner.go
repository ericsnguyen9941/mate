package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/nguyenngocanh94/mate/internal/store"
)

// crewRunnerWorkspace is the word that drops a project's own crew_runner.
const crewRunnerWorkspace = "workspace"

// cmdProjectCrewRunner implements `mate project crew-runner <project>
// [herdr|direct|workspace]`: a project's own word on where a crew spawned
// from now on runs its agent, over the workspace's (`mate crew runner`).
// Without a value it prints what holds; herdr or direct is recorded in
// project.yaml, and workspace takes the key out.
func cmdProjectCrewRunner(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("project crew-runner", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mate project crew-runner <project> [herdr|direct|workspace] [--workspace <dir>]")
	}
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fs.Usage()
		return newUsageError("mate project crew-runner: want <project> and optionally herdr, direct or workspace")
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
		if value != crewRunnerWorkspace && !store.ValidCrewRunner(value) {
			fs.Usage()
			return newUsageErrorf("mate project crew-runner: want herdr, direct or workspace, not %q", value)
		}
		if value == crewRunnerWorkspace {
			value = ""
		}
		cfg.CrewRunner = value
		if err := w.SaveProject(name, cfg); err != nil {
			return err
		}
	}
	key, whose := "project.yaml's crew_runner", "the project's own setting"
	if cfg.CrewRunner == "" {
		key, whose = "workspace.yaml's crew.runner", "the workspace's setting"
	}
	value := w.CrewRunnerFor(cfg)
	warnCrewRunner(stderr, key, value)
	fmt.Fprintf(stdout, "%s (%s)\n", crewRunnerLine(value), whose)
	return nil
}
