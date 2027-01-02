package webapp

import (
	"context"
	"errors"
	"net/http"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
)

// What the page's menu on a Project asks for (scripts/webui/MateMenu.tsx):
// its agents started again, or the Project out of the workspace, with what
// mate kept of it or without. T3 Code has no such calls, so they are mate's
// own.

var projectActions = map[string]coreapi.Action{
	"restart": coreapi.ActionForceRestart, "remove": coreapi.ActionRemoveProject, "delete": coreapi.ActionDeleteProject,
}

func (s *Server) projectHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/mate/project", func(w http.ResponseWriter, r *http.Request) {
		out := obj{"can": s.Act != nil}
		if old := s.chats("mate." + r.URL.Query().Get("project")); old != nil {
			out["chats"] = old
		}
		reply(w, out)
	})
	mux.HandleFunc("POST /api/mate/project", s.actOnProject)
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *Server) actOnProject(w http.ResponseWriter, r *http.Request) {
	var in struct{ Project, Action string }
	if !s.may(w, r, &in) {
		return
	}
	action, known := projectActions[in.Action]
	if !known || in.Project == "" {
		refuse(w, http.StatusBadRequest, errors.New("mate has no such action on a Project"))
		return
	}
	// A page that is closed half-way leaves no Project with its agents ended.
	said, err := s.Act(context.WithoutCancel(r.Context()), coreapi.ActionRequest{Action: action, Target: in.Project, TargetKind: "project"})
	if err != nil {
		refuse(w, http.StatusConflict, err)
		return
	}
	reply(w, obj{"said": said})
}
