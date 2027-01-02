package spawn

import (
	"context"
	"fmt"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// crewStart is one start of a crew's agent: the plan, the harness launch
// prepared for it, and the one line it is given first.
type crewStart struct {
	plan   crewPlan
	prep   harness.Prepared
	launch harness.LaunchSpec
	prompt string
	// conversation is the one the agent will be in (conversation).
	conversation string
}

// crewStarted is what a start established.
type crewStarted struct {
	// meta are the keys that say where the agent runs (runnerMetaKeys).
	meta       map[string]string
	sessionID  string
	launchedAt time.Time
	// omitted names what of the launch the crew runs without for want of a
	// terminal (harness.DirectLaunch.Omitted).
	omitted []string
	// delivered, warning and tail are the prompt's delivery, as CrewResult
	// reports it.
	delivered bool
	warning   string
	tail      string
	// undo ends the agent again, for a caller that fails after start. It
	// swallows its own failures and runs even once ctx is done.
	undo func(ctx context.Context)
}

// crewStopped is what a stop found and did.
type crewStopped struct {
	live      bool   // a live agent was ended
	forced    string // why its end was not its own clean exit
	confirmed bool   // proven gone, not merely unasked
}

// runnerMetaKeys are the `crews/<id>.meta` keys that say where an agent
// runs, or, of a crew an older mate left in a Herdr pane, ran. A relaunch
// drops them all before it records the new agent's: a key left from the old
// one would name something that is gone.
var runnerMetaKeys = []string{store.MetaCrewRunner, MetaAgent, MetaPane, MetaTab, MetaWorkspace, MetaSession, store.MetaCrewPID, store.MetaCrewSocket}

// startMetaKeys are the keys a start of a crew writes.
var startMetaKeys = append([]string{MetaSessionID, MetaTranscript, MetaSessions, MetaSessionStatusOffset, MetaStartedAt, MetaLaunchedAt, MetaResumed, MetaResumedFrom,
	MetaState, MetaStoppedAt, MetaTeardown, MetaFailedReason, store.MetaAutocompact}, runnerMetaKeys...)

// writeStartMeta puts next's startMetaKeys into the crew's meta as it is now.
// A crew is recorded before and after a start that may take a minute, and
// others write to its meta meanwhile (the pull request watcher).
func writeStartMeta(w *store.Workspace, project, crew string, next map[string]string) error {
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return err
	}
	for _, key := range startMetaKeys {
		if v, ok := next[key]; ok {
			meta[key] = v
		} else {
			delete(meta, key)
		}
	}
	return w.WriteCrewMeta(project, crew, meta)
}

// noPlaceError is a start that failed before there was anywhere to run the
// agent. It says nothing about the harness session, so a relaunch that asked
// to resume one does not give the conversation up over it.
type noPlaceError struct{ err error }

func (e *noPlaceError) Error() string { return e.err.Error() }
func (e *noPlaceError) Unwrap() error { return e.err }

// checkCrewHarness refuses a harness that cannot run without a terminal: no
// crew gets one.
func checkCrewHarness(kind harness.Kind, profile harness.Profile) error {
	direct := profile.Capabilities().Direct
	if direct.Verified() {
		return nil
	}
	return observability.NewError(observability.CodeUsage, fmt.Sprintf(
		"a crew runs without a terminal, which the %s harness cannot (%s)", kind, capReason(direct.Status, direct.Reason)))
}

// endAgent ends the agent meta records and proves it is gone. An agent that
// is not there is not an error.
func (h thisMachine) endAgent(ctx context.Context, project, crew string, meta map[string]string) (crewStopped, error) {
	if store.CrewInPane(meta) {
		return endPaneCrew(ctx, h.w, h.deps, project, crew, meta)
	}
	return hostRunner{w: h.w, deps: h.deps}.stop(ctx, project, crew)
}

// startCrewAgent starts the agent. A host that a start which died left behind
// is ended first: two agents must not share a worktree.
func startCrewAgent(ctx context.Context, w *store.Workspace, runner hostRunner, s crewStart) (crewStarted, error) {
	if _, err := crewhost.End(ctx, w.CrewDir(s.plan.project, s.plan.crew), crewStopWait); err != nil {
		return crewStarted{}, &noPlaceError{err}
	}
	return runner.start(ctx, s)
}

// captureProfile records the launch an agent is about to run under. A runner
// calls it last before it starts the agent, so a start that never got there
// leaves no profile.
func (s crewStart) captureProfile(ctx context.Context, w *store.Workspace, deps Deps) error {
	if err := captureCrewHarnessProfile(ctx, w, deps, s.plan, s.launch, deps.now()); err != nil {
		return fmt.Errorf("capture crew harness profile: %w", err)
	}
	return nil
}
