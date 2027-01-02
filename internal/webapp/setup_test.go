package webapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/onboard"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// pageCall is the page asking its server, from site.
func pageCall(t *testing.T, s http.Handler, method, target, body, site string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, "http://127.0.0.1:7790"+target, strings.NewReader(body))
	if site != "" {
		r.Header.Set("Sec-Fetch-Site", site)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// oneProject is a workspace with Project p, whose Mate offers can.
func oneProject(can ...string) coreapi.LoadFunc {
	return func(context.Context) (query.Snapshot, error) {
		p := query.ProjectNode{ProjectID: "p", Name: "p"}
		for _, a := range can {
			p.Mate.Actions = append(p.Mate.Actions, query.ActionAvailability{Action: a, Available: true})
		}
		return query.Snapshot{Projects: []query.ProjectNode{p}}, nil
	}
}

func TestAMateThatIsOffIsTurnedOnFromItsPage(t *testing.T) {
	var did []coreapi.ActionRequest
	refusal := error(nil)
	o := Options{Log: func(string) {}, UI: fstest.MapFS{}, MateDir: func(string) string { return t.TempDir() },
		Snapshot: oneProject("onboard"),
		Act: func(_ context.Context, r coreapi.ActionRequest) (string, error) {
			did = append(did, r)
			return "Mate p is running", refusal
		}}
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	const where, body = "/api/mate/mate", `{"thread":"mate.p"}`
	if code, got := pageCall(t, s, "GET", where+"?thread=mate.p", "", ""); code != 200 || got["off"] != true || got["can"] != true {
		t.Errorf("a Mate that never ran: %d %v", code, got)
	}
	if code, _ := pageCall(t, s, "POST", where, body, "cross-site"); code != http.StatusForbidden {
		t.Errorf("another site's press: %d", code)
	}
	if code, _ := pageCall(t, s, "POST", where, `{"thread":"crew.p.c"}`, "same-origin"); code != http.StatusBadRequest {
		t.Errorf("a Crew: %d", code)
	}
	if len(did) != 0 {
		t.Fatalf("the core was asked for %+v", did)
	}
	if code, got := pageCall(t, s, "POST", where, body, "same-origin"); code != 200 || got["said"] != "Mate p is running" {
		t.Errorf("%d %v", code, got)
	}
	if want := (coreapi.ActionRequest{Action: coreapi.ActionResume, Target: "p", TargetKind: "project"}); len(did) != 1 || did[0] != want {
		t.Errorf("the core was asked for %+v", did)
	}
	refusal = errors.New("no such harness")
	if code, got := pageCall(t, s, "POST", where, body, "same-origin"); code != http.StatusConflict || got["error"] != "no such harness" {
		t.Errorf("a refusal: %d %v", code, got)
	}

	refusal = errors.New(mateIsOff + " · start it first")
	srv := httptest.NewServer(s)
	defer srv.Close()
	read := ask(t, srv, "orchestration.dispatchCommand", `{"type":"message.dispatch","commandId":"k","threadId":"mate.p","messageId":"m","text":"hi"}`)
	if said, _ := json.Marshal(read()); !strings.Contains(string(said), "Mate đang tắt") {
		t.Errorf("a message to a Mate that is off: %s", said)
	}

	// It is in the list although it never ran, so its page opens.
	list, err := s.shell(t.Context())
	if err != nil || len(list["threads"].([]any)) != 1 {
		t.Errorf("the list holds %v, %v", list["threads"], err)
	}

	o.Act, o.Snapshot = nil, oneProject("restart_mate")
	if s, err = New(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	if _, got := pageCall(t, s, "GET", where+"?thread=mate.p", "", ""); got["off"] != false || got["can"] != false {
		t.Errorf("a Mate that runs: %v", got)
	}
	if code, _ := pageCall(t, s, "POST", where, body, "same-origin"); code != http.StatusForbidden {
		t.Errorf("a page that only looks started a Mate: %d", code)
	}
}

func TestAProjectIsAddedFromThePage(t *testing.T) {
	root := t.TempDir()
	if _, err := store.Init(root, store.Defaults{MateHarness: "m", CrewHarness: "c"}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var did []coreapi.Action
	s, err := New(t.Context(), Options{Root: root, Log: func(string) {}, UI: fstest.MapFS{},
		Snapshot: oneProject(), Setup: onboard.New(t.Context(), onboard.Options{Env: func(context.Context) []string { return os.Environ() }}),
		Act: func(_ context.Context, r coreapi.ActionRequest) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			did = append(did, r.Action)
			return "", nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	const where, add = "/api/mate/setup", `{"do":"add","from":"none","name":"shop"}`
	if code, _ := pageCall(t, s, "POST", where, add, "cross-site"); code != http.StatusForbidden {
		t.Errorf("another site's Project: %d", code)
	}
	if code, got := pageCall(t, s, "POST", where, `{"do":"rm -rf"}`, "same-origin"); code != http.StatusConflict {
		t.Errorf("no such step: %d %v", code, got)
	}
	if code, got := pageCall(t, s, "POST", where, `{"do":"add","from":"none","name":"Cửa hàng"}`, "same-origin"); code != http.StatusConflict || !strings.Contains(got["error"].(string), "tên dự án") {
		t.Errorf("a name no Project has: %d %v", code, got)
	}
	if code, got := pageCall(t, s, "POST", where, add, "same-origin"); code != 200 {
		t.Fatalf("%d %v", code, got)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		_, got := pageCall(t, s, "GET", where, "", "")
		adding, _ := got["adding"].(map[string]any)
		if adding["done"] == true {
			if adding["added"] != true || adding["error"] != nil || got["can"] != true {
				t.Errorf("it ended as %v", got)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatalf("it never ends: %v", got)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(did) < 2 || did[0] != coreapi.ActionOnboard || did[1] != coreapi.ActionResume {
		t.Errorf("the core was asked for %v", did)
	}
}
