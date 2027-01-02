package recovery

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A crew whose host died is brought back on its session. One that runs and one
// that was stopped are left.
func TestRunRestartsACrewWhoseHostDied(t *testing.T) {
	t.Setenv(claude.ClaudeConfigDirEnv, "")
	w := crewtest.Workspace(t, "shop")
	d := deps(t)
	hosts := crewtest.Play(t, &d, claude.KindClaude)
	for _, crew := range []string{"dead", "live", "halted"} {
		crewtest.Spawn(t, w, d, "shop", crew, claude.KindClaude)
	}
	hosts.Kill(w.CrewDir("shop", "dead"))
	if _, err := spawn.HaltCrew(context.Background(), w, d, "shop", "halted"); err != nil {
		t.Fatal(err)
	}
	before, err := w.ReadCrewMeta("shop", "dead")
	if err != nil {
		t.Fatal(err)
	}

	res := Run(context.Background(), w, d, nil)
	if res.Err != nil || len(res.Items) != 1 || res.Items[0].Crew != "dead" || res.Items[0].Err != nil || !res.Items[0].Resumed {
		t.Fatalf("items = %+v, %v; want the dead crew back on its session", res.Items, res.Err)
	}
	ran := hosts.Ran()
	if want := before[spawn.MetaSessionID] + " resumed"; len(ran) != 4 || ran[3] != want {
		t.Errorf("agents = %q, want one more on %q", ran, want)
	}
	if res = Run(context.Background(), w, d, nil); len(res.Items) != 0 || len(hosts.Ran()) != 4 {
		t.Errorf("a second pass restarted %+v", res.Items)
	}
}

func TestRestartCrewHostStartsOnlyTheHostFoundDead(t *testing.T) {
	t.Setenv(claude.ClaudeConfigDirEnv, "")
	w := crewtest.Workspace(t, "shop")
	d := deps(t)
	hosts := crewtest.Play(t, &d, claude.KindClaude)
	pid := crewtest.Spawn(t, w, d, "shop", "k3", claude.KindClaude).PID
	ctx := context.Background()
	left := func(why, pid string, hold func() (func(), bool)) {
		t.Helper()
		if it, acted := RestartCrewHost(ctx, w, d, "shop", "k3", pid, hold); acted || len(hosts.Starts()) != 1 {
			t.Fatalf("%s: acted = %v, item = %+v, %d hosts", why, acted, it, len(hosts.Starts()))
		}
	}
	left("the host runs", pid, nil)
	hosts.Kill(w.CrewDir("shop", "k3"))
	left("the meta records another host", "1", nil)
	left("somebody else holds the crew", pid, func() (func(), bool) { return nil, false })
	unlock, err := w.LockCrewStop(ctx, "shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	left("a stop of the crew takes its time", pid, nil)
	// One that began after the last look.
	if it, acted := restart(ctx, w, d, Item{Project: "shop", Crew: "k3"}); acted || len(hosts.Starts()) != 1 {
		t.Fatalf("item = %+v, acted = %v", it, acted)
	}
	unlock()
	it, acted := RestartCrewHost(ctx, w, d, "shop", "k3", pid, nil)
	if !acted || it.Err != nil || !it.Resumed || len(hosts.Starts()) != 2 {
		t.Fatalf("item = %+v, acted = %v", it, acted)
	}
	if _, err := spawn.HaltCrew(ctx, w, d, "shop", "k3"); err != nil {
		t.Fatal(err)
	}
	if _, acted := RestartCrewHost(ctx, w, d, "shop", "k3", pid, nil); acted || len(hosts.Starts()) != 2 {
		t.Fatal("a stopped crew was started again")
	}
}

// What the last host kept cannot be read: the crew comes back, and its item
// says what it may lack.
func TestRunSaysWhatADirectCrewMayHaveMissed(t *testing.T) {
	t.Setenv(claude.ClaudeConfigDirEnv, "")
	w := crewtest.Workspace(t, "shop")
	d := deps(t)
	hosts := crewtest.Play(t, &d, claude.KindClaude)
	crewtest.Spawn(t, w, d, "shop", "k3", claude.KindClaude)
	hosts.Kill(w.CrewDir("shop", "k3"))
	if err := os.WriteFile(filepath.Join(w.CrewDir("shop", "k3"), crewhost.MessagesName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := Run(context.Background(), w, d, nil)
	if len(res.Items) != 1 || res.Items[0].Err != nil || !strings.Contains(res.Items[0].Warning, "may have missed the first line of its last start") {
		t.Fatalf("items = %+v", res.Items)
	}
}

// Whoever stops or restarts the crew holds its lock, and sees to it.
func TestRunLeavesADirectCrewSomebodyFasterStopped(t *testing.T) {
	w := crewtest.Workspace(t, "shop")
	meta := map[string]string{"runner": "direct", spawn.MetaAgent: "crew-k3", "pid": "1", spawn.MetaHarness: "claude", spawn.MetaState: spawn.CrewStateSpawned}
	if err := w.WriteCrewMeta("shop", "k3", meta); err != nil {
		t.Fatal(err)
	}
	unlock, err := w.LockCrewStop(context.Background(), "shop", "k3")
	if err != nil {
		t.Fatal(err)
	}
	found := make(chan struct{})
	done := make(chan Result, 1)
	go func() {
		done <- Run(context.Background(), w, deps(t), func(p Progress) {
			if p.Total == 1 && p.Done == 0 {
				close(found)
			}
		})
	}()
	<-found
	delete(meta, spawn.MetaAgent)
	if err := w.WriteCrewMeta("shop", "k3", meta); err != nil {
		t.Fatal(err)
	}
	unlock()
	if res := <-done; len(res.Items) != 0 || res.Err != nil {
		t.Fatalf("result = %+v, want nothing said of a crew that was stopped", res)
	}
	if got, _ := w.ReadCrewMeta("shop", "k3"); store.CrewRecorded(got) {
		t.Errorf("meta = %v", got)
	}
}

// The crew that an older mate left in a pane, where nothing works any more,
// comes back in a host with its conversation, on this machine and on a node.
func TestRunMovesALostPaneCrewToAHost(t *testing.T) {
	t.Setenv(claude.ClaudeConfigDirEnv, "")
	for _, node := range []bool{false, true} {
		w := crewtest.Workspace(t, "shop")
		d := deps(t)
		hosts := crewtest.Play(t, &d, claude.KindClaude)
		crewtest.Spawn(t, w, d, "shop", "k3", claude.KindClaude)
		session := hosts.Ran()[0]
		hosts.Kill(w.CrewDir("shop", "k3"))
		meta, err := w.ReadCrewMeta("shop", "k3")
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{store.MetaCrewRunner, store.MetaCrewPID, store.MetaCrewSocket} {
			delete(meta, key)
		}
		meta[spawn.MetaPane] = "w1:p1"
		if err := w.WriteCrewMeta("shop", "k3", meta); err != nil {
			t.Fatal(err)
		}
		if node {
			data, err := os.ReadFile(w.WorkspaceFile())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(w.WorkspaceFile(), append(data, "\nnode_of: hub-1\n"...), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := w.LoadConfig(); err != nil {
				t.Fatal(err)
			}
		}

		res := Run(context.Background(), w, d, nil)
		if res.Err != nil || len(res.Items) != 1 || res.Items[0].Err != nil || !res.Items[0].Resumed || !strings.Contains(res.Items[0].Warning, spawn.PaneTabNote) {
			t.Fatalf("node %v: result = %+v", node, res)
		}
		if meta, err = w.ReadCrewMeta("shop", "k3"); err != nil || !store.CrewDirect(meta) || meta[spawn.MetaPane] != "" {
			t.Errorf("node %v: meta = %v, %v", node, meta, err)
		}
		if ran := hosts.Ran(); len(ran) != 2 || ran[1] != session+" resumed" {
			t.Errorf("node %v: agents = %q, want the second on the first's session", node, ran)
		}
	}
}
