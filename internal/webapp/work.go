package webapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/query"
)

// A Project's board: where it stands, for a captain who does not read the
// chat back (scripts/webui/MateBoard.tsx). It is the Mate's work board and
// the questions it waits on, as their logs have them; T3 Code has no such
// page, so these calls are mate's own.

// boardRow is one question or one piece of work.
type boardRow struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	Last  string `json:"last,omitempty"` // the Mate's latest line
	At    string `json:"at"`
}

// board is what the page shows, the newest row of each list first. Work that
// waits is in none of them: the question it waits on is.
type board struct {
	Act      bool       `json:"act"` // whether a row can be ticked off
	Crews    int        `json:"crews"`
	LastDone *boardRow  `json:"lastDone"` // ticked off or not
	Asks     []boardRow `json:"asks"`
	Working  []boardRow `json:"working"`
	Done     []boardRow `json:"done"`
}

// workHandler answers both calls, neither of them another site's to make.
func (s *Server) workHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/mate/work", s.serveWork)
	mux.HandleFunc("POST /api/mate/work", s.actOnWork)
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *Server) serveWork(w http.ResponseWriter, r *http.Request) {
	p, err := s.project(r.Context(), r.URL.Query().Get("project"))
	if err != nil {
		refuse(w, http.StatusNotFound, err)
		return
	}
	reply(w, s.board(p))
}

func (s *Server) project(ctx context.Context, id string) (query.ProjectNode, error) {
	snap, err := s.Snapshot(ctx)
	if err != nil {
		return query.ProjectNode{}, err
	}
	i := slices.IndexFunc(snap.Projects, func(p query.ProjectNode) bool { return p.ProjectID == id })
	if i < 0 {
		return query.ProjectNode{}, fmt.Errorf("no project %q", id)
	}
	return snap.Projects[i], nil
}

func (s *Server) work(project string) []matehost.Work {
	path := matehost.WorkPath(s.MateDir(project))
	list, _ := read(s, path, func() []matehost.Work {
		list, err := matehost.LoadWork(path)
		if err != nil {
			s.Log(err.Error())
		}
		return list
	})
	return list
}

func (s *Server) board(p query.ProjectNode) board {
	b := board{Act: s.Act != nil, Crews: len(p.Crews), Asks: []boardRow{}, Working: []boardRow{}, Done: []boardRow{}}
	// What the captain sent is off the board while it waits out its undo, as
	// it is off the chat.
	now := s.live.mate(s.ctx, s.MateDir(p.ProjectID))
	type dated struct {
		at  time.Time
		row boardRow
	}
	var asks, working, done []dated
	var last time.Time
	for _, n := range s.news(p.ProjectID) {
		if n.Owed() && !slices.ContainsFunc(now.held, func(h matehost.Held) bool { return h.Kind == matehost.HeldAnswer && h.News == n.ID }) {
			asks = append(asks, dated{n.At, boardRow{ID: n.ID, Title: n.Title, At: stamp(n.At)}})
		}
	}
	for _, w := range s.work(p.ProjectID) {
		row := boardRow{ID: w.ID, Title: w.Title, Last: w.Last, At: stamp(w.At)}
		_, ticked := now.ticked(w.ID)
		switch {
		case w.Status == matehost.WorkWorking:
			working = append(working, dated{w.At, row})
		case w.Status == matehost.WorkDone && !ticked:
			done = append(done, dated{w.At, row})
		}
		if (w.Status == matehost.WorkDone || w.Status == matehost.WorkOkayed) && w.DoneAt.After(last) {
			last, b.LastDone = w.DoneAt, &boardRow{ID: w.ID, Title: w.Title, At: stamp(w.DoneAt)}
		}
	}
	newest := func(list []dated) []boardRow {
		slices.SortStableFunc(list, func(x, y dated) int { return y.at.Compare(x.at) })
		out := make([]boardRow, len(list))
		for i, d := range list {
			out[i] = d.row
		}
		return out
	}
	b.Asks, b.Working, b.Done = newest(asks), newest(working), newest(done)
	return b
}

// ticked is the tick on a row that the Mate's host holds for its undo.
func (m mateNow) ticked(work int) (matehost.Held, bool) {
	i := slices.IndexFunc(m.held, func(h matehost.Held) bool { return h.Kind == matehost.HeldOkay && h.Work == work })
	if i < 0 {
		return matehost.Held{}, false
	}
	return m.held[i], true
}

// actOnWork ticks a done row off, takes that back, or asks again a question
// that was put aside in the chat.
func (s *Server) actOnWork(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Project, Action string
		ID              int
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&in); err != nil {
		refuse(w, http.StatusBadRequest, err)
		return
	}
	p, err := s.project(r.Context(), in.Project)
	if err != nil {
		refuse(w, http.StatusNotFound, err)
		return
	}
	var run func(ctx context.Context, project string, id int) (obj, error)
	switch in.Action {
	case "okay":
		run = s.okayWork
	case "undo":
		run = s.undoOkay
	case "ask":
		s.askAgain(p.ProjectID, in.ID)
		reply(w, obj{})
		return
	}
	switch {
	case run == nil || in.ID <= 0:
		refuse(w, http.StatusBadRequest, errors.New("mate has no such action on the board"))
	case s.Act == nil:
		refuse(w, http.StatusForbidden, errors.New("this page only looks: mate app runs without --act"))
	default:
		out, err := run(r.Context(), p.ProjectID, in.ID)
		if err != nil {
			refuse(w, http.StatusConflict, err)
			return
		}
		reply(w, out)
	}
}

// okayWork is the captain's tick. It says for how long it can be taken back:
// the time the Mate's host holds it, or none where no host runs and the core
// wrote it at once.
func (s *Server) okayWork(ctx context.Context, project string, id int) (obj, error) {
	said, err := s.Act(ctx, coreapi.ActionRequest{Action: coreapi.ActionOkayWork, Target: project, TargetKind: "project", Input: strconv.Itoa(id)})
	if err != nil {
		return nil, err
	}
	left := time.Duration(0)
	if slices.ContainsFunc(s.work(project), func(w matehost.Work) bool { return w.ID == id && w.Status == matehost.WorkDone }) {
		s.heard(ctx, project, func(now mateNow) bool {
			held, ok := now.ticked(id)
			if ok {
				left = time.Until(held.Due)
			}
			return ok
		})
	}
	return obj{"said": said, "undoMs": max(0, left.Milliseconds())}, nil
}

func (s *Server) undoOkay(ctx context.Context, project string, id int) (obj, error) {
	held, ok := s.live.mate(s.ctx, s.MateDir(project)).ticked(id)
	if !ok {
		return nil, matehost.ErrNotHeld
	}
	said, err := s.Act(ctx, coreapi.ActionRequest{Action: coreapi.ActionUndo, Target: project, TargetKind: "project", Input: strconv.Itoa(held.ID)})
	if err != nil {
		return nil, err
	}
	s.heard(ctx, project, func(now mateNow) bool { _, still := now.ticked(id); return !still })
	return obj{"said": said}, nil
}

// heard waits for the Mate's events to tell what its host has just done, so
// the board read next has it. They come right after; it gives up on a host
// that is not listened to yet.
func (s *Server) heard(ctx context.Context, project string, told func(mateNow) bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for {
		changed := s.live.changed()
		if told(s.live.mate(s.ctx, s.MateDir(project))) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// askAgain brings back a question the captain put aside in the chat.
func (s *Server) askAgain(project string, news int) {
	s.mu.Lock()
	delete(s.aside["mate."+project], news)
	s.mu.Unlock()
	s.live.poke()
}
