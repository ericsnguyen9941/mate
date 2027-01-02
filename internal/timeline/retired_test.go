package timeline_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/timeline"
)

// A closed crew of a harness mate has retired keeps what the timeline
// recorded of it, and stops no ingest: its transcript has no reader any
// more, which is recorded once like any transcript that cannot be read.
func TestACrewOfARetiredHarnessKeepsWhatIsRecorded(t *testing.T) {
	f := newFixture(t)
	transcript := filepath.Join(f.root, "crew-rollout.jsonl")
	copyFile(t, codexFixture, transcript)
	f.closeCrew(t, "finished", transcript)
	f.ingest(t)
	turns, tokens := `SELECT COUNT(*) FROM turn WHERE actor_id = ?`, `SELECT COALESCE(SUM(input_tokens + output_tokens), 0) FROM turn WHERE actor_id = ?`
	recorded, spent := f.count(t, turns, f.crewActor()), f.count(t, tokens, f.crewActor())
	if recorded == 0 || spent == 0 {
		t.Fatalf("the fixture crew recorded %d turn(s), %d token(s)", recorded, spent)
	}

	// The recorded turns are now an old crew's of a retired harness. A line
	// after the close makes the pass read the crew again, whatever its age.
	if err := f.ws.UpdateCrewMeta(fixtureProject, fixtureCrew, map[string]string{"harness": string(harness.RetiredKinds()[0])}); err != nil {
		t.Fatal(err)
	}
	if err := f.ws.AppendStatus(fixtureProject, fixtureCrew, "working: a line after the close"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := timeline.New(f.ws, f.db, timeline.Deps{
			Now:       func() time.Time { return fixtureNow.Add(2 * time.Hour) },
			Harnesses: catalog.Default(),
			TranscriptRoots: transcriptRoots(filepath.Join(f.root, "no-claude-projects"),
				filepath.Join(f.root, "no-codex-sessions")),
		}).Ingest(context.Background()); err != nil {
			t.Fatalf("a crew of a retired harness stopped the ingest: %v", err)
		}
	}
	if n, s := f.count(t, turns, f.crewActor()), f.count(t, tokens, f.crewActor()); n != recorded || s != spent {
		t.Errorf("%d turn(s), %d token(s) are left, want %d and %d", n, s, recorded, spent)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM event WHERE kind = ? AND actor_id = ? AND json_extract(payload, '$.reason') = 'unknown_harness'`,
		timeline.KindIngestUnresolved, f.crewActor()); n != 1 {
		t.Errorf("%d unknown_harness event(s) for the crew, want one", n)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM task WHERE crew_actor_id = ?`, f.crewActor()); n != 1 {
		t.Errorf("%d task row(s) for the crew, want one", n)
	}
}

// The same crew on a database that never read it: no turn, no error.
func TestACrewOfARetiredHarnessNeverReadStopsNoIngest(t *testing.T) {
	f := newFixture(t)
	transcript := filepath.Join(f.root, "old.jsonl")
	copyFile(t, codexFixture, transcript)
	f.closeCrew(t, "finished", transcript)
	if err := f.ws.UpdateCrewMeta(fixtureProject, fixtureCrew, map[string]string{"harness": string(harness.RetiredKinds()[0])}); err != nil {
		t.Fatal(err)
	}
	f.ingest(t)
	f.ingest(t)
	if n := f.count(t, `SELECT COUNT(*) FROM turn WHERE actor_id = ?`, f.crewActor()); n != 0 {
		t.Errorf("%d turn(s) from a transcript nothing reads", n)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM turn WHERE actor_id = ?`, f.mateActor()); n == 0 {
		t.Error("the Mate beside it lost its turns")
	}
}
