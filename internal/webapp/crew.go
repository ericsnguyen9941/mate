package webapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/query"
)

// What the page may do to a Crew beside talking to it: merge its branch,
// start it over, close it, set when it compacts. T3 Code has no such calls, so these are mate's
// own (scripts/webui/MateCrewActions.tsx). Each is the core's action, whose
// checks and words are those of the command line.

// rebase is no action of the core's: it is what a merge refused with
// needs-rebase tells the captain to say to the Crew, said for them.
const rebase = "rebase"

// crewActions are the ones the page has a control for.
var crewActions = map[string]coreapi.Action{
	"merge": coreapi.ActionMerge, "restart_crew": coreapi.ActionRestartCrew, "stop": coreapi.ActionStop,
	"context": coreapi.ActionCrewContext,
}

// crewHandler answers both calls. Merging must not be another site's to ask
// for, and a plain form can post to 127.0.0.1 from any page.
func (s *Server) crewHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/mate/crew", s.serveCrew)
	mux.HandleFunc("POST /api/mate/crew", s.actOnCrew)
	return http.NewCrossOriginProtection().Handler(mux)
}

// serveCrew says what can be done to a Crew now.
func (s *Server) serveCrew(w http.ResponseWriter, r *http.Request) {
	project, crew, _ := parseThread(r.URL.Query().Get("thread"))
	c, open, err := s.openCrew(r.Context(), project, crew)
	switch {
	case err != nil:
		refuse(w, http.StatusServiceUnavailable, err)
	case !open:
		reply(w, obj{"can": []string{}}) // a Mate, or a Crew that has closed
	default:
		out := obj{"base": c.Repo.Value.DefaultBranch, "can": s.can(c), "pr": s.LandsByPR != nil && s.LandsByPR(project, crew)}
		if old := s.chats("crew." + project + "." + crew); old != nil {
			out["chats"] = old
		}
		if s.CompactsAt != nil && s.Act != nil {
			if own, standard, ok := s.CompactsAt(project, crew); ok {
				out["compact"] = obj{"own": own, "standard": standard}
			}
		}
		reply(w, out)
	}
}

func (s *Server) openCrew(ctx context.Context, project, crew string) (query.CrewNode, bool, error) {
	snap, err := s.Snapshot(ctx)
	for _, p := range snap.Projects {
		for _, c := range p.Crews {
			if p.ProjectID == project && c.CrewID == crew {
				return c, true, err
			}
		}
	}
	return query.CrewNode{}, false, err
}

func (s *Server) can(c query.CrewNode) []string {
	can := []string{}
	for _, a := range c.Actions {
		if _, ok := crewActions[a.Action]; ok && a.Available && s.Act != nil {
			can = append(can, a.Action)
		}
	}
	return can
}

func (s *Server) actOnCrew(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Thread, Action string
		Tokens         int // of a context
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&in); err != nil {
		refuse(w, http.StatusBadRequest, err)
		return
	}
	project, crew, ok := parseThread(in.Thread)
	action, known := crewActions[in.Action]
	req := coreapi.ActionRequest{Action: action, Target: project, TargetKind: "crew", Crew: crew}
	ctx := r.Context()
	if in.Action == "context" {
		// A page that is closed half-way leaves no Crew with its agent ended.
		req.Input, ctx = strconv.Itoa(in.Tokens), context.WithoutCancel(ctx)
	}
	if in.Action == rebase {
		c, open, _ := s.openCrew(r.Context(), project, crew)
		known, req.Action, req.TargetKind = open, coreapi.ActionReply, "project"
		req.Input = fmt.Sprintf("Your branch is to be merged, but %[1]s has moved on. Rebase it onto the local %[1]s, check your work again, and hand back with wait-mate.", c.Repo.Value.DefaultBranch)
	}
	switch {
	case !ok || crew == "" || !known:
		refuse(w, http.StatusBadRequest, errors.New("mate has no such action on a Crew"))
	case s.Act == nil:
		refuse(w, http.StatusForbidden, errors.New("this page only looks: mate app runs without --act"))
	default:
		said, err := s.Act(ctx, req)
		if err != nil {
			refuse(w, http.StatusConflict, err)
			return
		}
		reply(w, obj{"said": said})
	}
}

func refuse(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(obj{"error": err.Error()})
}
