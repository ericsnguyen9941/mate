package spawn

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// crewPlace is the machine a crew runs on: every step of a crew's life that
// touches its agent or its worktree. What does not depend on the machine -
// what may be asked for, who may ask, what a closed crew answers, the merge
// itself - stays in SpawnCrew, StopCrew, RelaunchCrew and MergeCrew, once.
type crewPlace interface {
	// spawn starts the crew of a request SpawnCrew has checked.
	spawn(ctx context.Context, plan crewPlan) (CrewResult, error)
	// stop closes an open crew whose stop lock is held. out has what
	// StopCrew filled in from meta.
	stop(ctx context.Context, project, crew string, meta map[string]string, discard bool, out StopResult) (StopResult, error)
	// relaunch starts an open crew's agent again.
	relaunch(ctx context.Context, project, crew, note string, meta map[string]string, opt RelaunchOptions) (RelaunchResult, error)
	// readyToMerge makes the crew's branch in this machine's repo the one
	// it works on, refuses uncommitted work, and returns the meta as it is
	// then.
	readyToMerge(ctx context.Context, project, crew string, meta map[string]string) (map[string]string, error)
	// handle is the crew's pane in this machine's Herdr, or a refusal.
	handle(ctx context.Context, project, crew string, meta map[string]string) (runtime.AgentHandle, harness.Kind, error)
}

// placeOf is the place a crew's `node=` names, "" for this machine.
func placeOf(w *store.Workspace, deps Deps, node string) crewPlace {
	if node == "" {
		return thisMachine{w: w, deps: deps}
	}
	return onNode{w: w, deps: deps, name: node}
}

// thisMachine is the place of a crew under this workspace's own Herdr. Its
// spawn, stop and relaunch are in crew.go, crew_stop.go and crew_relaunch.go.
type thisMachine struct {
	w    *store.Workspace
	deps Deps
}

func (h thisMachine) readyToMerge(ctx context.Context, project, crew string, meta map[string]string) (map[string]string, error) {
	rel := meta[MetaWorktree]
	if rel == "" {
		return meta, nil
	}
	worktree := filepath.Join(h.w.Root(), filepath.FromSlash(rel))
	if _, err := os.Stat(worktree); err != nil {
		return meta, nil
	}
	dirty, err := h.deps.git().IsDirty(ctx, worktree)
	if err != nil {
		return nil, err
	}
	if dirty > 0 {
		return nil, mergeRefusal(observability.CodeStateConflict,
			fmt.Sprintf("crew %s/%s has %d uncommitted file(s) in %s; have the crew commit or drop them, then merge",
				project, crew, dirty, worktree))
	}
	return meta, nil
}

func (h thisMachine) handle(ctx context.Context, project, crew string, meta map[string]string) (runtime.AgentHandle, harness.Kind, error) {
	if store.CrewDirect(meta) {
		return runtime.AgentHandle{}, "", observability.NewError(observability.CodeStateConflict,
			fmt.Sprintf("crew %s of %s runs without a terminal; it has no pane, only its host's socket", crew, project))
	}
	return agentHandle(ctx, h.w, h.deps, meta, crew, CrewTabLabelPrefix+crew,
		fmt.Sprintf("crew %s of %s is not running; %s names no agent", crew, project, h.w.CrewMeta(project, crew)))
}

// onNode is the place of a crew on another machine (crew_node.go).
type onNode struct {
	w    *store.Workspace
	deps Deps
	name string
}

// readyToMerge reads the crew as the node has it now, not as the copy last
// had it. Its branch then stands in this repo like any other.
func (h onNode) readyToMerge(ctx context.Context, project, crew string, _ map[string]string) (map[string]string, error) {
	rec, err := PullCrew(ctx, h.w, h.deps, project, crew, h.name)
	if err != nil {
		return nil, observability.WrapError(observability.CodeRuntimeUnavailable,
			fmt.Sprintf("merge refused: crew %s/%s could not be read", project, crew), err)
	}
	if rec.Dirty > 0 {
		return nil, mergeRefusal(observability.CodeStateConflict,
			fmt.Sprintf("crew %s/%s has %d uncommitted file(s) in its worktree on node %s; have the crew commit or drop them, then merge", project, crew, rec.Dirty, h.name))
	}
	return h.w.ReadCrewMeta(project, crew)
}

func (h onNode) handle(_ context.Context, project, crew string, _ map[string]string) (runtime.AgentHandle, harness.Kind, error) {
	return runtime.AgentHandle{}, "", observability.NewError(observability.CodeStateConflict,
		fmt.Sprintf("crew %s of %s runs on node %s and has no pane on this machine; `mate peek %s %s` shows what it does", crew, project, h.name, project, crew))
}
