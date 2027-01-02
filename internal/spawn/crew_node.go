package spawn

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/node"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/teardown"
)

// A crew on a node (docs/plans/cluster-2026-12-28.md). The node runs the
// ordinary SpawnCrew, StopCrew and RelaunchCrew in its own workspace; what is
// here is the hub's half: what it decides before it asks, and the record it
// keeps. That record names no runner, agent, host or worktree, which
// every reader already takes for "nothing of it runs on this machine", so
// recovery, the observer, the watch over crew hosts and gc leave it alone.

// PullCrew brings the copy of a crew on a node up to date and returns what
// the node said of it.
func PullCrew(ctx context.Context, w *store.Workspace, deps Deps, project, crew, on string) (node.CrewRecord, error) {
	c, err := node.Dial(w, on)
	if err != nil {
		return node.CrewRecord{}, err
	}
	return node.Pull(ctx, w, deps.git(), c, project, crew)
}

// PullProject brings the copies of project's open crews on one node up to
// date. A node with none is not asked.
func PullProject(ctx context.Context, w *store.Workspace, deps Deps, on, project string) error {
	c, err := node.Dial(w, on)
	if err != nil {
		return err
	}
	return node.PullNode(ctx, w, deps.git(), c, project)
}

// spawn is SpawnCrew's second half for a crew on a node.
//
// The hub's record is written before the node is asked: a connection that
// breaks during the spawn leaves a crew that may be running, and the record
// is what makes the hub go on asking about it. A refusal the node answered
// with closes the record as failed, as a local spawn's does.
func (h onNode) spawn(ctx context.Context, plan crewPlan) (CrewResult, error) {
	w, deps, on := h.w, h.deps, h.name
	c, err := node.Dial(w, on)
	if err != nil {
		return CrewResult{}, err
	}
	git := deps.git()
	if exists, err := git.BranchExists(ctx, plan.repo, plan.branch); err != nil {
		return CrewResult{}, err
	} else if exists {
		return CrewResult{}, observability.NewError(observability.CodeAlreadyExists,
			fmt.Sprintf("branch %s already exists in %s; a crew always starts on a new branch", plan.branch, plan.repo))
	}
	base, err := git.HeadCommit(ctx, plan.repo, plan.repoCfg.DefaultBranch)
	if err != nil {
		return CrewResult{}, err
	}
	origin, err := git.RemoteURL(ctx, plan.repo, "origin")
	if err != nil {
		return CrewResult{}, err
	}
	if err := c.Call(ctx, node.OpRepo, node.RepoRequest{
		Project: plan.project, Path: plan.repoCfg.Path, Name: plan.repoCfg.Name,
		DefaultBranch: plan.repoCfg.DefaultBranch, Teardown: plan.repoCfg.Teardown, Origin: origin,
	}, nil); err != nil {
		return CrewResult{}, err
	}
	if err := node.PushBase(ctx, w, git, c, plan.repoCfg); err != nil {
		return CrewResult{}, err
	}

	startedAt := deps.now()
	meta := map[string]string{
		MetaTask:       plan.task,
		MetaHarness:    string(plan.kind),
		MetaBranch:     plan.branch,
		MetaKind:       planKind(plan).String(),
		MetaDelivery:   plan.delivery,
		MetaSize:       plan.size.String(),
		store.MetaRepo: plan.repoCfg.Name,
		store.MetaNode: on,
		// The time tells two spawns of one id apart.
		store.MetaHubSpawn: strconv.FormatInt(startedAt.UnixNano(), 10),
		MetaLane:           plan.lane,
		MetaSessions:       "1",
		MetaStartedAt:      startedAt.Format(time.RFC3339),
		MetaState:          CrewStateSpawned,
	}
	if plan.model != "" {
		meta[MetaModel] = plan.model
	}
	if plan.effort != "" {
		meta[MetaEffort] = string(plan.effort)
	}
	if plan.budget > 0 {
		meta[MetaBudget] = strconv.FormatInt(plan.budget, 10)
	}
	if plan.rotationSlot > 0 {
		meta[MetaRotationSlot] = strconv.Itoa(plan.rotationSlot)
	}
	statusPath := w.CrewStatus(plan.project, plan.crew)
	if err := createStatusFile(w, statusPath); err != nil {
		return CrewResult{}, err
	}
	// A crew id used before on this node starts past what that crew wrote
	// there: the node keeps the old logs, and so does the hub.
	var past node.SyncReply
	if err := c.Call(ctx, node.OpSync, node.SyncRequest{Crews: []node.CrewFrom{{Project: plan.project, Crew: plan.crew}}}, &past); err != nil {
		return CrewResult{}, err
	}
	cursor := store.NodeCursor{}
	if len(past.Records) == 1 {
		if past.Records[0].Error != "" {
			// Without where the old logs end, their lines would be taken
			// for the new crew's.
			return CrewResult{}, observability.NewError(observability.CodeStateConflict,
				fmt.Sprintf("node %s cannot read what an earlier crew %s left there: %s", on, plan.crew, past.Records[0].Error))
		}
		cursor.Status, cursor.Incidents = past.Records[0].StatusNext, past.Records[0].IncidentsNext
	}
	if err := w.WithNodeCursor(plan.project, plan.crew, func(_ store.NodeCursor, save func(store.NodeCursor) error) error {
		return save(cursor)
	}); err != nil {
		return CrewResult{}, err
	}
	if err := w.WriteCrewMeta(plan.project, plan.crew, meta); err != nil {
		return CrewResult{}, err
	}

	var reply node.SpawnReply
	err = c.Call(ctx, node.OpSpawn, node.SpawnRequest{
		Project: plan.project, Crew: plan.crew, Repo: plan.repoCfg.Name, Base: base, ID: meta[store.MetaHubSpawn],
		Harness: string(plan.kind), Model: plan.model, Effort: string(plan.effort),
		Brief: plan.brief, Task: plan.task, Scout: plan.scout, Delivery: plan.delivery,
		Budget: plan.budget, Size: plan.size.String(),
		WorkspaceRules: plan.crewRulesWS, ProjectRules: plan.crewRulesProject,
	}, &reply)
	if errors.Is(err, node.ErrUnreachable) {
		return CrewResult{}, observability.WrapError(observability.CodeRuntimeUnavailable, fmt.Sprintf(
			"the connection broke during the spawn, so crew %s/%s may be running on node %s; it is recorded and mate goes on asking the node - do not spawn it again before `mate crew list %s --all` says it failed",
			plan.project, plan.crew, on, plan.project), err)
	}
	if err != nil {
		_ = w.UpdateCrewMeta(plan.project, plan.crew, map[string]string{
			MetaState: CrewStateFailed, MetaFailedReason: oneLineReason(err),
		})
		return CrewResult{}, err
	}
	note := reply.Note
	if _, err := node.Pull(ctx, w, git, c, plan.project, plan.crew); err != nil {
		note = strings.TrimPrefix(note+"; the crew runs, but its first state was not read: "+err.Error(), "; ")
	}
	return CrewResult{
		Project: plan.project, Crew: plan.crew, Node: on, Note: note, Omitted: reply.Omitted,
		Harness: plan.kind, Model: plan.model, Effort: plan.effort, EffortOmitted: reply.EffortOmitted,
		Budget: plan.budget, Task: plan.task, Repo: plan.repoCfg.Name, Branch: plan.branch,
		Delivery: plan.delivery, Size: plan.size, Worktree: reply.Worktree,
		BriefPath: w.CrewBrief(plan.project, plan.crew), StatusPath: statusPath, StartedAt: startedAt,
		BriefDelivered: reply.BriefDelivered, DeliveryWarning: reply.DeliveryWarning, PaneTail: reply.Tail,
	}, nil
}

// stop is StopCrew for a crew on a node, under the crew's stop lock.
// Whether the work landed is decided here, from the branch as it was just
// brought over and this repo's default branch: the node has not seen the
// merge, nor a pull request GitHub squashed. The node stops nothing when its
// crew has moved past what was decided on.
func (h onNode) stop(ctx context.Context, project, crew string, _ map[string]string, discard bool, out StopResult) (StopResult, error) {
	w, deps, on := h.w, h.deps, h.name
	rec, err := PullCrew(ctx, w, deps, project, crew, on)
	if err != nil {
		return out, observability.WrapError(observability.CodeRuntimeUnavailable, fmt.Sprintf(
			"crew stop %s/%s: nothing was stopped; if node %s is gone for good, `mate node remove %s --abandon` closes its crews as failed", project, crew, on, on), err)
	}
	// The pull may have found that the node closed the crew itself.
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return out, err
	}
	cfg, err := w.LoadProject(project)
	if err != nil {
		return out, err
	}
	repoCfg, err := cfg.CrewRepo(meta)
	if err != nil {
		return out, err
	}
	repo, git := w.RepoDir(repoCfg.Path), deps.git()
	out.Branch, out.SessionID = meta[MetaBranch], meta[MetaSessionID]
	branchExists, err := git.BranchExists(ctx, repo, out.Branch)
	if err != nil {
		return out, err
	}
	landed, ahead := true, 0
	if branchExists {
		if landed, err = git.IsAncestor(ctx, repo, out.Branch, repoCfg.DefaultBranch); err != nil {
			return out, err
		}
		landed = landed || meta[crewstate.MetaPRState] == crewstate.PRStateMerged
		if !landed {
			if ahead, err = git.AheadCount(ctx, repo, out.Branch, repoCfg.DefaultBranch); err != nil {
				return out, err
			}
		}
	}
	unlanded := !landed || rec.Dirty > 0
	out.Unlanded, out.Ahead, out.DirtyFiles = unlanded, ahead, rec.Dirty
	if unlanded && !discard {
		return out, observability.WrapError(observability.CodeStateConflict, fmt.Sprintf(
			"branch %s is %d commit(s) ahead of %s and its worktree on node %s has %d dirty file(s); nothing was stopped - land the branch, or rerun with --discard to throw the work away",
			out.Branch, ahead, repoCfg.DefaultBranch, on, rec.Dirty), ErrUnlandedWork)
	}

	var reply node.StopReply
	if !rec.Missing {
		c, err := node.Dial(w, on)
		if err != nil {
			return out, err
		}
		if err := c.Call(ctx, node.OpStop, node.StopRequest{Project: project, Crew: crew, Head: rec.Head, Discard: discard}, &reply); err != nil {
			return out, err
		}
	}
	out.AlreadyGone, out.Untaken = reply.AlreadyGone || rec.Missing, reply.Untaken
	out.Forced, out.WorktreeRemoved = reply.Forced, reply.WorktreeRemoved
	if branchExists {
		if err := git.DeleteBranch(ctx, repo, out.Branch); err != nil {
			return out, err
		}
		out.BranchRemoved = true
	}
	stopped := clearCrewRunMeta(meta)
	if reply.Cleanup != "" {
		stopped[MetaCleanup] = reply.Cleanup
	}
	out.Teardown, out.State = TeardownClean, CrewStateFinished
	if unlanded {
		out.Teardown, out.State = TeardownDiscarded, CrewStateFailed
	}
	if verdict := ReviewerVerdict(w, project, crew); verdict != "" {
		out.State = CrewStateReviewed
		stopped[crewstate.MetaVerdict] = verdict
	}
	return out, writeCrewTeardownMeta(w, project, crew, stopped, deps.now(), out.Teardown, out.State)
}

// relaunch is RelaunchCrew for a crew on a node.
func (h onNode) relaunch(ctx context.Context, project, crew, note string, meta map[string]string, opt RelaunchOptions) (RelaunchResult, error) {
	w, deps, on := h.w, h.deps, h.name
	if opt.Fresh != nil {
		return RelaunchResult{}, observability.NewError(observability.CodeStateConflict,
			fmt.Sprintf("crew %s/%s runs on node %s, which opens its fresh sessions itself: use `mate send`", project, crew, on))
	}
	if opt.Autocompact != nil {
		return RelaunchResult{}, observability.NewError(observability.CodeStateConflict,
			fmt.Sprintf("crew %s/%s runs on node %s, whose own workspace says when a crew compacts", project, crew, on))
	}
	c, err := node.Dial(w, on)
	if err != nil {
		return RelaunchResult{}, err
	}
	var reply node.RelaunchReply
	if err := c.Call(ctx, node.OpRelaunch, node.RelaunchRequest{Project: project, Crew: crew, Note: note, Resume: opt.Resume || opt.Keep, Keep: opt.Keep}, &reply); err != nil {
		return RelaunchResult{}, err
	}
	// The crew runs again whether or not its new session is read now.
	_, _ = node.Pull(ctx, w, deps.git(), c, project, crew)
	return RelaunchResult{
		Project: project, Crew: crew, Harness: harness.Kind(meta[MetaHarness]), Model: meta[MetaModel], Effort: harness.Effort(meta[MetaEffort]),
		Agent: CrewAgentNamePrefix + "-" + crew, Node: on, Repo: meta[store.MetaRepo], Branch: meta[MetaBranch], Worktree: reply.Worktree,
		BriefPath: w.CrewBrief(project, crew), Stopped: reply.Stopped, Note: reply.Note, Omitted: reply.Omitted,
		DeliveryWarning: reply.DeliveryWarning, PaneTail: reply.Tail,
	}, nil
}

// NodeCLI runs a mate command about a crew on the node the crew runs on, and
// reads the crew's copy again after it. on is "" when the crew runs on this
// machine, and nothing was run. The command's `--workspace` is the node's.
func NodeCLI(ctx context.Context, w *store.Workspace, deps Deps, project, crew string, req node.CLIRequest) (on string, reply node.CLIReply, err error) {
	if err := store.ValidateProjectName(project); err != nil {
		return "", reply, err
	}
	if err := store.ValidateCrewID(crew); err != nil {
		return "", reply, err
	}
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return "", reply, err
	}
	on, open := node.OpenOn(meta)
	if on == "" {
		return "", reply, nil
	}
	if !open {
		return on, reply, observability.NewError(observability.CodeStateConflict, fmt.Sprintf("crew %s/%s is closed", project, crew))
	}
	c, err := node.Dial(w, on)
	if err != nil {
		return on, reply, err
	}
	req.Project, req.Crew = project, crew
	err = c.Call(ctx, node.OpCLI, req, &reply)
	if !errors.Is(err, node.ErrUnreachable) {
		// A refused command may still have changed something, such as the
		// brief it then could not tell the crew of.
		_, _ = node.Pull(ctx, w, deps.git(), c, project, crew)
	}
	return on, reply, err
}

// TellNode is NodeCLI for a command that says something to the crew, and the
// one way to do so: the node first gets the default branch, which the crew
// may be told to rebase onto, and what was said is recorded here too, so that
// this machine's box shows a question answered.
func TellNode(ctx context.Context, w *store.Workspace, deps Deps, project, crew, source, text string, req node.CLIRequest) (on string, reply node.CLIReply, err error) {
	if err := store.ValidateProjectName(project); err != nil {
		return "", reply, err
	}
	if err := store.ValidateCrewID(crew); err != nil {
		return "", reply, err
	}
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return "", reply, err
	}
	// NodeCLI answers for a crew of this machine and for a closed one.
	if on, open := node.OpenOn(meta); on != "" && open {
		if err := pushBaseFor(ctx, w, deps, project, meta); err != nil {
			return on, reply, err
		}
	}
	req.Mate = source == store.SourceMate
	on, reply, err = NodeCLI(ctx, w, deps, project, crew, req)
	if on == "" || err != nil {
		return on, reply, err
	}
	return on, reply, w.AppendSent(project, store.SentEntry{Source: source, Target: store.CrewTarget(crew), Text: text})
}

// pushBaseFor brings the default branch a crew on a node rebases onto up to
// this machine's.
func pushBaseFor(ctx context.Context, w *store.Workspace, deps Deps, project string, meta map[string]string) error {
	cfg, err := w.LoadProject(project)
	if err != nil {
		return err
	}
	repoCfg, err := cfg.CrewRepo(meta)
	if err != nil {
		return err
	}
	c, err := node.Dial(w, meta[store.MetaNode])
	if err != nil {
		return err
	}
	return node.PushBase(ctx, w, deps.git(), c, repoCfg)
}

// ServeStop is a node's side of onNode.stop: StopCrew once the crew is found
// as the hub saw it. What the hub decided landed is recorded as finished
// here too, though this machine has not seen it land.
func ServeStop(ctx context.Context, w *store.Workspace, deps Deps, req node.StopRequest) (node.StopReply, error) {
	if !req.Discard {
		rec, err := node.Collect(ctx, w, deps.git(), node.CrewFrom{Project: req.Project, Crew: req.Crew})
		if err != nil {
			return node.StopReply{}, err
		}
		if _, open := node.OpenOn(rec.Meta); open && (rec.Head != req.Head || rec.Dirty > 0) {
			return node.StopReply{}, observability.NewError(observability.CodeStateConflict, fmt.Sprintf(
				"crew %s/%s changed its branch or worktree after the hub looked; nothing was stopped - run the stop again", req.Project, req.Crew))
		}
	}
	res, err := StopCrew(ctx, w, deps, req.Project, req.Crew, true)
	if err != nil {
		return node.StopReply{}, err
	}
	if !req.Discard && !res.AlreadyClosed {
		if err := w.UpdateCrewMeta(req.Project, req.Crew, map[string]string{MetaTeardown: TeardownClean, MetaState: CrewStateFinished}); err != nil {
			return node.StopReply{}, err
		}
	}
	return node.StopReply{AlreadyGone: res.AlreadyGone, Forced: res.Forced, WorktreeRemoved: res.WorktreeRemoved,
		Cleanup: cleanupMeta(res.Cleanup), Untaken: res.Untaken}, nil
}

func cleanupMeta(r teardown.Report) string {
	if !r.Ran() {
		return ""
	}
	return r.Meta()
}
