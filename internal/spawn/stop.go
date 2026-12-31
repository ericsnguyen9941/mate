package spawn

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/teardown"
)

// StopResult is what a stop established.
type StopResult struct {
	Project string
	// Agent is the name that was stopped, as `mate.meta` recorded it. It is
	// empty when the meta named none.
	Agent string
	// Session is the workspace's session name the agent was started with.
	Session string
	// SessionID is the harness session uuid kept for a later resume.
	SessionID string
	// AlreadyGone is true when the agent was gone before the stop: the meta
	// was stale and nothing had to be killed.
	AlreadyGone bool
	// Confirmed is true when the stop proved the agent gone: its host let its
	// lock go, or nothing works any more where an older mate had left it in a
	// Herdr pane. It is false on a stop that changed nothing because the
	// record was already closed, and of a crew with no agent on record. Only
	// a confirmed stop may be taken to mean the harness has stopped writing
	// its transcript.
	Confirmed bool
	// Forced says why the agent's end was not its own clean exit. Empty when
	// the harness exited, or when there was no live agent to stop.
	Forced string

	// The fields below are set only by StopCrew; a Mate has no worktree or
	// branch of its own.

	// Branch and Worktree are the crew's, as recorded in its meta before
	// this stop's teardown decision.
	Branch   string
	Worktree string
	// Unlanded is true when the branch was not fully contained in the
	// project's default branch, or the worktree had uncommitted changes.
	Unlanded bool
	// Ahead is the commit count the branch had over the default branch.
	// Only meaningful when Unlanded is true because of the branch.
	Ahead int
	// DirtyFiles is the `git status --porcelain` line count of the
	// worktree. Only meaningful when Unlanded is true because of the
	// worktree. For an OrphanedWorktree it is the number of paths that
	// differ from the branch, and 0 when the files are exactly a commit
	// git already holds.
	DirtyFiles int
	// OrphanedWorktree is true when the worktree directory was there but
	// git no longer treated it as one (its `.git` named a gitdir that is
	// gone, as after the workspace moved machines). It is then judged by
	// its files and removed as a plain directory.
	OrphanedWorktree bool
	// Teardown is TeardownClean or TeardownDiscarded once StopCrew has torn
	// the crew down. It is empty on a refusal, which changes nothing.
	Teardown string
	// State is the terminal state written to `crews/<id>.meta`:
	// CrewStateFinished for a clean stop, CrewStateFailed for a --discard,
	// CrewStateReviewed for a reviewer that delivered a Verdict.
	// Empty on a refusal, for the same reason.
	State string
	// WorktreeRemoved and BranchRemoved report what a teardown actually did,
	// as distinct from what it decided: a crew whose worktree or branch had
	// already been removed by an earlier call leaves these false even on a
	// successful (idempotent) teardown.
	WorktreeRemoved bool
	BranchRemoved   bool
	// Cleanup is what the stop tore down besides the worktree: the repo's
	// teardown command and mate's sweeps (CON-111). Its Pending lines are
	// what was left behind.
	Cleanup teardown.Report
	// AlreadyClosed is true when the crew's meta already recorded a final
	// state: the stop changed nothing, and Teardown and State are the ones
	// recorded by the stop (or merge) that closed it.
	AlreadyClosed bool
	// FromPane is true for a crew an older mate had left in a Herdr pane
	// (PaneTabNote).
	FromPane bool
	// Untaken are the lines the crew's agent never took. Whoever sent one was
	// told that the crew's host keeps it.
	Untaken []string
}

// UntakenNote says what Untaken holds, for the end of a one-line report,
// empty when there is nothing.
func (res StopResult) UntakenNote() string {
	if len(res.Untaken) == 0 {
		return ""
	}
	quoted := make([]string, len(res.Untaken))
	for i, line := range res.Untaken {
		quoted[i] = strconv.Quote(line)
	}
	return fmt.Sprintf("; %d line(s) its agent never took: %s", len(quoted), strings.Join(quoted, ", "))
}

// CrewLine is the one line a crew's stop prints, in the console and in the
// CLI alike (`mate crew stop`, `mate project remove`): exactly what
// happened, what was kept, and the state the crew ends in.
func (res StopResult) CrewLine(project, crew string) string {
	if res.AlreadyClosed {
		return fmt.Sprintf("%s/%s: already closed, state %s; nothing changed", project, crew, res.State)
	}
	agent := res.Agent
	if agent == "" {
		agent = "(none recorded)"
	}
	stopped := "stopped"
	if res.AlreadyGone {
		stopped = "already gone"
	}
	tab := ""
	if res.FromPane {
		tab = "; " + PaneTabNote
	}
	orphan := ""
	if res.OrphanedWorktree && res.WorktreeRemoved {
		orphan = " (git no longer knew the worktree, so its directory was deleted)"
	}
	switch res.Teardown {
	case TeardownClean:
		return fmt.Sprintf("%s/%s: agent %s (%s%s); worktree%s and branch removed (%s was already landed in default); state %s%s",
			project, crew, agent, stopped, tab, orphan, res.Branch, res.State, res.Cleanup.Note()+res.UntakenNote())
	case TeardownDiscarded:
		return fmt.Sprintf("%s/%s: agent %s (%s%s); worktree%s and branch removed with --discard (%d commit(s) ahead, %d dirty file(s) discarded); state %s%s",
			project, crew, agent, stopped, tab, orphan, res.Ahead, res.DirtyFiles, res.State, res.Cleanup.Note()+res.UntakenNote())
	default:
		return fmt.Sprintf("%s/%s: agent %s (%s%s); worktree and branch kept; state %s%s",
			project, crew, agent, stopped, tab, res.State, res.UntakenNote())
	}
}

// StopMate stops the Mate of one project and proves it is gone. Its host's
// socket and host lock say whether it runs, and endHost ends it, its stop op
// first and signals to its pid after (CON-225). Confirmed means the host lock
// is free, so no host process is left to write the transcript.
//
// `mate.meta` keeps `session_id=` - task 10 resumes the conversation from it
// - while what named the host is dropped. A Mate that an older mate ran in a
// pane is not stopped here: stopPaneMate.
func StopMate(ctx context.Context, w *store.Workspace, deps Deps, project string) (StopResult, error) {
	if w == nil {
		return StopResult{}, errUsage("spawn: a workspace is required")
	}
	if err := store.ValidateProjectName(project); err != nil {
		return StopResult{}, err
	}
	meta, err := w.ReadMateMeta(project)
	if err != nil {
		return StopResult{}, err
	}
	out := StopResult{
		Project:   project,
		Agent:     meta[MetaAgent],
		Session:   meta[MetaSession],
		SessionID: meta[MetaSessionID],
	}
	if store.MateInPane(meta) {
		return stopPaneMate(ctx, w, deps, project, meta, out)
	}
	if !store.MateHosted(meta) {
		return out, observability.NewError(observability.CodeNotFound,
			fmt.Sprintf("no Mate is recorded for project %s; %s names no agent", project, w.MateMeta(project)))
	}
	held, err := hostLockHeld(w, project)
	if err != nil {
		return StopResult{}, err
	}
	answers := pingHost(ctx, w.MateDir(project)) == nil
	out.AlreadyGone = !answers && !held
	if !out.AlreadyGone {
		if out.Forced, err = endHost(ctx, w, deps, project, hostPID(meta), answers); err != nil {
			return StopResult{}, err
		}
	}
	return closeMateRecord(w, deps, project, meta, out)
}

// closeMateRecord ends the stop of a Mate that is gone: its meta keeps what a
// restart needs, with the session its harness names from disk when it can.
func closeMateRecord(w *store.Workspace, deps Deps, project string, meta map[string]string, out StopResult) (StopResult, error) {
	kind, _ := deps.Harnesses.Parse(meta[MetaHarness])
	if id := sessionAtStop(deps, kind, w.MateDir(project), meta); id != "" {
		meta[MetaSessionID] = id
		out.SessionID = id
	}
	out.Confirmed = true
	return out, clearRunMeta(w, project, meta, deps.now())
}

// capReason is why a capability is not verified, for a note: its declared
// reason, or its status when it gave none.
func capReason(status harness.CapStatus, reason string) string {
	if strings.TrimSpace(reason) != "" {
		return reason
	}
	if status == harness.CapUndeclared {
		return "undeclared"
	}
	return string(status)
}

// sessionAtStop is the session a stopping agent was in, for the next start to
// resume (task 35, B11), as its harness names it from what is on disk about
// cwd (harness.SessionIdentity.AtStop). Empty means the harness could not say - or has
// no verified session identity, so there is nothing to resume anyway - and
// the caller keeps whatever session_id the meta already had.
func sessionAtStop(deps Deps, kind harness.Kind, cwd string, meta map[string]string) string {
	profile, err := deps.Harnesses.Lookup(kind)
	if err != nil {
		return ""
	}
	session := profile.Capabilities().Session
	if !session.Verified() {
		return ""
	}
	// An unreadable launched_at is the zero time, which no harness goes by.
	launched, _ := time.Parse(time.RFC3339, strings.TrimSpace(meta[MetaLaunchedAt]))
	return session.Impl.AtStop(cwd, launched, "")
}

// clearRunMeta drops everything that named a live agent and keeps what a
// restart needs: the harness, the workspace's session and the harness
// session id. The mode kept is the one the Mate ran in: the next start says
// so when that was a pane.
func clearRunMeta(w *store.Workspace, project string, meta map[string]string, now time.Time) error {
	next := map[string]string{}
	for _, key := range []string{MetaHarness, MetaSession, MetaSessionID, MetaStartedAt, MetaMode} {
		if v := meta[key]; v != "" {
			next[key] = v
		}
	}
	next[MetaStoppedAt] = now.Format(time.RFC3339)
	return w.WriteMateMeta(project, next)
}
