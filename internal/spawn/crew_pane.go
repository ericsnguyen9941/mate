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
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/teardown"
)

// What an older mate left behind of a crew it ran in a Herdr pane and nobody
// stopped (store.CrewInPane). This mate reads no pane and types into none: the
// crew's own files are all it knows of it, and the process list says whether
// its agent still works in the worktree. Only a stop or a relaunch somebody
// asked for ends that agent; every start is refused while it may live.

// PaneCrewSource names the process list as what such a crew's health was read
// from.
const PaneCrewSource = "processes"

// PaneTabNote is what a reader of the result is told once such a crew is out
// of its pane: nothing closes the tab.
const PaneTabNote = "its tab in Herdr may still be open"

// PaneCrew is what the process list says of one such crew: the process that
// may be its agent, none when Agent.PID is 0, or why nobody can tell.
type PaneCrew struct {
	Agent process.InDir
	Err   error
}

// Gone reports whether its agent is known to run no more.
func (p PaneCrew) Gone() bool { return p.Err == nil && p.Agent.PID == 0 }

// Detail says it of the crew, and what to do about it.
func (p PaneCrew) Detail(project, crew string) string {
	move := fmt.Sprintf("`mate crew relaunch %s %s`", project, crew)
	switch {
	case p.Err != nil:
		return fmt.Sprintf("an older mate ran it in a Herdr pane, and nobody can tell whether it still runs there (%s)", oneLineErr(p.Err))
	case p.Agent.PID != 0:
		return fmt.Sprintf("it still runs in the Herdr pane an older mate started it in (%s, pid %d), which mate does not read any more; %s ends it there and goes on without a terminal", p.Agent.Name, p.Agent.PID, move)
	}
	return fmt.Sprintf("it ran in a Herdr pane, where it runs no more; %s goes on without a terminal", move)
}

// PaneCrewHealth is the health half of such a crew's state line.
func PaneCrewHealth(ctx context.Context, w *store.Workspace, deps Deps, project, crew string, meta map[string]string) crewstate.Health {
	look := lookAtPaneCrew(ctx, w, deps, meta)
	kind := crewstate.HealthUnrecognised
	if look.Gone() {
		kind = crewstate.HealthAgentGone
	}
	return crewstate.Health{Kind: kind, Source: PaneCrewSource, Detail: look.Detail(project, crew)}
}

// PaneCrews looks at every open crew of the workspace that an older mate left
// in a pane, with one reading of the process list for all of them and none
// when there is no such crew.
func PaneCrews(ctx context.Context, w *store.Workspace, deps Deps) map[query.CrewKey]PaneCrew {
	dirs := map[query.CrewKey]string{}
	for _, ref := range w.Projects() {
		ids, err := w.CrewIDs(ref.Name)
		if err != nil {
			continue
		}
		for _, id := range ids {
			meta, err := w.ReadCrewMeta(ref.Name, id)
			if err == nil && store.CrewInPane(meta) && !crewstate.State(meta[MetaState]).Closed() {
				dirs[query.CrewKey{Project: ref.Name, Crew: id}] = paneCrewDir(w, meta)
			}
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	all, err := processes(ctx, deps)
	out := make(map[query.CrewKey]PaneCrew, len(dirs))
	for key, dir := range dirs {
		look := PaneCrew{Err: err}
		if err == nil {
			look.Agent, look.Err = agentAmong(all, dir)
		}
		out[key] = look
	}
	return out
}

func lookAtPaneCrew(ctx context.Context, w *store.Workspace, deps Deps, meta map[string]string) PaneCrew {
	agent, err := agentIn(ctx, deps, paneCrewDir(w, meta))
	return PaneCrew{Agent: agent, Err: err}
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

// PaneCrewLeft is what a relaunch nobody asked for (RelaunchOptions.Lost)
// finds of such a crew when its agent may still run: it is left as it is.
type PaneCrewLeft struct{ Why string }

func (e *PaneCrewLeft) Error() string { return e.Why }

// checkPaneCrewGone is a PaneCrewLeft unless the crew's agent is known to run
// no more.
func checkPaneCrewGone(ctx context.Context, w *store.Workspace, deps Deps, project, crew string, meta map[string]string) error {
	if look := lookAtPaneCrew(ctx, w, deps, meta); !look.Gone() {
		return &PaneCrewLeft{Why: look.Detail(project, crew)}
	}
	return nil
}

// endPaneCrew ends the agent of such a crew for somebody who asked for it:
// what works in its worktree, as a stop ends what a crew left running there. A
// second look must find nothing, else nobody knows that the agent ended, and
// it is an error: the crew's record says what it said, and no agent starts.
func endPaneCrew(ctx context.Context, w *store.Workspace, deps Deps, project, crew string, meta map[string]string) (crewStopped, error) {
	unknown := func(err error) error {
		return observability.WrapError(observability.CodeStateConflict, fmt.Sprintf(
			"an older mate ran crew %s/%s in a Herdr pane, and nobody can tell whether its agent still runs there, so its record is as it was and nothing was started; end it in Herdr, take the `pane=` line out of %s, and try again",
			project, crew, w.CrewMeta(project, crew)), err)
	}
	look := lookAtPaneCrew(ctx, w, deps, meta)
	if look.Err != nil {
		return crewStopped{}, unknown(look.Err)
	}
	if look.Gone() {
		return crewStopped{confirmed: true}, nil
	}
	_, swept := teardown.Processes{Runner: deps.Processes}.Sweep(ctx, []teardown.Target{{Worktree: realDir(paneCrewDir(w, meta))}}, false)
	again := lookAtPaneCrew(ctx, w, deps, meta)
	switch {
	case again.Err != nil:
		return crewStopped{}, unknown(errors.Join(again.Err, swept))
	case !again.Gone():
		msg := fmt.Sprintf("the agent of crew %s/%s still runs in the Herdr pane an older mate started it in (%s, pid %d) after it was told to end; end it there, then try again",
			project, crew, again.Agent.Name, again.Agent.PID)
		if swept != nil {
			return crewStopped{}, observability.WrapError(observability.CodeStateConflict, msg, swept)
		}
		return crewStopped{}, observability.NewError(observability.CodeStateConflict, msg)
	}
	return crewStopped{live: true, forced: "it ran in a Herdr pane, where nothing but a signal reaches it", confirmed: true}, nil
}

// haltPaneCrew clears the record of such a crew whose agent runs no more and
// leaves its worktree and branch. running is true, and nothing done, when the
// agent runs or somebody has started the crew meanwhile.
func haltPaneCrew(ctx context.Context, w *store.Workspace, deps Deps, project, crew string) (running bool, err error) {
	unlock, err := w.LockCrewStop(ctx, project, crew)
	if err != nil {
		return false, err
	}
	defer unlock()
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil || !store.CrewInPane(meta) {
		return store.CrewRecorded(meta), err
	}
	look := lookAtPaneCrew(ctx, w, deps, meta)
	if look.Err != nil || !look.Gone() {
		// Its stop says why it cannot be ended, when it cannot.
		return true, nil
	}
	return false, w.WriteCrewMeta(project, crew, haltedCrewMeta(meta))
}

// agentInTimeout bounds one look at the process list.
const agentInTimeout = 20 * time.Second

// agentIn is the process that may be an agent an older mate started in a
// Herdr pane: one that works in dir, the agent's own directory, and is no
// shell or editor, nor mate's or Herdr's own. It is zero when there is none;
// an error is that nobody can tell.
func agentIn(ctx context.Context, deps Deps, dir string) (process.InDir, error) {
	if dir == "" {
		return process.InDir{}, errNoDir
	}
	all, err := processes(ctx, deps)
	if err != nil {
		return process.InDir{}, err
	}
	return agentAmong(all, dir)
}

var errNoDir = errors.New("no directory is on record for it")

// processes is the process list, by working directory. An error is that it
// cannot be relied on.
func processes(ctx context.Context, deps Deps) ([]process.InDir, error) {
	ctx, cancel := context.WithTimeout(ctx, agentInTimeout)
	defer cancel()
	run := deps.Processes
	if run == nil {
		run = process.ExecRunner{}
	}
	all, err := process.WorkingDirs(ctx, run)
	if err != nil {
		return nil, fmt.Errorf("list the processes: %w", err)
	}
	// A list without this very process says nothing about any other.
	self := os.Getpid()
	if !slices.ContainsFunc(all, func(p process.InDir) bool { return p.PID == self }) {
		return nil, errors.New("list the processes: lsof left this process out")
	}
	return all, nil
}

func agentAmong(all []process.InDir, dir string) (process.InDir, error) {
	if dir == "" {
		return process.InDir{}, errNoDir
	}
	// lsof names a directory by its real path.
	dir = realDir(dir)
	self := os.Getpid()
	for _, p := range all {
		own := p.PID == self || p.Name == "mate" || p.Name == "lsof" || strings.HasPrefix(p.Name, "herdr")
		if !own && !p.Interactive() && (p.Dir == dir || strings.HasPrefix(p.Dir, dir+string(filepath.Separator))) {
			return p, nil
		}
	}
	return process.InDir{}, nil
}

// realDir is dir with its symlinks resolved, as far as it still exists: a
// process may outlive the directory it works in.
func realDir(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return dir
	}
	return filepath.Join(realDir(parent), filepath.Base(dir))
}
