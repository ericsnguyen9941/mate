package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/gitx"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// HeartbeatEvery is how often a stream speaks when nothing changed.
const HeartbeatEvery = 10 * time.Second

// pollEvery is how often a stream looks at its Crews' files.
const pollEvery = time.Second

// The crew meta keys a node reads of its own Crews (internal/spawn's).
const (
	metaBranch   = "branch"
	metaWorktree = "worktree"
)

// ReadRequest reads one request and its body, refusing another protocol.
func ReadRequest(r io.Reader, body any) (Request, error) {
	var req Request
	if err := json.NewDecoder(r).Decode(&req); err != nil {
		return req, observability.WrapError(observability.CodeUsage, "reading the hub's request", err)
	}
	if req.Protocol != Protocol {
		return req, observability.NewError(observability.CodeStateConflict,
			fmt.Sprintf("the hub speaks protocol %d and this node %d: install the same mate on both", req.Protocol, Protocol))
	}
	if req.Cluster == "" {
		return req, observability.NewError(observability.CodeUsage, "the request names no hub")
	}
	if body == nil || len(req.Body) == 0 {
		return req, nil
	}
	return req, json.Unmarshal(req.Body, body)
}

// WriteResponse answers with body, or with err when it is not nil.
func WriteResponse(w io.Writer, body any, err error) error {
	resp := Response{Protocol: Protocol}
	if err != nil {
		resp.Error, resp.Code = err.Error(), string(observability.CodeUnknown)
		var coded *observability.Error
		if errors.As(err, &coded) {
			resp.Code = string(coded.Code)
		}
	} else if resp.Body, err = json.Marshal(body); err != nil {
		return err
	}
	data, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s%s\n", marker, data)
	return err
}

// CollectAll is Collect for each of from. A Crew that cannot be read is a
// record that says why: the others are none of its business.
func CollectAll(ctx context.Context, w *store.Workspace, git gitx.Git, from []CrewFrom) []CrewRecord {
	recs := make([]CrewRecord, 0, len(from))
	for _, f := range from {
		rec, err := Collect(ctx, w, git, f)
		if err != nil {
			rec = CrewRecord{Project: f.Project, Crew: f.Crew, Error: err.Error(),
				StatusFrom: f.Status, StatusNext: f.Status, IncidentsNext: f.Incidents}
		}
		recs = append(recs, rec)
	}
	return recs
}

// Collect reads one Crew of this node from the hub's offsets on.
func Collect(ctx context.Context, w *store.Workspace, git gitx.Git, from CrewFrom) (CrewRecord, error) {
	rec := CrewRecord{Project: from.Project, Crew: from.Crew, StatusFrom: from.Status, StatusNext: from.Status, IncidentsNext: from.Incidents}
	if _, ok := w.Project(from.Project); !ok {
		rec.Missing = true
		return rec, nil
	}
	// The status first: a Crew writes its hand-back and commits before it
	// says `wait-mate`, so what is read after the line is at least as new.
	lines, next, err := w.ReadStatus(from.Project, from.Crew, from.Status)
	if err != nil {
		return rec, err
	}
	var status strings.Builder
	for _, l := range lines {
		status.WriteString(l.Line + "\n")
	}
	rec.Status, rec.StatusNext = status.String(), next

	if rec.Meta, err = w.ReadCrewMeta(from.Project, from.Crew); err != nil {
		return rec, err
	}
	rec.Missing = len(rec.Meta) == 0
	incidents, inext, err := w.ReadIncidents(from.Project, from.Incidents)
	if err != nil {
		return rec, err
	}
	rec.IncidentsNext = inext
	for _, inc := range incidents {
		if inc.Crew == from.Crew {
			rec.Incidents = append(rec.Incidents, inc)
		}
	}
	rec.Docs = map[string]string{}
	for _, name := range store.NodeDocs {
		data, err := os.ReadFile(filepath.Join(w.CrewDir(from.Project, from.Crew), name))
		if err == nil {
			rec.Docs[name] = string(data)
		} else if !os.IsNotExist(err) {
			return rec, err
		}
	}
	if rec.Missing {
		return rec, nil
	}
	return rec, collectGit(ctx, w, git, &rec)
}

func collectGit(ctx context.Context, w *store.Workspace, git gitx.Git, rec *CrewRecord) error {
	cfg, err := w.LoadProject(rec.Project)
	if err != nil {
		return err
	}
	repoCfg, err := cfg.CrewRepo(rec.Meta)
	if err != nil {
		return err
	}
	repo, branch := w.RepoDir(repoCfg.Path), rec.Meta[metaBranch]
	if branch == "" {
		return nil
	}
	exists, err := git.BranchExists(ctx, repo, branch)
	if err != nil {
		return err
	}
	if exists {
		if rec.Head, err = git.HeadCommit(ctx, repo, branch); err != nil {
			return err
		}
	}
	if rel := rec.Meta[metaWorktree]; rel != "" {
		dir := filepath.Join(w.Root(), filepath.FromSlash(rel))
		if _, err := os.Stat(dir); err == nil {
			if rec.Dirty, err = git.IsDirty(ctx, dir); err != nil {
				return err
			}
		}
	}
	return nil
}

// Serve streams what changes of crews to out until ctx ends or out does.
func Serve(ctx context.Context, w *store.Workspace, git gitx.Git, crews []CrewFrom, out io.Writer, poll, heartbeat time.Duration) error {
	stamps := make([]string, len(crews))
	at := slices.Clone(crews)
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	// The first beat goes out at once: the hub learns that it is heard.
	if err := WriteResponse(out, Frame{}, nil); err != nil {
		return err
	}
	spoke := time.Now()
	for {
		// A Project the hub registered after the stream began.
		if err := w.LoadConfig(); err != nil {
			return WriteResponse(out, nil, err)
		}
		for i := range at {
			stamp := stampOf(w, at[i])
			if stamp == stamps[i] {
				continue
			}
			// One that cannot be read is said once: the hub asks again.
			rec := CollectAll(ctx, w, git, at[i:i+1])[0]
			if ctx.Err() != nil {
				return nil
			}
			if err := WriteResponse(out, Frame{Record: &rec}, nil); err != nil {
				return err
			}
			stamps[i], spoke = stamp, time.Now()
			at[i].Status, at[i].Incidents = rec.StatusNext, rec.IncidentsNext
		}
		if time.Since(spoke) >= heartbeat {
			if err := WriteResponse(out, Frame{}, nil); err != nil {
				return err
			}
			spoke = time.Now()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// ServeStream is Serve at the pace a hub expects.
func ServeStream(ctx context.Context, w *store.Workspace, crews []CrewFrom, out io.Writer) error {
	return Serve(ctx, w, gitx.New(), crews, out, pollEvery, HeartbeatEvery)
}

// stampOf changes whenever a file a record is read from does. A stamp taken
// before the read can only make the next look read once more.
func stampOf(w *store.Workspace, c CrewFrom) string {
	paths := map[string]string{
		"meta": w.CrewMeta(c.Project, c.Crew), "status": w.CrewStatus(c.Project, c.Crew), "incidents": w.IncidentsLog(c.Project),
	}
	for _, name := range store.NodeDocs {
		paths[name] = filepath.Join(w.CrewDir(c.Project, c.Crew), name)
	}
	var b strings.Builder
	for _, key := range slices.Sorted(maps.Keys(paths)) {
		if info, err := os.Stat(paths[key]); err == nil {
			fmt.Fprintf(&b, "%s:%d:%d ", key, info.Size(), info.ModTime().UnixNano())
		} else {
			fmt.Fprintf(&b, "%s:- ", key)
		}
	}
	return b.String()
}
