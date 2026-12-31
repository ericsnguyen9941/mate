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
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/query"
)

// configJSON is what the page's server says of itself: recorded from a
// real one, with mate's name and no capability mate lacks.
//
//go:embed config.json
var configJSON []byte

// Options are what a Server is made of.
type Options struct {
	// Root is the workspace directory; MateDir and CrewDir name a Mate's
	// and a Crew's own.
	Root    string
	MateDir func(project string) string
	CrewDir func(project, crew string) string
	// Snapshot reads the workspace, and Act runs one action: the core's.
	Snapshot coreapi.LoadFunc
	// Act nil makes the page read-only.
	Act coreapi.ActionFunc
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
	threads  map[string]kept // by the file each is built from
	sentMu   sync.Mutex
	sent     map[string][]sent   // by thread
	receipts map[string]*receipt // by command id

	ctx  context.Context // the server's own, which its listening ends with
	live *live
}

// New makes a Server, which listens to the Mates until ctx ends.
func New(ctx context.Context, o Options) (*Server, error) {
	s := &Server{Options: o, mux: http.NewServeMux(), threads: map[string]kept{}, sent: map[string][]sent{}, receipts: map[string]*receipt{}, ctx: ctx, live: newLive()}
	if err := json.Unmarshal(configJSON, &s.config); err != nil {
		return nil, err
	}
	s.config["cwd"], s.config["keybindingsConfigPath"] = o.Root, o.Root+"/keybindings.json"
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
			"payload": obj{"environment": env, "cwd": s.Root, "projectName": "mate"}})
		_ = k.chunk(ctx, obj{"version": 1, "sequence": 2, "type": "ready",
			"payload": obj{"environment": env, "at": stamp(time.Now())}})
		<-ctx.Done()
	case "orchestration.subscribeShell":
		s.followShell(ctx, k)
	case "orchestration.subscribeThread":
		var in struct{ ThreadID string }
		_ = json.Unmarshal(k.payload, &in)
		s.followThread(ctx, k, in.ThreadID)
	case "orchestration.getThreadProjection":
		var in struct{ ThreadID string }
		_ = json.Unmarshal(k.payload, &in)
		b, t, err := s.thread(ctx, in.ThreadID)
		if err != nil {
			_ = k.fail(ctx, noThread(in.ThreadID, err))
			return
		}
		_ = k.done(ctx, b.projection(t))
	case "orchestration.dispatchCommand":
		s.dispatch(ctx, k)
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

// dispatch runs a command of the page's: a message to a Mate or a Crew,
// or a stop of the Mate's turn. It goes through the core, as a press on
// any other page does.
func (s *Server) dispatch(ctx context.Context, k call) {
	var in struct {
		Type, CommandID, ThreadID, MessageID, Text string
		Attachments                                []json.RawMessage
		Context                                    struct{ Records []json.RawMessage }
	}
	if err := json.Unmarshal(k.payload, &in); err != nil {
		s.Log("command: " + err.Error())
	}
	refuse := func(err error) {
		_ = k.fail(ctx, obj{"_tag": "OrchestrationV2DispatchCommandError", "commandId": in.CommandID,
			"commandType": in.Type, "message": err.Error()})
	}
	project, crew, ok := parseThread(in.ThreadID)
	req := coreapi.ActionRequest{Target: project, TargetKind: "project", Crew: crew, Input: in.Text}
	switch {
	case in.Type == "thread.visit":
		_ = k.done(ctx, obj{"sequence": 1})
		return
	case !ok:
		refuse(fmt.Errorf("no such thread"))
		return
	case s.Act == nil:
		refuse(fmt.Errorf("this page only looks"))
		return
	case len(in.Attachments)+len(in.Context.Records) > 0:
		// Sent without them, the message would say something else.
		refuse(fmt.Errorf("mate cannot take files, images or quoted context yet; nothing was sent"))
		return
	case in.Type == "message.dispatch" && crew == "":
		req.Action = coreapi.ActionSay
	case in.Type == "message.dispatch":
		req.Action = coreapi.ActionReply
	case (in.Type == "run.interrupt" || in.Type == "thread.stop") && crew == "":
		req.Action = coreapi.ActionInterrupt
	default:
		s.Log("command " + in.Type)
		refuse(fmt.Errorf("mate has no %s", in.Type))
		return
	}
	if in.MessageID != "" {
		s.sentMu.Lock()
		s.sent[in.ThreadID] = append(s.sent[in.ThreadID], sent{in.MessageID, in.Text, time.Now()})
		s.sentMu.Unlock()
	}
	err := s.once(in.CommandID, func() error {
		_, err := s.Act(context.WithoutCancel(ctx), req)
		return err
	})
	if err != nil {
		refuse(err)
		return
	}
	_ = k.done(ctx, obj{"sequence": 1})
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
		if p.Mate.Designated.IsKnown() {
			b := s.mate(p)
			threads = append(threads, b.shell(p.ProjectID, "Mate", oldest, s.mateStatus(p.ProjectID), true))
		}
		for _, c := range p.Crews {
			b := s.crew(p.ProjectID, c)
			threads = append(threads, b.shell(p.ProjectID, crewTitle(c), c.CreatedAt, crewStatus(c.Status), false))
		}
	}
	return obj{"schemaVersion": 2, "snapshotSequence": 0, "threads": threads, "archivedThreads": []any{},
		"projects": projects, "eventLogId": "mate"}, nil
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
	if _, busy := s.live.mate(s.ctx, s.MateDir(project)); busy {
		return "running"
	}
	return "completed"
}

func crewStatus(st query.CrewStatus) string {
	switch st {
	case query.CrewSpawned, query.CrewWorking:
		return "running"
	case query.CrewNeedsDecision, query.CrewBlocked:
		return "waiting"
	case query.CrewFailed:
		return "failed"
	}
	return "completed"
}

// sent is a message the page sent to a thread, under the id it gave it.
type sent struct {
	id, text string
	at       time.Time
}

// sentID is the id of the last message with that text the page sent to the
// thread before at. The caller may hold mu.
func (s *Server) sentID(thread string) func(string, time.Time) string {
	s.sentMu.Lock()
	list := slices.Clone(s.sent[thread])
	s.sentMu.Unlock()
	return func(text string, at time.Time) string {
		for _, m := range slices.Backward(list) {
			if strings.TrimSpace(m.text) == strings.TrimSpace(text) && !m.at.After(at.Add(time.Second)) {
				return m.id
			}
		}
		return ""
	}
}

// kept is a thread built from a file, until the file changes.
type kept struct {
	size  int64
	mtime time.Time
	b     *builder
}

// cached returns the thread last built from file, or build's.
func (s *Server) cached(file string, build func() *builder) *builder {
	info, err := os.Stat(file)
	if err != nil {
		return build()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if k, ok := s.threads[file]; ok && k.size == info.Size() && k.mtime.Equal(info.ModTime()) {
		return k.b
	}
	b := build()
	s.threads[file] = kept{info.Size(), info.ModTime(), b}
	return b
}

func (s *Server) mate(p query.ProjectNode) *builder {
	dir := s.MateDir(p.ProjectID)
	turn, _ := s.live.mate(s.ctx, dir)
	b := s.cached(matehost.HistoryPath(dir), func() *builder { return s.readMate(p) })
	if turn != nil && turn.At.After(b.last) {
		now := *b
		now.sent = s.sentID(b.thread)
		return now.and(*turn)
	}
	return b
}

func (s *Server) crew(project string, c query.CrewNode) *builder {
	return s.cached(filepath.Join(s.CrewDir(project, c.CrewID), crewhost.LogName), func() *builder { return s.readCrew(project, c) })
}

func (s *Server) readMate(p query.ProjectNode) *builder {
	b := &builder{thread: "mate." + p.ProjectID, provider: s.provider(p.Mate.Designated.Value.HarnessKind), model: "default"}
	b.sent = s.sentID(b.thread)
	b.mateThread(s.MateDir(p.ProjectID))
	return b
}

func (s *Server) readCrew(project string, c query.CrewNode) *builder {
	b := &builder{thread: "crew." + project + "." + c.CrewID, provider: s.provider(c.HarnessKind), model: c.Model}
	if b.model == "" {
		b.model = "default"
	}
	b.sent = s.sentID(b.thread)
	b.crewThread(s.CrewDir(project, c.CrewID))
	return b
}

// base is what the list's row and the open thread say alike.
func (b *builder) base(project, title string, created time.Time, pinned bool) obj {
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
	return t
}

func (b *builder) shell(project, title string, created time.Time, status string, pinned bool) obj {
	t := b.base(project, title, created, pinned)
	delete(t, "lastVisitedAt")
	for k, v := range (obj{"latestRunId": nil, "activeRunId": nil, "status": status, "pendingRuntimeRequest": nil,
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
		m := b.messages[n-1].(obj)
		t["latestVisibleMessage"] = obj{"id": m["id"], "role": m["role"], "text": m["text"], "updatedAt": m["updatedAt"]}
	}
	return t
}

// thread is one conversation, and what the page knows it by.
func (s *Server) thread(ctx context.Context, id string) (*builder, obj, error) {
	project, crew, ok := parseThread(id)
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
		if crew == "" {
			b := s.mate(p)
			return b, b.base(project, "Mate", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), true), nil
		}
		for _, c := range p.Crews {
			if c.CrewID == crew {
				b := s.crew(project, c)
				return b, b.base(project, crewTitle(c), c.CreatedAt, false), nil
			}
		}
	}
	return nil, nil, fmt.Errorf("no thread %q", id)
}
