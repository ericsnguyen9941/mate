package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"

	"github.com/nguyenngocanh94/mate/internal/node"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// defaultPeekLines and maxPeekLines bound `mate peek --lines`
// (docs/mvp.md task 13).
const (
	defaultPeekLines = 40
	maxPeekLines     = 200
)

// cmdPeek implements `mate peek <project> <crew> [--lines 40] [--follow]`
// (docs/mvp.md task 13, section 4 "Doc crew"): the last lines of what the
// crew's agent was told, said and ran, read only. It tells the agent nothing
// and waits for nothing, so it is always safe to run on a crew that might be
// busy.
func cmdPeek(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("peek", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mate peek <project> <crew> [--lines 40] [--follow] [--workspace <dir>]")
	}
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	linesFlag := fs.Int("lines", defaultPeekLines, "how many of the last lines to show (max 200)")
	followFlag := fs.Bool("follow", false, "keep showing what the crew does, until ^C; for a person's terminal")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return newUsageError("mate peek: want exactly 2 arguments: <project> <crew>")
	}
	lines := clampPeekLines(*linesFlag)
	w, err := resolveWorkspace(*workspaceFlag)
	if err != nil {
		return err
	}
	if *followFlag {
		return cmdPeekFollow(w, fs.Arg(0), fs.Arg(1), lines, stdout)
	}
	if ran, err := onNode(w, fs.Arg(0), fs.Arg(1), node.CLIRequest{
		Args: []string{"peek", "--lines", strconv.Itoa(lines), "--", fs.Arg(0), fs.Arg(1)},
	}, stdout, stderr); ran || err != nil {
		return err
	}
	return peekCrew(context.Background(), w, baseDeps(), fs.Arg(0), fs.Arg(1), lines, stdout)
}

// clampPeekLines applies the 1..200 bound on --lines: zero or negative
// falls back to the default rather than erroring, since "give me the usual
// amount" is the more useful reading of an empty or malformed flag here.
func clampPeekLines(lines int) int {
	if lines <= 0 {
		return defaultPeekLines
	}
	if lines > maxPeekLines {
		return maxPeekLines
	}
	return lines
}

// peekCrew is peek's core, kept separate from flag parsing so a test can
// drive it. What the agent was told, said and ran outlives its host, so a
// crew whose agent is gone shows it too, with the tail of
// crews/<id>.status; a stopped crew has the status alone. Neither fails: a
// peek is a diagnostic, and "the agent is gone" is itself the answer worth
// printing. A crew an older mate left in a Herdr pane says so first
// (spawn.PeekPaneCrew).
func peekCrew(ctx context.Context, w *store.Workspace, deps spawn.Deps, project, crew string, lines int, stdout io.Writer) error {
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return err
	}
	switch {
	case store.CrewInPane(meta):
		text, err := spawn.PeekPaneCrew(ctx, w, deps, project, crew, meta, lines)
		fmt.Fprint(stdout, text)
		return err
	case store.CrewDirect(meta):
		text, running, err := spawn.PeekDirectCrew(ctx, w, project, crew, lines)
		if err == nil && !running {
			fmt.Fprintln(stdout, "agent absent; its last lines:")
		}
		fmt.Fprint(stdout, text)
		if err != nil || running {
			return err
		}
		fmt.Fprintln(stdout, "last status:")
	default:
		fmt.Fprintln(stdout, "agent absent; last status:")
	}
	return printStatusTail(w, project, crew, lines, stdout)
}

// printStatusTail prints the last n lines of crews/<id>.status, or a note
// that the crew has never written one.
func printStatusTail(w *store.Workspace, project, crew string, n int, stdout io.Writer) error {
	entries, _, err := w.ReadStatus(project, crew, 0)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		fmt.Fprintln(stdout, "(no status lines recorded)")
		return nil
	}
	if len(entries) > n {
		entries = entries[len(entries)-n:]
	}
	for _, e := range entries {
		fmt.Fprintln(stdout, e.Line)
	}
	return nil
}
