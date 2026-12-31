package spawn

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// What an older mate left behind of a crew it ran in a Herdr pane and nobody
// stopped (store.CrewInPane). This mate reads no pane and types into none: the
// crew's own files are all it knows of it, and the process list says whether
// its agent still works in the worktree.

// PaneCrewSource names the process list as what such a crew's health was read
// from.
const PaneCrewSource = "processes"

// PaneCrewHealth is the health half of such a crew's state line.
func PaneCrewHealth(ctx context.Context, w *store.Workspace, deps Deps, project, crew string, meta map[string]string) crewstate.Health {
	move := fmt.Sprintf("`mate crew relaunch %s %s`", project, crew)
	agent, err := agentIn(ctx, deps, paneCrewDir(w, meta))
	switch {
	case err != nil:
		return crewstate.Health{Kind: crewstate.HealthUnrecognised, Source: PaneCrewSource,
			Detail: fmt.Sprintf("an older mate ran it in a Herdr pane, and nobody can tell whether it still runs there (%s)", oneLineErr(err))}
	case agent.PID != 0:
		return crewstate.Health{Kind: crewstate.HealthUnrecognised, Source: PaneCrewSource,
			Detail: fmt.Sprintf("it still runs in the Herdr pane an older mate started it in (%s, pid %d), which mate does not read any more; %s ends it there and goes on without a terminal", agent.Name, agent.PID, move)}
	}
	return crewstate.Health{Kind: crewstate.HealthAgentGone, Source: PaneCrewSource,
		Detail: fmt.Sprintf("it ran in a Herdr pane, where it runs no more; %s goes on without a terminal", move)}
}

// paneCrewDir is the worktree such a crew's agent works in, "" when its meta
// names none.
func paneCrewDir(w *store.Workspace, meta map[string]string) string {
	rel := meta[MetaWorktree]
	if rel == "" || filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(w.Root(), filepath.FromSlash(rel))
}

// PaneCrewRefusal is the answer to whatever would have to reach such a crew's
// agent.
func PaneCrewRefusal(project, crew string) error {
	return observability.NewError(observability.CodeStateConflict, fmt.Sprintf(
		"crew %s of %s was started in a Herdr pane by an older mate, which nothing reaches any more, so nothing was sent; `mate crew relaunch %s %s` ends it there and goes on without a terminal", crew, project, project, crew))
}

// agentInTimeout bounds one look at the process list.
const agentInTimeout = 20 * time.Second

// agentIn is the process that may be an agent an older mate started in a
// Herdr pane: one that works in dir, the agent's own directory, and is no
// shell or editor, nor mate's or Herdr's own. It is zero when there is none;
// an error is that nobody can tell.
func agentIn(ctx context.Context, deps Deps, dir string) (process.InDir, error) {
	if dir == "" {
		return process.InDir{}, errors.New("no directory is on record for it")
	}
	ctx, cancel := context.WithTimeout(ctx, agentInTimeout)
	defer cancel()
	run := deps.Processes
	if run == nil {
		run = process.ExecRunner{}
	}
	all, err := process.WorkingDirs(ctx, run)
	if err != nil {
		return process.InDir{}, fmt.Errorf("list the processes: %w", err)
	}
	// A list without this very process says nothing about any other.
	self := os.Getpid()
	if !slices.ContainsFunc(all, func(p process.InDir) bool { return p.PID == self }) {
		return process.InDir{}, errors.New("list the processes: lsof left this process out")
	}
	// lsof names a directory by its real path.
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	for _, p := range all {
		own := p.PID == self || p.Name == "mate" || p.Name == "lsof" || strings.HasPrefix(p.Name, "herdr")
		if !own && !p.Interactive() && (p.Dir == dir || strings.HasPrefix(p.Dir, dir+string(filepath.Separator))) {
			return p, nil
		}
	}
	return process.InDir{}, nil
}
