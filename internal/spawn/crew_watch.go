package spawn

import (
	"context"

	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/watch"
)

// CrewHostWatch answers the observer for the direct crews of w, by asking
// their hosts.
func CrewHostWatch(w *store.Workspace) watch.DirectFunc {
	return func(ctx context.Context, project, crew string) (watch.DirectState, error) {
		s, alive, err := CrewHostState(ctx, w, project, crew)
		if err != nil || !alive {
			return watch.DirectState{Alive: alive}, err
		}
		out := watch.DirectState{
			Alive: true,
			// As of the last line: the observer says itself for how long
			// there was none.
			Health: CrewHostHealth(s, s.LastLineAt),
			Since:  s.Since, LastLineAt: s.LastLineAt,
		}
		// The refused messages come first, oldest first.
		notes := CrewHostNotes(s)
		for i, m := range s.RefusedMessages {
			out.Refused = append(out.Refused, m.At.Local().Format("15:04:05 ")+notes[i])
		}
		out.Notes = notes[len(s.RefusedMessages):]
		if s.Refused != "" && len(s.RefusedMessages) == 0 {
			out.Notes = append(out.Notes, "the agent last refused: "+flat(s.Refused))
		}
		return out, nil
	}
}
