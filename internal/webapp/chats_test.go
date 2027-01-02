package webapp

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A restart leaves an empty chat that still asks what is owed, and the chat
// before it is there to read, and only that.
func TestAChatPutAwayIsReadButNotSpokenIn(t *testing.T) {
	owed := question(nine.Add(2 * time.Minute))
	var asked []coreapi.ActionRequest
	act := func(_ context.Context, r coreapi.ActionRequest) (string, error) {
		asked = append(asked, r)
		return "", nil
	}
	s := mateLab(t, act, []matehost.Item{turn(nine, "cũ", "xong"), turn(nine.Add(5*time.Minute), "nữa", "xong nữa")}, owed)
	before, dir := open(t, s), s.MateDir("p")
	if len(before.requests) != 1 || len(s.chats("mate.p")) != 0 {
		t.Fatalf("%d questions, chats %v", len(before.requests), s.chats("mate.p"))
	}
	at := nine.Add(10 * time.Minute)
	if err := store.PutChatAway(matehost.HistoryPath(dir), at); err != nil {
		t.Fatal(err)
	}
	after := open(t, s)
	if len(after.runs) != 0 || len(after.requests) != 1 || !after.fresh {
		t.Errorf("the chat after it: runs %v, questions %v", after.runs, after.requests)
	}
	// One that has begun by the time the page looks leaves no old row either.
	if _, ok := after.changes(before, ""); ok {
		t.Error("the page keeps the old rows")
	}
	_, now := pageCall(t, s.mateHandler(), http.MethodGet, "/api/mate/mate?thread=mate.p", "", "same-origin")
	last, _ := now["last"].(map[string]any)
	if now["fresh"] != false || last["thread"] != "mate.p@1798708200000" {
		t.Fatalf("the Mate's page is told %v", now)
	}
	id := last["thread"].(string)
	old, row, err := s.thread(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got := rows(old); got != "user_message cũ, assistant_message xong, user_message nữa, assistant_message xong nữa" || len(old.requests) != 0 || !strings.HasPrefix(row["title"].(string), "Mate · chat cũ tới ") {
		t.Errorf("the old chat %q: %s, questions %v", row["title"], got, old.requests)
	}
	for _, kind := range []string{"message.dispatch", "run.interrupt", "thread.stop"} {
		if err := s.command(t.Context(), command{Type: kind, ThreadID: id, Text: "x"}); err == nil {
			t.Errorf("%s in an old chat went through", kind)
		}
	}
	if len(asked) != 0 {
		t.Errorf("asked of the core: %v", asked)
	}
	for _, bad := range []string{"mate.p@1", "mate.p@", "mate.q@1798708200000", "mate.../p@1"} {
		if _, _, err := s.thread(t.Context(), bad); err == nil {
			t.Errorf("%s is a thread", bad)
		}
	}
	if got := s.chats("mate.../p"); len(got) != 0 {
		t.Errorf("outside the workspace: %v", got)
	}
}

func TestACrewsChatPutAwayIsRead(t *testing.T) {
	s := mateLab(t, nil, nil)
	dir := s.CrewDir("p", "c")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"brief.md": "the task",
		crewhost.LogName: `{"at":"2026-12-31T09:00:00Z","kind":"asked","id":"a","text":"go"}` + "\n" + `{"at":"2026-12-31T09:00:01Z","kind":"said","text":"on it"}` + "\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.PutChatAway(filepath.Join(dir, crewhost.LogName), nine.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	now, _, err := s.thread(t.Context(), "crew.p.c")
	if err != nil || len(now.items) != 0 {
		t.Errorf("the chat in use: %s, %v", rows(now), err)
	}
	_, told := pageCall(t, s.crewHandler(), http.MethodGet, "/api/mate/crew?thread=crew.p.c", "", "same-origin")
	chats, _ := told["chats"].([]any)
	if len(chats) != 1 {
		t.Fatalf("the Crew's menu is told %v", told)
	}
	old, _, err := s.thread(t.Context(), chats[0].(map[string]any)["thread"].(string))
	if err != nil || rows(old) != "user_message go, assistant_message on it" || old.run()["status"] != "interrupted" {
		t.Errorf("the old chat: %s, %v", rows(old), err)
	}
}
