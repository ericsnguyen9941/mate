package node

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/gitx"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// The hub's meta keys for where a Crew runs on its node. They are not
// `agent=` and `session=`, which every reader takes for this machine's.
const (
	MetaNodeAgent   = "node_agent"
	MetaNodeSession = "node_session"
)

// nodeKeys are the meta keys the node decides, by the key the hub keeps them
// under. Every other key of the hub's meta - what it was asked, the review,
// the pull request, how the task ended - is the hub's, and a node never
// changes it.
var nodeKeys = map[string]string{
	"agent":                    MetaNodeAgent,
	"session":                  MetaNodeSession,
	"session_id":               "session_id",
	"sessions":                 "sessions",
	"launched_at":              "launched_at",
	store.MetaBudget:           store.MetaBudget,
	store.MetaBudgetLine:       store.MetaBudgetLine,
	store.MetaBudgetStop:       store.MetaBudgetStop,
	store.MetaBudgetExtensions: store.MetaBudgetExtensions,
	store.MetaBudgetReason:     store.MetaBudgetReason,
	store.MetaBudgetOriginal:   store.MetaBudgetOriginal,
}

// closingKeys go over only when the node closed the Crew by itself, as its
// budget daemon does.
var closingKeys = []string{crewstate.MetaState, crewstate.MetaStoppedAt, "teardown"}

// lostSpawnAfter is how long a Crew the node has no record of may still be
// on its way up: the node records a Crew last.
const lostSpawnAfter = 5 * time.Minute

// OpenOn reports whether meta is of an open Crew, and on which node; "" is
// this machine.
func OpenOn(meta map[string]string) (node string, open bool) {
	return meta[store.MetaNode], len(meta) > 0 && !crewstate.Declare(crewstate.Declaration{Meta: meta}).Closed()
}

// Pull brings the hub's copy of one Crew up to date and returns what the
// node said.
func Pull(ctx context.Context, w *store.Workspace, git gitx.Git, c Client, project, crew string) (CrewRecord, error) {
	recs, err := pull(ctx, w, git, c, [][2]string{{project, crew}})
	if err != nil {
		return CrewRecord{}, err
	}
	return recs[0], nil
}

// PullNode does the same for every open Crew of project on c's node; an
// empty project is every Project.
func PullNode(ctx context.Context, w *store.Workspace, git gitx.Git, c Client, project string) error {
	crews, err := openCrews(w, project, c.Config.Name)
	if err != nil || len(crews) == 0 {
		return err
	}
	_, err = pull(ctx, w, git, c, crews)
	return err
}

func pull(ctx context.Context, w *store.Workspace, git gitx.Git, c Client, crews [][2]string) ([]CrewRecord, error) {
	req, err := cursors(w, crews)
	if err != nil {
		return nil, err
	}
	var reply SyncReply
	if err := c.Call(ctx, OpSync, req, &reply); err != nil {
		if errors.Is(err, ErrUnreachable) {
			_ = w.SetNodeError(c.Config.Name, err.Error(), time.Now())
		}
		return nil, err
	}
	if len(reply.Records) != len(crews) {
		return nil, observability.NewError(observability.CodeUnknown,
			fmt.Sprintf("node %s answered for %d of %d crews", c.Config.Name, len(reply.Records), len(crews)))
	}
	if err := w.SetNodeSeen(c.Config.Name, time.Now()); err != nil {
		return nil, err
	}
	var errs []error
	for _, rec := range reply.Records {
		if err := Apply(ctx, w, git, c, rec); err != nil {
			errs = append(errs, fmt.Errorf("%s/%s: %w", rec.Project, rec.Crew, err))
		}
	}
	return reply.Records, errors.Join(errs...)
}

// cursors is the request for what is new of crews.
func cursors(w *store.Workspace, crews [][2]string) (SyncRequest, error) {
	var req SyncRequest
	for _, id := range crews {
		cur, err := w.ReadNodeCursor(id[0], id[1])
		if err != nil {
			return req, err
		}
		req.Crews = append(req.Crews, CrewFrom{Project: id[0], Crew: id[1], Status: cur.Status, Incidents: cur.Incidents})
	}
	return req, nil
}

// openCrews are the open Crews of project ("" for all) on node ("" for all
// nodes), as project and crew.
func openCrews(w *store.Workspace, project, node string) ([][2]string, error) {
	var out [][2]string
	for _, ref := range w.Projects() {
		if project != "" && ref.Name != project {
			continue
		}
		ids, err := w.CrewIDs(ref.Name)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			meta, err := w.ReadCrewMeta(ref.Name, id)
			if err != nil {
				continue
			}
			if on, open := OpenOn(meta); open && on != "" && (node == "" || on == node) {
				out = append(out, [2]string{ref.Name, id})
			}
		}
	}
	return out, nil
}

// Apply writes one record into the hub's copy. The branch, the documents and
// the meta go first and the status lines last: a `wait-mate` wakes the Mate,
// who must then find the work it speaks of. When any of it fails no line is
// written, and the next record brings them again. A record applied twice, or
// by two processes at once, changes nothing the second time.
//
// A failure is this Crew's alone. It is kept with the copy, for whoever shows
// the Crew to say that the copy is old.
func Apply(ctx context.Context, w *store.Workspace, git gitx.Git, c Client, rec CrewRecord) error {
	err := apply(ctx, w, git, c, rec)
	if ctx.Err() != nil {
		return err
	}
	why := ""
	if err != nil {
		why = err.Error()
	}
	return errors.Join(err, w.SetNodeCopyError(rec.Project, rec.Crew, why))
}

func apply(ctx context.Context, w *store.Workspace, git gitx.Git, c Client, rec CrewRecord) error {
	if rec.Error != "" {
		return fmt.Errorf("node %s could not read the crew: %s", c.Config.Name, rec.Error)
	}
	return w.WithNodeCursor(rec.Project, rec.Crew, func(cur store.NodeCursor, save func(store.NodeCursor) error) error {
		meta, err := w.ReadCrewMeta(rec.Project, rec.Crew)
		if err != nil {
			return err
		}
		if on, open := OpenOn(meta); !open || on != c.Config.Name {
			return nil
		}
		if rec.Missing || rec.Meta[store.MetaHubSpawn] != meta[store.MetaHubSpawn] {
			return applyMissing(w, rec, meta, c.Config.Name)
		}
		if rec.StatusFrom > cur.Status {
			return fmt.Errorf("node %s sent status from byte %d and the copy is at %d", c.Config.Name, rec.StatusFrom, cur.Status)
		}
		if rec.Head != "" && rec.Head != cur.Head {
			if err := fetchBranch(ctx, w, git, c, rec, meta); err != nil {
				return err
			}
			cur.Head = rec.Head
			if err := save(cur); err != nil {
				return err
			}
		}
		for _, name := range slices.Sorted(maps.Keys(rec.Docs)) {
			if err := w.WriteNodeDoc(rec.Project, rec.Crew, name, []byte(rec.Docs[name])); err != nil {
				return err
			}
		}
		if next := mergeMeta(meta, rec.Meta); !maps.Equal(next, meta) {
			if err := w.WriteCrewMeta(rec.Project, rec.Crew, next); err != nil {
				return err
			}
		}
		if err := dropLandedBranch(ctx, w, git, rec, meta); err != nil {
			return err
		}
		if cur, err = applyIncidents(w, rec, cur, save); err != nil {
			return err
		}
		if rec.StatusNext <= cur.Status {
			return nil
		}
		text := rec.Status[min(cur.Status-rec.StatusFrom, int64(len(rec.Status))):]
		_, err = w.AppendNodeStatus(rec.Project, rec.Crew, cur, text, rec.StatusNext, save)
		return err
	})
}

// applyMissing closes a Crew whose spawn never came up: the connection broke
// during it, so the hub could not know.
func applyMissing(w *store.Workspace, rec CrewRecord, meta map[string]string, node string) error {
	started, err := time.Parse(time.RFC3339, meta["started_at"])
	if err == nil && time.Since(started) < lostSpawnAfter {
		return nil
	}
	return w.UpdateCrewMeta(rec.Project, rec.Crew, map[string]string{
		crewstate.MetaState: string(crewstate.StateFailed),
		"failed_reason":     "node " + node + " has no record of this crew: its spawn did not come up, or its workspace was replaced",
	})
}

func mergeMeta(hub, node map[string]string) map[string]string {
	next := maps.Clone(hub)
	for from, to := range nodeKeys {
		if v, ok := node[from]; ok {
			next[to] = v
		} else {
			delete(next, to)
		}
	}
	if crewstate.Declare(crewstate.Declaration{Meta: node}).Closed() {
		for _, key := range closingKeys {
			if v, ok := node[key]; ok {
				next[key] = v
			}
		}
	}
	return next
}

// applyIncidents copies what the node's observer filed. A line the hub has
// already is skipped, so a crash between an append and the cursor's save
// repeats none.
func applyIncidents(w *store.Workspace, rec CrewRecord, cur store.NodeCursor, save func(store.NodeCursor) error) (store.NodeCursor, error) {
	if rec.IncidentsNext <= cur.Incidents {
		return cur, nil
	}
	if len(rec.Incidents) > 0 {
		have, _, err := w.ReadIncidents(rec.Project, 0)
		if err != nil {
			return cur, err
		}
		for _, inc := range rec.Incidents {
			if slices.ContainsFunc(have, func(h store.IncidentEntry) bool {
				return h.Time.Equal(inc.Time) && h.Crew == inc.Crew && h.Kind == inc.Kind && h.State == inc.State && h.Text == inc.Text
			}) {
				continue
			}
			if err := w.AppendIncident(rec.Project, inc); err != nil {
				return cur, err
			}
		}
	}
	cur.Incidents = rec.IncidentsNext
	return cur, save(cur)
}

func fetchBranch(ctx context.Context, w *store.Workspace, git gitx.Git, c Client, rec CrewRecord, meta map[string]string) error {
	repoCfg, repo, err := crewRepo(w, rec.Project, meta)
	if err != nil {
		return err
	}
	branch := meta[metaBranch]
	if err := git.FetchBranch(ctx, repo, c.RepoURL(c.repoDir(repoCfg)), branch, c.GitEnv()); err != nil {
		return fmt.Errorf("bringing branch %s over from node %s: %w", branch, c.Config.Name, err)
	}
	return nil
}

// dropLandedBranch deletes the hub's copy of the branch of a Crew the node
// closed by itself, which it does only for one with nothing unlanded: left
// here, the branch would refuse a new Crew of that id. One that holds
// anything the default branch lacks stays.
func dropLandedBranch(ctx context.Context, w *store.Workspace, git gitx.Git, rec CrewRecord, meta map[string]string) error {
	if rec.Head != "" || !crewstate.Declare(crewstate.Declaration{Meta: rec.Meta}).Closed() {
		return nil
	}
	repoCfg, repo, err := crewRepo(w, rec.Project, meta)
	if err != nil {
		return err
	}
	exists, err := git.BranchExists(ctx, repo, meta[metaBranch])
	if err != nil || !exists {
		return err
	}
	landed, err := git.IsAncestor(ctx, repo, meta[metaBranch], repoCfg.DefaultBranch)
	if err != nil || !landed {
		return err
	}
	return git.DeleteBranch(ctx, repo, meta[metaBranch])
}

func crewRepo(w *store.Workspace, project string, meta map[string]string) (store.RepoConfig, string, error) {
	cfg, err := w.LoadProject(project)
	if err != nil {
		return store.RepoConfig{}, "", err
	}
	repoCfg, err := cfg.CrewRepo(meta)
	if err != nil {
		return store.RepoConfig{}, "", err
	}
	return repoCfg, w.RepoDir(repoCfg.Path), nil
}

// repoDir is where the node keeps a repo: the same place under its root.
func (c Client) repoDir(repo store.RepoConfig) string {
	return strings.TrimSuffix(c.Config.Root, "/") + "/" + strings.TrimPrefix(repo.Path, "/")
}

// PushBase brings the node's default branch of repo up to the hub's, which a
// Crew there branches from and rebases onto.
func PushBase(ctx context.Context, w *store.Workspace, git gitx.Git, c Client, repo store.RepoConfig) error {
	if err := git.PushBranch(ctx, w.RepoDir(repo.Path), c.RepoURL(c.repoDir(repo)), repo.DefaultBranch, c.GitEnv()); err != nil {
		return observability.WrapError(observability.CodeRuntimeUnavailable,
			fmt.Sprintf("bringing %s of %s over to node %s", repo.DefaultBranch, repo.Name, c.Config.Name), err)
	}
	return nil
}
