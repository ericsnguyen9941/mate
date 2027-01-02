package webapp

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/onboard"
	"github.com/nguyenngocanh94/mate/internal/query"
)

// What the page does before there is a talk: see that the machine has what
// mate needs, make the workspace, add a Project, and turn a Mate on
// (docs/plans/app-design.md, 4.3). These are mate's own calls, like the
// Crew's (crew.go), and guarded like them: a POST is refused when another
// site asks for it, and on a page that only looks.

var errOnlyLooks = errors.New("trang này chỉ để xem, vì mate app chạy không có --act")

// setupHandler answers about the setup (internal/onboard).
func (s *Server) setupHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/mate/setup", s.serveSetup)
	mux.HandleFunc("POST /api/mate/setup", s.doSetup)
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *Server) serveSetup(w http.ResponseWriter, _ *http.Request) {
	reply(w, struct {
		onboard.State
		Can bool `json:"can"`
	}{s.Setup.Now(), s.Act != nil})
}

// doSetup runs one step, named by do. None takes a command line: a step
// runs what internal/onboard has for it.
func (s *Server) doSetup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Do, Tool string
		onboard.AddRequest
	}
	if !s.may(w, r, &in) {
		return
	}
	var err error
	switch in.Do {
	case "check":
		s.Setup.Check()
	case "signin":
		err = s.Setup.SignIn(in.Tool)
	case "stop-signin":
		s.Setup.StopSignIn()
	case "install":
		err = s.Setup.Install()
	case "workspace":
		err = s.Setup.MakeWorkspace(in.Path)
	case "repos":
		repos, err := s.Setup.Repos(r.Context())
		if err != nil {
			refuse(w, http.StatusConflict, err)
			return
		}
		reply(w, obj{"repos": repos})
		return
	case "add":
		err = s.Setup.Add(in.AddRequest)
	case "cancel":
		err = s.Setup.Cancel()
	default:
		err = errors.New("mate has no such step")
	}
	if err != nil {
		refuse(w, http.StatusConflict, err)
		return
	}
	s.serveSetup(w, r)
}

// may reads a POST's body into in, or says why it may not be done.
func (s *Server) may(w http.ResponseWriter, r *http.Request, in any) bool {
	if s.Act == nil {
		refuse(w, http.StatusForbidden, errOnlyLooks)
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(in); err != nil {
		refuse(w, http.StatusBadRequest, err)
		return false
	}
	return true
}

// mateHandler answers whether a Project's Mate is on and has been given any
// work, and turns it on.
func (s *Server) mateHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/mate/mate", s.serveMate)
	mux.HandleFunc("POST /api/mate/mate", s.startMate)
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *Server) serveMate(w http.ResponseWriter, r *http.Request) {
	project, crew, ok := parseThread(r.URL.Query().Get("thread"))
	if !ok || crew != "" {
		refuse(w, http.StatusBadRequest, errors.New("mate has no such Mate"))
		return
	}
	snap, err := s.Snapshot(r.Context())
	i := slices.IndexFunc(snap.Projects, func(p query.ProjectNode) bool { return p.ProjectID == project })
	if err != nil || i < 0 {
		refuse(w, http.StatusServiceUnavailable, cmp.Or(err, errors.New("mate has no such Project")))
		return
	}
	p := snap.Projects[i]
	off, empty, chats := mateOff(p), s.mate(p).fresh, s.chats("mate."+project)
	out := obj{"off": off, "can": off && s.Act != nil, "fresh": empty && len(chats) == 0, "source": len(p.Repos.Value) > 0}
	if empty && len(chats) > 0 {
		out["last"] = chats[0]
	}
	reply(w, out)
}

// mateIsOff is how the core refuses what only a running Mate takes.
const mateIsOff = "the Mate is not running"

// mateOff reports whether the core would start the Project's Mate: what it
// offers on one that does not run, by whatever name.
func mateOff(p query.ProjectNode) bool {
	return slices.ContainsFunc(slices.Concat(p.Actions, p.Mate.Actions), func(a query.ActionAvailability) bool {
		switch coreapi.Action(a.Action) {
		case coreapi.ActionStart, coreapi.ActionResume, coreapi.ActionOnboard:
			return a.Available
		}
		return false
	})
}

func (s *Server) startMate(w http.ResponseWriter, r *http.Request) {
	var in struct{ Thread string }
	if !s.may(w, r, &in) {
		return
	}
	project, crew, ok := parseThread(in.Thread)
	if !ok || crew != "" {
		refuse(w, http.StatusBadRequest, errors.New("mate has no such Mate"))
		return
	}
	said, err := s.Act(r.Context(), onboard.Start(project))
	if err != nil {
		refuse(w, http.StatusConflict, err)
		return
	}
	reply(w, obj{"said": said})
}
