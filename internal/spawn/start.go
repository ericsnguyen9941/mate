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

	"github.com/nguyenngocanh94/mate/internal/config"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/mateassets"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// ErrMateRunning is returned by StartMate when the recorded Mate still runs.
var ErrMateRunning = errors.New("mate is already running")

func errUsage(msg string) error { return observability.NewError(observability.CodeUsage, msg) }

// StartRequest is one start of a Mate: `mate mate-agent start`, a press in a UI,
// or a restart mate makes on its own.
type StartRequest struct {
	// Project is the registered project whose Mate is started.
	Project string
	// Harness is the harness kind to launch. Empty means the workspace
	// default for a Mate (Claude Code).
	Harness harness.Kind
	// Resume asks StartMate to resume the harness session recorded in
	// `mate.meta` (task 10) when one is there. The CLI defaults this true;
	// it only matters when Fresh is false, and only takes effect when
	// `mate.meta`'s session_id was recorded under the same harness this
	// start is launching.
	Resume bool
	// Fresh forces a brand new harness session even when `mate.meta`
	// carries one to resume: `mate mate-agent start --fresh`.
	Fresh bool
}

// StartResult is what a successful start recorded. Every field but StaleMeta,
// Adopted, MateDir, the notes and TUIScript is also a line of
// `mate/mate.meta`.
type StartResult struct {
	Project string
	Harness harness.Kind
	Agent   string
	// Session is the workspace's session name, which rides in the Mate's
	// environment for the Crews it spawns.
	Session   string
	SessionID string
	StartedAt time.Time
	MateDir   string
	StaleMeta bool
	// Resumed is true when this start resumed the harness session recorded
	// in `mate.meta` (task 10) instead of minting a fresh one.
	Resumed bool
	// ResumedFrom is the session id resumed from. Empty unless Resumed.
	ResumedFrom string
	// ResumeNote explains why a resume that was requested did not happen
	// (harness mismatch, or a session the harness no longer has), so this
	// start went fresh instead. Empty when nothing needed saying.
	ResumeNote string
	// Adopted reports that nothing was launched: an interrupted start had
	// left this Mate running without a mate.meta, and this start recorded it.
	Adopted bool
	// PID is the host's pid (CON-225); 0 for a host that gave none.
	PID int
	// ModeNote says that project.yaml or the last run asked for a pane,
	// which no Mate runs in any more. Empty when nothing needed saying.
	ModeNote string
	// TUIScript is the script that opens the Mate's session in the
	// harness's own TUI from any terminal (CON-227); TUINote says why there
	// is none. The Mate runs either way.
	TUIScript string
	TUINote   string
}

// Place is where the started Mate runs, for a one-line result.
func (r StartResult) Place() string {
	if r.PID > 0 {
		return fmt.Sprintf("headless, host pid %d", r.PID)
	}
	return "headless"
}

// StartMate starts the Mate of one project: it refreshes the Mate's
// directory, starts the Mate's host as a process of its own (startHost,
// CON-225), and records `mate.meta`. The host then runs the harness once per
// message (internal/matehost).
//
// A failure after the host was started ends it and leaves no `mate.meta`. The
// only state a successful start depends on is what the host's socket reports,
// never the previous meta.
func StartMate(ctx context.Context, w *store.Workspace, deps Deps, req StartRequest) (StartResult, error) {
	if w == nil {
		return StartResult{}, errUsage("spawn: a workspace is required")
	}
	project := req.Project
	if err := store.ValidateProjectName(project); err != nil {
		return StartResult{}, err
	}
	if _, ok := w.Project(project); !ok {
		return StartResult{}, fmt.Errorf("%w: %s", store.ErrNoProject, project)
	}
	cfg, err := w.LoadProject(project)
	if err != nil {
		return StartResult{}, err
	}
	kind := req.Harness
	if kind == "" {
		kind, err = deps.defaultHarness(w.Defaults().MateHarness, harness.RoleMate)
		if err != nil {
			return StartResult{}, err
		}
	}
	profile, err := deps.Harnesses.Lookup(kind)
	if err != nil {
		return StartResult{}, err
	}
	// A Mate's memory and inbox rest on its hooks; a harness without them
	// can run a Crew, never a Mate (plan section 3.7).
	if hooks := profile.Capabilities().Hooks; !hooks.Verified() {
		return StartResult{}, observability.NewError(observability.CodeUsage, fmt.Sprintf(
			"the %s harness cannot run a Mate: it declares no verified Hooks capability (%s); it can still run a Crew",
			kind, capReason(hooks.Status, hooks.Reason)))
	}
	if _, ok := profile.(harness.HeadlessTurns); !ok {
		return StartResult{}, observability.NewError(observability.CodeUsage, fmt.Sprintf(
			"the %s harness cannot run a Mate: a Mate runs only on a harness with headless turns; it can still run a Crew", kind))
	}

	// 1. The recorded Mate, re-checked. The meta alone is never trusted: a
	// stale one is reported and overwritten.
	priorMeta, err := w.ReadMateMeta(project)
	if err != nil {
		return StartResult{}, err
	}
	modeNote, err := paneModeNote(cfg.Mate, priorMeta)
	if err != nil {
		return StartResult{}, err
	}
	staleMeta, err := refuseIfLive(ctx, w, deps, project, priorMeta, req.Fresh)
	if err != nil {
		return StartResult{}, err
	}

	// 1b. Task 10: whether this start can resume the harness session
	// `mate.meta` still carries from before the last stop.
	if staleMeta && strings.TrimSpace(priorMeta[MetaSessionID]) == "" {
		// A Mate that died without `mate mate-agent stop` never had a session named
		// after launch recorded; what the harness wrote on disk can still
		// say which one it was.
		prior, _ := deps.Harnesses.Parse(priorMeta[MetaHarness])
		if id := sessionAtStop(deps, prior, w.MateDir(project), priorMeta, ""); id != "" {
			priorMeta[MetaSessionID] = id
		}
	}
	decision := checkResume(profile, decideResume(priorMeta, kind, req))

	// 2. The Mate's directory: the manual, rendered again on every start,
	// the skills of its plugins, and the files the harness launches with.
	plugins, err := resolveMatePlugins(w, project)
	if err != nil {
		return StartResult{}, err
	}
	mateDir := w.MateDir(project)
	if err := prepareMateDir(w, deps, project, cfg, profile, mateDir, plugins.skills); err != nil {
		return StartResult{}, err
	}
	prep, err := prepareMateLaunch(ctx, w, deps, profile, mateDir, decision, plugins.servers)
	if err != nil {
		return StartResult{}, err
	}

	// 3. A start interrupted after the host came up (the console quit
	// mid-start) leaves it running with no mate.meta: it is adopted, not
	// started a second time, which its host lock would refuse.
	var result StartResult
	adopted := false
	if strings.TrimSpace(priorMeta[MetaAgent]) == "" {
		if result, adopted, err = adoptInterruptedHost(ctx, w, deps, project, kind, mateDir); err != nil {
			return StartResult{}, err
		}
	}
	if !adopted {
		if result, err = startHost(ctx, w, deps, project, profile, mateDir, decision, prep, plugins.servers); err != nil {
			return StartResult{}, err
		}
	}
	result.StaleMeta, result.ModeNote = staleMeta, modeNote
	result.TUIScript, result.TUINote = writeTUIScript(w, deps, project, mateDir)
	return result, nil
}

// oneLineErr flattens an error for a one-line note: a refusal can carry a
// screen's or a log's tail on the lines after the message.
func oneLineErr(err error) string {
	msg, _, _ := strings.Cut(err.Error(), "\n")
	return strings.TrimSpace(msg)
}

// checkResume asks the harness, before anything is launched, whether the
// recorded session can be resumed (harness.SessionIdentity.Resumable). A
// harness with no verified session identity, or a session it says is gone,
// starts fresh with a note saying why (plan section 3.7).
func checkResume(profile harness.Profile, decision resumeDecision) resumeDecision {
	if !decision.Resume {
		return decision
	}
	session := profile.Capabilities().Session
	if !session.Verified() {
		return resumeDecision{Note: fmt.Sprintf("the %s harness declares no verified session identity (%s), so mate.meta's session %s cannot be resumed; starting a fresh session instead",
			profile.Kind(), capReason(session.Status, session.Reason), decision.SessionID)}
	}
	if err := session.Impl.Resumable(decision.SessionID); err != nil {
		var gone *harness.NoSessionError
		if errors.As(err, &gone) {
			return resumeDecision{Note: fmt.Sprintf("mate.meta recorded %s but %s; starting a fresh session instead", gone.Session, gone.Missing)}
		}
		return resumeDecision{Note: fmt.Sprintf("%v; starting a fresh session instead", err)}
	}
	return decision
}

// resumeDecision is what task 10's resume logic concluded before anything is
// started: whether this start resumes a recorded session, and if not, why not
// (so the caller can say so instead of silently going fresh).
type resumeDecision struct {
	Resume    bool
	SessionID string
	Note      string
}

// decideResume applies task 10's rule: resume only when the caller did not
// force Fresh, asked to Resume, `mate.meta` still carries a non-empty
// session_id from a previous stop, and that id was recorded under the same
// harness this start is launching. A harness mismatch is reported, not
// silently overridden - Stop keeps session_id= across a harness switch, so
// meta alone cannot tell a stale id from a live one.
func decideResume(meta map[string]string, kind harness.Kind, req StartRequest) resumeDecision {
	if req.Fresh || !req.Resume {
		return resumeDecision{}
	}
	priorID := strings.TrimSpace(meta[MetaSessionID])
	if priorID == "" {
		return resumeDecision{}
	}
	if priorHarness := meta[MetaHarness]; priorHarness != "" && priorHarness != string(kind) {
		return resumeDecision{Note: fmt.Sprintf(
			"mate.meta recorded harness %q but this start is launching %q; starting a fresh %s session instead of resuming",
			priorHarness, kind, kind,
		)}
	}
	return resumeDecision{Resume: true, SessionID: priorID}
}

// refuseIfLive asks whether the Mate that meta records still runs. It returns
// true when that Mate is gone - a stale record the caller may overwrite - and
// an error when it is not, or when nobody can tell. fresh is a start that
// resumes no session.
func refuseIfLive(ctx context.Context, w *store.Workspace, deps Deps, project string, meta map[string]string, fresh bool) (stale bool, err error) {
	switch {
	case store.MateHosted(meta):
		return refuseIfHostLive(ctx, w, project, meta)
	case store.MateInPane(meta):
		return refuseIfPaneLive(ctx, w, deps, project, fresh)
	}
	return false, nil
}

// refuseIfHostLive is refuseIfLive for a Mate that runs in a host: its socket
// says whether it runs. A host that holds its lock but does not answer is
// refused too: a second one would not get the lock, and a stop is what ends
// the first.
func refuseIfHostLive(ctx context.Context, w *store.Workspace, project string, meta map[string]string) (stale bool, err error) {
	pid := meta[MetaPID]
	if pingHost(ctx, w.MateDir(project)) == nil {
		return false, observability.NewError(observability.CodeAlreadyExists,
			fmt.Sprintf("%v: project %s is served by its headless host (pid %s); stop it first", ErrMateRunning, project, pid)).
			WithDetails(map[string]any{"agent_name": meta[MetaAgent], "pid": pid})
	}
	held, err := hostLockHeld(w, project)
	if err != nil {
		return false, err
	}
	if held {
		return false, observability.NewError(observability.CodeAlreadyExists,
			fmt.Sprintf("%v: the headless host of %s (pid %s) still runs but does not answer on its socket; stop it with mate mate-agent stop %s, then start again", ErrMateRunning, project, pid, project)).
			WithDetails(map[string]any{"agent_name": meta[MetaAgent], "pid": pid})
	}
	return true, nil
}

// prepareMateDir renders the Mate's cwd: the operating manual, the skills
// - its own and its plugins' - where the harness finds them, and the memory
// and backlog files mateassets creates only when missing.
func prepareMateDir(w *store.Workspace, deps Deps, project string, cfg store.ProjectConfig, profile harness.Profile, mateDir string, pluginSkills []mateassets.PluginSkill) error {
	if err := os.MkdirAll(mateDir, 0o755); err != nil {
		return err
	}
	binary, err := deps.binary()
	if err != nil {
		return err
	}
	harnesses, err := mateassets.HarnessesFrom(deps.Harnesses, profile.Kind())
	if err != nil {
		return err
	}
	repos := make([]mateassets.RepoParams, 0, len(cfg.Repos))
	for _, r := range cfg.Repos {
		repos = append(repos, mateassets.RepoParams{Name: r.Name, Path: w.RepoDir(r.Path), DefaultBranch: r.DefaultBranch})
	}
	if err := mateassets.Write(mateDir, mateassets.Params{
		ProjectName:      project,
		WorkspaceRoot:    w.Root(),
		Repos:            repos,
		Harness:          string(profile.Kind()),
		Harnesses:        harnesses,
		SkillsDir:        profile.Info().SkillsDir,
		WorkspaceDoc:     w.WorkspaceDoc(),
		ProjectDoc:       w.ProjectDoc(project),
		WorkspaceCrewDoc: w.WorkspaceCrewDoc(),
		ProjectCrewDoc:   w.ProjectCrewDoc(project),
		MemoryFile:       w.MemoryFile(project),
		BacklogFile:      w.BacklogFile(project),
		MatevBin:         binary,
		MateDir:          mateDir,
		CrewsDir:         w.CrewsDir(project),
		ReviewDecided:    cfg.Review != "",
		ProjectDocSeeded: mateassets.ProjectDocSeeded(w.ProjectDoc(project)),
	}); err != nil {
		return err
	}
	return writePluginSkills(mateDir, profile, pluginSkills)
}

// prepareMateLaunch asks the harness to lay out this start and writes what
// it names: the name it reads the manual under, its settings and hooks. A
// fresh start's session id is minted here, for a harness that names its
// session at launch. servers are the Mate's plugin MCP servers.
func prepareMateLaunch(ctx context.Context, w *store.Workspace, deps Deps, profile harness.Profile, mateDir string, decision resumeDecision, servers []harness.MCPServer) (harness.Prepared, error) {
	binary, err := deps.binary()
	if err != nil {
		return harness.Prepared{}, err
	}
	req := harness.PrepareRequest{
		Role:         harness.RoleMate,
		Cwd:          mateDir,
		StateDir:     mateDir,
		ContextPath:  filepath.Join(mateDir, mateassets.ManualName),
		Binary:       binary,
		NewSessionID: deps.NewSessionID,
		MCPServers:   servers,
	}
	if decision.Resume {
		req.ResumeSessionID = decision.SessionID
	}
	prep, err := profile.Launcher().Prepare(ctx, req)
	if err != nil {
		return harness.Prepared{}, err
	}
	// A Mate's directory is not a git working tree: nothing to exclude.
	if err := writeLaunchFiles(ctx, w, nil, mateDir, prep.Files); err != nil {
		return harness.Prepared{}, err
	}
	return prep, nil
}

// buildLaunchSpec asks the harness's launcher for the argv of the launch it
// prepared, with the same MCP servers it was prepared with. The cwd is the
// Mate directory, which is also where the manual is.
func buildLaunchSpec(ctx context.Context, profile harness.Profile, project, mateDir string, decision resumeDecision, prep harness.Prepared, servers []harness.MCPServer, env []harness.EnvVar, envKeys []string, profiles ...store.MateConfig) (harness.LaunchSpec, error) {
	spec := harness.AgentSpec{
		ID:          AgentNamePrefix + "-" + project,
		Role:        harness.RoleMate,
		Kind:        profile.Kind(),
		Cwd:         mateDir,
		ContextPath: prep.ContextPath,
		Launch:      prep.Launch,
		Env:         launchEnv(env, profile),
		EnvKeys:     envKeys,
		MCPServers:  servers,
	}
	if decision.Resume {
		spec.ResumeSessionID = decision.SessionID
	}
	var err error
	if len(profiles) > 0 {
		spec.Model, err = harness.ParseModel(profiles[0].Model)
		if err != nil {
			return harness.LaunchSpec{}, err
		}
		spec.Effort, err = harness.ParseEffort(profiles[0].Effort)
		if err != nil {
			return harness.LaunchSpec{}, err
		}
	}
	return profile.Launcher().Build(ctx, spec)
}

// ensureProjectWorkspace creates the Herdr workspace for a project, injecting
// the identity environment only on the create: Herdr can apply `--env` when
// the pane is made and never afterwards, so an existing workspace is adopted
// as it is.
func ensureProjectWorkspace(ctx context.Context, deps Deps, session runtime.SessionHandle, project, mateDir string) (runtime.WorkspaceHandle, error) {
	spec := runtime.WorkspaceSpec{Session: session, Label: project, Cwd: mateDir, EnvKeys: deps.Harnesses.EnvKeys()}
	if _, found, err := deps.Runtime.LookupProjectWorkspace(ctx, spec); err != nil {
		return runtime.WorkspaceHandle{}, err
	} else if found {
		return deps.Runtime.EnsureProjectWorkspace(ctx, spec)
	}
	env, err := mateEnv(deps.Harnesses, project, session.Name)
	if err != nil {
		return runtime.WorkspaceHandle{}, err
	}
	for _, v := range env {
		spec.Env = append(spec.Env, runtime.EnvVar{Key: v.Key, Value: v.Value})
	}
	return deps.Runtime.EnsureProjectWorkspace(ctx, spec)
}

// mateEnv is the Mate's environment: its identity, and what each registered
// harness pins for a launch of it the Mate makes itself
// (harness.Launcher.PaneEnv). session is the workspace's session name.
//
// MATE_CALLER is how `mate merge` knows a Mate typed it and applies the
// rule that a Mate merges only reviewed work (docs/mvp.md M19), and MATE_AGENT_ROLE is
// how `mate send` records a line as the Mate's. A harness's pane env is
// pinned whichever harness the Mate runs on, because the Mate's own `mate
// crew spawn` launches Crews of any of them and this process finds their
// records from the same values: a Mate that inherited whatever the process
// that started it had would put its Crews' state somewhere this process
// never looks.
func mateEnv(harnesses harness.Registry, project, session string) ([]harness.EnvVar, error) {
	env := []harness.EnvVar{
		{Key: config.EnvProjectID, Value: project},
		{Key: config.EnvAgentID, Value: AgentNamePrefix + "-" + project},
		{Key: config.EnvAgentRole, Value: string(harness.RoleMate)},
		{Key: config.EnvRuntimeSessionID, Value: session},
		{Key: config.EnvCaller, Value: CallerMate},
	}
	for _, k := range harnesses.Kinds() {
		profile, err := harnesses.Lookup(k)
		if err != nil {
			return nil, err
		}
		pinned, err := profile.Launcher().PaneEnv()
		if err != nil {
			return nil, err
		}
		env = append(env, pinned...)
	}
	return env, nil
}

// launchEnv is env as a launch carries it. The variables the harness
// declares (harness.Info.EnvKeys) are its own to set, and a launch refuses a
// second assignment, so they are left to it; another harness's variables
// ride along, because the agent may launch that harness.
func launchEnv(env []harness.EnvVar, profile harness.Profile) []harness.EnvVar {
	own := profile.Info().EnvKeys
	out := make([]harness.EnvVar, 0, len(env))
	for _, v := range env {
		if !slices.Contains(own, v.Key) {
			out = append(out, v)
		}
	}
	return out
}
