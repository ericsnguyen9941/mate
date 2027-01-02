package recovery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/nguyenngocanh94/mate/internal/gitx"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/prwatch"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// Item is one agent recovery tried to bring back.
type Item struct {
	// Crew is "" for the project's Mate.
	Project, Crew string
	// Resumed is true when the new agent picked its conversation up again;
	// Note says why it did not when it was asked to.
	Resumed bool
	Note    string
	// Warning is what else is to be known of an agent that came back, said of
	// the agent.
	Warning string
	// Err is why the agent did not come back. It stays on the agent's row.
	Err error
}

// Name is how the agent is called in a sentence.
func (i Item) Name() string {
	if i.Crew == "" {
		return "mate " + i.Project
	}
	return "crew " + i.Project + "/" + i.Crew
}

// Watcher is one pull request watcher recovery found dead and started again
// (docs/mvp.md M18).
type Watcher struct {
	Project, Crew string
	// PID is the new watcher's pid.
	PID int
	// Err is why it could not be started.
	Err error
}

// Name is how the watcher is called in a sentence.
func (w Watcher) Name() string { return "pull request watcher of " + w.Project + "/" + w.Crew }

// Progress is reported as recovery moves. Total is 0 until the agents to
// restart are known.
type Progress struct {
	Done, Total int
}

// Result is everything one recovery pass did.
type Result struct {
	// Fixes are the link repairs, failed ones included.
	Fixes []Fix
	// Items are the agents it tried to restart, in the order it tried them.
	Items []Item
	// Watchers are the pull request watchers it started again.
	Watchers []Watcher
	// Err is a failure that stopped the pass as a whole.
	Err error
}

// Recovered is how many agents came back.
func (r Result) Recovered() int {
	n := 0
	for _, it := range r.Items {
		if it.Err == nil {
			n++
		}
	}
	return n
}

// Failures are the sentences for everything that did not come back or could
// not be repaired.
func (r Result) Failures() []string {
	var out []string
	for _, f := range r.Fixes {
		if f.Err != nil {
			out = append(out, f.What+": "+oneLine(f.Err))
		}
	}
	if r.Err != nil {
		out = append(out, oneLine(r.Err))
	}
	for _, wt := range r.Watchers {
		if wt.Err != nil {
			out = append(out, wt.Name()+": "+oneLine(wt.Err))
		}
	}
	for _, it := range r.Items {
		if it.Err != nil {
			out = append(out, it.Name()+": "+oneLine(it.Err))
		}
	}
	return out
}

// Idle is true when the pass found nothing to do and nothing wrong.
func (r Result) Idle() bool {
	return len(r.Fixes) == 0 && len(r.Items) == 0 && len(r.Watchers) == 0 && r.Err == nil
}

func oneLine(err error) string {
	msg, _, _ := strings.Cut(err.Error(), "\n")
	return strings.TrimSpace(msg)
}

// Run recovers the workspace: the machine-bound links, then every Mate and
// Crew that its meta records and that is gone.
// It holds `.mate/recover.lock` throughout, so a second console opened at the
// same moment waits and then finds nothing left to do. A failure of one item
// never stops the next; progress, when non-nil, hears of each step.
func Run(ctx context.Context, ws *store.Workspace, deps spawn.Deps, progress func(Progress)) Result {
	unlock, err := ws.LockRecover(ctx)
	if err != nil {
		return Result{Err: fmt.Errorf("recovery lock: %w", err)}
	}
	defer unlock()
	say := func(p Progress) {
		if progress != nil {
			progress(p)
		}
	}

	binary := deps.Binary
	if binary == "" {
		binary, _ = os.Executable()
	}
	var res Result

	// 1. Links.
	say(Progress{})
	res.Fixes = RepairLinks(ctx, Env{WS: ws, Git: gitx.New(), Harnesses: deps.Harnesses, Binary: binary})

	// 1b. Pull request watchers. They are background processes of their own: a
	// watcher that died with the machine is the reason a merged pull request
	// would go unreported (docs/mvp.md M18).
	res.Watchers = RestartWatchers(ws)

	// 2. Which agents are gone.
	todo := lost(ws,
		query.Liveness{Hosts: spawn.HostLiveness(ctx, ws), CrewHosts: spawn.CrewHostLiveness(ctx, ws)},
		spawn.PaneCrews(ctx, ws, deps))
	if len(todo) == 0 {
		return res
	}
	say(Progress{Total: len(todo)})

	// 3. The agents.
	for i, it := range todo {
		if ctx.Err() != nil {
			res.Err = ctx.Err()
			return res
		}
		if it, acted := restart(ctx, ws, deps, it); acted {
			res.Items = append(res.Items, it)
		}
		say(Progress{Done: i + 1, Total: len(todo)})
	}
	return res
}

// lost lists the Mates and Crews to restart: the meta records a host that is
// dead, or a Herdr pane that an older mate ran the agent in and where it runs
// no more; and the crew is not over. A Mate of a pane is always one of them
// (query.Liveness.MateGone): its start finds out. A meta with neither is a
// stop somebody asked for and is left alone. panes is what the process list
// says of each Crew of a pane; one whose agent may live is left as it is, and
// its row says so (spawn.PaneCrewHealth).
func lost(ws *store.Workspace, live query.Liveness, panes map[query.CrewKey]spawn.PaneCrew) (todo []Item) {
	for _, ref := range ws.Projects() {
		if meta, err := ws.ReadMateMeta(ref.Name); err == nil && live.MateGone(ref.Name, meta) {
			todo = append(todo, Item{Project: ref.Name})
		}
		for _, c := range crewsOf(ws, ref.Name) {
			if query.CrewStateOf(c.meta, false, "").Closed() {
				continue
			}
			look, inPane := panes[query.CrewKey{Project: ref.Name, Crew: c.crew}]
			if inPane && look.Gone() || live.CrewGone(ref.Name, c.crew, c.meta) {
				todo = append(todo, Item{Project: ref.Name, Crew: c.crew})
			}
		}
	}
	return todo
}

// WatcherStarter starts a detached pull request watcher. A test replaces it.
var WatcherStarter prwatch.Starter = prwatch.ExecStarter{}

// RestartWatchers is prwatch.Sweep: a live watcher for every open crew with
// a pull request that has not ended, whether its meta records it or only its
// status names it (docs/mvp.md M18, M19). A crew that is over has nobody to
// wake and is left alone.
func RestartWatchers(ws *store.Workspace) []Watcher {
	var out []Watcher
	for _, s := range prwatch.Sweep(ws, WatcherStarter) {
		out = append(out, Watcher{Project: s.Project, Crew: s.Crew, PID: s.PID, Err: s.Err})
	}
	return out
}

// restart brings it back. acted is false when a Crew was stopped, or started
// again, by somebody faster, and when it is left in its Herdr pane.
func restart(ctx context.Context, ws *store.Workspace, deps spawn.Deps, it Item) (_ Item, acted bool) {
	if it.Crew != "" {
		res, err := spawn.RelaunchCrew(ctx, ws, deps, it.Project, it.Crew, "", spawn.RelaunchOptions{Resume: true, Lost: true})
		if errors.Is(err, spawn.ErrCrewNotLost) {
			return it, false
		}
		it.Resumed, it.Note, it.Warning, it.Err = res.Resumed, res.ResumeNote, res.Note, err
		if res.FromPane {
			it.Warning = strings.TrimPrefix(it.Warning+"; left its Herdr pane, and "+spawn.PaneTabNote, "; ")
		}
		var still *spawn.PaneCrewLeft
		return it, !errors.As(err, &still)
	}
	req := spawn.StartRequest{Project: it.Project, Resume: true}
	if meta, err := ws.ReadMateMeta(it.Project); err == nil && strings.TrimSpace(meta[spawn.MetaHarness]) != "" {
		// A restart keeps the harness the Mate was running (task 38).
		kind, err := deps.Harnesses.Parse(meta[spawn.MetaHarness])
		if err != nil {
			it.Err = err
			return it, true
		}
		req.Harness = harness.Kind(kind)
	}
	res, err := spawn.StartMate(ctx, ws, deps, req)
	it.Resumed, it.Note, it.Warning, it.Err = res.Resumed, res.ResumeNote, res.ModeNote, err
	return it, true
}

// RestartHost brings back the Mate of project whose host died while an engine
// ran (CON-226: the core watches each host). It is Run's restart of that one
// Mate: it holds `.mate/recover.lock`, so it never runs beside a recovery
// pass, and asks again under it. Only when
// mate.meta still records the host the caller found dead - same pid - and
// that host still does not answer does it start the Mate again, resumed on
// its session (restart), holding what hold takes - the caller's own lock on
// the Mate, tried only once recover.lock is held - for the restart. acted
// is false when there was nothing left to do: a stop cleared the record, a
// start replaced it, the host answers now, or hold was refused. A nil hold
// takes nothing.
func RestartHost(ctx context.Context, ws *store.Workspace, deps spawn.Deps, project, pid string, hold func() (release func(), ok bool)) (it Item, acted bool) {
	return restartHeld(ctx, ws, deps, Item{Project: project}, hold, func() bool {
		meta, err := ws.ReadMateMeta(project)
		if err != nil || !store.MateHosted(meta) || meta[store.MetaMatePID] != pid {
			return false
		}
		alive, asked := spawn.HostAlive(ctx, ws, project)
		return asked && !alive
	})
}

// CrewHostID tells the host that a Crew's meta records from any other: its
// pid, or, for a Crew that an older mate left in a Herdr pane, the pane.
func CrewHostID(meta map[string]string) string {
	if store.CrewInPane(meta) {
		return CrewPanePrefix + meta[spawn.MetaPane]
	}
	return meta[store.MetaCrewPID]
}

// CrewPanePrefix begins the CrewHostID of a pane.
const CrewPanePrefix = "pane "

// RestartCrewHost is RestartHost for the Crew whose host (CrewHostID) died. It
// asks again a last time under the Crew's own stop lock (spawn.ErrCrewNotLost,
// spawn.PaneCrewLeft).
func RestartCrewHost(ctx context.Context, ws *store.Workspace, deps spawn.Deps, project, crew, id string, hold func() (release func(), ok bool)) (it Item, acted bool) {
	return restartHeld(ctx, ws, deps, Item{Project: project, Crew: crew}, hold, func() bool {
		meta, err := ws.ReadCrewMeta(project, crew)
		if err != nil || !store.CrewRecorded(meta) || CrewHostID(meta) != id {
			return false
		}
		// Asked for whatever holds recover.lock now holds up every other
		// restart: a stop that has the crew may take its time.
		if held, err := ws.CrewStopping(project, crew); err != nil || held {
			return false
		}
		if store.CrewInPane(meta) {
			return true // the relaunch looks at the processes
		}
		alive, asked := spawn.CrewHostAlive(ctx, ws, project, crew)
		return asked && !alive
	})
}

// restartHeld restarts it under `.mate/recover.lock` and hold, when dead
// still says so there.
func restartHeld(ctx context.Context, ws *store.Workspace, deps spawn.Deps, it Item, hold func() (release func(), ok bool), dead func() bool) (_ Item, acted bool) {
	unlock, err := ws.LockRecover(ctx)
	if err != nil {
		it.Err = fmt.Errorf("recovery lock: %w", err)
		return it, false
	}
	defer unlock()
	if hold != nil {
		release, ok := hold()
		if !ok {
			return it, false
		}
		defer release()
	}
	if !dead() {
		return it, false
	}
	return restart(ctx, ws, deps, it)
}
