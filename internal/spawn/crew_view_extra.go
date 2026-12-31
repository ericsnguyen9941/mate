package spawn

import (
	"context"
	"strings"

	"github.com/nguyenngocanh94/mate/internal/store"
)

// TellCrew is SayToCrew for any crew of this machine: one an older mate left
// in a Herdr pane is refused (PaneCrewRefusal) before anything is written.
func TellCrew(ctx context.Context, w *store.Workspace, project, crew string, line CrewLine) (CrewSaid, error) {
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return CrewSaid{}, err
	}
	if store.CrewInPane(meta) {
		return CrewSaid{Agent: meta[MetaAgent]}, PaneCrewRefusal(project, crew)
	}
	return SayToCrew(ctx, w, project, crew, line)
}

// PeekPaneCrew is what a look at a crew left in a Herdr pane shows: how it is
// (PaneCrewHealth), then the last lines lines of its status file, which is
// all mate has of what it did.
func PeekPaneCrew(ctx context.Context, w *store.Workspace, deps Deps, project, crew string, meta map[string]string, lines int) (string, error) {
	entries, _, err := w.ReadStatus(project, crew, 0)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	out.WriteString(PaneCrewHealth(ctx, w, deps, project, crew, meta).Detail + "\nlast status:\n")
	if len(entries) == 0 {
		out.WriteString("(no status lines recorded)\n")
	}
	for _, e := range entries[max(0, len(entries)-lines):] {
		out.WriteString(e.Line + "\n")
	}
	return out.String(), nil
}
