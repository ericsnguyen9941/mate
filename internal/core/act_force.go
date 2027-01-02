package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// What the app page's menus on a Project and on a Crew ask for, and no other
// UI does.

// forceRestart is ActionForceRestart. Every agent goes on in the conversation
// it remembers, and its chat in the UIs begins anew. One that does not come up
// keeps none of the others down.
func (e *Engine) forceRestart(ctx context.Context, req coreapi.ActionRequest) (string, error) {
	ws, deps := e.o.Workspace, e.o.Spawn
	if err := ws.RequireProject(req.Target); err != nil {
		return "", err
	}
	kind, err := e.restartHarness(req.Target)
	if err != nil {
		return "", err
	}
	if _, err := spawn.StopMate(ctx, ws, deps, req.Target); err != nil && !mateNotRecorded(err) {
		return "", err
	}
	var failed []error
	if err := e.newMateChat(req.Target); err != nil {
		failed = append(failed, fmt.Errorf("the Mate's chat so far stays: %w", err))
	}
	if _, err := spawn.StartMate(ctx, ws, deps, spawn.StartRequest{Project: req.Target, Resume: true, Harness: kind}); err != nil {
		failed = append(failed, fmt.Errorf("the Mate: %w", err))
	}
	ids, err := ws.CrewIDs(req.Target)
	if err != nil {
		failed = append(failed, err)
	}
	crews := 0
	for _, id := range ids {
		meta, err := ws.ReadCrewMeta(req.Target, id)
		if err == nil && (crewstate.State(meta[spawn.MetaState]).Closed() || !store.CrewRecorded(meta) && meta[store.MetaNode] == "") {
			continue
		}
		if err == nil {
			_, err = spawn.RelaunchCrew(ctx, ws, deps, req.Target, id, "", spawn.RelaunchOptions{Keep: true, NewChat: true})
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("crew %s: %w", id, err))
			continue
		}
		crews++
	}
	if len(failed) > 0 {
		return "", fmt.Errorf("%d of %d agents of %s did not start again: %w", len(failed), len(failed)+crews, req.Target, errors.Join(failed...))
	}
	return fmt.Sprintf("the Mate of %s and %d crew(s) started again in their conversations", req.Target, crews), nil
}

// crewContext is ActionCrewContext.
func (e *Engine) crewContext(ctx context.Context, req coreapi.ActionRequest) (string, error) {
	tokens, err := strconv.Atoi(req.Input)
	if err != nil || tokens < 0 || req.Target == "" || req.Crew == "" {
		return "", observability.NewError(observability.CodeUsage,
			fmt.Sprintf("a compaction threshold needs a Crew and a number of tokens; the request named %s/%s and %q", req.Target, req.Crew, req.Input))
	}
	res, err := spawn.RelaunchCrew(ctx, e.o.Workspace, e.o.Spawn, req.Target, req.Crew, "", spawn.RelaunchOptions{Keep: true, Autocompact: &tokens})
	if err != nil {
		return "", err
	}
	line := fmt.Sprintf("crew %s compacts at %d tokens from now on", res.Crew, tokens)
	if tokens == 0 {
		line = fmt.Sprintf("crew %s compacts where the workspace says again", res.Crew)
	}
	if res.ResumeNote != "" {
		line += "; " + res.ResumeNote
	}
	return line, nil
}

// deleteProject is ActionDeleteProject. The Mate is asked to record nothing
// first: what it would write goes as well.
func (e *Engine) deleteProject(ctx context.Context, req coreapi.ActionRequest) (string, error) {
	if e.trash == "" {
		return "", observability.NewError(observability.CodeStateConflict,
			"mate knows no Trash on this system to put the Project in; remove it instead, which keeps its files")
	}
	w, err := store.Open(e.o.Workspace.Root()) // as removeProject does, and for its reason
	if err != nil {
		return "", err
	}
	if err := e.nothingUnlanded(ctx, w, req.Target); err != nil {
		return "", err
	}
	if _, err := spawn.RemoveProject(ctx, w, e.o.Spawn, req.Target, spawn.RemoveProjectOptions{}); err != nil {
		return "", err
	}
	dir := w.ProjectDir(req.Target)
	if out, err := exec.CommandContext(ctx, e.trash, dir).CombinedOutput(); err != nil {
		return "", fmt.Errorf("Project %s is removed, but what mate kept of it is still at %s: %w %s", req.Target, dir, err, bytes.TrimSpace(out))
	}
	return fmt.Sprintf("Project %s removed, and what mate kept of it is in the Trash; its repos stay", req.Target), nil
}

// nothingUnlanded refuses to take a Project away while a Crew of it has work
// that is nowhere else. RemoveProject refuses too, but only once it has
// stopped the Mate and every other Crew.
func (e *Engine) nothingUnlanded(ctx context.Context, w *store.Workspace, project string) error {
	crews, err := spawn.UnlandedCrews(ctx, w, e.o.Spawn, project)
	if err != nil {
		return err
	}
	if len(crews) > 0 {
		return observability.NewError(observability.CodeStateConflict,
			fmt.Sprintf("unlanded-work: crew %s. Nothing was stopped; land the work or close the crew first", strings.Join(crews, ", crew ")))
	}
	return nil
}
