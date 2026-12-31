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

	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// What an older mate left behind of a Mate it ran in a terminal pane
// (store.MateInPane). No Mate runs in a pane any more, and none that still
// does can be reached: what this mate must not do is start a second one on
// its session. Nothing in mate.meta says whether its agent ended, so the
// process list does: an agent works in the Mate's own directory.

// The notes are said of the Mate: `mate <project> <note>`.
const (
	configPaneNote = "runs headless: project.yaml's mate.mode is pane, which no Mate runs in any more"
	lastPaneNote   = "runs headless: it last ran in a pane, which no Mate does any more"
)

// paneModeNote is StartResult.ModeNote for a Mate whose project.yaml or last
// run chose a pane, empty for every other. A mode that is neither is refused.
func paneModeNote(cfg store.MateConfig, prior map[string]string) (string, error) {
	switch cfg.Mode {
	case ModePane:
		return configPaneNote, nil
	case ModeHeadless, "":
	default:
		return "", errUsage(fmt.Sprintf("project.yaml mate.mode %q is not a Mate mode (want %s)", cfg.Mode, ModeHeadless))
	}
	if prior[MetaMode] == ModePane || store.MateInPane(prior) {
		return lastPaneNote, nil
	}
	return "", nil
}

// refuseIfPaneLive is refuseIfLive for a Mate that mate.meta records in a
// pane. When nobody can tell whether its agent ended, only a fresh start goes
// ahead: it shares no session with an agent that may still run.
func refuseIfPaneLive(ctx context.Context, w *store.Workspace, deps Deps, project string, fresh bool) (stale bool, err error) {
	agent, err := paneAgent(ctx, deps, w.MateDir(project))
	switch {
	case err != nil && fresh:
		return false, nil
	case err != nil:
		return false, observability.WrapError(observability.CodeStateConflict, fmt.Sprintf(
			"an older mate ran the Mate of %s in a Herdr pane, and nobody can tell whether it still runs there; close that pane, then run `mate mate-agent start %s --fresh`, which takes a new conversation", project, project), err)
	case agent.PID != 0:
		return false, observability.NewError(observability.CodeAlreadyExists, fmt.Sprintf(
			"%v: %s; then start it again", ErrMateRunning, paneLive(project, agent))).
			WithDetails(map[string]any{"pid": agent.PID})
	}
	return true, nil
}

// stopPaneMate is StopMate for such a Mate. It ends nothing: its agent is a
// person's to end where it runs, and once it is gone the record is cleared.
func stopPaneMate(ctx context.Context, w *store.Workspace, deps Deps, project string, meta map[string]string, out StopResult) (StopResult, error) {
	agent, err := paneAgent(ctx, deps, w.MateDir(project))
	if err != nil {
		return StopResult{}, observability.WrapError(observability.CodeUnknown, fmt.Sprintf(
			"an older mate ran the Mate of %s in a Herdr pane, and nobody can tell whether it still runs there; stop is not confirmed", project), err)
	}
	if agent.PID != 0 {
		return StopResult{}, observability.NewError(observability.CodeStateConflict,
			paneLive(project, agent)+"; then stop it again").
			WithDetails(map[string]any{"pid": agent.PID})
	}
	out.AlreadyGone = true
	return closeMateRecord(w, deps, project, meta, out)
}

// paneState is MateStatus for such a Mate.
func paneState(ctx context.Context, w *store.Workspace, deps Deps, project string) (State, string) {
	agent, err := paneAgent(ctx, deps, w.MateDir(project))
	switch {
	case err != nil:
		return StateStale, fmt.Sprintf("an older mate ran it in a Herdr pane, and nobody can tell whether it still runs there (%s)", oneLineErr(err))
	case agent.PID != 0:
		return StateRunning, paneLive(project, agent)
	}
	return StateStale, "an older mate ran it in a Herdr pane, where it runs no more; a start runs it headless"
}

// paneLive says that agent is the Mate's and how to end it.
func paneLive(project string, agent process.InDir) string {
	return fmt.Sprintf("the Mate of %s still runs in the Herdr pane an older mate started it in (%s, pid %d); end it there, or with `kill %d`",
		project, agent.Name, agent.PID, agent.PID)
}

// paneAgentTimeout bounds one look at the process list.
const paneAgentTimeout = 20 * time.Second

// paneAgent is the process that may be the agent of a Mate in a pane: one
// that works in mateDir and is no shell or editor, nor mate's or Herdr's own.
// It is zero when there is none; an error is that nobody can tell.
func paneAgent(ctx context.Context, deps Deps, mateDir string) (process.InDir, error) {
	ctx, cancel := context.WithTimeout(ctx, paneAgentTimeout)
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
	if real, err := filepath.EvalSymlinks(mateDir); err == nil {
		mateDir = real
	}
	for _, p := range all {
		own := p.PID == self || p.Name == "mate" || p.Name == "lsof" || strings.HasPrefix(p.Name, "herdr")
		if !own && !p.Interactive() && (p.Dir == mateDir || strings.HasPrefix(p.Dir, mateDir+string(filepath.Separator))) {
			return p, nil
		}
	}
	return process.InDir{}, nil
}
