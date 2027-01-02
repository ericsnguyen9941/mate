package spawn

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/outbox"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A Mate (CON-78) runs `mate mate-agent host <project>`, a background process
// of its own (CON-225, hostproc.go), not the harness's TUI. Everything up to
// the launch is common to every start: the manual, the settings and hooks,
// the launch argv. The host is handed that launch and runs it once per
// message (internal/matehost).

// HostStopWait is how long a stop lets a headless Mate finish its turn.
const HostStopWait = 2 * time.Minute

// startHost starts the host as a process of its own, waits until it
// answers on its socket, and records mate.meta: the host's pid and socket
// (CON-225). A failure after the process started ends it and leaves no meta.
func startHost(ctx context.Context, w *store.Workspace, deps Deps, project string, profile harness.Profile, mateDir string, decision resumeDecision, prep harness.Prepared, servers []harness.MCPServer) (StartResult, error) {
	agent, err := agentName(AgentNamePrefix, project)
	if err != nil {
		return StartResult{}, err
	}
	hostLaunch, launch, err := buildHostLaunch(ctx, w, deps, project, profile, mateDir, decision, prep, servers, agent)
	if err != nil {
		return StartResult{}, err
	}
	if err := matehost.WriteLaunch(mateDir, hostLaunch); err != nil {
		return StartResult{}, err
	}
	binary, err := deps.binary()
	if err != nil {
		return StartResult{}, err
	}
	env, err := mateEnv(deps.Harnesses, project, w.Session())
	if err != nil {
		return StartResult{}, err
	}
	launchedAt := deps.now()
	pid, exited, err := deps.hosts().StartHost(HostSpec{
		Argv: HostArgv(binary, w.Root(), project),
		Dir:  mateDir,
		Env:  hostEnv(os.Environ(), env),
		Log:  matehost.LogPath(mateDir),
	})
	if err != nil {
		return StartResult{}, err
	}
	res, err := waitAndRecordHost(ctx, w, deps, project, profile.Kind(), mateDir, decision, agent, pid, exited, hostLaunch.SessionID, launchedAt, launch)
	if err != nil {
		compensateHost(ctx, w, deps, project, pid)
		return StartResult{}, err
	}
	return res, nil
}

// HostArgv is the command a headless Mate's host runs as.
func HostArgv(binary, root, project string) []string {
	return []string{binary, "mate-agent", "host", project, "--workspace", root, "--no-repl"}
}

func waitAndRecordHost(ctx context.Context, w *store.Workspace, deps Deps, project string, kind harness.Kind, mateDir string, decision resumeDecision, agent string, pid int, exited <-chan struct{}, sessionID string, launchedAt time.Time, launch harness.LaunchSpec) (StartResult, error) {
	if err := waitHostUp(ctx, deps, mateDir, pid, exited); err != nil {
		return StartResult{}, err
	}
	return recordHeadless(w, deps, project, kind, mateDir, decision, agent, pid, sessionID, launchedAt, launch)
}

// compensateHost undoes a host start that failed after the process was
// started: the host is ended and mate.meta removed. Its own failures are
// swallowed: the caller must see why the start was refused.
func compensateHost(ctx context.Context, w *store.Workspace, deps Deps, project string, pid int) {
	ctx, cancel := cleanupContext(ctx)
	defer cancel()
	_, _ = endHost(ctx, w, deps, project, pid, pingHost(ctx, w.MateDir(project)) == nil)
	_ = os.Remove(w.MateMeta(project))
}

// buildHostLaunch is the launch the host of agent runs each message with:
// the argv a pane launch of the harness would use, and its session id.
func buildHostLaunch(ctx context.Context, w *store.Workspace, deps Deps, project string, profile harness.Profile, mateDir string, decision resumeDecision, prep harness.Prepared, servers []harness.MCPServer, agent string) (matehost.Launch, harness.LaunchSpec, error) {
	env, err := mateEnv(deps.Harnesses, project, w.Session())
	if err != nil {
		return matehost.Launch{}, harness.LaunchSpec{}, err
	}
	cfg, err := w.LoadProject(project)
	if err != nil {
		return matehost.Launch{}, harness.LaunchSpec{}, err
	}
	launch, err := buildLaunchSpec(ctx, profile, project, mateDir, decision, prep, servers, env, deps.Harnesses.EnvKeys(), cfg.Mate)
	if err != nil {
		return matehost.Launch{}, harness.LaunchSpec{}, err
	}
	turns, ok := profile.(harness.HeadlessTurns)
	if !ok {
		return matehost.Launch{}, harness.LaunchSpec{}, errUsage(fmt.Sprintf("the %s harness cannot run a headless Mate", profile.Kind()))
	}
	sessionID := turns.LaunchSessionID(launch.Args())
	if sessionID == "" {
		sessionID = prep.SessionID
	}
	hostLaunch := matehost.Launch{
		Project:   project,
		Agent:     agent,
		Harness:   string(profile.Kind()),
		Program:   launch.Kind(),
		Args:      launch.Args(),
		Dir:       mateDir,
		UnsetEnv:  launch.UnsetEnv(),
		SessionID: sessionID,
	}
	for _, v := range launch.Env() {
		hostLaunch.Env = append(hostLaunch.Env, v.Key+"="+v.Value)
	}
	return hostLaunch, launch, nil
}

// ErrNoReload is a Mate ReloadMate cannot give a fresh session in place: no
// host runs it, or its host does not answer, or is too old to know the op.
// The caller stops and starts it instead.
var ErrNoReload = errors.New("the Mate cannot change session in place")

// ReloadMate gives a live Mate a fresh harness session without stopping its
// host (context refresh, CON-133): the directory is rendered again and a
// fresh launch prepared, as a fresh StartMate would, and the host switches to
// it between turns. The host, its pid and every REPL connected to it stay as
// they were.
//
// A *matehost.BusyError means a turn runs or waits: nothing changed.
// ErrNoReload means the caller must stop and start the Mate instead.
func ReloadMate(ctx context.Context, w *store.Workspace, deps Deps, project string) (StartResult, error) {
	return reloadMate(ctx, w, deps, project, StartRequest{Fresh: true})
}

// MateOutdated reports whether the Mate meta records runs a launch that
// another mate prepared.
func MateOutdated(deps Deps, meta map[string]string) bool {
	return deps.Version != "" && store.MateHosted(meta) && meta[MetaVersion] != deps.Version
}

// RenewMate is ReloadMate in the conversation the Mate is in: its host takes
// the launch this mate prepares - tools, settings, manual - and goes on from
// there. A conversation the harness no longer has begins anew, as on a start.
func RenewMate(ctx context.Context, w *store.Workspace, deps Deps, project string) (StartResult, error) {
	return reloadMate(ctx, w, deps, project, StartRequest{Resume: true})
}

// SlimMate is the prompt the Mate that meta records needs before it can work
// with what its launch says (harness.SessionSlimmer), or "".
func SlimMate(w *store.Workspace, deps Deps, project string, meta map[string]string) string {
	profile, err := deps.Harnesses.Lookup(harness.Kind(meta[MetaHarness]))
	if err != nil {
		return ""
	}
	slimmer, ok := profile.Capabilities().Session.Impl.(harness.SessionSlimmer)
	if !ok {
		return ""
	}
	return slimmer.Slim(w.MateDir(project), meta[MetaSessionID])
}

func reloadMate(ctx context.Context, w *store.Workspace, deps Deps, project string, req StartRequest) (StartResult, error) {
	if w == nil {
		return StartResult{}, errUsage("spawn: a workspace is required")
	}
	if err := store.ValidateProjectName(project); err != nil {
		return StartResult{}, err
	}
	meta, err := w.ReadMateMeta(project)
	if err != nil {
		return StartResult{}, err
	}
	if !store.MateHosted(meta) {
		return StartResult{}, ErrNoReload
	}
	mateDir := w.MateDir(project)
	client := matehost.Dial(mateDir)
	if err := client.Ping(ctx); err != nil {
		return StartResult{}, fmt.Errorf("%w: the host does not answer (%v)", ErrNoReload, err)
	}
	kind, err := deps.Harnesses.Parse(meta[MetaHarness])
	if err != nil {
		return StartResult{}, err
	}
	profile, err := deps.Harnesses.Lookup(kind)
	if err != nil {
		return StartResult{}, err
	}
	if _, ok := profile.(harness.HeadlessTurns); !ok {
		return StartResult{}, ErrNoReload
	}
	cfg, err := w.LoadProject(project)
	if err != nil {
		return StartResult{}, err
	}
	plugins, err := resolveMatePlugins(w, project)
	if err != nil {
		return StartResult{}, err
	}
	if err := prepareMateDir(w, deps, project, cfg, profile, mateDir, plugins.skills); err != nil {
		return StartResult{}, err
	}
	decision := checkResume(profile, decideResume(meta, kind, req))
	prep, err := prepareMateLaunch(ctx, w, deps, profile, mateDir, decision, plugins.servers)
	if err != nil {
		return StartResult{}, err
	}
	hostLaunch, launch, err := buildHostLaunch(ctx, w, deps, project, profile, mateDir, decision, prep, plugins.servers, meta[MetaAgent])
	if err != nil {
		return StartResult{}, err
	}
	launchedAt := deps.now()
	if err := client.Reload(ctx, hostLaunch); err != nil {
		var busy *matehost.BusyError
		if errors.As(err, &busy) {
			return StartResult{}, err
		}
		return StartResult{}, fmt.Errorf("%w: %v", ErrNoReload, err)
	}
	// After the host switched: a host started again later reads its
	// session from here (adoptInterruptedHost too).
	if err := matehost.WriteLaunch(mateDir, hostLaunch); err != nil {
		return StartResult{}, err
	}
	return recordHeadless(w, deps, project, kind, mateDir, decision, meta[MetaAgent], hostPID(meta), hostLaunch.SessionID, launchedAt, launch)
}

// recordHeadless writes mate.meta for a Mate whose host runs as pid, 0 for a
// host that gave none.
func recordHeadless(w *store.Workspace, deps Deps, project string, kind harness.Kind, mateDir string, decision resumeDecision, agent string, pid int, sessionID string, launchedAt time.Time, launch harness.LaunchSpec) (StartResult, error) {
	startedAt := deps.now()
	meta := map[string]string{
		MetaHarness:    string(kind),
		MetaAgent:      agent,
		MetaSession:    w.Session(),
		MetaSessionID:  sessionID,
		MetaStartedAt:  startedAt.Format(time.RFC3339),
		MetaLaunchedAt: launchedAt.Format(time.RFC3339),
		MetaMode:       ModeHeadless,
		MetaSocket:     matehost.SocketPath(mateDir),
	}
	if pid > 0 {
		meta[MetaPID] = strconv.Itoa(pid)
	}
	if deps.Version != "" {
		meta[MetaVersion] = deps.Version
	}
	if launch.Model() != "" {
		meta[MetaModel] = launch.Model()
	}
	if launch.Effort() != "" {
		meta[MetaEffort] = string(launch.Effort())
	}
	res := StartResult{
		Project: project, Harness: kind, Agent: agent, Session: w.Session(), PID: pid, SessionID: sessionID,
		StartedAt: startedAt, MateDir: mateDir, ResumeNote: decision.Note,
	}
	if decision.Resume {
		meta[MetaResumed] = "true"
		meta[MetaResumedFrom] = decision.SessionID
		res.Resumed, res.ResumedFrom = true, decision.SessionID
	}
	if err := w.WriteMateMeta(project, meta); err != nil {
		return StartResult{}, err
	}
	return res, nil
}

// HostClient is the host of project's Mate, if mate.meta records one.
func HostClient(w *store.Workspace, project string) (matehost.Client, bool) {
	if !w.MateHeadless(project) {
		return matehost.Client{}, false
	}
	return matehost.Dial(w.MateDir(project)), true
}

// MateHost is HostClient, or why no Mate of project can be reached.
func MateHost(w *store.Workspace, project string) (matehost.Client, error) {
	if _, err := outbox.Running(w, project); err != nil {
		return matehost.Client{}, err
	}
	return matehost.Dial(w.MateDir(project)), nil
}

// adoptInterruptedHost records a host left running in the Mate directory by
// a start that was interrupted before it wrote mate.meta, and still answering
// on its socket, instead of starting one again (its host lock would refuse a
// second one). ok is false when no host answers.
func adoptInterruptedHost(ctx context.Context, w *store.Workspace, deps Deps, project string, kind harness.Kind, mateDir string) (StartResult, bool, error) {
	client := matehost.Dial(mateDir)
	client.Timeout = hostPingTimeout
	st, err := client.State(ctx)
	if err != nil {
		return StartResult{}, false, nil
	}
	l, err := matehost.ReadLaunch(mateDir)
	if err != nil {
		return StartResult{}, false, err
	}
	// The host runs the harness its launch names, whatever this start
	// asked for.
	if launched, err := deps.Harnesses.Parse(l.Harness); err == nil {
		kind = launched
	}
	agent := l.Agent
	if agent == "" {
		if agent, err = agentName(AgentNamePrefix, project); err != nil {
			return StartResult{}, false, err
		}
	}
	// A host of an older binary gives no pid: it is adopted all the same,
	// and its stop op is then the only way to end it.
	decision := resumeDecision{Note: fmt.Sprintf(
		"adopted the headless host (pid %d), left running by a start that was interrupted before it finished", st.PID)}
	res, err := recordHeadless(w, deps, project, kind, mateDir, decision, agent, st.PID, l.SessionID, deps.now(), harness.LaunchSpec{})
	res.Adopted = err == nil
	return res, true, err
}
