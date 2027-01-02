package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/loopstat"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/notifications"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/recovery"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// The core watches the host of every Mate (CON-226): nothing else is there to
// say it died (CON-225). A host found dead is started again on its session
// through recovery, a few times at most; then the captain is told and the core
// leaves it. The host of every Crew is watched the same way, by a loop of its
// own (newCrewHostWatch).

// HostWatchEvery is how often the core asks each host whether it is alive.
const HostWatchEvery = 5 * time.Second

// A Mate's host is started again at most hostRestartLimit times within
// hostRestartWindow; the next death within it is left to the captain.
const (
	hostRestartLimit  = 3
	hostRestartWindow = 10 * time.Minute
)

// hostLimit is how many restarts a host gets within a time before the loop
// gives it up.
type hostLimit struct {
	restarts int
	within   time.Duration
}

// left is what of the restarts at still counts at now.
func (l hostLimit) left(at []time.Time, now time.Time) []time.Time {
	return slices.DeleteFunc(slices.Clone(at), func(t time.Time) bool { return now.Sub(t) >= l.within })
}

// mateHostLimits are a Mate's; a hostWatch that names none has them.
var mateHostLimits = []hostLimit{{hostRestartLimit, hostRestartWindow}}

// hostWatch is the engine's loop over the hosts. What tells a death from a
// stop is mate.meta: a stop drops the host's `agent`, `pid` and `socket`
// (spawn.StopMate), and a Mate whose meta no longer records a host
// (store.MateHosted) is not watched. A stop's own window - its
// host gone, its meta not yet rewritten - is why a host must be found dead
// twice in a row, under the same pid, before anything is started.
type hostWatch struct {
	ws *store.Workspace
	// of is whose hosts they are; nil is the Mates', by project.
	of hostOwners
	// limits, shortest first, each end the restarts on their own; none is
	// mateHostLimits.
	limits []hostLimit
	every  time.Duration
	now    func() time.Time
	// alive asks the host of project (spawn.HostAlive): asked is false
	// when the question was cut short.
	alive func(ctx context.Context, project string) (alive, asked bool)
	// restart starts project's Mate again when mate.meta still records the
	// dead host pid (recovery.RestartHost, under recover.lock and then the
	// engine's action lock on the Project); acted is false when there was
	// nothing left to do, or an action of a UI held the Mate and decides.
	restart func(ctx context.Context, project, pid string) (recovery.Item, bool)
	// renew gives the live host of project what this mate runs a Mate with,
	// when another mate started it: a host outlives a core, and its launch
	// with it. Then it has the session drop what an older launch left there.
	// done is false to be asked again at the next check; line is for the log.
	// Nil renews nothing.
	renew func(ctx context.Context, project string) (line string, done bool)
	// changed drops the engine's cached snapshot once what the loop says
	// about a Mate changed.
	changed func()
	// tell sends the captain the notification for a Mate given up on.
	tell func(ctx context.Context, project, line string)
	// log is core.log: one line for every restart and every give-up.
	log io.Writer
	// stat records each check (CON-263); nil records nothing.
	stat *loopstat.Loop

	// cancel and done are set by Start and read by Stop: the engine calls
	// each once, Stop on a goroutine it starts after Start has returned.
	cancel context.CancelFunc
	done   chan struct{}

	// mates is the loop's own: only its goroutine touches it.
	mates map[string]*watchedHost

	mu      sync.Mutex
	notices map[string]string
}

// hostOwners are the agents whose hosts a hostWatch looks at. An owner is
// the word every func of the watch names it by.
type hostOwners interface {
	// owners are all there may be, watched or not.
	owners() []string
	// pid is the host owner's meta records; ok is false when it records
	// none, or one that is not to be watched.
	pid(owner string) (pid string, ok bool, err error)
	// name is owner in a sentence.
	name(owner string) string
}

// mateHosts are the Mates whose meta records a host.
type mateHosts struct{ ws *store.Workspace }

func (m mateHosts) owners() []string {
	var out []string
	for _, ref := range m.ws.Projects() {
		out = append(out, ref.Name)
	}
	return out
}

func (m mateHosts) pid(project string) (string, bool, error) {
	meta, err := m.ws.ReadMateMeta(project)
	return meta[store.MetaMatePID], store.MateHosted(meta), err
}

func (mateHosts) name(project string) string { return "Mate " + project }

// watchedHost is what the loop keeps of one Mate's host.
type watchedHost struct {
	// pid is the host mate.meta records; another one is another host.
	pid string
	// started is the pid of the host the loop itself last started. A host
	// of any other pid was started by someone else - the captain, a UI's
	// restart, recovery - and begins a new count.
	started string
	// suspect is true once the host was found dead, until it is found
	// alive or started again.
	suspect bool
	// restarts are when the loop started this Mate again, within the
	// longest limit.
	restarts []time.Time
	// notice is the line a UI says about this Mate: why it was given up
	// on, or why its last restart failed. Empty while all is well.
	notice string
	// gaveUp is true once the limit was reached, until mate.meta records
	// another host (a start of the captain's) or none.
	gaveUp bool
	// renewed is true once renew is done with this host.
	renewed bool
	// dirty is true when what the loop says about this Mate changed in
	// this check, so the cached snapshot is dropped once it is published.
	dirty bool
}

// Start begins the loop and returns at once; it cannot fail.
func (h *hostWatch) Start(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	h.cancel, h.done = cancel, done
	go func() {
		defer close(done)
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			start := h.stat.Begin()
			h.check(ctx)
			h.stat.End(start)
			timer.Reset(h.every)
		}
	}()
	return nil
}

// Stop ends the loop and waits for the check in flight; a restart it
// cancels halfway is undone by spawn and put right by the next recovery.
// It sends nothing to any host: a host outlives the core (CON-216), and
// the next core finds it alive on its socket.
func (h *hostWatch) Stop() {
	if h.cancel == nil {
		return
	}
	h.cancel()
	<-h.done
}

// check looks at every host once.
func (h *hostWatch) check(ctx context.Context) {
	if h.mates == nil {
		h.mates = map[string]*watchedHost{}
	}
	if h.of == nil {
		h.of = mateHosts{h.ws}
	}
	if h.limits == nil {
		h.limits = mateHostLimits
	}
	watched := map[string]bool{}
	for _, owner := range h.of.owners() {
		if ctx.Err() != nil {
			return
		}
		pid, ok, err := h.of.pid(owner)
		if err != nil {
			// Unread is not stopped: what the loop kept stays.
			watched[owner] = h.mates[owner] != nil
			continue
		}
		if !ok {
			continue
		}
		watched[owner] = true
		h.checkOne(ctx, owner, pid)
	}
	dirty := false
	for project, m := range h.mates {
		if !watched[project] {
			// Stopped, removed, or no longer a host of its own.
			dirty = dirty || m.notice != ""
			delete(h.mates, project)
			continue
		}
		dirty = dirty || m.dirty
		m.dirty = false
	}
	h.publish()
	if dirty {
		h.changed()
	}
}

// checkOne looks at project's host, which mate.meta records as pid.
func (h *hostWatch) checkOne(ctx context.Context, project, pid string) {
	m := h.mates[project]
	if m == nil {
		m = &watchedHost{pid: pid}
		h.mates[project] = m
	}
	if m.pid != pid {
		// Another host. One the loop did not start - the captain's, a UI's
		// restart, recovery's - begins a new count and ends a give-up.
		dirty := m.dirty || m.notice != ""
		if pid != m.started {
			*m = watchedHost{}
		}
		m.pid, m.suspect, m.renewed, m.notice, m.dirty = pid, false, false, "", dirty
	}
	if m.gaveUp {
		return
	}
	alive, asked := h.alive(ctx, project)
	if !asked {
		return
	}
	if alive {
		m.suspect = false
		if h.renew != nil && !m.renewed {
			var line string
			if line, m.renewed = h.renew(ctx, project); line != "" {
				h.say(line)
			}
		}
		return
	}
	if !m.suspect {
		m.suspect = true
		return
	}
	m.suspect = false
	now := h.now()
	m.restarts = h.limits[len(h.limits)-1].left(m.restarts, now)
	for _, l := range h.limits {
		n := len(l.left(m.restarts, now))
		if n < l.restarts {
			continue
		}
		m.gaveUp, m.dirty = true, true
		m.notice = fmt.Sprintf("%s: host died %d times in %dm; not restarting", h.of.name(project), n+1, int(l.within/time.Minute))
		h.say(m.notice + "; start it again by hand")
		h.tell(ctx, project, m.notice+"; start it again by hand")
		return
	}
	item, acted := h.restart(ctx, project, pid)
	if !acted {
		return
	}
	m.restarts, m.dirty = append(m.restarts, now), true
	if started, _, err := h.of.pid(project); err == nil {
		m.started = started
	}
	if item.Err != nil {
		m.notice = fmt.Sprintf("%s: %s; restart failed: %s", h.of.name(project), died(pid), firstLine(item.Err.Error()))
		h.say(m.notice)
		return
	}
	m.notice = ""
	resumed := "resumed its session"
	switch {
	case item.Note != "":
		resumed = item.Note
	case !item.Resumed:
		resumed = "started a fresh session"
	}
	if item.Warning != "" {
		resumed += "; it " + item.Warning
	}
	h.say(fmt.Sprintf("%s: %s; started again (%d of %d in %dm), %s", h.of.name(project), died(pid),
		len(h.limits[0].left(m.restarts, now)), h.limits[0].restarts, int(h.limits[0].within/time.Minute), resumed))
}

// died says of the host pid (hostOwners.pid) that it is gone.
func died(pid string) string {
	if pane, ok := strings.CutPrefix(pid, recovery.CrewPanePrefix); ok {
		return "its agent ended in Herdr pane " + pane
	}
	return "host pid " + pid + " died"
}

func (h *hostWatch) say(line string) {
	if h.log != nil {
		fmt.Fprintln(h.log, "mate core: "+line)
	}
}

// publish hands the notices to the readers.
func (h *hostWatch) publish() {
	notices := map[string]string{}
	for owner, m := range h.mates {
		if m.notice != "" {
			notices[owner] = m.notice
		}
	}
	h.mu.Lock()
	h.notices = notices
	h.mu.Unlock()
}

// read is the notice of each owner that has one.
func (h *hostWatch) read() map[string]string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.notices
}

// newHostWatch is the engine's watch over its workspace's hosts: liveness
// and the restart through spawn and recovery over Options.Spawn, the
// restart under the engine's action lock on the Project.
func (e *Engine) newHostWatch() *hostWatch {
	ws, deps := e.o.Workspace, e.o.Spawn
	return &hostWatch{
		ws:    ws,
		every: HostWatchEvery,
		now:   time.Now,
		alive: func(ctx context.Context, project string) (bool, bool) {
			return spawn.HostAlive(ctx, ws, project)
		},
		restart: func(ctx context.Context, project, pid string) (recovery.Item, bool) {
			// The action lock is tried only under recover.lock: a recovery
			// pass may hold that one for minutes, and a UI's stop or start
			// on this Mate must not be refused as busy meanwhile.
			hold := func() (func(), bool) {
				if e.locks.take(project, project, coreapi.ActionRestartMate) != nil {
					return nil, false
				}
				return func() { e.locks.release(project) }, true
			}
			return recovery.RestartHost(ctx, ws, deps, project, pid, hold)
		},
		renew:   e.renewMate,
		changed: e.Invalidate,
		tell:    e.tellHostGivenUp,
		log:     e.stderr(),
	}
}

// renewMate is hostWatch.renew: between two turns, and never beside an action
// of a UI's or a line on its way to the Mate. The conversation goes on.
func (e *Engine) renewMate(ctx context.Context, project string) (line string, done bool) {
	ws, deps := e.o.Workspace, e.o.Spawn
	meta, err := ws.ReadMateMeta(project)
	if err != nil {
		return "", false
	}
	outdated := spawn.MateOutdated(deps, meta)
	if !outdated && !store.MateHosted(meta) {
		return "", true
	}
	// Asked first: a renewal writes the Mate's directory before its host can
	// refuse, and a turn may be reading it.
	host := matehost.Dial(ws.MateDir(project))
	now, err := host.State(ctx)
	if err != nil || now.Busy || now.Queued > 0 || len(now.Held) > 0 {
		return "", false
	}
	if e.locks.take(project, project, coreapi.ActionRestartMate) != nil {
		return "", false
	}
	defer e.locks.release(project)
	release, ok, err := ws.TryMateMaintenance(project, true)
	if err != nil || !ok {
		return "", false
	}
	defer release()
	if !outdated {
		prompt := spawn.SlimMate(ws, deps, project, meta)
		if prompt == "" {
			return "", true
		}
		if err := host.Deliver(ctx, prompt); err != nil {
			return "", false
		}
		return fmt.Sprintf("Mate %s: its session still carried the tools of an older launch in full; sent it %s", project, prompt), true
	}
	res, err := spawn.RenewMate(ctx, ws, deps, project)
	switch {
	case errors.As(err, new(*matehost.BusyError)) || ctx.Err() != nil:
		return "", false
	case err != nil:
		return fmt.Sprintf("Mate %s still runs as an older mate started it: %s; restart it", project, firstLine(err.Error())), true
	}
	line = fmt.Sprintf("Mate %s: renewed for mate %s", project, deps.Version)
	if res.ResumeNote != "" {
		line += "; " + res.ResumeNote
	}
	return line, false // what its session carries is for the next check
}

// tellHostGivenUp sends the captain the native notification that a Mate's
// host is no longer started again, unless the workspace turned
// notifications off. A click opens the captain's desk in the Office.
func (e *Engine) tellHostGivenUp(ctx context.Context, project, line string) {
	e.notifyGivenUp(ctx, notifications.Message{ID: "mate-host/" + project, Title: "Mate " + project, Body: line})
}

func (e *Engine) notifyGivenUp(ctx context.Context, msg notifications.Message) {
	if e.o.Notifier == nil {
		return
	}
	if on, err := notificationsOn(e.o.Workspace); err != nil || !on {
		return
	}
	if fields := strings.Fields(e.dashboardURL()); len(fields) > 0 {
		msg.URL = strings.TrimRight(fields[0], "/") + "/office/#captain"
	}
	if err := e.o.Notifier.Send(ctx, msg); err != nil {
		fmt.Fprintf(e.stderr(), "mate core: the notification for %s could not be sent: %v\n", msg.Title, err)
	}
}

// withHostWatch puts what the watch says about each Mate into a snapshot:
// on the Mate's row as its error, and on the status line.
func withHostWatch(snap query.Snapshot, notices map[string]string) query.Snapshot {
	if len(notices) == 0 {
		return snap
	}
	var lines []string
	for p := range snap.Projects {
		project := &snap.Projects[p]
		line, ok := notices[project.ProjectID]
		if !ok {
			continue
		}
		reason := line
		if prior := project.Mate.Error; prior.IsKnown() && prior.Value != "" {
			// Recovery's word stays beside it.
			reason = string(prior.Value) + "; " + line
		}
		project.Mate.Error = query.KnownField(query.ErrorReason(reason))
		lines = append(lines, line)
	}
	if len(lines) > 0 {
		if snap.Runtime.Notice != "" {
			snap.Runtime.Notice += "; "
		}
		snap.Runtime.Notice += strings.Join(lines, "; ")
	}
	return snap
}

// hostNotices are the watch's lines for core status, by owner.
func hostNotices(notices map[string]string) []string {
	var out []string
	for _, p := range slices.Sorted(maps.Keys(notices)) {
		out = append(out, notices[p])
	}
	return out
}
