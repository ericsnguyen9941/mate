package webapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/query"
)

// lab is a Server over one project with a Crew whose log is lines.
func lab(t *testing.T, act coreapi.ActionFunc, lines ...string) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(t.Context(), Options{Root: dir, Act: act, Log: func(string) {},
		MateDir: func(string) string { return filepath.Join(dir, "mate") },
		CrewDir: func(string, string) string { return dir },
		UI:      fstest.MapFS{"index.html": {Data: []byte("page")}},
		Snapshot: func(context.Context) (query.Snapshot, error) {
			return query.Snapshot{Projects: []query.ProjectNode{{ProjectID: "p", Name: "p", Crews: []query.CrewNode{
				{CrewID: "c", Task: "Two notes", HarnessKind: "claude", Status: query.CrewWorking}}}}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv, dir
}

// ask opens a socket, sends one request and returns a reader of its answers.
func ask(t *testing.T, srv *httptest.Server, method, payload string) func() map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(1 << 20)
	t.Cleanup(func() { _ = ws.CloseNow() })
	// The page's ids are numbers.
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"_tag":"Request","id":7,"tag":"`+method+`","payload":`+payload+`,"headers":[]}`)); err != nil {
		t.Fatal(err)
	}
	return func() map[string]any {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		if v["requestId"] != float64(7) {
			t.Fatalf("requestId = %v, want 7 as it was sent", v["requestId"])
		}
		return v
	}
}

const (
	asked = `{"at":"2026-12-31T09:00:00Z","kind":"asked","id":"a","text":"Do it"}`
	step  = `{"at":"2026-12-31T09:00:01Z","kind":"step","id":"s","name":"Bash","text":"ls"}`
	steer = `{"at":"2026-12-31T09:00:02Z","kind":"asked","id":"b","text":"And this"}`
	said  = `{"at":"2026-12-31T09:00:03Z","kind":"said","text":"Done"}`
	ended = `{"at":"2026-12-31T09:00:04Z","kind":"turn_end"}`
)

func TestACrewsLogIsAThreadThatGrows(t *testing.T) {
	srv, dir := lab(t, nil, asked, step, steer)
	next := ask(t, srv, "orchestration.subscribeThread", `{"threadId":"crew.p.c"}`)
	item := next()["values"].([]any)[0].(map[string]any)
	p := item["projection"].(map[string]any)
	var kinds []string
	for _, it := range p["turnItems"].([]any) {
		it := it.(map[string]any)
		kind := it["type"].(string) + " " + it["status"].(string)
		if intent, ok := it["inputIntent"].(string); ok {
			kind += " " + intent
		}
		kinds = append(kinds, kind)
	}
	want := "user_message completed turn_start, command_execution running, user_message completed steer"
	if got := strings.Join(kinds, ", "); got != want || len(p["runs"].([]any)) != 1 {
		t.Fatalf("items = %s in %d runs, want %s in 1", got, len(p["runs"].([]any)), want)
	}
	if mark := next()["values"].([]any)[0].(map[string]any); mark["kind"] != "synchronized" {
		t.Fatalf("after the snapshot came %v, want synchronized", mark["kind"])
	}

	f, err := os.OpenFile(filepath.Join(dir, "agent.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(said + "\n" + ended + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	var events []string
	for len(events) < 4 {
		ev := next()["values"].([]any)[0].(map[string]any)["event"].(map[string]any)
		status, _ := ev["payload"].(map[string]any)["status"].(string)
		events = append(events, strings.TrimSpace(ev["type"].(string)+" "+status))
	}
	want = "run.updated completed, message.updated, turn-item.updated completed, turn-item.updated completed"
	if got := strings.Join(events, ", "); got != want {
		t.Fatalf("events = %s, want %s", got, want)
	}
}

func TestAMessageKeepsThePagesID(t *testing.T) {
	got := make(chan coreapi.ActionRequest, 1)
	srv, dir := lab(t, func(_ context.Context, r coreapi.ActionRequest) (string, error) { got <- r; return "", nil }, asked, ended)
	next := ask(t, srv, "orchestration.dispatchCommand", `{"type":"message.dispatch","commandId":"k","threadId":"crew.p.c","messageId":"mine","text":"And this"}`)
	if exit := next()["exit"].(map[string]any); exit["_tag"] != "Success" {
		t.Fatalf("exit = %v", exit)
	}
	if r := <-got; r.Action != coreapi.ActionReply || r.Target != "p" || r.Crew != "c" || r.Input != "And this" {
		t.Fatalf("request = %+v", r)
	}
	line := strings.Replace(steer, "2026-12-31T09:00:02Z", time.Now().UTC().Format(time.RFC3339Nano), 1)
	if err := os.WriteFile(filepath.Join(dir, "agent.jsonl"), []byte(asked+"\n"+ended+"\n"+line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	next = ask(t, srv, "orchestration.getThreadProjection", `{"threadId":"crew.p.c"}`)
	messages := next()["exit"].(map[string]any)["value"].(map[string]any)["messages"].([]any)
	if id := messages[len(messages)-1].(map[string]any)["id"]; id != "mine" {
		t.Fatalf("the message's id = %v, want the page's own", id)
	}
}

func TestAPageWithNoActOnlyLooks(t *testing.T) {
	srv, _ := lab(t, nil, asked)
	next := ask(t, srv, "orchestration.dispatchCommand", `{"type":"message.dispatch","commandId":"k","threadId":"crew.p.c","messageId":"m","text":"x"}`)
	if exit := next()["exit"].(map[string]any); exit["_tag"] != "Failure" {
		t.Fatalf("exit = %v, want a refusal", exit)
	}
}

func TestACommandAskedTwiceRunsOnce(t *testing.T) {
	var runs atomic.Int32
	srv, _ := lab(t, func(context.Context, coreapi.ActionRequest) (string, error) { runs.Add(1); return "", nil }, asked)
	for range 2 {
		next := ask(t, srv, "orchestration.dispatchCommand", `{"type":"message.dispatch","commandId":"k","threadId":"crew.p.c","messageId":"m","text":"x","attachments":[]}`)
		if exit := next()["exit"].(map[string]any); exit["_tag"] != "Success" {
			t.Fatalf("exit = %v", exit)
		}
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("the message was sent %d times, want once", n)
	}
}

func TestAMessageWithAFileIsRefusedWhole(t *testing.T) {
	for _, extra := range []string{`"attachments":[{"type":"image"}]`, `"attachments":[],"context":{"version":1,"records":[{"contextId":"a"}]}`} {
		srv, _ := lab(t, func(context.Context, coreapi.ActionRequest) (string, error) { t.Error("it was sent"); return "", nil }, asked)
		next := ask(t, srv, "orchestration.dispatchCommand", `{"type":"message.dispatch","commandId":"k","threadId":"crew.p.c","messageId":"m","text":"x",`+extra+`}`)
		if exit := next()["exit"].(map[string]any); exit["_tag"] != "Failure" {
			t.Fatalf("%s: exit = %v, want a refusal", extra, exit)
		}
	}
}

func TestStreamsShareASnapshot(t *testing.T) {
	loads := 0
	c := &snapshots{load: func(context.Context) (query.Snapshot, error) { loads++; return query.Snapshot{}, nil }}
	for range 3 {
		_, _ = c.get(t.Context())
	}
	if loads != 1 {
		t.Errorf("three readers made %d snapshots", loads)
	}
	if c.stale(); loads != 1 {
		t.Error("it was read with nobody asking")
	}
	if _, _ = c.get(t.Context()); loads != 2 {
		t.Error("what an action did waits")
	}
}

func TestAnotherHostNameIsRefused(t *testing.T) {
	srv, _ := lab(t, nil, asked)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/orchestration/shell", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "evil.example:7790"
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", res.StatusCode)
	}
}

// The page puts the newest Crew first, which it knows by createdAt.
func TestCrewIsAsOldAsItsOpening(t *testing.T) {
	dir, at := t.TempDir(), time.Date(2026, 12, 22, 2, 23, 17, 0, time.UTC)
	s, err := New(t.Context(), Options{Root: dir, Log: func(string) {}, UI: fstest.MapFS{},
		MateDir:  func(string) string { return dir },
		CrewDir:  func(string, string) string { return dir },
		OpenedAt: func(project, crew string) time.Time { return at },
		Snapshot: func(context.Context) (query.Snapshot, error) {
			return query.Snapshot{Projects: []query.ProjectNode{{ProjectID: "p", Crews: []query.CrewNode{{ProjectID: "p", CrewID: "c"}}}}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.shell(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := list["threads"].([]any)[1].(obj)["createdAt"]; got != stamp(at) { // after its Mate
		t.Fatalf("createdAt = %v, want %v", got, stamp(at))
	}
}
