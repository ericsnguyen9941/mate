package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A Crew gets a threshold of its own, in the middle of its work and without
// losing its conversation, and keeps it over the next start.
func TestACrewCompactsWhereTheCaptainSays(t *testing.T) {
	w, deps, hosts := directCrew(t)
	e := New(Options{Workspace: w, Spawn: deps, Harnesses: testHarnesses})
	t.Cleanup(e.Stop)
	act := func(action coreapi.Action, input string) (string, error) {
		return e.Act(context.Background(), coreapi.ActionRequest{Action: action, Target: "shop", TargetKind: "crew", Crew: "k3", Input: input})
	}
	launched := func() string {
		t.Helper()
		launch, err := crewhost.ReadLaunch(w.CrewDir("shop", "k3"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(launch.Args, " ")
	}
	session := func() string {
		t.Helper()
		meta, err := w.ReadCrewMeta("shop", "k3")
		if err != nil {
			t.Fatal(err)
		}
		return meta["session_id"]
	}
	first := session()
	crewtest.Say(t, w.CrewDir("shop", "k3"), "work on", crewhost.StatusWorking)
	if _, err := act(coreapi.ActionCrewContext, "400000"); err != nil {
		t.Fatal(err)
	}
	told := hosts.Told()
	if got := launched(); !strings.Contains(got, "--autocompact 400000") || session() != first || !strings.Contains(told[len(told)-1], "This is the same conversation") {
		t.Errorf("started with %s in %s, not %s, and told %q", got, session(), first, told[len(told)-1])
	}
	if _, err := act(coreapi.ActionRestartCrew, ""); err != nil || !strings.Contains(launched(), "--autocompact 400000") {
		t.Errorf("the next start: %s, %v", launched(), err)
	}
	for _, bad := range []string{"", "lots", "-1", "5000"} {
		n := len(hosts.Starts())
		if _, err := act(coreapi.ActionCrewContext, bad); err == nil || len(hosts.Starts()) != n {
			t.Errorf("%q: %v, %d starts", bad, err, len(hosts.Starts())-n)
		}
	}
	if _, err := act(coreapi.ActionCrewContext, "0"); err != nil || !strings.Contains(launched(), "--autocompact 200000") {
		t.Errorf("the workspace's again: %s, %v", launched(), err)
	}
}

// What mate kept of a deleted Project goes to the Trash, its repos stay, and
// a Crew with work that is nowhere else holds all of it back.
func TestADeletedProjectGoesToTheTrash(t *testing.T) {
	w, deps, _ := directCrew(t)
	e := New(Options{Workspace: w, Spawn: deps, Harnesses: testHarnesses})
	t.Cleanup(e.Stop)
	act := func() (string, error) {
		return e.Act(context.Background(), coreapi.ActionRequest{Action: coreapi.ActionDeleteProject, Target: "shop", TargetKind: "project"})
	}
	e.trash = ""
	if _, err := act(); err == nil || w.RequireProject("shop") != nil {
		t.Fatalf("with no Trash: %v", err)
	}
	bin := t.TempDir()
	e.trash = filepath.Join(bin, "trash")
	if err := os.WriteFile(e.trash, []byte("#!/bin/sh\nmv \"$1\" \""+bin+"/kept\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	meta, err := w.ReadCrewMeta("shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	unlanded := filepath.Join(w.Root(), meta["worktree"], "new.txt")
	if err := os.WriteFile(unlanded, []byte("work"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []coreapi.Action{coreapi.ActionDeleteProject, coreapi.ActionRemoveProject} {
		_, err := e.Act(context.Background(), coreapi.ActionRequest{Action: action, Target: "shop", TargetKind: "project"})
		if err == nil || !strings.Contains(err.Error(), "unlanded-work: crew k3.") || w.LoadConfig() != nil || w.RequireProject("shop") != nil {
			t.Fatalf("%s over unlanded work: %v", action, err)
		}
		if live := spawn.CrewHostLiveness(context.Background(), w); !live[query.CrewKey{Project: "shop", Crew: "k3"}] {
			t.Errorf("%s stopped agents it had no leave to: %v", action, live)
		}
	}
	if err := os.Remove(unlanded); err != nil {
		t.Fatal(err)
	}
	if _, err := act(); err != nil {
		t.Fatal(err)
	}
	if err := w.LoadConfig(); err != nil || w.RequireProject("shop") == nil {
		t.Errorf("shop is still registered (%v)", err)
	}
	if _, err := os.Stat(filepath.Join(bin, "kept", "project.yaml")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(w.ProjectDir("shop")); !os.IsNotExist(err) {
		t.Errorf("the Project's folder: %v", err)
	}
	if _, err := os.Stat(w.ProjectHome("shop")); err != nil {
		t.Errorf("the repos: %v", err)
	}
}

// A Project's agents all start again at once, each in the conversation it was
// in, whatever it was at. A Crew that has closed stays closed.
func TestAForcedRestartKeepsEveryConversation(t *testing.T) {
	t.Setenv(claude.ClaudeConfigDirEnv, "")
	w := crewtest.Workspace(t, "shop")
	deps := spawn.Deps{Harnesses: catalog.Default(), Binary: filepath.Join(t.TempDir(), "mate"), Processes: matehosttest.Machine()}
	mates := matehosttest.Play(t, w, &deps, "shop")
	hosts := crewtest.Play(t, &deps, claude.KindClaude)
	for _, id := range []string{"k3", "k4"} {
		crewtest.Spawn(t, w, deps, "shop", id, claude.KindClaude)
	}
	if _, err := spawn.StopCrew(context.Background(), w, deps, "shop", "k4", false); err != nil {
		t.Fatal(err)
	}
	e := New(Options{Workspace: w, Spawn: deps, Harnesses: testHarnesses})
	t.Cleanup(e.Stop)
	restart := func() string {
		t.Helper()
		said, err := e.Act(context.Background(), coreapi.ActionRequest{Action: coreapi.ActionForceRestart, Target: "shop", TargetKind: "project"})
		if err != nil {
			t.Fatal(err)
		}
		return said
	}
	restart() // the Mate's first start
	crewtest.Say(t, w.CrewDir("shop", "k3"), "work on", crewhost.StatusWorking)
	first, err := w.ReadCrewMeta("shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	mateChat, crewChat := matehost.HistoryPath(w.MateDir("shop")), filepath.Join(w.CrewDir("shop", "k3"), crewhost.LogName)
	for _, path := range []string{mateChat, crewChat} {
		if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if said := restart(); said != "the Mate of shop and 1 crew(s) started again in their conversations" {
		t.Error(said)
	}
	now, err := w.ReadCrewMeta("shop", "k3")
	if err != nil || now["session_id"] != first["session_id"] || len(hosts.Starts()) != 4 {
		t.Errorf("the Crew is in %s, not %s, after %d starts (%v)", now["session_id"], first["session_id"], len(hosts.Starts()), err)
	}
	if l := mates.Launches(); len(l) != 2 {
		t.Errorf("the Mate had %d starts", len(l))
	}
	// What was said is put away, whole; the chats begin anew.
	for _, path := range []string{mateChat, crewChat} {
		old := store.ChatsPutAway(filepath.Dir(path))
		if len(old) == 0 {
			t.Fatalf("%s was not put away", path)
		}
		kept, err := os.ReadFile(old[len(old)-1].Path)
		if now, _ := os.ReadFile(path); err != nil || !strings.HasPrefix(string(kept), "{}\n") || strings.HasPrefix(string(now), "{}\n") {
			t.Errorf("%s holds %q, and %q was put away (%v)", path, now, kept, err)
		}
	}
}
