package spawn_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A node's side of its crews: a workspace that is a hub's node. The hub's side
// and the ssh between them are tested in cmd/mate/node_test.go.

// becomeNode makes w a hub's node, crews and all: what a node is after its
// mate was upgraded.
func becomeNode(t *testing.T, w *store.Workspace) {
	t.Helper()
	data, err := os.ReadFile(w.WorkspaceFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.WorkspaceFile(), append(data, "\nnode_of: hub-1\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.LoadConfig(); err != nil || w.NodeOf() != "hub-1" {
		t.Fatalf("node of %q, %v", w.NodeOf(), err)
	}
}

// terminalOnly is a harness that cannot run without a terminal.
type terminalOnly struct{ harness.Profile }

func (p terminalOnly) Capabilities() harness.Capabilities {
	c := p.Profile.Capabilities()
	c.Direct = harness.Cap[harness.DirectAgent]{Status: harness.CapUnknown, Reason: "nobody measured it"}
	return c
}

func terminalOnlyHarnesses(t *testing.T, r harness.Registry) harness.Registry {
	t.Helper()
	p, err := r.Lookup(claude.KindClaude)
	if err != nil {
		t.Fatal(err)
	}
	out, err := harness.NewRegistry(map[harness.AgentRole]harness.Kind{harness.RoleCrew: claude.KindClaude}, terminalOnly{p})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Whoever writes to a crew of a node is on the hub, whose own core has nothing
// to do with that crew's host.
func TestALineToADeadHostOnANodeNamesTheNodesCore(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	becomeNode(t, d.w)
	d.spawn(t)
	d.Kill(d.dir)
	_, err := spawn.SayToCrew(context.Background(), d.w, "shop", "k3", spawn.CrewLine{Text: "hello", Source: store.SourceMate})
	if err == nil || !strings.Contains(err.Error(), "this node's core starts it again") || strings.Contains(err.Error(), "mate core status") {
		t.Errorf("err = %v", err)
	}
}
