package spawn

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nguyenngocanh94/mate/internal/config"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A direct crew (store.CrewDirect) has no terminal and nothing in Herdr: its
// agent runs on the pipes of `mate crew host`, a background process of the
// crew's own (internal/crewhost). The host's socket says whether it is
// alive, and only crewhost.End proves that no agent runs: every start goes
// through it first (startCrewAgent).

// DefaultCrewHostTimeout is how long a start waits for the agent to take its
// first message. The host reads the captain's login shell before it starts
// the agent, for up to 20 seconds.
const DefaultCrewHostTimeout = 45 * time.Second

// crewStopWait is how long a stop lets a direct crew's agent wind up its
// turn and exit before it is signalled.
const crewStopWait = 10 * time.Second

// hostRunner runs a crew's agent on the pipes of a host of the crew's own.
type hostRunner struct {
	w    *store.Workspace
	deps Deps
	// agent is the harness's data channel, set to start with only.
	agent harness.DirectAgent
}

// directRunner is hostRunner for plan, or a refusal of what its host would
// refuse, asked for while the crew's old agent still lives.
func (h thisMachine) directRunner(plan crewPlan, launch harness.LaunchSpec, agent harness.DirectAgent) (crewRunner, error) {
	if _, err := agent.Direct(harness.DirectSpec{Launch: launch.Args(), Cwd: plan.worktree}); err != nil {
		return nil, err
	}
	if err := crewhost.CheckSocketPath(h.w.CrewDir(plan.project, plan.crew)); err != nil {
		return nil, err
	}
	if _, err := h.deps.binary(); err != nil {
		return nil, err
	}
	return hostRunner{w: h.w, deps: h.deps, agent: agent}, nil
}

// crewPlaceLine is where a started crew runs, for a one-line result.
func crewPlaceLine(pane, pid, node string) string {
	if node != "" {
		return "on node " + node
	}
	if pid != "" {
		return "with no terminal, host pid " + pid
	}
	return "in pane " + pane
}

// Place is where the crew runs: "in pane <id>", for a direct crew "with no
// terminal, host pid <n>", or "on node <name>".
func (r CrewResult) Place() string { return crewPlaceLine(r.Pane, r.PID, r.Node) }

// Place is CrewResult.Place for a relaunched crew.
func (r RelaunchResult) Place() string { return crewPlaceLine(r.Pane, r.PID, r.Node) }

// CrewHostArgv is the command a direct crew's host runs as.
func CrewHostArgv(binary, root, project, crew string) []string {
	return []string{binary, "crew", "host", project, crew, "--workspace", root}
}

// place implements crewRunner. The host can be found by the crew's directory
// alone, so a mate that dies while it waits for the agent leaves a crew that
// stop, relaunch and the core can deal with. The pid comes with the start.
func (r hostRunner) place(plan crewPlan) (map[string]string, error) {
	name, err := runtime.SanitizeAgentName(CrewAgentNamePrefix, plan.crew)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		store.MetaCrewRunner: store.CrewRunnerDirect,
		MetaAgent:            name,
		store.MetaCrewSocket: crewhost.SocketPath(r.w.CrewDir(plan.project, plan.crew)),
	}, nil
}

// start implements crewRunner. The host's cwd is the crew's directory and
// not its worktree: a teardown ends what still runs in there.
func (r hostRunner) start(ctx context.Context, s crewStart) (crewStarted, error) {
	project, crew := s.plan.project, s.plan.crew
	crewDir := r.w.CrewDir(project, crew)
	meta, err := r.place(s.plan)
	if err != nil {
		return crewStarted{}, err
	}
	direct, err := r.agent.Direct(harness.DirectSpec{Launch: s.launch.Args(), Cwd: s.plan.worktree})
	if err != nil {
		return crewStarted{}, err
	}
	binary, err := r.deps.binary()
	if err != nil {
		return crewStarted{}, &noPlaceError{err}
	}
	launch, err := r.launch(s)
	if err != nil {
		return crewStarted{}, &noPlaceError{err}
	}
	if err := crewhost.WriteLaunch(crewDir, launch); err != nil {
		return crewStarted{}, &noPlaceError{err}
	}
	undo := func(ctx context.Context) { _, _ = crewhost.End(ctx, crewDir, crewStopWait) }
	if err := privateHostLog(crewhost.OutputPath(crewDir)); err != nil {
		undo(ctx)
		return crewStarted{}, &noPlaceError{err}
	}
	if err := s.captureProfile(ctx, r.w, r.deps); err != nil {
		undo(ctx)
		return crewStarted{}, err
	}
	launchedAt := r.deps.now()
	pid, exited, err := r.deps.hosts().StartHost(HostSpec{
		Argv: CrewHostArgv(binary, r.w.Root(), project, crew),
		Dir:  crewDir,
		Env:  hostEnv(os.Environ(), nil),
		Log:  crewhost.OutputPath(crewDir),
	})
	if err != nil {
		undo(ctx)
		return crewStarted{}, &noPlaceError{err}
	}
	state, warning, err := r.waitBriefed(ctx, crew, crewDir, launchedAt, pid, exited)
	if err != nil {
		undo(ctx)
		return crewStarted{}, err
	}
	meta[store.MetaCrewPID] = strconv.Itoa(state.PID)
	out := crewStarted{
		meta:       meta,
		sessionID:  state.SessionID,
		launchedAt: launchedAt,
		omitted:    append(direct.Omitted, refusedParts(crewDir, launchedAt)...),
		delivered:  warning == "",
		warning:    warning,
		undo:       undo,
	}
	if out.sessionID == "" {
		out.sessionID = s.prep.SessionID
	}
	if warning != "" {
		out.tail = crewTail(crewDir, launchedAt)
	}
	return out, nil
}

// privateHostLog makes the log a crew's host is started on readable by its
// user alone, like the crew's other host files: the agent's stderr is in it.
// A full one is rotated here, so the start does not make a new one.
func privateHostLog(path string) error {
	if err := rotateHostLog(path, HostLogMax); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(f.Chmod(0o600), f.Close())
}

// launch is what the host runs: the launch a pane would get, with the crew's
// identity and what the harness pins for its panes.
func (r hostRunner) launch(s crewStart) (crewhost.Launch, error) {
	pinned, err := runtime.PaneEnv(s.launch)
	if err != nil {
		return crewhost.Launch{}, err
	}
	l := crewhost.Launch{
		Project:  s.plan.project,
		Crew:     s.plan.crew,
		Harness:  string(s.plan.kind),
		Program:  s.launch.Kind(),
		Args:     s.launch.Args(),
		Dir:      s.plan.worktree,
		UnsetEnv: s.launch.UnsetEnv(),
		Prompt:   s.prompt,

		Conversation: s.conversation,
	}
	for _, v := range append(crewPaneEnv(s.plan, runtime.SessionHandle{}, r.w.CrewStatus(s.plan.project, s.plan.crew)), pinned...) {
		if v.Key != config.EnvRuntimeSessionID { // there is no Herdr session
			l.Env = append(l.Env, v.Key+"="+v.Value)
		}
	}
	return l, nil
}

// waitBriefed waits for the agent of the host just started to take its first
// message. A host that ends first, or an agent that does not open its
// session, is an error. An agent that is only slow is left to run, and
// warning says that nobody saw it take its brief.
func (r hostRunner) waitBriefed(ctx context.Context, crew, crewDir string, launchedAt time.Time, pid int, exited <-chan struct{}) (state crewhost.State, warning string, err error) {
	timeout := r.deps.crewHostTimeout()
	waited, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := crewhost.Dial(crewDir)
	client.Timeout = hostPingTimeout
	answered := false
	for {
		s, err := client.State(waited)
		switch {
		case err != nil || pid > 0 && s.PID != pid:
			// Not there yet, or a host that is on its way out.
		case s.SessionID == "" && s.Refused != "":
			return s, "", observability.NewError(observability.CodeUnknown,
				fmt.Sprintf("the agent of crew %s did not open its session: %s", crew, s.Refused))
		case s.Briefed:
			return s, "", nil
		case s.Unsent > 0 && s.Unsent == len(s.RefusedMessages):
			return s, "the agent refused its brief: " + s.Refused, nil
		default:
			state, answered = s, true
		}
		select {
		case <-exited:
			return state, "", observability.NewError(observability.CodeUnknown, fmt.Sprintf(
				"the host of crew %s ended before its agent took the brief:\n%s", crew, crewTail(crewDir, launchedAt)))
		default:
		}
		if waited.Err() == nil && r.deps.sleep()(waited, 100*time.Millisecond) == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return state, "", err
		}
		if !answered {
			return state, "", &noPlaceError{observability.NewError(observability.CodeUnknown, fmt.Sprintf(
				"the host of crew %s did not answer on its socket within %s; the end of %s:\n%s",
				crew, timeout, crewhost.OutputPath(crewDir), logTail(crewhost.OutputPath(crewDir), 10)))}
		}
		return state, fmt.Sprintf("brief may not have been delivered: the agent of crew %s had not taken it after %s and is still %s",
			crew, timeout, state.Status), nil
	}
}

// tailSince is the end of a direct crew's log from since on: the log of a
// crew's directory goes on when its id is used again.
func tailSince(crewDir string, n int, since time.Time) ([]crewhost.Item, error) {
	items, err := crewhost.Tail(crewDir, n)
	return itemsSince(items, since), err
}

func itemsSince(items []crewhost.Item, since time.Time) []crewhost.Item {
	since = since.Truncate(time.Second) // as the meta keeps it
	return slices.DeleteFunc(items, func(it crewhost.Item) bool { return it.At.Before(since) })
}

// refusedParts is what of its launch the agent refused once it ran, such as
// an effort its model does not offer.
func refusedParts(crewDir string, launchedAt time.Time) []string {
	items, _ := tailSince(crewDir, 50, launchedAt)
	var out []string
	for _, it := range items {
		if it.Kind == string(harness.DirectRefused) && it.ID == "" {
			out = append(out, it.Text)
		}
	}
	return out
}

// CrewHostSession is the harness session a direct crew is in, by its host's
// word: what it answers, else, when meta has none, the last one its log says
// was opened since the launch. What the harness keeps on disk is not asked:
// that may be another conversation of the same directory, or none.
func CrewHostSession(ctx context.Context, w *store.Workspace, project, crew string, meta map[string]string) string {
	crewDir := w.CrewDir(project, crew)
	client := crewhost.Dial(crewDir)
	client.Timeout = hostPingTimeout
	if s, err := client.State(ctx); err == nil && s.SessionID != "" {
		return s.SessionID
	}
	if id := strings.TrimSpace(meta[MetaSessionID]); id != "" {
		return id
	}
	launched, err := time.Parse(time.RFC3339, meta[MetaLaunchedAt])
	if err != nil {
		return ""
	}
	items, _ := tailSince(crewDir, 1000, launched)
	for _, it := range slices.Backward(items) {
		if it.Kind == string(harness.DirectOpened) {
			return it.ID
		}
	}
	return ""
}

// crewHostPID is the host a crew's meta records, in a sentence.
func crewHostPID(meta map[string]string) string {
	if pid := meta[store.MetaCrewPID]; pid != "" {
		return "pid " + pid
	}
	return "start not finished"
}

// KeepCrewSession records what a start of a direct crew did not see: the
// session its agent opened after the wait for it was over, or another than
// the start expected, and the host of a start that died itself. The host
// names the session only while it lives, and its log is read from the end,
// so a crew that dies without this in its meta may not find its conversation
// again.
func KeepCrewSession(ctx context.Context, w *store.Workspace, project, crew string) error {
	ctx, cancel := context.WithTimeout(ctx, hostPingTimeout)
	defer cancel()
	lacks := func() (map[string]string, error) {
		meta, err := w.ReadCrewMeta(project, crew)
		if err != nil || !store.CrewDirect(meta) || !store.CrewRecorded(meta) {
			return nil, err
		}
		s, err := crewhost.Dial(w.CrewDir(project, crew)).State(ctx)
		if err != nil {
			return nil, err
		}
		set := map[string]string{}
		if pid := strconv.Itoa(s.PID); meta[store.MetaCrewPID] == "" {
			set[store.MetaCrewPID] = pid
		} else if meta[store.MetaCrewPID] != pid {
			return nil, nil // the meta is of an earlier start; the next one is about to be
		}
		if s.SessionID != "" && s.SessionID != meta[MetaSessionID] {
			set[MetaSessionID] = s.SessionID
		}
		return set, nil
	}
	if set, err := lacks(); err != nil || len(set) == 0 {
		return err
	}
	unlock, err := w.LockCrewStop(ctx, project, crew)
	if err != nil {
		return err
	}
	defer unlock()
	set, err := lacks()
	if err != nil || len(set) == 0 {
		return err
	}
	return w.UpdateCrewMeta(project, crew, set)
}

// crewTail is what a direct crew's agent and its host last said, for a start
// that went wrong.
func crewTail(crewDir string, since time.Time) string {
	log := crewhost.OutputPath(crewDir)
	out := fmt.Sprintf("the end of %s:\n%s", log, logTail(log, 10))
	if items, err := tailSince(crewDir, 5, since); err == nil && len(items) > 0 {
		out = fmt.Sprintf("the agent's last lines:\n%s\n%s", strings.TrimRight(crewhost.Text(items, 10), "\n"), out)
	}
	return out
}

// stop implements crewRunner.
func (r hostRunner) stop(ctx context.Context, project, crew string, _ map[string]string) (crewStopped, error) {
	ended, err := crewhost.End(ctx, r.w.CrewDir(project, crew), crewStopWait)
	if err != nil {
		return crewStopped{}, err
	}
	return crewStopped{live: ended.Live, forced: ended.Forced, confirmed: true}, nil
}

// live implements crewRunner by asking the host.
func (r hostRunner) live(ctx context.Context, project, crew string, _ map[string]string) (bool, error) {
	alive, asked := crewhost.Alive(ctx, r.w.CrewDir(project, crew))
	if !asked {
		return false, observability.NewError(observability.CodeRuntimeUnavailable,
			fmt.Sprintf("the host of crew %s/%s could not be asked whether it runs", project, crew))
	}
	return alive, nil
}

// untakenLines are the lines a direct crew's agent never took, for whoever
// ends the crew: they go with it.
func untakenLines(w *store.Workspace, project, crew string) []string {
	lines, err := crewhost.Unsent(w.CrewDir(project, crew))
	if err != nil {
		lines = append(lines, "(what its host kept cannot be read: "+oneLineErr(err)+")")
	}
	return lines
}

// haltDirectCrew ends what is left of a direct crew that lost its agent, or
// has none. running is true, and nothing done, when somebody has started it
// meanwhile. The task stays open, so what its host keeps is not dropped; the
// lines are returned for whoever may never start it again.
func haltDirectCrew(ctx context.Context, w *store.Workspace, project, crew string) (untaken []string, running bool, err error) {
	unlock, err := w.LockCrewStop(ctx, project, crew)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return nil, false, err
	}
	if store.CrewRecorded(meta) {
		if running, err = (hostRunner{w: w}).live(ctx, project, crew, meta); running || err != nil {
			return nil, running, err
		}
	}
	if _, err := endDirectCrew(ctx, w, project, crew, meta); err != nil {
		return nil, false, err
	}
	return untakenLines(w, project, crew), false, nil
}

// endDirectCrew ends what runs or is left of an open direct crew and says so
// in its meta. live is true when an agent ran. The caller holds the crew's
// stop lock.
func endDirectCrew(ctx context.Context, w *store.Workspace, project, crew string, meta map[string]string) (live bool, err error) {
	recorded := store.CrewRecorded(meta)
	if recorded {
		meta[MetaSessionID] = CrewHostSession(ctx, w, project, crew, meta)
	}
	ended, err := crewhost.End(ctx, w.CrewDir(project, crew), crewStopWait)
	if err != nil {
		return false, err
	}
	if recorded {
		err = w.WriteCrewMeta(project, crew, haltedCrewMeta(meta))
	}
	return ended.Live, err
}

// holdDirectCrews ends what runs of a project's open direct crews after each
// was stopped once: a relaunch that waited for that stop has started an agent
// since. Their stop locks are held until release, so that one which waits now
// finds the project gone. again are the crews of which an agent ran.
func holdDirectCrews(ctx context.Context, w *store.Workspace, project string) (again []StoppedAgent, release func(), err error) {
	var held []func()
	release = func() {
		for _, unlock := range held {
			unlock()
		}
	}
	// In the order of their ids, so two removals do not wait for each other.
	ids, err := w.CrewIDs(project)
	if err != nil {
		return nil, release, err
	}
	for _, id := range ids {
		failed := func(err error) ([]StoppedAgent, func(), error) {
			return again, release, fmt.Errorf("crew %s: %w", id, err)
		}
		meta, err := w.ReadCrewMeta(project, id)
		if err != nil {
			return failed(err)
		}
		if !store.CrewDirect(meta) || crewstate.State(meta[MetaState]).Closed() {
			continue
		}
		unlock, err := w.LockCrewStop(ctx, project, id)
		if err != nil {
			return failed(err)
		}
		held = append(held, unlock)
		if meta, err = w.ReadCrewMeta(project, id); err != nil {
			return failed(err)
		}
		live, err := endDirectCrew(ctx, w, project, id, meta)
		if err != nil {
			return failed(err)
		}
		if live {
			again = append(again, StoppedAgent{Crew: id, Stop: StopResult{Project: project, Agent: meta[MetaAgent],
				State: meta[MetaState], Confirmed: true, Direct: true, Untaken: untakenLines(w, project, id)}})
		}
	}
	return again, release, nil
}

// closeCrewHost ends what a host of the crew left, if any, and drops the
// messages its agent never took: the id is about to be another crew's.
func closeCrewHost(ctx context.Context, w *store.Workspace, project, crew string) error {
	crewDir := w.CrewDir(project, crew)
	if _, err := crewhost.End(ctx, crewDir, crewStopWait); err != nil {
		return err
	}
	return crewhost.Forget(crewDir)
}

// ErrCrewNotLost is what a relaunch asked for only because the crew's host
// died (RelaunchOptions.Lost) finds when somebody was faster.
var ErrCrewNotLost = errors.New("the crew's agent is not lost")

// checkLost refuses a relaunch over a direct crew that runs again, or that
// was stopped meanwhile. The caller holds the crew's stop lock.
func checkLost(ctx context.Context, w *store.Workspace, project, crew string, meta map[string]string) error {
	if _, ok := w.Project(project); !ok {
		return fmt.Errorf("%w: project %s was removed", ErrCrewNotLost, project)
	}
	if !store.CrewRecorded(meta) || crewstate.State(meta[MetaState]).Closed() {
		return fmt.Errorf("%w: crew %s/%s was stopped", ErrCrewNotLost, project, crew)
	}
	alive, err := hostRunner{w: w}.live(ctx, project, crew, meta)
	if err != nil {
		return err
	}
	if alive {
		return fmt.Errorf("%w: crew %s/%s runs again", ErrCrewNotLost, project, crew)
	}
	return nil
}

// CrewHostLiveness asks the host of every open direct crew whose meta
// records an agent whether it is alive, all at once. A crew whose question
// ctx cut short is left out, which query.Liveness reads as not asked.
func CrewHostLiveness(ctx context.Context, w *store.Workspace) map[query.CrewKey]bool {
	out := map[query.CrewKey]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, ref := range w.Projects() {
		ids, err := w.CrewIDs(ref.Name)
		if err != nil {
			continue
		}
		for _, id := range ids {
			meta, err := w.ReadCrewMeta(ref.Name, id)
			if err != nil || !store.CrewDirect(meta) || !store.CrewRecorded(meta) || crewstate.State(meta[MetaState]).Closed() {
				continue
			}
			wg.Add(1)
			go func(key query.CrewKey) {
				defer wg.Done()
				alive, asked := CrewHostAlive(ctx, w, key.Project, key.Crew)
				if !asked {
					return
				}
				mu.Lock()
				out[key] = alive
				mu.Unlock()
			}(query.CrewKey{Project: ref.Name, Crew: id})
		}
	}
	wg.Wait()
	return out
}

// CrewHostAlive asks one direct crew's host whether it is alive. asked is
// false when the question was cut short. Not alive does not say that no
// agent runs: a start goes through crewhost.End.
func CrewHostAlive(ctx context.Context, w *store.Workspace, project, crew string) (alive, asked bool) {
	return crewhost.Alive(ctx, w.CrewDir(project, crew))
}
