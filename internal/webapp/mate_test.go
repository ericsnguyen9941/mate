package webapp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/onboard"
	"github.com/nguyenngocanh94/mate/internal/query"
)

var nine = time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)

// mateLab is a Server over one project whose Mate has said these turns and
// opened these news. No host runs; what one would say goes in s.live.
func mateLab(t *testing.T, act coreapi.ActionFunc, turns []matehost.Item, news ...matehost.News) *Server {
	t.Helper()
	dir := t.TempDir()
	var lines []string
	for _, it := range turns {
		line, err := json.Marshal(it)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(line))
	}
	if err := os.WriteFile(matehost.HistoryPath(dir), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, n := range news {
		if _, err := matehost.OpenNews(matehost.NewsPath(dir), n, n.OpenedAt); err != nil {
			t.Fatal(err)
		}
	}
	s, err := New(t.Context(), Options{Root: dir, Act: act, Log: func(string) {},
		MateDir: func(string) string { return dir },
		CrewDir: func(string, string) string { return filepath.Join(dir, "crew") },
		Snapshot: func(context.Context) (query.Snapshot, error) {
			p := query.ProjectNode{ProjectID: "p", Name: "p", Crews: []query.CrewNode{{CrewID: "c"}}}
			p.Mate.Designated = query.KnownField(query.MateIdentity{HarnessKind: "claude"})
			return query.Snapshot{Projects: []query.ProjectNode{p}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// now has the Mate's host say how things stand.
func now(s *Server, ev matehost.Event) {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	m := s.live.mates[s.MateDir("p")]
	m.take(ev)
	m.n++
}

func open(t *testing.T, s *Server) *builder {
	t.Helper()
	b, _, err := s.thread(t.Context(), "mate.p")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func rows(b *builder) string {
	var out []string
	for _, it := range b.items {
		text, _ := it["text"].(string)
		out = append(out, strings.TrimSpace(it["type"].(string)+" "+text))
	}
	return strings.Join(out, ", ")
}

func turn(at time.Time, text, reply string) matehost.Item {
	return matehost.Item{At: at, Source: matehost.SourceCaptain, Text: text, Reply: reply, Done: true, MS: 1000}
}

func question(at time.Time) matehost.News {
	return matehost.News{Title: "Merge", Question: "Merge it?", OpenedAt: at,
		Options: []matehost.NewsOption{{Key: "a", Text: "Yes", Recommended: true}, {Key: "b", Text: "No"}}}
}

func TestAQuestionIsAskedUntilItIsAnswered(t *testing.T) {
	var got []coreapi.ActionRequest
	s := mateLab(t, func(_ context.Context, r coreapi.ActionRequest) (string, error) { got = append(got, r); return "", nil },
		[]matehost.Item{turn(nine, "one", "1"), turn(nine.Add(time.Hour), "two", "2")}, question(nine.Add(time.Minute)))
	b := open(t, s)
	if want := "user_message one, assistant_message 1, user_input_request, user_message two, assistant_message 2"; rows(b) != want {
		t.Fatalf("rows = %s, want %s", rows(b), want)
	}
	asks, _ := b.pending().(obj)
	if asks == nil {
		t.Fatal("nothing is asked")
	}
	id := asks["id"].(string)
	if err := s.command(t.Context(), command{Type: "runtime-request.respond", CommandID: "k", ThreadID: "mate.p", RequestID: id,
		Answers: map[string]any{answerID: "[a] Yes"}}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Action != coreapi.ActionAnswer || got[0].News != 1 || got[0].Input != "[a] Yes" {
		t.Fatalf("requests = %+v", got)
	}

	// On its way it is asked no more, and it can be taken back.
	now(s, matehost.Event{Seq: 1, State: matehost.State{Held: []matehost.Held{{ID: 4, Kind: matehost.HeldAnswer, Text: "[a] Yes", News: 1, At: time.Now()}}}})
	b = open(t, s)
	if b.pending() != nil || len(b.waiting) != 1 || b.waiting[0].message != "answer-k" {
		t.Fatalf("pending %v, waiting %+v", b.pending(), b.waiting)
	}
	if err := s.command(t.Context(), command{Type: "queued-run.cancel", ThreadID: "mate.p", RunID: b.waiting[0].run["id"].(string)}); err != nil {
		t.Fatal(err)
	}
	if last := got[len(got)-1]; last.Action != coreapi.ActionUndo || last.Input != "4" {
		t.Fatalf("request = %+v, want an undo of 4", last)
	}
	was := b
	now(s, matehost.Event{Seq: 2})
	b = open(t, s)
	if b.pending() == nil || len(b.waiting) != 0 {
		t.Fatalf("taken back, pending %v, waiting %+v", b.pending(), b.waiting)
	}
	if _, ok := b.changes(was, ""); ok {
		t.Fatal("a run that went away was told as a change")
	}
}

func TestAChatLineThatNamesAQuestionAnswersIt(t *testing.T) {
	var got coreapi.ActionRequest
	s := mateLab(t, func(_ context.Context, r coreapi.ActionRequest) (string, error) { got = r; return "", nil }, nil, question(nine))
	if err := s.command(t.Context(), command{Type: "message.dispatch", ThreadID: "mate.p", MessageID: "m", Text: "#1 b"}); err != nil {
		t.Fatal(err)
	}
	if got.Action != coreapi.ActionAnswer || got.News != 1 || got.Input != "[b] No" {
		t.Fatalf("request = %+v", got)
	}
}

func TestAQuestionPutAsideComesBackWithTheMate(t *testing.T) {
	s := mateLab(t, nil, nil, question(nine))
	id := open(t, s).pending().(obj)["id"].(string)
	if err := s.command(t.Context(), command{Type: "thread.user-input.dismiss", ThreadID: "mate.p", RequestID: id}); err != nil {
		t.Fatal(err)
	}
	if p := open(t, s).pending(); p != nil {
		t.Fatalf("pending = %v after it was put aside", p)
	}
	if err := matehost.UpdateNews(matehost.NewsPath(s.MateDir("p")), 1, "Still need this", true, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if open(t, s).pending() == nil {
		t.Fatal("the Mate asked again and the page does not")
	}
}

func TestAWaitingMessageBecomesItsTurnUnderOneID(t *testing.T) {
	s := mateLab(t, func(context.Context, coreapi.ActionRequest) (string, error) { return "", nil }, []matehost.Item{turn(nine, "ok", "1")})
	for _, id := range []string{"first", "second"} { // two that say the same
		if err := s.command(t.Context(), command{Type: "message.dispatch", ThreadID: "mate.p", MessageID: id, Text: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	open(t, s)
	at := time.Now()
	now(s, matehost.Event{Seq: 1, Item: &matehost.Item{At: at, Source: matehost.SourceCaptain, Text: "ok"},
		Queue: []string{"ok"}, State: matehost.State{Busy: true}})
	b := open(t, s)
	if len(b.waiting) != 1 || b.waiting[0].message != "second" || b.run()["userMessageId"] != "first" || b.run()["status"] != "running" {
		t.Fatalf("waiting %+v, running %v", b.waiting, b.run())
	}
	was := b
	now(s, matehost.Event{Seq: 2, State: matehost.State{Busy: true}, Queue: []string{"ok"}}) // an event of the state alone
	if b = open(t, s); b.run()["status"] != "running" {
		t.Fatal("the running turn went away with an event that named none")
	}
	now(s, matehost.Event{Seq: 3, Item: &matehost.Item{At: at.Add(time.Second), Source: matehost.SourceCaptain, Text: "ok"}, State: matehost.State{Busy: true}})
	done := turn(at, "ok", "2")
	line, _ := json.Marshal(done)
	f, err := os.OpenFile(matehost.HistoryPath(s.MateDir("p")), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(string(line) + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	b = open(t, s)
	if len(b.waiting) != 0 || b.run()["userMessageId"] != "second" {
		t.Fatalf("waiting %+v, running %v", b.waiting, b.run())
	}
	if _, ok := b.changes(was, ""); !ok {
		t.Fatal("a message that went from waiting to running needs a whole snapshot")
	}
}

func TestStoppingACrewStopsItsOwnTurn(t *testing.T) {
	s := mateLab(t, func(context.Context, coreapi.ActionRequest) (string, error) {
		t.Error("the core was asked")
		return "", nil
	}, nil)
	runs := true
	s.StopTurn = func(_ context.Context, project, crew string) (bool, error) {
		if project != "p" || crew != "c" {
			return false, errors.New("the wrong crew")
		}
		return runs, nil
	}
	stop := command{Type: "run.interrupt", ThreadID: "crew.p.c"}
	if err := s.command(t.Context(), stop); err != nil {
		t.Fatal(err)
	}
	runs = false
	if err := s.command(t.Context(), stop); err == nil {
		t.Fatal("stopping a Crew between turns said it had stopped one")
	}
}

func TestACrewRunsWhileItIsOnATurn(t *testing.T) {
	on := func(status string) *builder {
		b := &builder{}
		if status != "" {
			b.runs = append(b.runs, obj{"status": status})
		}
		return b
	}
	for _, c := range []struct {
		reported query.CrewStatus
		turn     string
		want     string
	}{
		{query.CrewSpawned, "", "running"},
		{query.CrewWorking, "running", "running"},
		{query.CrewWorking, "interrupted", "interrupted"},
		{query.CrewWaitMate, "running", "running"}, // spoken to after its report
		{query.CrewWaitMate, "completed", "completed"},
		{query.CrewBlocked, "completed", "waiting"},
		{query.CrewFailed, "completed", "failed"},
	} {
		if got := crewStatus(c.reported, on(c.turn)); got != c.want {
			t.Errorf("a Crew that said %q with its turn %q shows %q, want %q", c.reported, c.turn, got, c.want)
		}
	}
}

// An agent that ends between turns leaves the one before as it was.
func TestAnAgentsEndCutsOnlyTheTurnItIsOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), crewhost.LogName)
	asked, done, exit := `{"at":"2026-12-31T09:00:00Z","kind":"asked","id":"a","text":"go"}`+"\n", `{"at":"2026-12-31T09:00:02Z","kind":"turn_end"}`+"\n", `{"at":"2026-12-31T09:00:03Z","kind":"exit"}`+"\n"
	for log, want := range map[string]string{asked + done + exit: "completed", asked + exit: "interrupted"} {
		if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		b := &builder{thread: "crew.p.c"}
		b.crewThread(path)
		if got := b.run()["status"]; got != want {
			t.Errorf("%s is %v, want %s", log, got, want)
		}
	}
}

func TestAnInterruptedTurnIsNoFailure(t *testing.T) {
	for text, want := range map[string]string{harness.DirectInterrupted: "interrupted", "the model is gone": "failed"} {
		dir := t.TempDir()
		log := `{"at":"2026-12-31T09:00:00Z","kind":"asked","id":"a","text":"go"}` + "\n" +
			`{"at":"2026-12-31T09:00:01Z","kind":"turn"}` + "\n" +
			`{"at":"2026-12-31T09:00:02Z","kind":"turn_end","failed":true,"text":"` + text + `"}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, crewhost.LogName), []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		b := &builder{thread: "crew.p.c"}
		b.crewThread(filepath.Join(dir, crewhost.LogName))
		if got := b.run()["status"]; got != want {
			t.Errorf("a turn that ended with %q is %v, want %s", text, got, want)
		}
	}
}

// The app's first message to a new Mate shows as what had been done by then,
// and the Mate counts as one nobody has given any work.
func TestTheAppsGreetingIsNotShownAsTheCaptains(t *testing.T) {
	s := mateLab(t, nil, nil)
	if b := open(t, s); !b.fresh || len(b.runs) != 0 {
		t.Errorf("a Mate nobody has written to: fresh %v, runs %v", b.fresh, b.runs)
	}
	hello := onboard.Greeting(onboard.FromGitHub)
	now(s, matehost.Event{Seq: 1, State: matehost.State{Held: []matehost.Held{{ID: 1, Kind: matehost.HeldSay, Text: hello, At: nine}}}})
	held := open(t, s)
	if !held.fresh || len(held.waiting) != 0 || len(held.messages) != 0 || rows(held) != "system_notice, system_notice" || held.run()["status"] != "running" {
		t.Errorf("on its way: fresh %v, %s", held.fresh, rows(held))
	}

	s = mateLab(t, nil, []matehost.Item{turn(nine.Add(5*time.Second), hello, "Chào captain")})
	b := open(t, s)
	// The page is told of a turn that went on, not of a second one.
	if events, ok := b.changes(held, ""); !ok || b.run()["id"] != held.run()["id"] || len(events) != 5 {
		t.Errorf("the page is told %v, %v", ok, events)
	}
	if got := rows(b); got != "system_notice, system_notice, assistant_message Chào captain" || !b.fresh {
		t.Errorf("answered: fresh %v, %s", b.fresh, got)
	}
	if text := b.items[0]["message"]; text != "Đã tải mã nguồn từ GitHub" {
		t.Errorf("it begins with %q", text)
	}
	s = mateLab(t, nil, []matehost.Item{turn(nine, hello, "Chào captain"), turn(nine.Add(time.Minute), "Chạy thử đi", "ok")})
	if open(t, s).fresh {
		t.Error("still fresh after the captain's first words")
	}
}
