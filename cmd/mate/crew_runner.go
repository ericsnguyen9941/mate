package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/nguyenngocanh94/mate/internal/store"
)

// crewRunnerLine is the whole answer to where a crew runs its agent.
const crewRunnerLine = "every Crew runs without a terminal, in a background host of its own; there is nothing to choose"

// cmdCrewRunner implements `mate crew runner [direct]`, which once chose where
// a crew runs its agent. direct is still recorded in workspace.yaml, over
// whatever an older mate left there; "herdr" is refused.
func cmdCrewRunner(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("crew runner", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mate crew runner [direct] [--workspace <dir>]")
	}
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() > 1 {
		fs.Usage()
		return newUsageErrorf("mate crew runner: want at most direct, not %q", fs.Args())
	}
	if fs.NArg() == 1 && fs.Arg(0) != store.CrewRunnerDirect {
		return newUsageErrorf("mate crew runner: not %q: %s", fs.Arg(0), crewRunnerLine)
	}
	w, err := resolveWorkspace(*workspaceFlag)
	if err != nil {
		return err
	}
	if fs.NArg() == 1 {
		if err := w.SetCrewRunner(store.CrewRunnerDirect); err != nil {
			return err
		}
	}
	noteCrewRunner(stderr, w.CrewRunnerNote())
	for _, p := range w.Projects() {
		cfg, err := w.LoadProject(p.Name)
		if err != nil {
			fmt.Fprintf(stderr, "mate: project %s: %v\n", p.Name, err)
			continue
		}
		noteCrewRunner(stderr, store.ProjectCrewRunnerNote(p.Name, cfg))
	}
	fmt.Fprintln(stdout, crewRunnerLine)
	return nil
}

// noteCrewRunner says that a setting still names another way, when one does.
func noteCrewRunner(stderr io.Writer, note string) {
	if note != "" {
		fmt.Fprintf(stderr, "note: %s\n", note)
	}
}
