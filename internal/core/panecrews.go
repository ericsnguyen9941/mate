package core

import (
	"context"
	"sync"
	"time"

	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// paneCrewEvery is how long what the process list said of a Crew stands: one
// look at it lists every process of the machine, which took 0.7 s on the
// captain's (2026-12-31), and a snapshot is computed every two seconds.
const paneCrewEvery = 30 * time.Second

// paneCrews is how the Crews an older mate left in a Herdr pane
// (store.CrewInPane) were at the last look.
type paneCrews struct {
	mu   sync.Mutex
	last map[query.CrewKey]paneCrewLook
}

type paneCrewLook struct {
	at   time.Time
	says string
}

// withPaneCrews says on the row of each such Crew how it is
// (spawn.PaneCrewHealth). It has no host to ask, so its record proves nothing
// and its binding is never an active one. The looks a snapshot needs are made
// side by side, within livenessBound.
func (e *Engine) withPaneCrews(ctx context.Context, snap query.Snapshot) query.Snapshot {
	ctx, cancel := context.WithTimeout(ctx, livenessBound)
	defer cancel()
	var wg sync.WaitGroup
	for p := range snap.Projects {
		project := &snap.Projects[p]
		for c := range project.Crews {
			crew := &project.Crews[c]
			if crew.Closed {
				continue
			}
			meta, err := e.o.Workspace.ReadCrewMeta(project.ProjectID, crew.CrewID)
			if err != nil || !store.CrewInPane(meta) {
				continue
			}
			wg.Go(func() {
				crew.Binding = query.AbsentField[query.BindingValue](
					e.paneCrews.says(ctx, e, query.CrewKey{Project: project.ProjectID, Crew: crew.CrewID}, meta))
			})
		}
	}
	wg.Wait()
	return snap
}

func (p *paneCrews) says(ctx context.Context, e *Engine, key query.CrewKey, meta map[string]string) string {
	now := e.now()
	p.mu.Lock()
	look, ok := p.last[key]
	p.mu.Unlock()
	if ok && now.Sub(look.at) < paneCrewEvery {
		return look.says
	}
	look = paneCrewLook{at: now, says: spawn.PaneCrewHealth(ctx, e.o.Workspace, e.o.Spawn, key.Project, key.Crew, meta).Detail}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == nil {
		p.last = map[query.CrewKey]paneCrewLook{}
	}
	p.last[key] = look
	return look.says
}
