package spawn_test

import (
	"os"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
)

// A closed crew's meta is read once, until it changes: one that is opened
// again is listed at the next look.
func TestOpenCrewsReadsAClosedMetaOnce(t *testing.T) {
	t.Parallel()
	w := crewtest.Workspace(t, "shop")
	write := func(crew, state string, age time.Duration) {
		t.Helper()
		if err := w.WriteCrewMeta("shop", crew, map[string]string{"state": state, "harness": "claude"}); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(w.CrewMeta("shop", crew), at, at); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when string, crews ...string) {
		t.Helper()
		got := map[string]bool{}
		for _, c := range spawn.OpenCrews(w) {
			got[c.Key.Crew] = true
		}
		if len(got) != len(crews) {
			t.Fatalf("%s: open = %v, want %v", when, got, crews)
		}
		for _, crew := range crews {
			if !got[crew] {
				t.Fatalf("%s: open = %v, want %v", when, got, crews)
			}
		}
	}
	write("k1", "spawned", time.Hour)
	write("k2", "finished", time.Hour)
	write("k3", "finished", 0)
	want("at first", "k1")

	// Nobody reads k2 again: were it read, it would now be open. k3 was
	// written just now, so its next write might have the same mtime.
	for _, crew := range []string{"k2", "k3"} {
		path := w.CrewMeta("shop", crew)
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("harness=claude\nstate=spawned\n\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
			t.Fatal(err)
		}
		if now, err := os.Stat(path); err != nil || now.Size() != fi.Size() {
			t.Fatalf("%s: size %d became %d, %v", crew, fi.Size(), now.Size(), err)
		}
	}
	want("with the same stamps", "k1", "k3")

	write("k2", "spawned", time.Minute)
	want("k2 opened again", "k1", "k2", "k3")
	if err := os.WriteFile(w.CrewMeta("shop", "k1"), []byte("no meta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want("k1 unreadable", "k1", "k2", "k3")
}
