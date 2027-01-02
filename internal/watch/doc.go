// Package watch is the observer of docs/mvp.md section 4b: the one thing in
// mate that notices a crew which can no longer speak for itself.
//
// Every poll, for every open crew of every project, it asks two questions and
// nothing more:
//
//   - What does the crew's own host say of its agent (Deps.Direct, direct.go):
//     does it work, wait, or need somebody, since when, and when did it last
//     write a line? The hosts of a project are asked all at once.
//   - Has the crew appended anything to `crews/<id>.status`?
//
// From those it opens and resolves incidents in `incidents.log`. It writes
// nowhere else: a crew's `.status` belongs to the crew (section 4b - the
// observer never puts words in its mouth), and its `.meta` belongs to spawn
// and to `crew stop`. `blocked` is not a state anybody stores; it is what
// internal/box derives from an incident this package left open.
//
// Two kinds exist today:
//
//   - `stale`: the agent and the status file have both stood still for the
//     threshold, and the crew's last status verb is not one of the waiting
//     verbs. A crew that asked a question (`needs-decision`), handed back
//     (`wait-mate`) or reported it was done is waiting for a human, not stuck,
//     and silence is the correct behaviour for it. Nor is an agent at work, or
//     one between turns that waits on a task it left running, until it has
//     written no line for the working ceiling (DefaultStaleWorkingAfter,
//     project.yaml's stale_working_after, CON-281): a background task that
//     hung leaves its crew waiting with nothing to wake it. An agent that has
//     needed a person for the threshold - a sign-in, a quota - is stale
//     whatever the verb; at once, one that refused a message after its sender
//     was told that it was kept; and so is a host that runs but has not
//     answered for the threshold.
//   - `runtime_lost`: the crew's host is dead, and nobody stops the crew or
//     starts it again.
//
// A crew an older mate left in a Herdr pane (store.CrewInPane) has no host to
// ask. Its status file is read and its incidents resolved when it writes or
// closes, but none is opened for it, and it has no Health here: the process
// list says how it is (spawn.PaneCrewHealth), not this package.
//
// Two more are filed through this package's seams at the end of a poll by
// the timeline's ledger checks (internal/timeline): `budget`, a crew past
// its token budget, and `no_turn` (CON-74), a working crew launched more
// than Deps.NoTurnAfter ago with no turn in the ledger - resolved when a
// turn appears. Neither makes a crew `blocked`.
//
// An incident still open on a crew that has since closed is resolved: the
// crew is not watched any more, so nothing else would clear it.
//
// Not every project is examined every round (CON-267). With the core's
// change feed (Deps.Notices) a round examines a project that has an open
// crew or a live Mate - whose agents, status lines and transcripts change
// without telling anyone - one a notice named, and one never examined;
// once a minute (DefaultSweepInterval) it examines every project. Without
// a feed every round is such a sweep. Since an open crew's project is
// examined every round, the stale and no-turn deadlines are met as before.
// The timeline ingest and the ledger checks after a round read the same
// projects (Round).
//
// Both resolve when the condition clears - the agent moved, the crew wrote a
// status line, the host answers again - and a resolve is a new `resolved` line,
// never an edit.
//
// What it refuses to conclude matters as much as what it detects. A question
// that got no answer produces no incident and no health, because "mate could
// not look" is not evidence that anything is wrong (mvp.md decision 8). Only a
// host known to be dead opens `runtime_lost`.
//
// The observer lives in the console process. Closing the console means
// nobody is watching and no new incidents appear; mvp.md section 4b accepts
// that for the MVP. What it already wrote stays in `incidents.log`, so a
// console that starts again re-reads which incidents are open rather than
// re-deciding them.
package watch
