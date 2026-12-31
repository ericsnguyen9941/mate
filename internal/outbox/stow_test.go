package outbox_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/deliver"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/harness/codex"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/memory"
	"github.com/nguyenngocanh94/mate/internal/outbox"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// The stow before a restart (docs/mvp.md task 37, B7), against a host whose
// state the test sets: the line goes through the outbox, the wait ends on the
// Mate's own turn-end signal, and a line that never got in is withdrawn so
// the next Mate never sees it.

// tickSleeper advances the fake clock by each sleep and runs onSleep with
// the number of sleeps so far, the way the Mate would move on while
// the stow waits.
type tickSleeper struct {
	clock   *fakeClock
	n       int
	onSleep func(n int)
}

func (s *tickSleeper) Sleep(ctx context.Context, d time.Duration) error {
	s.clock.Advance(d)
	s.n++
	if s.onSleep != nil {
		s.onSleep(s.n)
	}
	return ctx.Err()
}

func (f *fixture) stowSender(sleeper *tickSleeper) *outbox.Sender {
	f.t.Helper()
	d := f.deps()
	d.Sleeper = sleeper
	ws, err := store.Open(f.ws.Root())
	if err != nil {
		f.t.Fatal(err)
	}
	return outbox.New(ws, d)
}

func (f *fixture) outboxItems() []store.OutboxItem {
	f.t.Helper()
	items, err := f.ws.ReadOutbox(project)
	if err != nil {
		f.t.Fatal(err)
	}
	return items
}

// TestStowEndsOnTheStopHookAnswer: a Claude Mate takes the stow line, is
// busy, and its Stop hook writes its answer to sent.log; the stow is done.
func TestStowEndsOnTheStopHookAnswer(t *testing.T) {
	f := newFixture(t)
	f.host.OnDeliver(func(string) { f.busy() })
	sleeper := &tickSleeper{clock: f.clock, onSleep: func(n int) {
		if n == 3 {
			if err := f.ws.AppendSent(project, store.SentEntry{Source: store.SourceMate, Target: store.SourceUser, Text: "stowed: 2 lessons"}); err != nil {
				t.Fatal(err)
			}
			f.idle()
		}
	}}
	res, err := f.stowSender(sleeper).Stow(context.Background(), project, outbox.StowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stowed || res.Outcome() != "stowed" {
		t.Fatalf("result = %+v", res)
	}
	if lines := f.delivered(); len(lines) != 1 || lines[0] != deliver.Marker+memory.StowLine {
		t.Fatalf("delivered %+v, want the marked stow line once", lines)
	}
	items := f.outboxItems()
	if len(items) != 1 || items[0].Source != store.OutboxSourceStow || items[0].State != store.OutboxSent {
		t.Fatalf("outbox = %+v", items)
	}
}

// endsInTranscript is Claude declaring the turn-end evidence of a harness that
// records a turn's end in its transcript, which here is the word "ended".
type endsInTranscript struct{ claude.Claude }

func (c endsInTranscript) Capabilities() harness.Capabilities {
	caps := c.Claude.Capabilities()
	caps.TurnEnd = harness.Cap[harness.TurnEndEvidence]{Status: harness.CapVerified, Impl: transcriptEnd{}}
	return caps
}

type transcriptEnd struct{}

func (transcriptEnd) LogsAnswers() bool      { return false }
func (transcriptEnd) EndsInTranscript() bool { return true }
func (transcriptEnd) TranscriptTurnEnded(data []byte, _ time.Time) bool {
	return strings.Contains(string(data), "ended")
}

// TestStowWaitsForTheTranscriptToFinishTheTurn: once mate.meta names the
// transcript of a Mate whose harness records a turn's end there, the stow
// ends only on that record - measured 2026-09-24 (task 38): a stow that went
// by the idle composer was cut off mid-turn by the restart it said was safe.
func TestStowWaitsForTheTranscriptToFinishTheTurn(t *testing.T) {
	f := newFixture(t)
	reg, err := harness.NewRegistry(nil, endsInTranscript{})
	if err != nil {
		t.Fatal(err)
	}
	f.harnesses = reg
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(transcript, []byte("started\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.mate("claude", transcript)
	f.host.OnDeliver(func(string) { f.busy() })
	sleeper := &tickSleeper{clock: f.clock, onSleep: func(n int) {
		switch n {
		case 2:
			// Idle, and it stays idle, before the transcript says so.
			f.idle()
		case 12:
			if err := os.WriteFile(transcript, []byte("started\nended\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}}
	res, err := f.stowSender(sleeper).Stow(context.Background(), project, outbox.StowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stowed {
		t.Fatalf("result = %+v", res)
	}
	if sleeper.n < 12 {
		t.Fatalf("the stow ended after %d sleeps, on the idle host, before the transcript recorded the turn's end", sleeper.n)
	}
}

// withoutTurnEnd is Claude declaring no turn-end evidence.
type withoutTurnEnd struct{ claude.Claude }

func (c withoutTurnEnd) Capabilities() harness.Capabilities {
	caps := c.Claude.Capabilities()
	caps.TurnEnd = harness.Cap[harness.TurnEndEvidence]{Status: harness.CapUnknown, Reason: "a test harness that never measured it"}
	return caps
}

// TestStowFallsBackToTheHostWithoutTurnEndEvidence: the stow asks the harness
// for its evidence, not the kind. A Mate registered without it, its
// transcript named, is judged by its host alone (plan section 3.7): busy,
// then idle on two looks in a row.
func TestStowFallsBackToTheHostWithoutTurnEndEvidence(t *testing.T) {
	f := newFixture(t)
	reg, err := harness.NewRegistry(nil, withoutTurnEnd{})
	if err != nil {
		t.Fatal(err)
	}
	f.harnesses = reg
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(transcript, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f.mate("claude", transcript)
	f.host.OnDeliver(func(string) { f.busy() })
	sleeper := &tickSleeper{clock: f.clock, onSleep: func(n int) {
		if n == 4 {
			f.idle()
		}
	}}
	res, err := f.stowSender(sleeper).Stow(context.Background(), project, outbox.StowOptions{Ceiling: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stowed {
		t.Fatalf("result = %+v: with no turn-end evidence the host decides", res)
	}
	if sleeper.n < 5 {
		t.Fatalf("the stow ended after %d sleeps, before the host had been idle twice", sleeper.n)
	}
}

func TestCodexTurnCompletedAfter(t *testing.T) {
	at := time.Date(2026, 9, 24, 10, 0, 0, 0, time.UTC)
	rec := func(kind string, ts time.Time) string {
		return fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":%q,"turn_id":"t"}}`, ts.Format(time.RFC3339Nano), kind)
	}
	for _, c := range []struct {
		name    string
		rollout string
		want    bool
	}{
		{"finished after", rec("task_complete", at.Add(time.Second)), true},
		{"finished before", rec("task_complete", at.Add(-time.Second)), false},
		{"aborted after", rec("turn_aborted", at.Add(time.Second)), false},
		{"started only", rec("task_started", at.Add(time.Second)), false},
		{"garbage then finished", "not json\n" + rec("task_complete", at.Add(time.Millisecond)), true},
	} {
		if got := codex.CodexTurnCompletedAfter([]byte(c.rollout), at); got != c.want {
			t.Errorf("%s: CodexTurnCompletedAfter = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestStowWithdrawsALineThatNeverGotIn: a Mate busy for the whole ceiling
// never takes the line, the restart goes ahead, and the line is dropped
// rather than left queued for the Mate the restart starts.
func TestStowWithdrawsALineThatNeverGotIn(t *testing.T) {
	f := newFixture(t)
	f.busy()
	res, err := f.stowSender(&tickSleeper{clock: f.clock}).Stow(context.Background(), project, outbox.StowOptions{Ceiling: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stowed || res.Outcome() != "not stowed: the stow line did not reach the Mate within 1 minute" {
		t.Fatalf("outcome = %q", res.Outcome())
	}
	items := f.outboxItems()
	if len(items) != 1 || items[0].State != store.OutboxDropped {
		t.Fatalf("outbox = %+v, want the stow line dropped", items)
	}
	if len(f.delivered()) != 0 {
		t.Fatalf("delivered %+v to a busy Mate", f.delivered())
	}
	// A later sender finds nothing to type.
	if a, err := f.sender().Attempt(context.Background(), project); err != nil || a.Tried() {
		t.Fatalf("a later attempt = %+v, %v", a, err)
	}
}

// A stow never goes over the captain's unsent text, and a stop that wants the Mate gone
// now does not wait on a busy one.
func TestStowRefusalsQueueNothing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state matehost.State
		opts  outbox.StowOptions
		held  bool
		want  string
	}{
		{"pending", matehost.State{Draft: "half a thought"}, outbox.StowOptions{}, true, "not stowed: the composer holds unsent text"},
		{"busy, empty required", matehost.State{Busy: true}, outbox.StowOptions{RequireEmpty: true}, false, "not stowed: the Mate is mid-turn"},
		{"a message waits, empty required", matehost.State{Queued: 1}, outbox.StowOptions{RequireEmpty: true}, false, "not stowed: the Mate is mid-turn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.host.Set(tc.state)
			res, err := f.stowSender(&tickSleeper{clock: f.clock}).Stow(context.Background(), project, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if res.Held != tc.held || res.Outcome() != tc.want {
				t.Fatalf("result = %+v (%q)", res, res.Outcome())
			}
			if tc.held && !strings.Contains(res.Pending, "half a thought") {
				t.Fatalf("pending = %q", res.Pending)
			}
			if len(f.outboxItems()) != 0 || len(f.delivered()) != 0 {
				t.Fatal("a refused stow queued or delivered something")
			}
		})
	}
}

func TestStrictStowRejectsAnIdleMateWithoutTurnEnd(t *testing.T) {
	f := newFixture(t)
	sleeper := &tickSleeper{clock: f.clock}
	res, err := f.stowSender(sleeper).Stow(context.Background(), project, outbox.StowOptions{RequireCompletion: true, Ceiling: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stowed {
		t.Fatal("an idle Mate alone must not authorize a context refresh")
	}
}

func TestStrictStowIgnoresMateMessagesToCrews(t *testing.T) {
	f := newFixture(t)
	sleeper := &tickSleeper{clock: f.clock, onSleep: func(n int) {
		if n == 3 {
			_ = f.ws.AppendSent(project, store.SentEntry{Source: store.SourceMate, Target: "crew-x", Text: "continue"})
		}
	}}
	res, err := f.stowSender(sleeper).Stow(context.Background(), project, outbox.StowOptions{RequireCompletion: true, Ceiling: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stowed {
		t.Fatal("a crew message is not a Stop hook")
	}
}

// A Mate that is not running, or whose host does not answer, is not stowed,
// and nothing is queued for the next one.
func TestStowOfAMateNothingReaches(t *testing.T) {
	for _, tc := range []struct {
		name string
		lose func(f *fixture)
		want string
	}{
		{"not started", func(f *fixture) {
			if err := f.ws.WriteMateMeta(project, map[string]string{"harness": "claude"}); err != nil {
				t.Fatal(err)
			}
		}, "not stowed: the Mate was not running"},
		{"in a pane", func(f *fixture) {
			if err := f.ws.WriteMateMeta(project, map[string]string{"harness": "claude", "agent": "mate-" + project, "pane": "w1:p1"}); err != nil {
				t.Fatal(err)
			}
		}, "not stowed: the Mate was not running"},
		{"host gone", func(f *fixture) { f.host.Close() }, "not stowed: its host did not answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.lose(f)
			res, err := f.stowSender(&tickSleeper{clock: f.clock}).Stow(context.Background(), project, outbox.StowOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if res.Stowed || !strings.HasPrefix(res.Outcome(), tc.want) {
				t.Fatalf("result = %+v (%q), want %q", res, res.Outcome(), tc.want)
			}
			if len(f.outboxItems()) != 0 || len(f.delivered()) != 0 {
				t.Fatal("a stow of a Mate nothing reaches queued or delivered something")
			}
		})
	}
}
