package webapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/matehost"
)

// send has the page send a file, and returns the id it got.
func send(t *testing.T, s *Server, name, kind, data, site string) string {
	t.Helper()
	slot, err := s.slotFor(name, kind, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+slot["relativeUrl"].(string), strings.NewReader(data))
	r.Header.Set("Sec-Fetch-Site", site)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if want := map[string]int{"same-origin": 204, "cross-site": 403}[site]; w.Code != want {
		t.Fatalf("%s from %s = %d %s, want %d", name, site, w.Code, w.Body, want)
	}
	return slot["attachmentId"].(string)
}

func uploadLab(t *testing.T, act coreapi.ActionFunc) *Server {
	t.Helper()
	s := mateLab(t, act, nil)
	o := s.Options
	o.Uploads = filepath.Join(o.Root, "uploads")
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAFileGoesToTheAgentAsAPathAndComesBackAsAFile(t *testing.T) {
	var got []coreapi.ActionRequest
	s := uploadLab(t, func(_ context.Context, r coreapi.ActionRequest) (string, error) { got = append(got, r); return "", nil })
	folder := filepath.Join(s.Root, "Tài liệu (mới)")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	pic := send(t, s, "ảnh chụp.png", "image/png", "png", "same-origin")
	doc := send(t, s, "../a\nb.txt", "text/plain", "words", "same-origin")
	link := "[Tài liệu (mới)](" + strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29").Replace(folder) + ")"
	in := command{Type: "message.dispatch", ThreadID: "mate.p", MessageID: "m", Text: "Xem [ảnh chụp.png](t3-context:x) và " + link,
		Attachments: []json.RawMessage{json.RawMessage(`{"type":"image","id":"` + pic + `"}`), json.RawMessage(`{"type":"file","id":"` + doc + `"}`)}}
	in.Context.Records = []json.RawMessage{json.RawMessage(`{"kind":"image","attachmentId":"` + pic + `"}`)}
	if err := s.command(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	words := "Xem ảnh chụp.png và " + link
	want := words + "\n\n" + attachedHead + "\n- " + strings.Join([]string{filepath.Join(s.Uploads, pic, "ảnh chụp.png"), filepath.Join(s.Uploads, doc, ".._a_b.txt"), folder}, "\n- ")
	if len(got) != 1 || got[0].Input != want {
		t.Fatalf("the Mate got %+v\nwant %s", got, want)
	}
	if data, err := os.ReadFile(filepath.Join(s.Uploads, doc, ".._a_b.txt")); err != nil || string(data) != "words" {
		t.Fatalf("the file holds %q, %v", data, err)
	}

	// The thread shows the words and the files, not the paths.
	open(t, s)
	now(s, matehost.Event{Seq: 1, State: matehost.State{Busy: true}, Item: &matehost.Item{At: time.Now(), Source: matehost.SourceCaptain, Text: want}})
	b := open(t, s)
	m := b.messages[len(b.messages)-1]
	files := m["attachments"].([]any)
	if m["text"] != words || len(files) != 2 {
		t.Fatalf("message = %v", m)
	}
	if f := files[0].(obj); f["id"] != pic || f["type"] != "image" || f["name"] != "ảnh chụp.png" || f["sizeBytes"] != int64(3) {
		t.Fatalf("file = %v", f)
	}
	if f := files[1].(obj); f["type"] != "file" {
		t.Fatalf("file = %v", f)
	}
	// Its bytes come back, and a file that was sent is not the page's to drop.
	s.dropUpload(pic)
	out, err := s.uploadURL(t.Context(), pic)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+out["relativeUrl"].(string), nil))
	if w.Code != 200 || w.Body.String() != "png" || w.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("asset = %d %q %s", w.Code, w.Body, w.Header().Get("Content-Type"))
	}
	// One that is gone leaves the message as the agent has it.
	if err := os.RemoveAll(filepath.Join(s.Uploads, pic)); err != nil {
		t.Fatal(err)
	}
	if text, files := s.filesOf(want); text != want || files != nil {
		t.Fatalf("with a file gone the message is %q, %v", text, files)
	}
}

func TestAFileIsTakenOnceAndOnlyFromThePage(t *testing.T) {
	s := uploadLab(t, func(context.Context, coreapi.ActionRequest) (string, error) { t.Error("it was sent"); return "", nil })
	send(t, s, "a.txt", "text/plain", "x", "cross-site")
	slot, err := s.slotFor("a.txt", "text/plain", 5)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"longer than said", "hello"} { // the address is spent by the first
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+slot["relativeUrl"].(string), strings.NewReader(body)))
		if w.Code == 204 {
			t.Fatalf("%q was taken", body)
		}
	}
	if _, err := s.slotFor("big", "", uploadLimit+1); err == nil {
		t.Fatal("a file over the limit got an address")
	}
	// A file dropped before its message was sent fails that message whole.
	id := send(t, s, "a.txt", "text/plain", "x", "same-origin")
	s.dropUpload(id)
	in := command{Type: "message.dispatch", ThreadID: "mate.p", MessageID: "m", Text: "x", Attachments: []json.RawMessage{json.RawMessage(`{"id":"` + id + `","name":"a.txt"}`)}}
	if err := s.command(t.Context(), in); err == nil {
		t.Fatal("a message went without its file")
	}
	for _, bad := range []string{"", "..", "../x", unsent, strings.Repeat("a", 24)} {
		if path, err := s.uploaded(bad); err == nil {
			t.Fatalf("id %q is %s", bad, path)
		}
	}
}

func TestAPageThatOnlyLooksTakesNoFiles(t *testing.T) {
	s := uploadLab(t, nil)
	if _, err := s.slotFor("a", "", 1); err == nil {
		t.Fatal("it gave an address")
	}
	if can := s.config["environment"].(obj)["capabilities"].(obj); can["fileAttachments"] != nil {
		t.Fatal("it offers to attach files")
	}
}
