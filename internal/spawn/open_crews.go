package spawn

import (
	"os"
	"sync"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// OpenCrew is a crew whose meta does not say it is closed. Err is that its
// meta could not be read, which does not say it is closed either.
type OpenCrew struct {
	Key  query.CrewKey
	Meta map[string]string
	Err  error
}

// OpenCrews is every open crew of the workspace. The core asks for them every
// few seconds, and nearly all of a workspace's crews are closed: 3,098 metas on
// the captain's, of which a handful are open (2026-12-31). So a meta that said
// its crew is closed is read again only once its size or mtime moves.
func OpenCrews(w *store.Workspace) []OpenCrew {
	var out []OpenCrew
	for _, ref := range w.Projects() {
		ids, err := w.CrewIDs(ref.Name)
		if err != nil {
			continue
		}
		for _, id := range ids {
			path := w.CrewMeta(ref.Name, id)
			at, statErr := metaStampOf(path)
			if said, ok := closedMetas.Load(path); ok && statErr == nil && said == at {
				continue
			}
			meta, err := w.ReadCrewMeta(ref.Name, id)
			if err == nil && crewstate.State(meta[MetaState]).Closed() {
				if statErr == nil && at.settled() {
					closedMetas.Store(path, at)
				}
				continue
			}
			out = append(out, OpenCrew{Key: query.CrewKey{Project: ref.Name, Crew: id}, Meta: meta, Err: err})
		}
	}
	return out
}

// closedMetas is the stamp at which each meta, by path, said its crew is
// closed.
var closedMetas sync.Map

type metaStamp struct{ size, mtime int64 }

func metaStampOf(path string) (metaStamp, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return metaStamp{}, err
	}
	return metaStamp{size: fi.Size(), mtime: fi.ModTime().UnixNano()}, nil
}

// settled is that the next write gets another mtime, however coarse the file
// system's clock is.
func (s metaStamp) settled() bool { return time.Since(time.Unix(0, s.mtime)) > 2*time.Second }
