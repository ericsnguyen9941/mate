package spawn

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// crewRunner runs a crew's agent on this machine. It owns where the agent
// runs and nothing else: the worktree, the brief, the harness files and the
// rest of `crews/<id>.meta` belong to spawn, relaunch and stop, which read
// the same whatever the agent runs in.
type crewRunner interface {
	// place are the keys of runnerMetaKeys a start records before it starts
	// anything, none when there is nothing to find an agent by yet.
	place(plan crewPlan) (map[string]string, error)
	// start runs the agent and gives it its prompt. On an error it has
	// ended whatever it started. An error before there was anywhere to run
	// the agent is a noPlaceError.
	start(ctx context.Context, s crewStart) (crewStarted, error)
	// stop ends the agent meta records, and proves it is gone. An agent
	// that is not there is not an error.
	stop(ctx context.Context, project, crew string, meta map[string]string) (crewStopped, error)
	// live asks whether the agent meta records runs.
	live(ctx context.Context, project, crew string, meta map[string]string) (bool, error)
}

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
	settled    Settlement
	// omitted names what of the launch a direct crew runs without
	// (harness.DirectLaunch.Omitted).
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
// runs. A relaunch drops them all before it records the new agent's: the
// two may run in different places, and a key left from the old one would
// name something that is gone.
var runnerMetaKeys = []string{store.MetaCrewRunner, MetaAgent, MetaPane, MetaTab, MetaWorkspace, MetaSession, store.MetaCrewPID, store.MetaCrewSocket}

// startMetaKeys are the keys a start of a crew writes.
var startMetaKeys = append([]string{MetaSessionID, MetaTranscript, MetaSessions, MetaSessionStatusOffset, MetaStartedAt, MetaLaunchedAt, MetaResumed, MetaResumedFrom,
	MetaState, MetaStoppedAt, MetaTeardown, MetaFailedReason}, runnerMetaKeys...)

// writeStartMeta puts next's startMetaKeys into the crew's meta as it is now.
// A direct crew is recorded before and after a start that may take a minute,
// and others write to its meta meanwhile (the pull request watcher).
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

// runner is what runs the agent meta records.
func (h thisMachine) runner(meta map[string]string) crewRunner {
	if store.CrewDirect(meta) {
		return hostRunner{w: h.w, deps: h.deps}
	}
	return herdrRunner{w: h.w, deps: h.deps}
}

// checkNodeHarness refuses, for a crew on a node, a harness that cannot run
// without a terminal: a crew there gets none.
func checkNodeHarness(kind harness.Kind, profile harness.Profile) error {
	direct := profile.Capabilities().Direct
	if direct.Verified() {
		return nil
	}
	return observability.NewError(observability.CodeUsage, fmt.Sprintf(
		"a crew on a node runs without a terminal, which the %s harness cannot (%s)", kind, direct.Reason))
}

// newRunner is what will run launch, the agent of plan, or a refusal made
// before anything is touched: a relaunch asks it while the old agent still
// lives. A crew that cannot have the runner it is to have (plan.runner) gets
// a Herdr pane, and note says why; one on a node is refused.
func (h thisMachine) newRunner(plan crewPlan, launch harness.LaunchSpec) (runner crewRunner, note string, err error) {
	if h.w.NodeOf() != "" {
		if err := checkNodeHarness(plan.kind, plan.profile); err != nil {
			return nil, "", err
		}
	}
	switch plan.runner {
	case "", store.CrewRunnerHerdr:
	case store.CrewRunnerDirect:
		direct := plan.profile.Capabilities().Direct
		if direct.Verified() {
			runner, err := h.directRunner(plan, launch, direct.Impl)
			return runner, "", err
		}
		note = fmt.Sprintf("runs in a Herdr pane: the %s harness cannot run a crew without a terminal (%s)", plan.kind, direct.Reason)
	default:
		note = fmt.Sprintf("runs in a Herdr pane: crew_runner is %q, which is neither %s nor %s", plan.runner, store.CrewRunnerHerdr, store.CrewRunnerDirect)
	}
	if _, err := h.deps.sessionSpec(h.w); err != nil {
		return nil, "", err
	}
	return herdrRunner{w: h.w, deps: h.deps}, note, nil
}

// startCrewAgent starts the agent. Whatever runs it, a host that a start
// which died left behind is ended first: two agents must not share a
// worktree.
func startCrewAgent(ctx context.Context, w *store.Workspace, runner crewRunner, s crewStart) (crewStarted, error) {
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

// herdrRunner runs a crew's agent as the harness's own TUI in a Herdr pane:
// a tab labelled crew-<id> in the project's Herdr workspace.
type herdrRunner struct {
	w    *store.Workspace
	deps Deps
}

// place implements crewRunner: a pane has no name before Herdr opened it.
func (herdrRunner) place(crewPlan) (map[string]string, error) { return nil, nil }

// start implements crewRunner.
func (r herdrRunner) start(ctx context.Context, s crewStart) (crewStarted, error) {
	pane, err := r.openTab(ctx, s.plan)
	if err != nil {
		return crewStarted{}, &noPlaceError{err}
	}
	started, err := pane.launch(ctx, s)
	if err != nil {
		pane.undo(ctx)
		return crewStarted{}, err
	}
	started.undo = pane.undo
	return started, nil
}

// openTab opens the crew's tab: cwd the worktree, environment the crew's
// identity. EnsureSession starts a server that a machine restart left gone.
func (r herdrRunner) openTab(ctx context.Context, plan crewPlan) (*crewPane, error) {
	spec, err := r.deps.sessionSpec(r.w)
	if err != nil {
		return nil, err
	}
	session, err := r.deps.Runtime.EnsureSession(ctx, spec)
	if err != nil {
		return nil, err
	}
	mateDir := r.w.MateDir(plan.project)
	if err := os.MkdirAll(mateDir, 0o755); err != nil {
		return nil, err
	}
	workspace, err := ensureProjectWorkspace(ctx, r.deps, session, plan.project, mateDir)
	if err != nil {
		return nil, err
	}
	tab, err := r.deps.Runtime.CreateAgentTab(ctx, runtime.TabSpec{
		Workspace: workspace,
		Label:     CrewTabLabelPrefix + plan.crew,
		Cwd:       plan.worktree,
		Env:       crewPaneEnv(plan, session, r.w.CrewStatus(plan.project, plan.crew)),
	})
	if err != nil {
		return nil, err
	}
	return &crewPane{w: r.w, deps: r.deps, session: session, tab: tab}, nil
}

// crewPane is a tab opened for a crew and what runs in it so far, so a
// failure can undo it in reverse order.
type crewPane struct {
	w            *store.Workspace
	deps         Deps
	session      runtime.SessionHandle
	tab          runtime.TabHandle
	agentName    string
	startedAgent bool
}

// launch is everything after the tab exists that a failure has to undo: the
// agent, its startup screen, readiness and the prompt.
func (p *crewPane) launch(ctx context.Context, s crewStart) (crewStarted, error) {
	deps, session := p.deps, p.session
	reservation, err := runtime.AllocateAgentName(deps.Names, session.Name, CrewAgentNamePrefix, s.plan.crew, runtime.FailOnCollision)
	if err != nil {
		return crewStarted{}, err
	}
	p.agentName = reservation.Name()
	spec, err := runtime.NewAgentStartSpec(p.tab, reservation, s.launch, deps.startTimeout())
	if err != nil {
		return crewStarted{}, err
	}
	if err := s.captureProfile(ctx, p.w, deps); err != nil {
		return crewStarted{}, err
	}
	launchedAt := deps.now()
	handle, err := deps.Runtime.StartAgent(ctx, spec)
	if err != nil {
		return crewStarted{}, err
	}
	p.startedAgent = true
	settled, err := settleStartupPrompt(ctx, deps.Runtime, handle, s.plan.profile, deps.observer(), deps.startupPromptTimeout(), deps.sleep())
	if err != nil {
		return crewStarted{}, err
	}
	observed, err := deps.Runtime.WaitAgent(ctx, handle, runtime.DefaultWait(deps.readinessTimeout()))
	if err != nil {
		return crewStarted{}, err
	}
	if readiness := runtime.ClassifyObservation(observed); readiness.Kind == runtime.ReadinessFailed {
		return crewStarted{}, readiness.Err
	}
	// The brief is delivered as a pointer, not as a paste: a multi-line
	// document typed into a TUI composer is fragile (a blank line submits,
	// a leading slash opens a command popup), and the file is already on
	// disk where the harness can read it whole.
	delivered, warning, tail, err := deliverPrompt(ctx, deps, handle, s.prompt, s.plan.profile)
	if err != nil {
		return crewStarted{}, err
	}
	return crewStarted{
		meta: map[string]string{
			MetaAgent:     handle.Name,
			MetaPane:      p.tab.PaneID,
			MetaTab:       p.tab.TabID,
			MetaWorkspace: p.tab.WorkspaceID,
			MetaSession:   session.Name,
		},
		sessionID:  s.prep.SessionID,
		launchedAt: launchedAt,
		settled:    settled,
		delivered:  delivered,
		warning:    warning,
		tail:       tail,
	}, nil
}

// undo ends the agent and closes the tab. Best effort: the caller already
// has the error it reports. A tab left behind is closed by the next
// relaunch, which removes the recorded tab before it opens its own.
func (p *crewPane) undo(ctx context.Context) {
	ctx, cancel := cleanupContext(ctx)
	defer cancel()
	if p.startedAgent && p.agentName != "" {
		handle := runtime.AgentHandle{Session: p.session, Name: p.agentName, Tab: p.tab}
		_ = p.deps.Runtime.StopAgent(ctx, handle, runtime.StopForce)
	}
	_ = p.deps.Runtime.RemoveTab(ctx, p.tab)
	if p.agentName != "" && p.session.Name != "" {
		p.deps.Names.Release(p.session.Name, p.agentName)
	}
}

// deliverPrompt sends a one-line prompt and then checks the pane left idle.
// A pane that stayed idle is reported as a warning with its screen tail, not
// as a failure: the crew, its worktree and its meta are all real, and the
// line can be re-sent.
func deliverPrompt(ctx context.Context, deps Deps, handle runtime.AgentHandle, prompt string, profile harness.Profile) (delivered bool, warning, tail string, err error) {
	if err := deps.Runtime.PromptAgent(ctx, handle, prompt); err != nil {
		return false, "", "", err
	}
	observed, waitErr := deps.Runtime.WaitAgent(ctx, handle, runtime.WaitCondition{
		Until:   []runtime.AgentStatus{runtime.AgentWorking, runtime.AgentDone},
		Timeout: deps.briefDeliveryTimeout(),
	})
	if waitErr == nil {
		return true, "", "", nil
	}
	screen, readErr := deps.Runtime.ReadAgent(ctx, handle, profile.Screen().ReadSource(), startupScreenLines)
	if readErr != nil {
		screen = "(pane not readable: " + readErr.Error() + ")"
	}
	tail = harness.StartupScreenTail(screen, startupErrorTailLines)
	warning = fmt.Sprintf("brief may not have been delivered: after prompting %s the %s pane was still %s after %s",
		handle.Name, profile.Kind(), observed.Status, deps.briefDeliveryTimeout().Round(time.Millisecond))
	return false, warning, tail, nil
}

// stop implements crewRunner: it ends whatever Herdr still has for the crew
// and closes its tab, so the label is free for a new one. A session that is
// not running, or an agent Herdr does not know, is not an error: that is
// what a crash leaves behind.
func (r herdrRunner) stop(ctx context.Context, project, crew string, meta map[string]string) (crewStopped, error) {
	deps := r.deps
	session, running, err := r.session(ctx)
	if err != nil {
		return crewStopped{}, err
	}
	if !running {
		return crewStopped{}, nil
	}
	tab := runtime.TabHandle{
		Session:     session,
		WorkspaceID: meta[MetaWorkspace],
		TabID:       meta[MetaTab],
		PaneID:      meta[MetaPane],
		Label:       CrewTabLabelPrefix + crew,
	}
	name := meta[MetaAgent]
	if name == "" {
		// No recorded agent, but a tab may still be there from a partial
		// record. Closing it keeps the label free for the new one.
		if err := deps.Runtime.RemoveTab(ctx, tab); err != nil && !runtime.IsTabGone(err) {
			return crewStopped{}, err
		}
		return crewStopped{}, nil
	}
	kind, _ := deps.Harnesses.Parse(meta[MetaHarness])
	handle := runtime.AgentHandle{Session: session, Name: name, RawID: crew, Kind: kind, Tab: tab}
	var out crewStopped
	if out.live, err = agentLive(ctx, deps, handle); err != nil {
		return crewStopped{}, err
	}
	if out.live {
		if out.forced, err = stopLiveAgent(ctx, deps, handle, false, ""); err != nil {
			return crewStopped{}, err
		}
	}
	if err := confirmGone(ctx, deps, handle); err != nil {
		return crewStopped{}, err
	}
	out.confirmed = true
	deps.Names.Release(session.Name, handle.Name)
	if tab.PaneID != "" || tab.TabID != "" {
		if err := deps.Runtime.RemoveTab(ctx, tab); err != nil && !runtime.IsTabGone(err) {
			return crewStopped{}, err
		}
	}
	return out, nil
}

// live implements crewRunner by asking Herdr about the recorded name.
func (r herdrRunner) live(ctx context.Context, project, crew string, meta map[string]string) (bool, error) {
	session, running, err := r.session(ctx)
	if err != nil || !running {
		return false, err
	}
	return agentLive(ctx, r.deps, runtime.AgentHandle{Session: session, Name: meta[MetaAgent]})
}

// session is the workspace's Herdr session, and whether it is running. It
// never starts one.
func (r herdrRunner) session(ctx context.Context) (runtime.SessionHandle, bool, error) {
	spec, err := r.deps.sessionSpec(r.w)
	if err != nil {
		return runtime.SessionHandle{}, false, err
	}
	return r.deps.Runtime.LookupSession(ctx, spec)
}
