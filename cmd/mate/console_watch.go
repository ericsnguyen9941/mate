package main

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/nguyenngocanh94/mate/internal/core"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/db"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/loopstat"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/send"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/timeline"
	"github.com/nguyenngocanh94/mate/internal/watch"
)

// The observer's wiring (mvp.md task 18). It lives here, beside the
// Console's other seams, for the same reason they do: internal/query is
// file-only and internal/ui/console may reach neither Herdr nor
// internal/watch (its boundary test), so the one place that can build an
// observer over the live runtime is this package. What the observer saw is
// put into the snapshot by internal/core (CON-208).

// consoleWatcher builds the observer for an open workspace.
//
// It opens its own *store.Workspace over the same directory rather than
// sharing the Console's. A Workspace caches workspace.yaml and rewrites that
// cache on every LoadConfig - which query.Load does on every refresh, on the
// UI goroutine - while the observer polls on its own. Two handles over the
// same files cost one more yaml read per poll and remove the shared mutable
// state entirely; the files themselves are read and appended under flock.
//
// It records no timeline: a database handle holds an advisory lock for as
// long as it is open, so the one place that opens it is the one place that
// can close it. engineOptions uses consoleWatcherWithTimeline for that
// reason, and the engine it builds closes the handle (internal/core).
func consoleWatcher(dir string, deps spawn.Deps) (*watch.Watcher, error) {
	ws, err := store.Open(dir)
	if err != nil {
		return nil, err
	}
	deps = roundDeps(deps)
	return watch.New(ws, watch.Deps{
		Runtime:  deps.Runtime,
		Handle:   consoleCrewHandle(ws, deps),
		Session:  consoleSession(ws, deps),
		Direct:   spawn.CrewHostWatch(ws),
		Observer: deps.Observer,
	}), nil
}

// consoleWatcherWithTimeline is consoleWatcher plus the M5 timeline: the
// observer becomes the single writer of `.mate/mate.db`, recording at the
// end of every poll what the files say.
//
// The returned handle owns the database and its advisory lock; the
// caller closes it when the workspace closes. Since CON-162 a second
// console never gets this far (consoleClaim), but another writer such as
// `mate reindex` can hold the database: that is not an error here. That
// process is the writer, this console still observes, and the timeline is
// recorded once rather than twice (internal/db.ErrLocked).
func consoleWatcherWithTimeline(dir string, deps spawn.Deps) (*watch.Watcher, *db.DB, *timeline.Ingester, error) {
	ws, err := store.Open(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	return engineWatcher(ws, deps, nil, false)
}

// engineWatcher is consoleWatcherWithTimeline over ws, whose rounds and
// ingest passes stats records (core.LoopObserver, core.LoopIngest;
// CON-263); nil records nothing. shared says ws is the engine's own
// handle, whose workspace.yaml the engine keeps current: a round then does
// not read the file again (watch.Deps.SharedConfig, CON-270).
func engineWatcher(ws *store.Workspace, deps spawn.Deps, stats *loopstat.Recorder, shared bool) (*watch.Watcher, *db.DB, *timeline.Ingester, error) {
	deps = roundDeps(deps)
	// The round first: `mate core stats` lists the loops as they were named.
	round := stats.Loop(core.LoopObserver)
	var watcher *watch.Watcher
	handle, err := db.Open(ws)
	if err != nil {
		if !errors.Is(err, db.ErrLocked) {
			return nil, nil, nil, err
		}
		watcher = watch.New(ws, watch.Deps{
			Runtime:  deps.Runtime,
			Handle:   consoleCrewHandle(ws, deps),
			Session:  consoleSession(ws, deps),
			Direct:   spawn.CrewHostWatch(ws),
			Observer: deps.Observer,
			Pass:     round,

			SharedConfig: shared,
		})
		return watcher, nil, nil, nil
	}
	ingest := timeline.New(ws, handle, timeline.Deps{
		SessionRef: consoleSessionRef(ws, deps),
		Harnesses:  deps.Harnesses,
		// The readings of the round that has just finished: Poll swaps the
		// health snapshot in before it calls the ingest, and the closure
		// reads `watcher` at call time, after it has been assigned.
		Health: func() []timeline.HealthReading {
			if watcher == nil {
				return nil
			}
			return healthReadings(watcher.Snapshot())
		},
	})
	watcher = watch.New(ws, watch.Deps{
		Runtime:  deps.Runtime,
		Handle:   consoleCrewHandle(ws, deps),
		Session:  consoleSession(ws, deps),
		Direct:   spawn.CrewHostWatch(ws),
		Observer: deps.Observer,
		Timeline: timedIngest{ingest, stats.Loop(core.LoopIngest)},
		// The same *timeline.Ingester is also the budget check (mvp.md M5
		// task 27): it already holds the writable db.DB and the workspace
		// handle a budget check needs, and it is the same single writer
		// the rest of M5 keeps to one.
		Budget: roundChecks{ingest},
		// And the no-turn check (CON-74), which reads the same ledger.
		Turns: roundChecks{ingest},
		Pass:  round,

		SharedConfig: shared,
	})
	return watcher, handle, ingest, nil
}

// roundDeps is deps with a runtime that answers each watcher round from one
// Herdr inventory (runtime.RoundCache, CON-264). Everything the watcher's
// round asks Herdr goes through it: the crew handles (spawn.CrewHandle's
// session lookup), the session check, each crew's agent, and the timeline
// ingest's session ref, which runs at the end of the same Poll - so a round
// is one `session list` and one `agent list` however many crews are open,
// and the ingest asks nothing the watcher has not. Poll begins the round
// (watch.Rounds). Only the watcher's own copy of deps holds it; the
// snapshot, sends and spawns ask Herdr directly, as before.
func roundDeps(deps spawn.Deps) spawn.Deps {
	if deps.Runtime != nil {
		deps.Runtime = runtime.NewRoundCache(deps.Runtime)
	}
	return deps
}

// timedIngest is the observer's ingest, each pass recorded in stat
// (CON-263): the pass a 2026-11-11 core spent 4.9 s of every 5 s poll in.
type timedIngest struct {
	ingest *timeline.Ingester
	stat   *loopstat.Loop
}

func (t timedIngest) Ingest(ctx context.Context, round watch.Round) error {
	defer t.stat.End(t.stat.Begin())
	return t.ingest.IngestScope(ctx, roundScope(round))
}

// roundChecks is the ingest's budget and no-turn checks over the projects
// of the observer's round (CON-267).
type roundChecks struct{ ingest *timeline.Ingester }

func (c roundChecks) CheckBudgets(ctx context.Context, round watch.Round) error {
	return c.ingest.CheckBudgetsScope(ctx, roundScope(round))
}

func (c roundChecks) CheckNoTurn(ctx context.Context, round watch.Round, after time.Duration) error {
	return c.ingest.CheckNoTurnScope(ctx, roundScope(round), after)
}

// roundScope is the timeline's scope of an observer round: the projects
// it examined, or everything on a sweep. The two packages spell it each
// their own way so internal/watch imports nothing of the timeline's.
func roundScope(round watch.Round) timeline.Scope {
	return timeline.Scope{Sweep: round.Sweep, Projects: round.Projects}
}

// consoleSessionRef is timeline.SessionRefFunc over the Herdr adapter: the
// `agent_session.value` Herdr records for a crew's agent, which for Codex is
// the rollout id and for Claude is nothing at all (measured 2026-09-20,
// Herdr 0.8.2). It lives here for the reason consoleCrewHandle does:
// internal/timeline may not reach Herdr. A direct crew's own host says it.
func consoleSessionRef(ws *store.Workspace, deps spawn.Deps) timeline.SessionRefFunc {
	return func(ctx context.Context, project, crew string) (string, error) {
		if meta, err := ws.ReadCrewMeta(project, crew); err == nil && store.CrewDirect(meta) {
			return spawn.CrewHostSession(ctx, ws, project, crew, meta), nil
		}
		handle, _, err := spawn.CrewHandle(ctx, ws, deps, project, crew)
		if err != nil {
			return "", err
		}
		observed, err := deps.Runtime.InspectAgent(ctx, handle)
		if err != nil {
			return "", err
		}
		return observed.SessionRef, nil
	}
}

// consoleCrewHandle is watch.HandleFunc over spawn.CrewHandle: the recorded
// `crews/<id>.meta` resolved against the session Herdr currently answers
// for, with the screen profile of the harness it records. The observer takes
// it as a function so it imports nothing that could start or stop an agent.
func consoleCrewHandle(ws *store.Workspace, deps spawn.Deps) watch.HandleFunc {
	return func(ctx context.Context, project, crew string) (runtime.AgentHandle, harness.ScreenProfile, error) {
		handle, kind, err := spawn.CrewHandle(ctx, ws, deps, project, crew)
		if err != nil {
			return runtime.AgentHandle{}, nil, err
		}
		screens, err := deps.Harnesses.Screen(kind)
		if err != nil {
			return runtime.AgentHandle{}, nil, err
		}
		return handle, screens, nil
	}
}

// consoleSession is watch.SessionFunc over the same session check the stage
// preflight uses: the observer hears that Herdr is gone whether or not any
// crew is open to resolve a handle for.
func consoleSession(ws *store.Workspace, deps spawn.Deps) watch.SessionFunc {
	return func(ctx context.Context) error {
		return herdrSession(ctx, ws, deps)
	}
}

// healthReadings turns the observer's snapshot into what the timeline ingest
// reads. It lives here rather than in internal/watch for the reason
// consoleCrewHandle does: the observer's own imports stay to what it needs to
// watch, and this package is the one place that already holds both halves.
//
// The composer word travels as crewstate's, the spelling `mate state` and
// the console already share, so internal/timeline needs neither internal/send
// nor the Herdr adapter it pulls in.
func healthReadings(snapshot map[watch.CrewRef]watch.Health) []timeline.HealthReading {
	out := make([]timeline.HealthReading, 0, len(snapshot))
	for ref, h := range snapshot {
		out = append(out, timeline.HealthReading{
			Project:      ref.Project,
			Crew:         ref.Crew,
			AgentPresent: h.AgentPresent,
			Composer:     composerWord(h.Composer),
			At:           h.ObservedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		return out[i].Crew < out[j].Crew
	})
	return out
}

func composerWord(state send.ComposerState) crewstate.Composer {
	switch state {
	case send.StateEmpty:
		return crewstate.ComposerEmpty
	case send.StatePending:
		return crewstate.ComposerPending
	case send.StateBusy:
		return crewstate.ComposerBusy
	default:
		return crewstate.ComposerUnknown
	}
}
