package store_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/store"
)

func readStatusFile(t *testing.T, w *store.Workspace) string {
	t.Helper()
	data, err := os.ReadFile(w.CrewStatus("shop", "k3"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// A crash between the append and the cursor's save must neither lose the
// lines nor write them twice, whichever side of the append it fell on, and
// also when the hub wrote a line of its own in between.
func TestNodeStatusAppendSurvivesACrash(t *testing.T) {
	for _, tc := range []struct{ name, file, want string }{
		{"before the append", "old\n", "old\nworking: a\n"},
		{"after the append", "old\nworking: a\n", "old\nworking: a\n"},
		{"a hub line first", "old\nhub\n", "old\nhub\nworking: a\n"},
		{"a hub line then the append", "old\nhub\nworking: a\n", "old\nhub\nworking: a\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newProjectWorkspace(t)
			if err := os.MkdirAll(w.CrewsDir("shop"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(w.CrewStatus("shop", "k3"), []byte(tc.file), 0o644); err != nil {
				t.Fatal(err)
			}
			crashed := store.NodeCursor{Status: 5, Pending: &store.PendingStatus{Text: "working: a\n", At: 4, Next: 16}}
			if err := w.WithNodeCursor("shop", "k3", func(_ store.NodeCursor, save func(store.NodeCursor) error) error {
				return save(crashed)
			}); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := w.WithNodeCursor("shop", "k3", func(cur store.NodeCursor, _ func(store.NodeCursor) error) error {
					if cur.Status != 16 || cur.Pending != nil {
						t.Errorf("cursor = %+v, want status 16 and nothing pending", cur)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if got := readStatusFile(t, w); got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSetNodeOfRefusesAWorkspaceInUse(t *testing.T) {
	if err := newProjectWorkspace(t).SetNodeOf("hub-1"); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("a workspace with a project became a node: %v", err)
	}
	w := newWorkspace(t)
	for range 2 {
		if err := w.SetNodeOf("hub-1"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.SetNodeOf("hub-2"); err == nil {
		t.Fatal("a node of one hub became another's")
	}
}

func TestSetNodeRefusesWhatSSHWouldReadAsAnOption(t *testing.T) {
	w := newWorkspace(t)
	for _, host := range []string{"", "-oProxyCommand=x", "a b", "host:path"} {
		if err := w.SetNode(store.NodeConfig{Name: "mini", SSH: host, Root: "/n"}); err == nil {
			t.Errorf("ssh destination %q was accepted", host)
		}
	}
}

func TestNodeStateKeepsWhenTheSilenceBegan(t *testing.T) {
	w := newWorkspace(t)
	at := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	for _, err := range []error{
		w.SetNodeSeen("mini", at),
		w.SetNodeError("mini", "first", at.Add(time.Minute)),
		w.SetNodeError("mini", "second", at.Add(time.Hour)),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	st, err := w.ReadNodeState("mini")
	if err != nil || !st.Seen.Equal(at) || !st.Since.Equal(at.Add(time.Minute)) || st.Error != "second" {
		t.Fatalf("state = %+v, %v", st, err)
	}
	if err := w.SetNodeSeen("mini", at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if st, _ := w.ReadNodeState("mini"); st.Unreachable() || !st.Since.IsZero() {
		t.Fatalf("a node that answered is still unreachable: %+v", st)
	}
}
