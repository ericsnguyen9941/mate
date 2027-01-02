package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/spawn"
)

// `mate project remove` stops the Mate (stowing first for the captain)
// before it unregisters, and says so line by line. That a crew whose agent
// runs is stopped too is TestConsoleRemoveProjectStopsAgentsThenUnregisters,
// over the same spawn.RemoveProject.
func TestProjectRemoveStopsTheMateThenUnregisters(t *testing.T) {
	t.Parallel()
	f := newBoxFixture(t)
	var out, errw bytes.Buffer
	if err := projectRemove(context.Background(), f.ws, f.deps, "shop", spawn.CallerUser, &out, &errw); err != nil {
		t.Fatalf("projectRemove: %v (%s)", err, errw.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || lines[0] != "shop/k3: no agent ran; run meta cleared" || !strings.HasPrefix(lines[1], "shop: Mate stopped (agent ") || lines[2] != "removed project shop" {
		t.Fatalf("stdout = %q, want a line per agent and the removed line", out.String())
	}
	if lines := f.host().Lines(); len(lines) != 1 {
		t.Fatalf("delivered %q, want the captain's stow", lines)
	}
	if _, ok := f.ws.Project("shop"); ok {
		t.Fatal("project is still registered")
	}
	if ops := f.host().Ops(); len(ops) == 0 || ops[len(ops)-1] != matehost.OpStop {
		t.Fatalf("the Mate's host was asked %q, want a stop last", ops)
	}
}
