package spawn

import (
	"context"
	"fmt"

	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/runtime"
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
	Pane    string
	Harness string
	// SessionID is the harness session `mate.meta` carries: the one a
	// stopped Mate resumes into, or the one currently live.
	SessionID string
	// Resumed and ResumedFrom report task 10's last start decision, read
	// straight from `mate.meta`'s resumed=/resumed_from= (absent, not
	// "false", when the last start went fresh).
	Resumed     bool
	ResumedFrom string
	// Observed is the Herdr agent status behind StateRunning of a Crew in a
	// pane.
	Observed runtime.AgentStatus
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

// CrewStatus is MateStatus for one crew: `crews/<id>.meta` names an agent,
// Herdr says whether it still has it. Task, session id and the harness
// come from the meta; Resumed/ResumedFrom stay empty because a crew is
// never resumed (mvp.md task 16).
func CrewStatus(ctx context.Context, w *store.Workspace, deps Deps, project, crew string) (Status, error) {
	if w == nil {
		return Status{}, errUsage("spawn: a workspace is required")
	}
	if deps.Runtime == nil {
		return Status{}, errUsage("spawn: a runtime adapter is required")
	}
	if err := store.ValidateProjectName(project); err != nil {
		return Status{}, err
	}
	if err := store.ValidateCrewID(crew); err != nil {
		return Status{}, err
	}
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return Status{}, err
	}
	if store.CrewDirect(meta) && store.CrewRecorded(meta) {
		return crewHostStatus(ctx, w, project, crew, meta), nil
	}
	return agentStatus(ctx, w, deps, meta, Status{Project: project})
}

// crewHostStatus is CrewStatus for a crew that runs on a host of its own.
func crewHostStatus(ctx context.Context, w *store.Workspace, project, crew string, meta map[string]string) Status {
	out := Status{Project: project, State: StateRunning, Agent: meta[MetaAgent], Harness: meta[MetaHarness], SessionID: meta[MetaSessionID],
		Detail: fmt.Sprintf("crew host runs, %s", crewHostPID(meta))}
	if alive, asked := CrewHostAlive(ctx, w, project, crew); asked && !alive {
		out.State = StateStale
		out.Detail = fmt.Sprintf("the crew host (%s) is gone", crewHostPID(meta))
	}
	return out
}

// agentStatus fills out from one recorded meta and one question to Herdr.
// The meta is never the answer on its own: an agent it names is `running`
// only when Herdr still has it, `stale` otherwise, and no agent at all is
// the stopped state.
func agentStatus(ctx context.Context, w *store.Workspace, deps Deps, meta map[string]string, out Status) (Status, error) {
	out.Agent = meta[MetaAgent]
	out.Session = meta[MetaSession]
	out.Pane = meta[MetaPane]
	out.Harness = meta[MetaHarness]
	out.SessionID = meta[MetaSessionID]
	if out.Agent == "" {
		out.State = StateStopped
		out.Detail = "no agent recorded"
		return out, nil
	}
	spec, err := deps.sessionSpec(w)
	if err != nil {
		return Status{}, err
	}
	session, running, err := deps.Runtime.LookupSession(ctx, spec)
	if err != nil {
		return Status{}, err
	}
	if !running {
		out.State = StateStale
		out.Detail = fmt.Sprintf("herdr session %s is not running, meta names agent %s", session.Name, out.Agent)
		return out, nil
	}
	observed, err := deps.Runtime.InspectAgent(ctx, runtime.AgentHandle{Session: session, Name: out.Agent})
	if err != nil {
		if runtime.IsAgentNotFound(err) {
			out.State = StateStale
			out.Detail = fmt.Sprintf("herdr session %s has no agent %s", session.Name, out.Agent)
			return out, nil
		}
		return Status{}, err
	}
	out.State = StateRunning
	out.Observed = observed.Status
	out.Detail = fmt.Sprintf("herdr agent %s is %s in pane %s", out.Agent, observed.Status, observed.Handle.Tab.PaneID)
	if observed.Handle.Tab.PaneID == "" {
		out.Detail = fmt.Sprintf("herdr agent %s is %s", out.Agent, observed.Status)
	}
	return out, nil
}
