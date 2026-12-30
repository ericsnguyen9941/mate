package core

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/notifications"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/recovery"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// crewHosts are the open direct Crews of this machine, each as
// "<project>/<crew>".
type crewHosts struct{ ws *store.Workspace }

func (c crewHosts) owners() []string {
	var out []string
	for _, ref := range c.ws.Projects() {
		ids, err := c.ws.CrewIDs(ref.Name)
		if err != nil {
			continue
		}
		for _, id := range ids {
			out = append(out, ref.Name+"/"+id)
		}
	}
	return out
}

func (c crewHosts) pid(owner string) (string, bool, error) {
	project, crew, _ := strings.Cut(owner, "/")
	meta, err := c.ws.ReadCrewMeta(project, crew)
	open := store.CrewDirect(meta) && store.CrewRecorded(meta) && !crewstate.State(meta[crewstate.MetaState]).Closed()
	return meta[store.MetaCrewPID], open, err
}

func (crewHosts) name(owner string) string { return "Crew " + owner }

// crewHostLimits are a direct Crew's. Every restart gives its agent a turn
// that is paid for, so one that dies a few minutes after each, too rarely for
// the first limit, is given up as well.
var crewHostLimits = []hostLimit{mateHostLimits[0], {6, 2 * time.Hour}}

// newCrewHostWatch is hostWatch over the direct Crews' hosts. A Crew that is
// being stopped, or started again, by anybody is not looked at: whoever does
// it holds the Crew's stop lock until its meta is right.
func (e *Engine) newCrewHostWatch() *hostWatch {
	ws, deps := e.o.Workspace, e.o.Spawn
	return &hostWatch{
		ws:     ws,
		of:     crewHosts{ws},
		limits: crewHostLimits,
		every:  HostWatchEvery,
		now:    time.Now,
		alive: func(ctx context.Context, owner string) (alive, asked bool) {
			project, crew, _ := strings.Cut(owner, "/")
			if stopping, err := ws.CrewStopping(project, crew); err != nil || stopping {
				return false, false
			}
			alive, asked = spawn.CrewHostAlive(ctx, ws, project, crew)
			if alive {
				// Missed, it is tried again at the next look.
				_ = spawn.KeepCrewSession(ctx, ws, project, crew)
			}
			return alive, asked
		},
		restart: func(ctx context.Context, owner, pid string) (recovery.Item, bool) {
			project, crew, _ := strings.Cut(owner, "/")
			hold := func() (func(), bool) {
				if e.locks.take(owner, owner, coreapi.ActionRestartCrew) != nil {
					return nil, false
				}
				return func() { e.locks.release(owner) }, true
			}
			return recovery.RestartCrewHost(ctx, ws, deps, project, crew, pid, hold)
		},
		changed: e.Invalidate,
		tell: func(ctx context.Context, owner, line string) {
			e.notifyGivenUp(ctx, notifications.Message{ID: "crew-host/" + owner, Title: "Crew " + owner, Body: line})
		},
		log: e.stderr(),
	}
}

// withCrewHostWatch puts what the watch says about each direct Crew into a
// snapshot, as withHostWatch does for a Mate.
func withCrewHostWatch(snap query.Snapshot, notices map[string]string) query.Snapshot {
	for p := range snap.Projects {
		project := &snap.Projects[p]
		for c := range project.Crews {
			crew := &project.Crews[c]
			line, ok := notices[project.ProjectID+"/"+crew.CrewID]
			if !ok {
				continue
			}
			if prior := crew.Error; prior.IsKnown() && prior.Value != "" {
				line = string(prior.Value) + "; " + line
			}
			crew.Error = query.KnownField(query.ErrorReason(line))
		}
	}
	for _, owner := range slices.Sorted(maps.Keys(notices)) {
		if snap.Runtime.Notice != "" {
			snap.Runtime.Notice += "; "
		}
		snap.Runtime.Notice += notices[owner]
	}
	return snap
}
