package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/matehost/matehosttest"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// TestPeekFallsBackToStatusLogWhenTheAgentIsAbsent is the task 13 fallback:
// a crew whose meta names no agent (stopped, via spawn.StopCrew) still has
// something worth showing - the tail of crews/<id>.status - and peek must
// print that instead of failing. One an older mate left in a Herdr pane says
// how it is first; what is on its screen nobody reads.
func TestPeekFallsBackToStatusLogWhenTheAgentIsAbsent(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	recordCrew(t, w, "shop", "stopped", map[string]string{store.MetaCrewRunner: "", spawn.MetaAgent: ""})
	recordPaneCrew(t, w, "shop", "pane")
	for crew, header := range map[string]string{
		"stopped": "agent absent; last status:\n",
		"pane":    "it ran in a Herdr pane, where it runs no more; `mate crew relaunch shop pane` goes on without a terminal\nlast status:\n",
	} {
		peek := func(lines int) string {
			t.Helper()
			var out bytes.Buffer
			if err := peekCrew(context.Background(), w, spawn.Deps{Processes: matehosttest.Machine()}, "shop", crew, lines, &out); err != nil {
				t.Fatalf("peekCrew: %v", err)
			}
			return out.String()
		}
		if got, want := peek(40), header+"(no status lines recorded)\n"; got != want {
			t.Errorf("peek output = %q, want %q", got, want)
		}
		for _, line := range []string{"working: reading the ticket", "done: ready in branch"} {
			if err := w.AppendStatus("shop", crew, line); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := peek(40), header+"working: reading the ticket\ndone: ready in branch\n"; got != want {
			t.Errorf("peek output = %q, want %q", got, want)
		}
		if got, want := peek(1), header+"done: ready in branch\n"; got != want {
			t.Errorf("peek --lines 1 = %q, want %q", got, want)
		}
	}
}

// TestPeekClampsLines checks the 1..200 clamp docs/mvp.md task 13 sets on
// --lines, independent of any runtime.
func TestPeekClampsLines(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   int
		want int
	}{
		{0, defaultPeekLines},
		{-5, defaultPeekLines},
		{500, maxPeekLines},
		{10, 10},
	}
	for _, tc := range tests {
		if got := clampPeekLines(tc.in); got != tc.want {
			t.Errorf("clampPeekLines(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
