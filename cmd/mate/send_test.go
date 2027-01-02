package main

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A crew no line can reach is refused with what to do, as an ordinary failure
// (exit 1) and not a wrong command, and nothing is left behind of the line:
// neither in sent.log nor as an attempt to finish later.
func TestSendRefusesACrewNoLineReaches(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	recordCrew(t, w, "shop", "gone", nil)
	recordCrew(t, w, "shop", "stopped", map[string]string{spawn.MetaAgent: "", spawn.MetaStoppedAt: "2026-09-17T10:00:00Z"})
	recordPaneCrew(t, w, "shop", "pane")
	recordPaneCrew(t, w, "shop", "resting")
	if err := w.AppendStatus("shop", "resting", "pr-open: https://github.com/x/shop/pull/7"); err != nil {
		t.Fatal(err)
	}
	pane := "was started in a Herdr pane by an older mate, which nothing reaches any more, so nothing was sent; `mate crew relaunch shop "
	for crew, want := range map[string]string{
		"gone":    "the host of crew shop/gone is gone, so nothing was sent",
		"stopped": "crew shop/stopped is stopped",
		"pane":    pane + "pane`",
		// The same before a fresh session is opened for one that handed back.
		"resting": pane + "resting`",
	} {
		before, err := os.ReadDir(w.CrewsDir("shop"))
		if err != nil {
			t.Fatal(err)
		}
		meta, _ := w.ReadCrewMeta("shop", crew)
		var out, errw bytes.Buffer
		if code := testCLI().mainRun([]string{"send", "shop", crew, "A", "--from", "mate", "--workspace", w.Root()}, &out, &errw); code != 1 {
			t.Errorf("%s: exit %d, want 1", crew, code)
		}
		if out.Len() != 0 || !strings.Contains(errw.String(), want) {
			t.Errorf("%s: stdout %q, stderr %q; want %q", crew, out.String(), errw.String(), want)
		}
		if after, _ := w.ReadCrewMeta("shop", crew); !maps.Equal(meta, after) {
			t.Errorf("%s: the meta went from %v to %v", crew, meta, after)
		}
		after, err := os.ReadDir(w.CrewsDir("shop"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(want, "`") && len(before) != len(after) {
			t.Errorf("%s: files %v, before %v", crew, after, before)
		}
	}
	if entries, _, err := w.ReadSent("shop", 0); err != nil || len(entries) != 0 {
		t.Errorf("sent.log = %+v, %v; want nothing", entries, err)
	}
}

func TestResolveSendSource(t *testing.T) {
	t.Parallel()
	if got, err := resolveSendSource("", noEnv); err != nil || got != store.SourceUser {
		t.Fatalf("resolveSendSource(\"\") with no env = %q, %v, want user", got, err)
	}
	mate := testCLI().withEnv("MATE_AGENT_ROLE", "mate").getenv
	if got, err := resolveSendSource("", mate); err != nil || got != store.SourceMate {
		t.Fatalf("resolveSendSource(\"\") with MATE_AGENT_ROLE=mate = %q, %v, want mate", got, err)
	}
	if got, err := resolveSendSource("user", mate); err != nil || got != store.SourceUser {
		t.Fatalf("resolveSendSource(user) = %q, %v, want user (explicit --from wins over env)", got, err)
	}
	if _, err := resolveSendSource("bogus", noEnv); err == nil {
		t.Fatal("resolveSendSource(bogus) must fail")
	}
}

func TestCrewSendUsageErrors(t *testing.T) {
	t.Parallel()
	var ue *usageError
	if err := cmdSend(nil, nil, new(strings.Builder)); !errors.As(err, &ue) {
		t.Fatalf("cmdSend with no args: err = %v, want *usageError", err)
	}
	if err := cmdSend([]string{"shop"}, nil, new(strings.Builder)); !errors.As(err, &ue) {
		t.Fatalf("cmdSend with 1 arg: err = %v, want *usageError", err)
	}
	if err := cmdSend([]string{"shop", "k3", "hi", "--from", "bogus"}, nil, new(strings.Builder)); !errors.As(err, &ue) {
		t.Fatalf("cmdSend with a bad --from: err = %v, want *usageError", err)
	}
}
