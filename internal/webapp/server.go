// Package webapp serves T3 Code's web app over mate's own data: it speaks
// the protocol that page speaks to its server (orchestration protocol 2),
// so the page's components are used as they are and mate writes only this
// adapter. A project is a project there, and a Mate and each Crew a
// thread. Methods mate does not have answer "Unknown request tag", as the
// page's own server answers one it does not know, and the capabilities the
// config leaves out keep the page from offering them.
//
// It is a trial: `mate app` runs it, on loopback only.
package webapp

import (
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/onboard"
	"github.com/nguyenngocanh94/mate/internal/query"
)

// configJSON is what the page's server says of itself: recorded from a
// real one, with mate's name and no capability mate lacks.
//
//go:embed config.json
var configJSON []byte

// Options are what a Server is made of.
type Options struct {
	// Root is the workspace directory, "" while Setup is still to make one;
	// MateDir and CrewDir name a Mate's and a Crew's own.
	Root    string
	MateDir func(project string) string
	CrewDir func(project, crew string) string
	// Snapshot reads the workspace, and Act runs one action: the core's.
	Snapshot coreapi.LoadFunc
	// Act nil makes the page read-only.
	Act coreapi.ActionFunc
	// StopTurn ends a Crew's running turn, and reports whether one ran.
	StopTurn func(ctx context.Context, project, crew string) (bool, error)
	// LandsByPR reports whether merging a Crew merges its pull request.
	LandsByPR func(project, crew string) bool
	// CompactsAt is a Crew's own compaction threshold, 0 for none, and the
	// workspace's, in tokens; ok is false for a Crew that takes neither.
	CompactsAt func(project, crew string) (own, standard int, ok bool)
	// Away reports a Crew on another machine, which reads none of this one's
	// files.
	Away func(project, crew string) bool
	// OpenedAt is when a Crew was opened, zero if that is not known.
	OpenedAt func(project, crew string) time.Time
	// Setup is what makes a workspace and adds a Project; nil and the page
	// cannot.
	Setup *onboard.Service
	// Uploads is the folder for the files the captain sends with a message;
	// "" and the page cannot attach any.
	Uploads string
	// UI is the page's built files.
	UI fs.FS
	// Log is told of every method the page asked for that mate lacks.
	Log func(string)
}

// Server is the page's server.
type Server struct {
	Options
	config obj
	mux    *http.ServeMux

	mu       sync.Mutex
	threads  map[string]kept              // as last built, by thread
	files    map[string]kept              // as last read, by path
	aside    map[string]map[int]time.Time // questions put aside, by thread
	sentMu   sync.Mutex
	sent     map[string][]sent   // by thread
	receipts map[string]*receipt // by command id
	slots    map[string]slot     // files the page is to send, by address

	key  []byte          // what its files' addresses are signed with
	ctx  context.Context // the server's own, which its listening ends with
	live *live
}

// New makes a Server, which listens to the Mates until ctx ends.
func New(ctx context.Context, o Options) (*Server, error) {
	s := &Server{Options: o, mux: http.NewServeMux(), threads: map[string]kept{}, files: map[string]kept{}, aside: map[string]map[int]time.Time{}, sent: map[string][]sent{}, receipts: map[string]*receipt{}, slots: map[string]slot{}, key: make([]byte, 32), ctx: ctx, live: newLive()}
	_, _ = rand.Read(s.key)
	shared := &snapshots{load: o.Snapshot}
	s.Snapshot = shared.get
	if o.Act != nil {
		s.Act = func(ctx context.Context, r coreapi.ActionRequest) (string, error) {
			defer shared.stale() // what it did shows at once
			return o.Act(ctx, r)
		}
	}
	if err := json.Unmarshal(configJSON, &s.config); err != nil {
		return nil, err
	}
	// The page takes no blank one, and reads nothing by it.
	s.config["cwd"], s.config["keybindingsConfigPath"] = cmp.Or(o.Root, "/"), o.Root+"/keybindings.json"
	if s.takesUploads() {
		can := s.config["environment"].(obj)["capabilities"].(obj)
		can["fileAttachments"], can["questionAttachments"] = obj{"maxUploadBytes": uploadLimit}, true
		s.dropUnsent()
		s.mux.Handle("/api/attachments/upload/", s.uploadHandler())
	}
	s.mux.HandleFunc("GET /.well-known/t3/environment", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, s.config["environment"])
	})
	s.mux.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, _ *http.Request) { reply(w, s.session()) })
	s.mux.HandleFunc("GET /api/orchestration/shell", func(w http.ResponseWriter, r *http.Request) {
		snap, err := s.shell(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		reply(w, snap)
	})
	s.mux.HandleFunc("GET /ws", s.serveSocket)
	s.mux.HandleFunc("GET /api/assets/{token}/{name}", s.serveAsset)
	s.mux.Handle("/api/mate/crew", s.crewHandler())
	s.mux.Handle("/api/mate/mate", s.mateHandler())
	s.mux.Handle("/api/mate/project", s.projectHandler())
	if s.Setup != nil {
		if o.Root != "" {
			s.Setup.Use(o.Root, s.Act)
		}
		s.mux.Handle("/api/mate/setup", s.setupHandler())
	}
	s.mux.Handle("/api/mate/work", s.workHandler())
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		s.Log(r.Method + " " + r.URL.Path)
		http.NotFound(w, r)
	})
	files := http.FileServerFS(o.UI)
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if f, err := fs.Stat(o.UI, strings.TrimPrefix(r.URL.Path, "/")); err != nil || f.IsDir() {
			http.ServeFileFS(w, r, o.UI, "index.html") // the page's own routes
			return
		}
		files.ServeHTTP(w, r)
	})
	return s, nil
}

// snapshots has everything that follows something share one snapshot.
type snapshots struct {
	load coreapi.LoadFunc
	mu   sync.Mutex
	last query.Snapshot
	at   time.Time
}

func (c *snapshots) get(ctx context.Context) (query.Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) < snapshotFor {
		return c.last, nil
	}
	snap, err := c.load(ctx)
	if err == nil {
		c.last, c.at = snap, time.Now()
	}
	return snap, err
}

func (c *snapshots) stale() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = time.Time{}
}

// ServeHTTP answers only a page asked for by this machine's own name: a site
// that points its name at 127.0.0.1 would otherwise read the page's data.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if host != "localhost" && !net.ParseIP(host).IsLoopback() {
		http.Error(w, "this page is for this machine", http.StatusForbidden)
		return
	}
	s.mux.ServeHTTP(w, r)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// session says the page is signed in: only this machine reaches it.
func (s *Server) session() obj {
	may := []any{"orchestration:read"}
	if s.Act != nil {
		may = append(may, "orchestration:operate")
	}
	// The page asks for a new sign-in when every permission is one its
	// older servers gave; this one it knows is new.
	may = append(may, "filesystem:read")
	return obj{"authenticated": true, "auth": s.config["auth"], "permissions": may,
		"sessionMethod": "browser-session-cookie", "expiresAt": stamp(time.Now().AddDate(1, 0, 0))}
}

const (
	// snapshotFor is how long one snapshot serves everything that follows
	// something: making and reading one is the page's dearest work.
	snapshotFor = 3 * time.Second
	// poll is how often a stream looks for something new.
	poll = time.Second
	// gather is how long a stream lets a Mate's events add up.
	gather = 80 * time.Millisecond
)

func (s *Server) answer(ctx context.Context, method string, k call) {
	switch method {
	case "subscribeServerConfig":
		_ = k.chunk(ctx, obj{"version": 1, "type": "snapshot", "config": s.config})
		<-ctx.Done()
	case "server.getConfig":
		_ = k.done(ctx, s.config)
	case "server.getSettings":
		_ = k.done(ctx, s.config["settings"])
	case "server.probe":
		_ = k.done(ctx, obj{})
	case "subscribeServerLifecycle":
		env := s.config["environment"]
		_ = k.chunk(ctx, obj{"version": 1, "sequence": 1, "type": "welcome",
			"payload": obj{"environment": env, "cwd": s.config["cwd"], "projectName": "mate"}})
		_ = k.chunk(ctx, obj{"version": 1, "sequence": 2, "type": "ready",
			"payload": obj{"environment": env, "at": stamp(time.Now())}})
		<-ctx.Done()
	case "orchestration.subscribeShell":
		s.followShell(ctx, k)
	case "orchestration.subscribeThread":
		s.followThread(ctx, k, input[struct{ ThreadID string }](k).ThreadID)
	case "orchestration.getThreadProjection":
		id := input[struct{ ThreadID string }](k).ThreadID
		b, t, err := s.thread(ctx, id)
		if err != nil {
			_ = k.fail(ctx, noThread(id, err))
			return
		}
		_ = k.done(ctx, b.projection(t))
	case "orchestration.dispatchCommand":
		s.dispatch(ctx, k)
	case "subscribeVcsStatus":
		s.followStatus(ctx, k, input[struct{ Cwd string }](k).Cwd)
	case "review.getDiffPreview":
		in := input[previewInput](k)
		out, err := s.preview(ctx, in)
		k.end(ctx, out, err, func() obj { return gitError(in.Cwd, err) })
	case "review.getBranchCommits":
		cwd := input[struct{ Cwd string }](k).Cwd
		out, err := s.commits(ctx, cwd)
		k.end(ctx, out, err, func() obj { return gitError(cwd, err) })
	case "review.getDiffFileContents":
		in := input[contentsInput](k)
		out, err := s.contents(ctx, in)
		k.end(ctx, out, err, func() obj { return gitError(in.Cwd, err) })
	case "workspace.taskFolder":
		_ = k.done(ctx, obj{"taskFolder": nil}) // a Crew has one checkout
	case "projects.readFile":
		out, failed := s.file(ctx, input[fileInput](k))
		if failed != nil {
			_ = k.fail(ctx, failed)
			return
		}
		_ = k.done(ctx, out)
	case "projects.listEntries":
		in := input[struct{ Cwd, DirectoryPath string }](k)
		out, err := s.list(ctx, in.Cwd, in.DirectoryPath)
		k.end(ctx, out, err, func() obj {
			return obj{"_tag": "ProjectListEntriesError", "cwd": in.Cwd, "message": err.Error()}
		})
	case "projects.searchEntries":
		in := input[struct {
			Cwd, Query string
			Limit      int
		}](k)
		out, err := s.search(ctx, in.Cwd, in.Query, in.Limit)
		k.end(ctx, out, err, func() obj {
			return obj{"_tag": "ProjectSearchEntriesError", "cwd": in.Cwd, "message": err.Error()}
		})
	case "filesystem.getMetadata":
		_ = k.done(ctx, s.metadata(ctx, input[struct{ Paths []string }](k).Paths))
	case "assets.createUrl":
		resource := input[struct{ Resource json.RawMessage }](k).Resource
		var in struct {
			Tag                          string `json:"_tag"`
			ThreadID, Path, AttachmentID string
		}
		_ = json.Unmarshal(resource, &in)
		if in.Tag == "attachment" {
			out, err := s.uploadURL(ctx, in.AttachmentID)
			k.end(ctx, out, err, func() obj {
				return obj{"_tag": "AssetAttachmentNotFoundError", "resource": resource}
			})
			return
		}
		out, err := s.assetURL(ctx, in.ThreadID, in.Path)
		k.end(ctx, out, err, func() obj {
			return obj{"_tag": "AssetWorkspaceAssetNotFoundError", "resource": resource}
		})
	case "attachments.createUploadUrl":
		in := input[attachment](k)
		out, err := s.slotFor(in.Name, in.MimeType, in.SizeBytes)
		k.end(ctx, out, err, func() obj {
			return obj{"_tag": "AttachmentUploadSigningKeyError", "cause": err.Error()}
		})
	case "attachments.delete":
		s.dropUpload(input[struct{ AttachmentID string }](k).AttachmentID)
		_ = k.done(ctx, obj{})
	default:
		s.Log(method)
		_ = k.unknown(ctx, method)
	}
}

func noThread(id string, err error) obj {
	return obj{"_tag": "OrchestrationV2GetThreadProjectionError", "threadId": id, "message": err.Error()}
}

// wait returns when something may have changed, or false when the page has
// left. A Mate that is writing sends many events a second, so it lets a few
// gather.
func (s *Server) wait(ctx context.Context, changed <-chan struct{}) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(poll):
	case <-changed:
		select {
		case <-ctx.Done():
			return false
		case <-time.After(gather):
		}
	}
	return true
}

// followShell sends the side list, again each time it changes, until the
// page leaves.
func (s *Server) followShell(ctx context.Context, k call) {
	var last any
	for n := 1; ; n++ {
		changed := s.live.changed()
		snap, err := s.shell(ctx)
		if err != nil && last == nil {
			_ = k.fail(ctx, noThread("", err))
			return
		}
		if err == nil && !reflect.DeepEqual(snap, last) {
			first := last == nil
			last = maps.Clone(snap)
			snap["snapshotSequence"] = n
			if k.chunk(ctx, obj{"kind": "snapshot", "snapshot": snap}) != nil {
				return
			}
			if first { // until then the page says it is still connecting
				_ = k.chunk(ctx, obj{"kind": "synchronized", "eventLogId": "mate"})
			}
		}
		if !s.wait(ctx, changed) {
			return
		}
	}
}

// followThread sends a conversation, then what changes in it, until the
// page leaves.
func (s *Server) followThread(ctx context.Context, k call, id string) {
	s.mu.Lock()
	delete(s.aside, id) // opened again, it asks again what was put aside
	s.mu.Unlock()
	var was *builder
	for n := 1; ; {
		changed := s.live.changed()
		b, t, err := s.thread(ctx, id)
		if err != nil && was == nil {
			_ = k.fail(ctx, noThread(id, err))
			return
		}
		if err == nil && b != was {
			events, ok := []any(nil), false
			if was != nil {
				events, ok = b.changes(was, stamp(time.Now()))
			}
			for _, ev := range events {
				n++
				if k.chunk(ctx, obj{"kind": "event", "sequence": n, "event": ev}) != nil {
					return
				}
			}
			if !ok {
				n++
				if k.chunk(ctx, obj{"kind": "snapshot", "snapshotSequence": n, "projection": b.projection(t)}) != nil {
					return
				}
			}
			if was == nil { // the page shows nothing before it
				_ = k.chunk(ctx, obj{"kind": "synchronized", "eventLogId": "mate"})
			}
			was = b
		}
		if !s.wait(ctx, changed) {
			return
		}
	}
}

// command is one the page sent.
type command struct {
	Type, CommandID, ThreadID, MessageID, Text, RunID, RequestID string
	Answers                                                      map[string]any
	Attachments                                                  []json.RawMessage
	AttachmentsByQuestionID                                      map[string][]json.RawMessage
	Context                                                      struct{ Records []json.RawMessage }
}

// dispatch runs a command of the page's: words for a Mate or a Crew, a stop
// of its turn, or taking back what waits. It goes through the core, as a
// press on any other page does.
func (s *Server) dispatch(ctx context.Context, k call) {
	var in command
	if err := json.Unmarshal(k.payload, &in); err != nil {
		s.Log("command: " + err.Error())
	}
	err := s.once(in.CommandID, func() error { return s.command(context.WithoutCancel(ctx), in) })
	if err != nil {
		if strings.Contains(err.Error(), mateIsOff) {
			err = errors.New("Mate đang tắt nên chưa nhận được lời nhắn. Bấm “Bật Mate” ngay trên ô nhắn rồi gửi lại.")
		}
		_ = k.fail(ctx, obj{"_tag": "OrchestrationV2DispatchCommandError", "commandId": in.CommandID,
			"commandType": in.Type, "message": err.Error()})
		return
	}
	_ = k.done(ctx, obj{"sequence": 1})
}

func (s *Server) command(ctx context.Context, in command) error {
	project, crew, ok := parseThread(in.ThreadID)
	switch {
	case in.Type == "thread.visit":
		return nil
	case !ok:
		return errors.New("no such thread")
	case in.Type == "thread.user-input.dismiss":
		return s.putAside(in)
	case s.Act == nil:
		return errors.New("this page only looks")
	}
	text, ok := withComments(in.Text, in.Context.Records)
	if !ok {
		// Sent without it, the message would say something else.
		return errors.New("mate cannot take quoted context yet; nothing was sent")
	}
	switch in.Type {
	case "queued-run.edit":
		if in.Attachments == nil { // the page means those it had
			had, err := s.filesWaiting(ctx, in)
			if err != nil {
				return err
			}
			in.Attachments = had
		}
		fallthrough
	case "message.dispatch":
		var err error
		if in.Text, err = s.withFiles(text, in.Attachments); err != nil {
			return err
		}
		if in.Text != text && crew != "" && s.Away != nil && s.Away(project, crew) {
			return errors.New("Crew này chạy trên máy khác nên không đọc được file ở máy này; lời nhắn chưa được gửi")
		}
	}
	switch in.Type {
	case "message.dispatch":
		return s.say(ctx, project, crew, in.ThreadID, in.MessageID, in.Text)
	case "runtime-request.respond":
		news, ok := newsOf(in.ThreadID, in.RequestID)
		answer, err := s.withFiles(answerText(in.Answers[answerID]), in.AttachmentsByQuestionID[answerID])
		if err != nil {
			return err
		}
		if !ok || answer == "" {
			return errors.New("an answer has no words")
		}
		return s.answerNews(ctx, project, in.ThreadID, "answer-"+in.CommandID, news, answer)
	case "queued-run.start":
		return nil // it goes by itself, once its undo is over
	case "queued-run.cancel":
		_, err := s.takeBack(ctx, project, in)
		return err
	case "queued-run.edit":
		message, err := s.takeBack(ctx, project, in)
		if err != nil {
			return err
		}
		return s.say(ctx, project, crew, in.ThreadID, message, in.Text)
	case "run.interrupt", "thread.stop":
		if crew == "" {
			_, err := s.Act(ctx, coreapi.ActionRequest{Action: coreapi.ActionInterrupt, Target: project, TargetKind: "project"})
			return err
		}
		stopped, err := s.StopTurn(ctx, project, crew)
		if err == nil && !stopped {
			err = errors.New("the Crew has no turn to stop")
		}
		return err
	}
	s.Log("command " + in.Type)
	return fmt.Errorf("mate has no %s", in.Type)
}

// say gives a Mate or a Crew the captain's words. One that names a news
// answers it, as it does in the Mate's REPL.
func (s *Server) say(ctx context.Context, project, crew, thread, message, text string) error {
	if crew != "" {
		return s.send(ctx, thread, message, text, coreapi.ActionRequest{Action: coreapi.ActionReply,
			Target: project, TargetKind: "project", Crew: crew, Input: text})
	}
	if n, answer, ok := matehost.NewsRef(strings.TrimSpace(text), s.news(project)); ok && !n.Closed() {
		return s.answerNews(ctx, project, thread, message, n.ID, answer)
	}
	return s.send(ctx, thread, message, text, coreapi.ActionRequest{Action: coreapi.ActionSay,
		Target: project, TargetKind: "project", Input: text})
}

func (s *Server) answerNews(ctx context.Context, project, thread, message string, news int, answer string) error {
	return s.send(ctx, thread, message, newsText(news, answer), coreapi.ActionRequest{Action: coreapi.ActionAnswer,
		Target: project, TargetKind: "project", News: news, Input: answer})
}

// send runs req and remembers the id the page gave its message, which the
// thread will show as shows.
func (s *Server) send(ctx context.Context, thread, message, shows string, req coreapi.ActionRequest) error {
	s.sentMu.Lock()
	s.sent[thread] = append(s.sent[thread], sent{message, shows, time.Now()})
	s.sentMu.Unlock()
	_, err := s.Act(ctx, req)
	if err != nil {
		s.forget(thread, message)
	}
	return err
}

func (s *Server) forget(thread, message string) {
	s.sentMu.Lock()
	defer s.sentMu.Unlock()
	s.sent[thread] = slices.DeleteFunc(s.sent[thread], func(m sent) bool { return m.id == message })
}

// answerText is the captain's answer to a question, picked or typed.
func answerText(v any) string {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		all := []string{}
		for _, x := range v {
			all = append(all, answerText(x))
		}
		return strings.Join(all, ", ")
	}
	return ""
}

// newsOf is the news a request of the thread's asks about.
func newsOf(thread, request string) (int, bool) {
	rest, ok := strings.CutPrefix(request, thread+".news")
	id, err := strconv.Atoi(rest)
	return id, ok && err == nil
}

// putAside stops asking a question until the thread is opened again or the
// Mate comes back to it. The news stays open.
func (s *Server) putAside(in command) error {
	news, ok := newsOf(in.ThreadID, in.RequestID)
	if !ok {
		return errors.New("no such question")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aside[in.ThreadID] == nil {
		s.aside[in.ThreadID] = map[int]time.Time{}
	}
	s.aside[in.ThreadID][news] = time.Now()
	return nil
}

// filesWaiting are the files of a message that waits, as the page names them.
func (s *Server) filesWaiting(ctx context.Context, in command) ([]json.RawMessage, error) {
	b, _, err := s.thread(ctx, in.ThreadID)
	if err != nil {
		return nil, err
	}
	var all []json.RawMessage
	for _, w := range b.waiting {
		if w.run["id"] == in.RunID {
			_, files := s.filesOf(w.text)
			for _, f := range files {
				raw, err := json.Marshal(f)
				if err != nil {
					return nil, err
				}
				all = append(all, raw)
			}
		}
	}
	return all, nil
}

// takeBack takes back a message the Mate has not started on, and returns
// the page's id of it.
func (s *Server) takeBack(ctx context.Context, project string, in command) (string, error) {
	b, _, err := s.thread(ctx, in.ThreadID)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(b.waiting, func(w waiting) bool { return w.run["id"] == in.RunID })
	if i < 0 {
		return "", errors.New("the Mate has it already")
	}
	switch w := b.waiting[i]; {
	case w.held > 0:
		_, err = s.Act(ctx, coreapi.ActionRequest{Action: coreapi.ActionUndo, Target: project, TargetKind: "project", Input: strconv.Itoa(w.held)})
	case !w.last:
		err = errors.New("only the last message in the queue can be taken back")
	default:
		host := matehost.Dial(s.MateDir(project))
		text, ok, takeErr := host.TakeLast(ctx)
		switch {
		case takeErr != nil:
			err = takeErr
		case !ok:
			err = errors.New("the Mate has it already")
		case text != w.text: // another page's, queued since
			if _, err = host.Submit(ctx, text); err == nil {
				err = errors.New("only the last message in the queue can be taken back")
			}
		}
	}
	if err != nil {
		return "", err
	}
	s.forget(in.ThreadID, b.waiting[i].message)
	return b.waiting[i].message, nil
}

// receipt is how a command of the page's went.
type receipt struct {
	done chan struct{}
	err  error
}

// once runs a command the first time its id is seen, and tells a second
// ask how that went: a page that lost its socket before the answer may ask
// again, and a message must not reach an agent twice.
func (s *Server) once(id string, run func() error) error {
	if id == "" {
		return run()
	}
	s.sentMu.Lock()
	r, seen := s.receipts[id]
	if !seen {
		r = &receipt{done: make(chan struct{})}
		s.receipts[id] = r
	}
	s.sentMu.Unlock()
	if seen {
		<-r.done
		return r.err
	}
	defer close(r.done)
	r.err = run()
	return r.err
}

// Thread ids: "mate.<project>" and "crew.<project>.<crew>".
func parseThread(id string) (project, crew string, ok bool) {
	if _, old := liveThread(id); old {
		return "", "", false
	}
	kind, rest, _ := strings.Cut(id, ".")
	if kind == "mate" {
		return rest, "", rest != ""
	}
	project, crew, ok = strings.Cut(rest, ".")
	return project, crew, ok && kind == "crew"
}

// provider is the page's name for a harness: its own, for one config.json
// has a provider for, or the first of them, so a row always has an icon.
func (s *Server) provider(kind query.HarnessKind) string {
	first := ""
	for _, p := range s.config["providers"].([]any) {
		id, _ := p.(obj)["instanceId"].(string)
		if id == string(kind) {
			return id
		}
		if first == "" {
			first = id
		}
	}
	return first
}

// shell is the page's side list: the projects, and in each its Mate,
// pinned, and its open Crews.
func (s *Server) shell(ctx context.Context) (obj, error) {
	snap, err := s.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	projects, threads := []any{}, []any{}
	for _, p := range snap.Projects {
		oldest := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		projects = append(projects, obj{"id": p.ProjectID, "title": p.Name, "workspaceRoot": s.MateDir(p.ProjectID),
			"defaultModelSelection": nil, "scripts": []any{}, "createdAt": stamp(oldest), "updatedAt": stamp(oldest)})
		threads = append(threads, s.mate(p).shell(p.ProjectID, "Mate", oldest, s.mateStatus(p.ProjectID), true, "", ""))
		for _, c := range p.Crews {
			b := s.crew(p.ProjectID, c)
			threads = append(threads, b.shell(p.ProjectID, crewTitle(c), s.openedAt(c), crewStatus(c.Status, b), false, c.Worktree.Value.Branch, s.worktree(c)))
		}
	}
	return obj{"schemaVersion": 2, "snapshotSequence": 0, "threads": threads, "archivedThreads": []any{},
		"projects": projects, "eventLogId": "mate"}, nil
}

func (s *Server) openedAt(c query.CrewNode) time.Time {
	if s.OpenedAt == nil {
		return c.CreatedAt
	}
	return s.OpenedAt(c.ProjectID, c.CrewID)
}

func crewTitle(c query.CrewNode) string {
	if c.Task != "" {
		return c.Task
	}
	return c.CrewID
}

// mateStatus is "running" on a turn; the page's "idle" waits for work of
// its own in the background, which is not what a Mate between turns does.
func (s *Server) mateStatus(project string) string {
	if s.live.mate(s.ctx, s.MateDir(project)).busy {
		return "running"
	}
	return "completed"
}

// crewStatus is where a Crew stands: "running" while it is on a turn, else
// what it last reported, or how the turn went that ended with no report.
func crewStatus(st query.CrewStatus, b *builder) string {
	ran := ""
	if len(b.runs) > 0 {
		ran = b.run()["status"].(string)
	}
	switch {
	case ran == "running":
		return ran
	case st == query.CrewNeedsDecision || st == query.CrewBlocked:
		return "waiting"
	case st == query.CrewFailed:
		return "failed"
	case (st == query.CrewSpawned || st == query.CrewWorking) && ran == "":
		return "running" // still starting, or a Crew with no log to read
	case st == query.CrewSpawned || st == query.CrewWorking:
		return ran
	}
	return "completed"
}

// sent is a message the page sent to a thread, under the id it gave it.
type sent struct {
	id, text string
	at       time.Time
}

// sentID finds the ids the page gave its messages, for one reading of the
// thread from its start: two that say the same are told apart by order.
func (s *Server) sentID(thread string) func(string, time.Time) string {
	s.sentMu.Lock()
	list := slices.Clone(s.sent[thread])
	s.sentMu.Unlock()
	return func(text string, at time.Time) string {
		for i, m := range list {
			if strings.TrimSpace(m.text) == strings.TrimSpace(text) && !m.at.After(at.Add(time.Second)) {
				list = slices.Delete(list, i, i+1)
				return m.id
			}
		}
		return ""
	}
}

// kept is something made from files, until they change: key says of what.
type kept struct {
	key string
	v   any
}

// read is load's answer about the file at path, from the last time unless
// the file has changed, and what tells this reading from another.
func read[T any](s *Server, path string, load func() T) (T, string) {
	key := ""
	if info, err := os.Stat(path); err == nil {
		key = fmt.Sprint(info.Size(), info.ModTime().UnixNano())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if k, ok := s.files[path]; ok && k.key == key {
		return k.v.(T), key
	}
	v := load()
	s.files[path] = kept{key, v}
	return v, key
}

// built is a thread as build makes it, again only when key has changed.
func (s *Server) built(id, key string, build func(*builder)) *builder {
	s.mu.Lock()
	k, ok := s.threads[id]
	s.mu.Unlock()
	if ok && k.key == key {
		return k.v.(*builder)
	}
	b := &builder{thread: id, sent: s.sentID(id), files: s.filesOf}
	build(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.threads[id] = kept{key, b}
	return b
}

func (s *Server) newsLog(project string) ([]matehost.News, string) {
	path := matehost.NewsPath(s.MateDir(project))
	return read(s, path, func() []matehost.News {
		list, err := matehost.LoadNews(path)
		if err != nil {
			s.Log(err.Error())
		}
		return list
	})
}

func (s *Server) news(project string) []matehost.News {
	list, _ := s.newsLog(project)
	return list
}

func (s *Server) mate(p query.ProjectNode) *builder {
	id, dir := "mate."+p.ProjectID, s.MateDir(p.ProjectID)
	now := s.live.mate(s.ctx, dir)
	turns, one := read(s, matehost.HistoryPath(dir), func() []matehost.Item {
		return matehost.History(matehost.HistoryPath(dir), historyLimit)
	})
	news, two := s.newsLog(p.ProjectID)
	s.mu.Lock()
	aside := maps.Clone(s.aside[id])
	s.mu.Unlock()
	chat := chatsKey(dir)
	return s.built(id, fmt.Sprint(one, "|", two, "|", now.n, aside, chat), func(b *builder) {
		b.chat = chat
		b.provider, b.model = s.provider(p.Mate.Designated.Value.HarnessKind), "default"
		b.mateThread(turns, now, news, aside)
	})
}

func (s *Server) crew(project string, c query.CrewNode) *builder {
	dir := s.CrewDir(project, c.CrewID)
	log, chat := filepath.Join(dir, crewhost.LogName), chatsKey(dir)
	key := fmt.Sprint(chat)
	if info, err := os.Stat(log); err == nil {
		key = fmt.Sprint(chat, info.Size(), info.ModTime().UnixNano())
	}
	return s.built("crew."+project+"."+c.CrewID, key, func(b *builder) {
		b.provider, b.model = s.provider(c.HarnessKind), cmp.Or(c.Model, "default")
		b.chat = chat
		b.crewThread(log)
		if chat == 0 && len(b.items) == 0 {
			b.oldCrew(dir)
		}
	})
}

// base is what the list's row and the open thread say alike.
func (b *builder) base(project, title string, created time.Time, pinned bool, branch, worktree string) obj {
	updated := created
	if b.last.After(updated) {
		updated = b.last
	}
	t := obj{
		"createdBy": "user", "creationSource": "web", "id": b.thread, "projectId": project, "title": title,
		"providerInstanceId": b.provider, "modelSelection": obj{"instanceId": b.provider, "model": b.model},
		"runtimeMode": "full-access", "interactionMode": "default", "branch": nil, "worktreePath": nil,
		"lineage":    obj{"parentThreadId": nil, "relationshipToParent": nil, "rootThreadId": b.thread},
		"forkedFrom": nil, "activeProviderThreadId": nil, "createdAt": stamp(created), "updatedAt": stamp(updated),
		"archivedAt": nil, "settledOverride": nil, "settledAt": nil, "deletedAt": nil, "lastVisitedAt": stamp(updated),
	}
	if pinned {
		t["pinnedAt"] = stamp(created)
	}
	if worktree != "" {
		t["branch"], t["worktreePath"] = branch, worktree
	}
	return t
}

func (b *builder) shell(project, title string, created time.Time, status string, pinned bool, branch, worktree string) obj {
	t := b.base(project, title, created, pinned, branch, worktree)
	delete(t, "lastVisitedAt")
	for k, v := range (obj{"latestRunId": nil, "activeRunId": nil, "status": status, "pendingRuntimeRequest": b.pending(),
		"latestVisibleMessage": nil, "latestUserMessageAt": nil, "hasActionableProposedPlan": false,
		"itemCount": len(b.items), "visibleItemCount": len(b.items)}) {
		t[k] = v
	}
	if len(b.runs) > 0 {
		r := b.run()
		t["latestRunId"], t["latestRunStartedAt"], t["latestRunCompletedAt"] = r["id"], r["startedAt"], r["completedAt"]
		if status == "running" {
			t["activeRunId"], t["activityRunStatus"], t["activityRunStartedAt"] = r["id"], "running", r["startedAt"]
		}
	}
	if n := len(b.messages); n > 0 {
		m := b.messages[n-1]
		t["latestVisibleMessage"] = obj{"id": m["id"], "role": m["role"], "text": m["text"], "updatedAt": m["updatedAt"]}
	}
	return t
}

// thread is one conversation, and what the page knows it by.
func (s *Server) thread(ctx context.Context, id string) (*builder, obj, error) {
	live, old := liveThread(id)
	project, crew, ok := parseThread(live)
	if !ok {
		return nil, nil, fmt.Errorf("no thread %q", id)
	}
	snap, err := s.Snapshot(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range snap.Projects {
		if p.ProjectID != project {
			continue
		}
		if old && crew == "" {
			return s.putAway(id, p, nil)
		}
		if crew == "" {
			b := s.mate(p)
			return b, b.base(project, "Mate", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), true, "", ""), nil
		}
		for _, c := range p.Crews {
			if c.CrewID == crew && old {
				return s.putAway(id, p, &c)
			}
			if c.CrewID == crew {
				b := s.crew(project, c)
				return b, b.base(project, crewTitle(c), s.openedAt(c), false, c.Worktree.Value.Branch, s.worktree(c)), nil
			}
		}
	}
	return nil, nil, fmt.Errorf("no thread %q", id)
}
