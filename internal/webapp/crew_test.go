package webapp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/query"
)

func TestTheCaptainMergesACrewFromThePage(t *testing.T) {
	var did []coreapi.ActionRequest
	refusal := error(nil)
	dir := t.TempDir()
	s, err := New(t.Context(), Options{Log: func(string) {}, UI: fstest.MapFS{},
		MateDir: func(string) string { return dir }, CrewDir: func(string, string) string { return dir },
		LandsByPR:  func(_, crew string) bool { return crew == "c" },
		CompactsAt: func(string, string) (int, int, bool) { return 400_000, 200_000, true },
		Act: func(_ context.Context, r coreapi.ActionRequest) (string, error) {
			did = append(did, r)
			return "p/c: merged", refusal
		},
		Snapshot: func(context.Context) (query.Snapshot, error) {
			c := query.CrewNode{CrewID: "c", Actions: []query.ActionAvailability{
				{Action: "stop", Available: true}, {Action: "repair", Available: true}, {Action: "restart_crew"}, {Action: "merge", Available: true}}}
			c.Repo.Value.DefaultBranch = "main"
			return query.Snapshot{Projects: []query.ProjectNode{{ProjectID: "p", Crews: []query.CrewNode{c}}}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, target, body, site string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:7790"+target, strings.NewReader(body))
		if site != "" {
			r.Header.Set("Sec-Fetch-Site", site)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		out, _ := io.ReadAll(w.Result().Body)
		return w.Code, strings.TrimSpace(string(out))
	}

	if code, got := call(http.MethodGet, "/api/mate/crew?thread=crew.p.c", "", ""); code != 200 || got != `{"base":"main","can":["stop","merge"],"compact":{"own":400000,"standard":200000},"pr":true}` {
		t.Errorf("a Crew: %d %s", code, got)
	}
	if _, got := call(http.MethodGet, "/api/mate/crew?thread=mate.p", "", ""); got != `{"can":[]}` {
		t.Errorf("a Mate: %s", got)
	}

	const merge = `{"thread":"crew.p.c","action":"merge"}`
	if code, _ := call(http.MethodPost, "/api/mate/crew", merge, "cross-site"); code != http.StatusForbidden {
		t.Errorf("another site's merge: %d", code)
	}
	for _, bad := range []string{`{"thread":"mate.p","action":"stop"}`, `{"thread":"crew.p.c","action":"repair"}`} {
		if code, _ := call(http.MethodPost, "/api/mate/crew", bad, "same-origin"); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if len(did) != 0 {
		t.Fatalf("the core was asked for %+v", did)
	}
	code, got := call(http.MethodPost, "/api/mate/crew", merge, "same-origin")
	if code != 200 || got != `{"said":"p/c: merged"}` || len(did) != 1 || did[0] != (coreapi.ActionRequest{Action: coreapi.ActionMerge, Target: "p", TargetKind: "crew", Crew: "c"}) {
		t.Errorf("%d %s, and the core was asked for %+v", code, got, did)
	}
	refusal = errors.New("needs-rebase: main has moved on")
	if code, got := call(http.MethodPost, "/api/mate/crew", merge, "same-origin"); code != http.StatusConflict || !strings.Contains(got, "needs-rebase") {
		t.Errorf("a refusal: %d %s", code, got)
	}
	refusal = nil
	call(http.MethodPost, "/api/mate/crew", `{"thread":"crew.p.c","action":"rebase"}`, "same-origin")
	if last := did[len(did)-1]; last.Action != coreapi.ActionReply || last.Crew != "c" || !strings.Contains(last.Input, "Rebase it onto the local main") {
		t.Errorf("a rebase asks the core for %+v", last)
	}
	call(http.MethodPost, "/api/mate/crew", `{"thread":"crew.p.c","action":"context","tokens":500000}`, "same-origin")
	if last := did[len(did)-1]; last != (coreapi.ActionRequest{Action: coreapi.ActionCrewContext, Target: "p", TargetKind: "crew", Crew: "c", Input: "500000"}) {
		t.Errorf("a threshold asks the core for %+v", last)
	}

	if _, got := call(http.MethodGet, "/api/mate/project", "", ""); got != `{"can":true}` {
		t.Errorf("a Project: %s", got)
	}
	n := len(did)
	for body, site := range map[string]string{`{"project":"p","action":"delete"}`: "cross-site", `{"project":"p","action":"stop"}`: "same-origin", `{"action":"delete"}`: "same-origin"} {
		if code, _ := call(http.MethodPost, "/api/mate/project", body, site); code < 400 || len(did) != n {
			t.Errorf("%s from %s: %d", body, site, code)
		}
	}
	for action, want := range map[string]coreapi.Action{"restart": coreapi.ActionForceRestart, "remove": coreapi.ActionRemoveProject, "delete": coreapi.ActionDeleteProject} {
		code, _ := call(http.MethodPost, "/api/mate/project", `{"project":"p","action":"`+action+`"}`, "same-origin")
		if last := did[len(did)-1]; code != 200 || last != (coreapi.ActionRequest{Action: want, Target: "p", TargetKind: "project"}) {
			t.Errorf("%s: %d, and the core was asked for %+v", action, code, last)
		}
	}
}
