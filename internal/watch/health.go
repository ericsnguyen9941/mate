package watch

import (
	"time"

	"github.com/nguyenngocanh94/mate/internal/send"
)

// Health is one observation of a crew: whether its host runs, what the host
// said its agent does, and how long nothing about it has moved. It is the
// health column of docs/mvp.md section 4b - an observation beside the state,
// never a state - and the console draws it in the crew row's NOTE cell.
//
// It exists only in memory. Nothing writes a health file: an observation is
// true at the instant it was made and stale immediately afterwards, which is
// what ObservedAt is for.
type Health struct {
	// AgentPresent is whether the crew's host runs. False means that it is
	// known to be gone; a question that got no answer produces no Health at
	// all rather than a false here.
	AgentPresent bool
	// Composer is what the agent does: send.StateBusy in a turn or with work
	// it left running, send.StateEmpty between turns, and send.StateUnknown
	// for one that needs somebody, has not begun, or is gone.
	Composer send.ComposerState
	// Source is who said so, "host", empty for an agent that is gone.
	Source string
	// QuietFor is how long the agent and the crew's status file have both
	// stood still: an agent at work since its last line, any other since it
	// began to wait (direct.go).
	QuietFor time.Duration
	// ComposerFor is how long Composer has been the same, counted from the
	// first poll that saw this crew; the console shows it as "busy for". An
	// agent at work writes lines all the time, so its QuietFor is near zero.
	ComposerFor time.Duration
	// ObservedAt is when this observation was made.
	ObservedAt time.Time
}

// CrewRef names one crew of one project. It is the key of a health snapshot,
// because the console asks about a crew it found in a snapshot of the whole
// workspace.
type CrewRef struct {
	Project string
	Crew    string
}

// Snapshot is every crew's latest health, copied. It never blocks on a poll
// in flight: the poller builds its results off the lock and swaps them in
// under it, so a reader waits only for the swap.
func (w *Watcher) Snapshot() map[CrewRef]Health {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make(map[CrewRef]Health, len(w.health))
	for ref, h := range w.health {
		out[ref] = h
	}
	return out
}

// Health is one crew's latest observation, and whether there is one.
func (w *Watcher) Health(project, crew string) (Health, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	h, ok := w.health[CrewRef{Project: project, Crew: crew}]
	return h, ok
}
