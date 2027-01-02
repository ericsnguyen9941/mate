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
// [direct|workspace]`, the project's own word over `mate crew runner`, which
// chooses nothing either. direct is still recorded in project.yaml, and
// workspace takes the key out; "herdr" is refused.
func cmdProjectCrewRunner(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("project crew-runner", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mate project crew-runner <project> [direct|workspace] [--workspace <dir>]")
	}
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		fs.Usage()
		return newUsageError("mate project crew-runner: want <project> and optionally direct or workspace")
	}
	value := fs.Arg(1)
	if fs.NArg() == 2 && value != crewRunnerWorkspace && value != store.CrewRunnerDirect {
		return newUsageErrorf("mate project crew-runner: not %q: %s", value, crewRunnerLine)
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
		if value == crewRunnerWorkspace {
			value = ""
		}
		cfg.CrewRunner = value
		if err := w.SaveProject(name, cfg); err != nil {
			return err
		}
	}
	noteCrewRunner(stderr, store.ProjectCrewRunnerNote(name, cfg))
	noteCrewRunner(stderr, w.CrewRunnerNote())
	fmt.Fprintln(stdout, crewRunnerLine)
	return nil
}
