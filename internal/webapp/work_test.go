package webapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/matehost"
)

// workLab is a mateLab whose Mate keeps a board: two rows going on, one that
// waits on the first question, and two done.
func workLab(t *testing.T, act coreapi.ActionFunc) (*Server, string) {
	t.Helper()
	s := mateLab(t, act, nil, question(nine), question(nine.Add(time.Hour)))
	path := matehost.WorkPath(s.MateDir("p"))
	for i, title := range []string{"Login page", "Dark mode", "Payment", "Logo", "Search"} {
		if _, err := matehost.AddWork(path, matehost.WorkAssigned, title, "", nine.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	for _, err := range []error{
		matehost.ProgressWork(path, 1, "Form is in", nine.Add(time.Hour)),
		matehost.WaitWork(path, 3, 1, "Which one?", nine.Add(time.Hour)),
		matehost.DoneWork(path, 4, "On main", nine.Add(2*time.Hour)),
		matehost.DoneWork(path, 5, "", nine.Add(3*time.Hour)),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return s, path
}

func callWork(t *testing.T, s *Server, method, query, body, site string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, "http://127.0.0.1:7790/api/mate/work"+query, strings.NewReader(body))
	r.Header.Set("Sec-Fetch-Site", site)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	out := map[string]any{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil && w.Code != http.StatusForbidden {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	return w.Code, out
}

// titles reads the board and says what each list has, in its order.
func titles(t *testing.T, s *Server) string {
	t.Helper()
	code, got := callWork(t, s, http.MethodGet, "?project=p", "", "same-origin")
	if code != http.StatusOK {
		t.Fatalf("the board: %d %v", code, got)
	}
	var lists []string
	for _, name := range []string{"asks", "working", "done"} {
		row := []string{}
		for _, v := range got[name].([]any) {
			v := v.(map[string]any)
			last, _ := v["last"].(string)
			row = append(row, strings.TrimSpace(strconv.Itoa(int(v["id"].(float64)))+" "+last))
		}
		lists = append(lists, name+": "+strings.Join(row, ", "))
	}
	return strings.Join(lists, "; ")
}

func TestTheBoardIsTheMatesOwnNewestFirst(t *testing.T) {
	s, path := workLab(t, nil)
	if got, want := titles(t, s), "asks: 2, 1; working: 1 Form is in, 2; done: 5, 4 On main"; got != want {
		t.Errorf("the board has %s, want %s", got, want)
	}
	_, got := callWork(t, s, http.MethodGet, "?project=p", "", "same-origin")
	if last := got["lastDone"].(map[string]any); last["title"] != "Search" || last["at"] != stamp(nine.Add(3*time.Hour)) {
		t.Errorf("done last: %v", last)
	}
	if got["crews"] != 1.0 || got["act"] != false {
		t.Errorf("crews %v, act %v", got["crews"], got["act"])
	}
	// Ticked off it is still what was done last, and off the board.
	if err := matehost.OkayWork(path, 5, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, want := titles(t, s), "asks: 2, 1; working: 1 Form is in, 2; done: 4 On main"; got != want {
		t.Errorf("after a tick the board has %s, want %s", got, want)
	}
	if _, got := callWork(t, s, http.MethodGet, "?project=p", "", "same-origin"); got["lastDone"].(map[string]any)["title"] != "Search" {
		t.Errorf("done last: %v", got["lastDone"])
	}
	if code, _ := callWork(t, s, http.MethodGet, "?project=../p", "", "same-origin"); code != http.StatusNotFound {
		t.Errorf("a Project that is not there: %d", code)
	}
}

func TestATickGoesThroughTheCoreAndCanBeTakenBack(t *testing.T) {
	var s *Server
	var did []coreapi.ActionRequest
	s, _ = workLab(t, func(_ context.Context, r coreapi.ActionRequest) (string, error) {
		did = append(did, r)
		ev := matehost.Event{Seq: int64(len(did))}
		if r.Action == coreapi.ActionOkayWork {
			ev.State.Held = []matehost.Held{{ID: 7, Kind: matehost.HeldOkay, Work: 4, Due: time.Now().Add(matehost.UndoDelay)}}
		}
		now(s, ev)
		return "said", nil
	})
	before := titles(t, s)
	const tick, undo = `{"project":"p","action":"okay","id":4}`, `{"project":"p","action":"undo","id":4}`
	if code, _ := callWork(t, s, http.MethodPost, "", tick, "cross-site"); code != http.StatusForbidden || len(did) != 0 {
		t.Errorf("another site's tick: %d, and the core was asked for %+v", code, did)
	}
	if code, _ := callWork(t, s, http.MethodPost, "", undo, "same-origin"); code != http.StatusConflict || len(did) != 0 {
		t.Errorf("an undo of nothing: %d, and the core was asked for %+v", code, did)
	}
	code, got := callWork(t, s, http.MethodPost, "", tick, "same-origin")
	if want := (coreapi.ActionRequest{Action: coreapi.ActionOkayWork, Target: "p", TargetKind: "project", Input: "4"}); code != http.StatusOK || len(did) != 1 || did[0] != want {
		t.Fatalf("%d %v, and the core was asked for %+v", code, got, did)
	}
	if ms := got["undoMs"].(float64); ms <= 0 || ms > float64(matehost.UndoDelay.Milliseconds()) {
		t.Errorf("it can be taken back for %v ms", ms)
	}
	if got := titles(t, s); strings.Contains(got, "On main") {
		t.Errorf("ticked, the board still has %s", got)
	}
	if code, _ := callWork(t, s, http.MethodPost, "", undo, "same-origin"); code != http.StatusOK || did[1] != (coreapi.ActionRequest{Action: coreapi.ActionUndo, Target: "p", TargetKind: "project", Input: "7"}) {
		t.Errorf("%d, and the core was asked for %+v", code, did)
	}
	if got := titles(t, s); got != before {
		t.Errorf("taken back, the board has %s, want %s", got, before)
	}
}

func TestAnAnswerOnItsWayIsOffTheBoard(t *testing.T) {
	s, _ := workLab(t, nil)
	titles(t, s) // listens to the Mate's host from here on
	now(s, matehost.Event{Seq: 1, State: matehost.State{Held: []matehost.Held{{ID: 3, Kind: matehost.HeldAnswer, News: 1}}}})
	if got := titles(t, s); !strings.HasPrefix(got, "asks: 2;") {
		t.Errorf("the board has %s", got)
	}
}

func TestATickWithNoHostIsFinal(t *testing.T) {
	var path string
	var s *Server
	s, path = workLab(t, func(context.Context, coreapi.ActionRequest) (string, error) {
		return "said", matehost.OkayWork(path, 4, time.Now())
	})
	if code, got := callWork(t, s, http.MethodPost, "", `{"project":"p","action":"okay","id":4}`, "same-origin"); code != http.StatusOK || got["undoMs"] != 0.0 {
		t.Errorf("%d %v", code, got)
	}
}

func TestTheBoardOfAPageWithNoActOnlyLooks(t *testing.T) {
	s, _ := workLab(t, nil)
	for _, action := range []string{"okay", "undo"} {
		if code, _ := callWork(t, s, http.MethodPost, "", `{"project":"p","action":"`+action+`","id":4}`, "same-origin"); code != http.StatusForbidden {
			t.Errorf("%s: %d", action, code)
		}
	}
	if code, _ := callWork(t, s, http.MethodPost, "", `{"project":"p","action":"drop","id":4}`, "same-origin"); code != http.StatusBadRequest {
		t.Errorf("an action the board has not got: %d", code)
	}
}

func TestTheBoardAsksAgainWhatWasPutAside(t *testing.T) {
	s, _ := workLab(t, nil)
	for _, id := range []string{"mate.p.news1", "mate.p.news2"} {
		if err := s.command(t.Context(), command{Type: "thread.user-input.dismiss", ThreadID: "mate.p", RequestID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if open(t, s).pending() != nil || !strings.HasPrefix(titles(t, s), "asks: 2, 1;") {
		t.Fatalf("pending %v, the board %s", open(t, s).pending(), titles(t, s))
	}
	if code, _ := callWork(t, s, http.MethodPost, "", `{"project":"p","action":"ask","id":2}`, "same-origin"); code != http.StatusOK {
		t.Errorf("asked again: %d", code)
	}
	if asks, _ := open(t, s).pending().(obj); asks["id"] != "mate.p.news2" {
		t.Errorf("pending = %v, want the second question", asks)
	}
}
