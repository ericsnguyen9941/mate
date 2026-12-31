package spawn

import (
	"context"
	"fmt"

	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// State is what MateStatus concluded about a project's Mate.
type State string

const (
	// StateRunning is a recorded agent that still runs.
	StateRunning State = "running"
	// StateStopped is a project whose meta names no agent.
	StateStopped State = "stopped"
	// StateStale is a recorded agent that is gone. The record is wrong, not
	// the runtime: a start may proceed over it.
	StateStale State = "stale"
)

// Status is one line about a project's Mate.
type Status struct {
	Project string
	State   State
	Agent   string
	Session string
	Harness string
	// SessionID is the harness session `mate.meta` carries: the one a
	// stopped Mate resumes into, or the one currently live.
	SessionID string
	// Resumed and ResumedFrom report task 10's last start decision, read
	// straight from `mate.meta`'s resumed=/resumed_from= (absent, not
	// "false", when the last start went fresh).
	Resumed     bool
	ResumedFrom string
	// Detail is what was observed, in words, for the one-line report.
	Detail string
}

// Line is the single line `mate mate-agent status` prints.
func (s Status) Line() string {
	session := s.SessionID
	if session == "" {
		session = "none"
	}
	resume := "fresh"
	if s.Resumed {
		resume = fmt.Sprintf("resumed from %s", s.ResumedFrom)
	}
	return fmt.Sprintf("%s: %s (%s), session_id=%s, last start: %s", s.Project, s.State, s.Detail, session, resume)
}

// MateStatus reads `mate.meta` and asks the host it records whether it is
// there. The meta is never the answer on its own.
func MateStatus(ctx context.Context, w *store.Workspace, deps Deps, project string) (Status, error) {
	if w == nil {
		return Status{}, errUsage("spawn: a workspace is required")
	}
	if err := store.ValidateProjectName(project); err != nil {
		return Status{}, err
	}
	meta, err := w.ReadMateMeta(project)
	if err != nil {
		return Status{}, err
	}
	out := Status{
		Project:     project,
		Agent:       meta[MetaAgent],
		Session:     meta[MetaSession],
		Harness:     meta[MetaHarness],
		SessionID:   meta[MetaSessionID],
		Resumed:     meta[MetaResumed] == "true",
		ResumedFrom: meta[MetaResumedFrom],
	}
	switch {
	case store.MateHosted(meta):
		out.State, out.Detail = hostState(ctx, w, project, meta)
	case store.MateInPane(meta):
		out.State, out.Detail = paneState(ctx, w, deps, project)
	default:
		out.State, out.Detail = StateStopped, "no agent recorded"
	}
	return out, nil
}

// hostState is what a Mate's host says of itself: its socket is asked, then
// its host lock.
func hostState(ctx context.Context, w *store.Workspace, project string, meta map[string]string) (State, string) {
	host := "headless host"
	if pid := meta[MetaPID]; pid != "" {
		host += " pid " + pid
	}
	socket := matehost.SocketPath(w.MateDir(project))
	if pingHost(ctx, w.MateDir(project)) == nil {
		return StateRunning, host + " answers on its socket"
	}
	if alive, asked := hostAlive(ctx, w, project); asked && alive {
		return StateRunning, fmt.Sprintf("%s still runs but does not answer on %s; mate mate-agent stop ends it", host, socket)
	}
	return StateStale, fmt.Sprintf("the %s does not answer on %s", host, socket)
}
