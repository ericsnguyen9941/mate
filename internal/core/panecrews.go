package core

import (
	"context"
	"sync"
	"time"

	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// paneCrewEvery is how long what the process list said of the Crews left in a
// pane stands: one look lists every process of the machine, which took 0.7 s on
// the captain's (2026-12-31), and a snapshot is computed every two seconds.
const paneCrewEvery = 30 * time.Second

// paneCrews is how the Crews an older mate left in a Herdr pane
// (store.CrewInPane) were at the last look.
type paneCrews struct {
	mu   sync.Mutex
	at   time.Time
	last map[query.CrewKey]spawn.PaneCrew
}

// withPaneCrews says on the row of each such Crew how it is. It has no host to
// ask, so its record proves nothing and its binding is never an active one.
func (e *Engine) withPaneCrews(ctx context.Context, snap query.Snapshot) query.Snapshot {
	rows := map[query.CrewKey]*query.CrewNode{}
	for p := range snap.Projects {
		project := &snap.Projects[p]
		for c := range project.Crews {
			crew := &project.Crews[c]
			if crew.Closed {
				continue
			}
			if meta, err := e.o.Workspace.ReadCrewMeta(project.ProjectID, crew.CrewID); err == nil && store.CrewInPane(meta) {
				rows[query.CrewKey{Project: project.ProjectID, Crew: crew.CrewID}] = crew
			}
		}
	}
	if len(rows) == 0 {
		return snap
	}
	looks := e.paneCrews.look(ctx, e)
	for key, crew := range rows {
		// One no look has told of yet was relaunched, or closed, meanwhile.
		if look, ok := looks[key]; ok {
			crew.Binding = query.AbsentField[query.BindingValue](look.Detail(key.Project, key.Crew))
		}
	}
	return snap
}

func (p *paneCrews) look(ctx context.Context, e *Engine) map[query.CrewKey]spawn.PaneCrew {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now := e.now(); p.last == nil || now.Sub(p.at) >= paneCrewEvery {
		ctx, cancel := context.WithTimeout(ctx, livenessBound)
		defer cancel()
		p.last, p.at = spawn.PaneCrews(ctx, e.o.Workspace, e.o.Spawn), now
	}
	return p.last
}
