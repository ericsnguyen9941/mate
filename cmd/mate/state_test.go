package main

import (
	"context"
	"errors"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/db"
	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/timeline"
)

// TestStateOfCrewGathersTheInputs exercises stateOfCrew - the CLI's
// gathering half of docs/mvp.md task 13, in the vocabulary of section 4b -
// over a crew's files. internal/crewstate/state_test.go covers Declare and
// Observe in isolation; these check that the CLI hands them the right inputs.
// TestStateAndPeekOfADirectCrew has the health a host reports beside them.
func TestStateOfCrewGathersTheInputs(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	recordCrew(t, w, "shop", "k3", nil)
	recordCrew(t, w, "shop", "closed", map[string]string{spawn.MetaAgent: "", spawn.MetaState: string(crewstate.StateFinished), spawn.MetaStoppedAt: "2026-09-17T10:00:00Z"})
	recordPaneCrew(t, w, "shop", "pane")
	for _, tc := range []struct{ crew, status, want string }{
		{"k3", "", "state: spawned · health: agent-gone (the crew's host is gone)"},
		{"k3", "needs-decision: pick a db", "state: needs-decision · health: agent-gone (the crew's host is gone)"},
		// The legacy done verb reads as wait-mate.
		{"k3", "done: chose A", "state: wait-mate · health: agent-gone (the crew's host is gone)"},
		{"closed", "", "state: finished · health: no-agent (no agent is recorded for this crew)"},
		{"pane", "needs-decision: pick a db", "state: needs-decision · health: agent-gone (it ran in a Herdr pane, where it runs no more; `mate crew relaunch shop pane` goes on without a terminal) · via processes"},
	} {
		if tc.status != "" {
			if err := w.AppendStatus("shop", tc.crew, tc.status); err != nil {
				t.Fatal(err)
			}
		}
		got, err := stateOfCrew(context.Background(), w, spawn.Deps{Processes: matehosttest.Machine()}, "shop", tc.crew)
		if err != nil {
			t.Fatalf("stateOfCrew: %v", err)
		}
		if got.Line() != tc.want {
			t.Errorf("%s after %q: %q, want %q", tc.crew, tc.status, got.Line(), tc.want)
		}
	}
}

// TestStateOfCrewWithNoMetaAtAll: "there is no such crew" is not a state.
// `unknown` left the vocabulary with mvp.md section 4b, so the command
// refuses rather than inventing a seventh answer.
func TestStateOfCrewWithNoMetaAtAll(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	_, err := stateOfCrew(context.Background(), w, spawn.Deps{}, "shop", "ghost")
	if err == nil {
		t.Fatal("stateOfCrew on a crew that was never recorded must fail")
	}
	var oerr *observability.Error
	if !errors.As(err, &oerr) || oerr.Code != observability.CodeNotFound {
		t.Fatalf("err = %v, want a not-found refusal", err)
	}
}

// tokensSuffix (mvp.md M5 task 27): empty with no database at all, and
// " · tokens: … · ctx: …%" once the ledger has a row for the crew.
func TestTokensSuffix(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	if err := w.WriteCrewMeta("shop", "k3", map[string]string{"state": "spawned"}); err != nil {
		t.Fatalf("WriteCrewMeta: %v", err)
	}
	if got := tokensSuffix(w, "shop", "k3"); got != "" {
		t.Fatalf("tokensSuffix with no database = %q, want empty", got)
	}

	handle, err := db.Open(w)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer handle.Close()
	actorID := timeline.CrewActorID("shop", "k3")
	seedActorTurnAndPricing(t, handle, actorID, "shop", "crew", "test-model", 90_000, 6_000, 0, 300, 100_000)

	if got := tokensSuffix(w, "shop", "k3"); got != " · tokens: 96.3k · ctx: 96%" {
		t.Fatalf("tokensSuffix = %q, want tokens and ctx", got)
	}

	// A crew nothing has been recorded for yet has no row in the ledger.
	if got := tokensSuffix(w, "shop", "k9"); got != "" {
		t.Fatalf("tokensSuffix for an unrecorded crew = %q, want empty", got)
	}
}

func TestCrewStateUsageErrors(t *testing.T) {
	t.Parallel()
	var ue *usageError
	if err := cmdState(nil, nil, discard{}); !errors.As(err, &ue) {
		t.Fatalf("cmdState with no args: err = %v, want *usageError", err)
	}
	if err := cmdState([]string{"shop"}, nil, discard{}); !errors.As(err, &ue) {
		t.Fatalf("cmdState with 1 arg: err = %v, want *usageError", err)
	}
}

// discard is a minimal io.Writer that keeps these tests from needing
// bytes.Buffer just to satisfy the stderr parameter.
type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
