package main

import (
	"context"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/db"
	"github.com/nguyenngocanh94/mate/internal/deliver"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/memory"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// The two recovery actions the Mate row's Actions menu offers as
// restart_mate and clear_composer (internal/ui/console/actions.go), over a
// played Mate host. They exist because a Mate shares its composer with the
// reader: a stray key sequence leaves junk in it, and an agent can stop
// answering altogether. What is under test is the bridge - which spawn seams
// each one drives, and what it does *not* touch.

// TestConsoleRestartMateStopsThenStartsTheSameProject.
func TestConsoleRestartMateStopsThenStartsTheSameProject(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	before, err := f.ws.ReadMateMeta("shop")
	if err != nil {
		t.Fatalf("ReadMateMeta: %v", err)
	}
	old := f.host()

	out, err := f.action(context.Background(), coreapi.ActionRequest{
		Action: coreapi.ActionRestartMate, Target: "shop", TargetKind: "project",
	})
	if err != nil {
		t.Fatalf("restart action: %v", err)
	}
	t.Logf("restart action: %s", out)
	if !strings.HasPrefix(out, "stowed; ") || !strings.Contains(out, "stopped") || !strings.Contains(out, "is running") {
		t.Fatalf("restart line = %q, want it to open with the stow outcome and name both halves of what happened", out)
	}

	status, err := spawn.MateStatus(context.Background(), f.ws, f.deps, "shop")
	if err != nil {
		t.Fatalf("MateStatus after the restart: %v", err)
	}
	if status.State != spawn.StateRunning {
		t.Fatalf("state after the restart = %q, want a running Mate", status.Line())
	}
	after, err := f.ws.ReadMateMeta("shop")
	if err != nil {
		t.Fatalf("ReadMateMeta after the restart: %v", err)
	}
	if after[spawn.MetaAgent] == "" {
		t.Fatalf("mate.meta names no agent after the restart: %+v", after)
	}
	if before[spawn.MetaAgent] == "" {
		t.Fatalf("setup: the fixture Mate was not running before the restart: %+v", before)
	}

	// The one line a restart sends (task 37, B7) is the stow line, to
	// the Mate that is about to go, through the outbox; nothing else.
	lines := sentLines(t, f.ws)
	if len(lines) != 1 || lines[0].Source != store.SourceApp || lines[0].Target != store.TargetMate || lines[0].Text != memory.StowLine {
		t.Fatalf("sent.log after the restart = %+v, want exactly the stow line to the Mate", lines)
	}
	if got := old.Lines(); len(got) != 1 || got[0] != deliver.Marker+memory.StowLine {
		t.Fatalf("delivered to the old host = %q, want the marked stow line only", got)
	}
	if f.host() == old || len(f.host().Lines()) != 0 {
		t.Fatalf("delivered to the new host = %q, want a second host and nothing sent to it", f.host().Lines())
	}
}

// TestConsoleRestartMateStartsAMateThatWasAlreadyGone: the state a reader
// reaching for a restart is most often already in. StopMate reporting
// "already gone" is not a failure, and the start must still happen -
// otherwise the one gesture that exists to bring a Mate back leaves the
// project with none at all.
func TestConsoleRestartMateStartsAMateThatWasAlreadyGone(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	if _, err := f.action(context.Background(), coreapi.ActionRequest{
		Action: coreapi.ActionStop, Target: "shop", TargetKind: "mate",
	}); err != nil {
		t.Fatalf("stop the Mate first: %v", err)
	}

	out, err := f.action(context.Background(), coreapi.ActionRequest{
		Action: coreapi.ActionRestartMate, Target: "shop", TargetKind: "project",
	})
	if err != nil {
		t.Fatalf("restart action on a stopped Mate: %v", err)
	}
	t.Logf("restart action: %s", out)
	if !strings.Contains(out, "already gone") {
		t.Fatalf("restart line = %q, want it to say the previous Mate was already gone", out)
	}
	status, err := spawn.MateStatus(context.Background(), f.ws, f.deps, "shop")
	if err != nil {
		t.Fatalf("MateStatus: %v", err)
	}
	if status.State != spawn.StateRunning {
		t.Fatalf("state after the restart = %q, want a running Mate", status.Line())
	}
}

// TestConsoleRestartMateKeepsItsHarness: a restart brings back the Mate
// the project had, on the same harness. StartMate alone launches the
// workspace default, and a Codex Mate restarted from the console came back
// as a fresh Claude Mate, with neither its conversation nor its harness
// (found 2026-09-24 writing task 38's acceptance). Codex runs no Mate any
// more, so the restart of one an older mate left is refused by name.
func TestConsoleRestartMateKeepsItsHarness(t *testing.T) {
	t.Parallel()
	ws, deps := consoleFixture(t, "shop")
	left := map[string]string{spawn.MetaHarness: "codex", spawn.MetaSessionID: "11111111-2222-3333-4444-555555555555", spawn.MetaStoppedAt: "2026-09-17T10:00:00Z"}
	if err := ws.WriteMateMeta("shop", left); err != nil {
		t.Fatal(err)
	}
	out, err := engineAction(t, ws, deps)(context.Background(), coreapi.ActionRequest{
		Action: coreapi.ActionRestartMate, Target: "shop", TargetKind: "project",
	})
	if err == nil || !strings.Contains(err.Error(), "codex") {
		t.Fatalf("restart = %q, %v; want the harness it had refused by name", out, err)
	}
	meta, err := ws.ReadMateMeta("shop")
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(meta, left) {
		t.Fatalf("mate.meta after the refused restart = %v, want it as it was", meta)
	}
}

// TestConsoleClearComposerDropsTheDraftAndSendsNothing: the point of this
// action is to be rid of what is in the composer, so it sends nothing,
// submits nothing and records nothing - it only drops the draft.
func TestConsoleClearComposerDropsTheDraftAndSendsNothing(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	f.host().Set(matehost.State{Draft: "half typed"})

	out, err := f.action(context.Background(), coreapi.ActionRequest{
		Action: coreapi.ActionClearComposer, Target: "shop", TargetKind: "project",
	})
	if err != nil {
		t.Fatalf("clear composer action: %v", err)
	}
	t.Logf("clear composer action: %s", out)
	if !strings.Contains(out, "nothing was sent") {
		t.Fatalf("clear line = %q, want it to say nothing was sent", out)
	}

	state, err := matehost.Dial(f.ws.MateDir("shop")).State(context.Background())
	if err != nil || state.Draft != "" {
		t.Fatalf("draft after the clear = %q, %v; want none", state.Draft, err)
	}
	if lines := f.host().Lines(); len(lines) != 0 {
		t.Fatalf("the composer clear sent %q", lines)
	}
	if lines := sentLines(t, f.ws); len(lines) != 0 {
		t.Fatalf("the composer clear wrote to sent.log: %+v", lines)
	}
}

// TestConsoleClearComposerRefusesAProjectWithNoMate: there is no host to
// drop a draft in, and the refusal says so rather than reporting a success it
// did not establish.
func TestConsoleClearComposerRefusesAProjectWithNoMate(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	if _, err := f.action(context.Background(), coreapi.ActionRequest{
		Action: coreapi.ActionStop, Target: "shop", TargetKind: "mate",
	}); err != nil {
		t.Fatalf("stop the Mate first: %v", err)
	}
	if _, err := f.action(context.Background(), coreapi.ActionRequest{
		Action: coreapi.ActionClearComposer, Target: "shop", TargetKind: "project",
	}); err == nil {
		t.Fatal("clearing the composer of a stopped Mate returned no error")
	}
}

// TestConsoleRestartHeldByUnsentTextAsksFirst is B7's one refusal: the
// captain's own words in the Mate's composer are never typed over and never
// discarded without being asked. The first press restarts nothing and says
// what it found; the second, within the window, restarts without stowing.
func TestConsoleRestartHeldByUnsentTextAsksFirst(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	f.host().Set(matehost.State{Draft: "half typed"})
	before, err := f.ws.ReadMateMeta("shop")
	if err != nil {
		t.Fatal(err)
	}
	old := f.host()
	restart := coreapi.ActionRequest{Action: coreapi.ActionRestartMate, Target: "shop", TargetKind: "project"}

	out, err := f.action(context.Background(), restart)
	if err != nil {
		t.Fatalf("first press: %v", err)
	}
	t.Logf("first press: %s", out)
	if !strings.HasPrefix(out, "held: ") || !strings.Contains(out, `"half typed"`) || !strings.Contains(out, "Restart again") {
		t.Fatalf("first press = %q, want it held, quoting the unsent text and asking for a second press", out)
	}
	if len(old.Lines()) != 0 || len(sentLines(t, f.ws)) != 0 {
		t.Fatalf("a held restart sent or recorded something: %q", old.Lines())
	}
	if meta, _ := f.ws.ReadMateMeta("shop"); meta[spawn.MetaAgent] != before[spawn.MetaAgent] || meta[spawn.MetaStartedAt] != before[spawn.MetaStartedAt] {
		t.Fatalf("a held restart restarted the Mate: %+v", meta)
	}

	out, err = f.action(context.Background(), restart)
	if err != nil {
		t.Fatalf("second press: %v", err)
	}
	t.Logf("second press: %s", out)
	if !strings.HasPrefix(out, "not stowed: the composer held unsent text; restarted on your confirmation; stopped ") || !strings.Contains(out, "is running") {
		t.Fatalf("second press = %q, want a restart that says it did not stow and why", out)
	}
	if len(old.Lines()) != 0 {
		t.Fatalf("the confirmed restart sent a line over the captain's text: %q", old.Lines())
	}
}

// The hold is the engine's, not a UI's (CON-231): a restart that the console
// or a page of Office held is confirmed by the other's press.
func TestARestartHeldInOneUIIsConfirmedInTheOther(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"console", "page"} {
		t.Run(first+" first", func(t *testing.T) {
			f := newBoxFixture(t)
			f.host().Set(matehost.State{Draft: "half typed"})
			old := f.host()
			handle, err := db.Open(f.ws)
			if err != nil {
				t.Fatal(err)
			}
			if err := handle.Close(); err != nil {
				t.Fatal(err)
			}
			snap, err := query.Load(context.Background(), f.ws, consoleHarnesses(), nil)
			if err != nil {
				t.Fatal(err)
			}
			base := pageServer(t, f.ws, consoleDashboard(f.ws, "", false), f.action, snap)
			presses := map[string]func() string{
				"console": func() string {
					out, err := f.action(context.Background(), coreapi.ActionRequest{Action: coreapi.ActionRestartMate, Target: "shop", TargetKind: "project"})
					if err != nil {
						t.Fatalf("the console's press: %v", err)
					}
					return out
				},
				"page": func() string {
					status, out := pagePress(t, base, `{"action":"restart_mate","project":"shop"}`)
					if status != http.StatusOK {
						t.Fatalf("the page's press = %d %q", status, out)
					}
					return out
				},
			}
			second := "page"
			if first == "page" {
				second = "console"
			}
			if out := presses[first](); !strings.HasPrefix(out, "held: ") {
				t.Fatalf("the %s's press = %q, want it held for the unsent text", first, out)
			}
			if out := presses[second](); !strings.HasPrefix(out, "not stowed: the composer held unsent text; restarted on your confirmation; stopped ") {
				t.Fatalf("the %s's press = %q, want the %s's hold taken as the confirmation", second, out, first)
			}
			if len(old.Lines()) != 0 {
				t.Fatalf("the confirmed restart sent a line over the captain's text: %q", old.Lines())
			}
		})
	}
}

// project.yaml's `mate.mode: pane` starts no pane, and what the console's
// status line and a page show of a start or a restart says so.
func TestConsoleSaysAConfiguredPaneRunsHeadless(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	cfg, err := f.ws.LoadProject("shop")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mate.Mode = spawn.ModePane
	if err := f.ws.SaveProject("shop", cfg); err != nil {
		t.Fatal(err)
	}
	// The host is gone, so nothing holds the restart up.
	f.host().Close()
	for _, req := range []coreapi.ActionRequest{
		{Action: coreapi.ActionRestartMate, Target: "shop", TargetKind: "project"},
		{Action: coreapi.ActionStop, Target: "shop", TargetKind: "mate"},
		{Action: coreapi.ActionStart, Target: "shop", TargetKind: "mate"},
	} {
		out, err := f.action(context.Background(), req)
		if err != nil {
			t.Fatalf("%s: %v", req.Action, err)
		}
		if req.Action == coreapi.ActionStop {
			continue
		}
		if !strings.Contains(out, "project.yaml's mate.mode is pane") || !strings.Contains(out, "headless, host pid") {
			t.Errorf("%s = %q, want the Mate headless and the note about project.yaml", req.Action, out)
		}
	}
}

// TestConsoleRestartAfterTheCeilingSaysSoAndRestarts: a Mate that takes the
// stow line and never ends its turn does not hold the restart hostage. The
// restart goes ahead once the ceiling passes, and says it did.
func TestConsoleRestartAfterTheCeilingSaysSoAndRestarts(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	old := f.host()
	// The stow line went in; the Mate is busy from here on.
	old.OnDeliver(func(string) { old.Set(matehost.State{Busy: true}) })
	out, err := f.action(context.Background(), coreapi.ActionRequest{Action: coreapi.ActionRestartMate, Target: "shop", TargetKind: "project"})
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	t.Logf("restart: %s", out)
	if !strings.HasPrefix(out, "not stowed: the Mate had not finished its stow turn after 3 minutes; stopped ") || !strings.Contains(out, "is running") {
		t.Fatalf("restart line = %q, want the ceiling named and the restart done", out)
	}
	if lines := old.Lines(); len(lines) != 1 {
		t.Fatalf("delivered %q, want the stow line once", lines)
	}
}

// TestConsoleRestartOfAGoneMateSaysItDidNotStow: nothing to ask, and the
// outcome line says so rather than implying a stow happened.
func TestConsoleRestartOfAGoneMateSaysItDidNotStow(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	if _, err := f.action(context.Background(), coreapi.ActionRequest{Action: coreapi.ActionStop, Target: "shop", TargetKind: "mate"}); err != nil {
		t.Fatal(err)
	}
	out, err := f.action(context.Background(), coreapi.ActionRequest{Action: coreapi.ActionRestartMate, Target: "shop", TargetKind: "project"})
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if !strings.HasPrefix(out, "not stowed: the Mate was not running; ") {
		t.Fatalf("restart line = %q", out)
	}
	items, err := f.ws.ReadOutbox("shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("a restart of a gone Mate queued %+v", items)
	}
}
