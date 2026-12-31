package watch

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/nguyenngocanh94/mate/internal/box"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/send"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A crew's host holds its agent and says how it is (internal/crewhost). A
// round asks the host of every open crew (store.CrewDirect), and writes the
// incidents from the answer.

// DefaultHostTimeout bounds what a round waits for the hosts of one
// project's direct crews, which it asks all at once. It leaves room for the
// two questions of a second each after which spawn calls a host silent: a
// round that ends first has learned nothing.
const DefaultHostTimeout = 3 * time.Second

// DirectFunc asks a direct crew's host how its agent is. It is a seam rather
// than a call to internal/spawn, so that the observer imports no code that can
// start or stop an agent; spawn.CrewHostWatch is the one cmd/mate wires.
//
// An error means that nobody could say, which is not a finding, unless
// DirectState.Alive is true beside it: a host runs and gives no answer. One
// that is dead is no error, and Alive is false. It returns when ctx ends, and
// is called from several goroutines at once.
type DirectFunc func(ctx context.Context, project, crew string) (DirectState, error)

// DirectState is what a direct crew's host said of its agent.
type DirectState struct {
	// Alive is false when no host runs, and the rest is then empty.
	Alive bool
	// Health is what the agent does, as `mate state` words it: HealthBusy
	// for a turn or work one left running, HealthIdle, HealthNeeds, and any
	// other kind for an agent that has not begun.
	Health crewstate.Health
	// Since is when the agent began to do that, and LastLineAt when it last
	// wrote anything at all.
	Since, LastLineAt time.Time
	// Refused has a sentence for each message the agent refused after its
	// sender was told that it was kept. A later refusal of the same message
	// is another sentence.
	Refused []string
	// Notes is what else a reader should know.
	Notes []string
}

// hostAnswer is what a round heard of one direct crew.
type hostAnswer struct {
	// meta is the crew's from before its host was asked.
	meta  map[string]string
	asked bool
	state DirectState
	err   error
}

// askHosts asks the hosts of direct, the open direct crews of a project by
// their meta, all at once: however many are slow or hung, the round waits
// for them once. A crew whose meta records no agent is not asked, and
// nobody is without Deps.Direct.
func (w *Watcher) askHosts(ctx context.Context, project string, direct map[string]map[string]string) map[string]*hostAnswer {
	ctx, cancel := context.WithTimeout(ctx, w.deps.hostTimeout())
	defer cancel()
	answers := make(map[string]*hostAnswer, len(direct))
	var wg sync.WaitGroup
	for crew, meta := range direct {
		a := &hostAnswer{meta: meta, asked: w.deps.Direct != nil && store.CrewRecorded(meta)}
		answers[crew] = a
		if !a.asked {
			continue
		}
		wg.Go(func() {
			a.state, a.err = w.deps.Direct(ctx, project, crew)
			// The deadline passes a moment before ctx says so.
			if end, _ := ctx.Deadline(); a.err != nil && (ctx.Err() != nil || !time.Now().Before(end)) {
				a.state.Alive = false // cut short here, which is no silence of the host's
			}
		})
	}
	wg.Wait()
	return answers
}

// pollDirect is pollCrew for a direct crew, from what its host answered.
//
// How long the agent has stood still is counted from its last line while it
// works, and otherwise from when it began to wait: an idle agent may still
// write lines that are no work. That clock is the host's and outlives the
// observer, so an incident an earlier one left open is judged by it at the
// first look.
func (w *Watcher) pollDirect(ref CrewRef, obs *observation, a *hostAnswer, statusMoved bool, now time.Time,
	open map[incidentKey]bool, results map[CrewRef]Health) error {

	s := a.state
	if a.err != nil {
		if s.Alive {
			return errors.Join(a.err, w.silentDirect(ref, obs, a.meta, now, open))
		}
		obs.silentAt = time.Time{}
		return a.err
	}
	obs.silentAt, obs.silentFor = time.Time{}, 0
	if !a.asked {
		return nil
	}
	if !s.Alive {
		if settled, err := w.settled(ref, a.meta); err != nil || !settled {
			return err
		}
		if err := w.openIncident(ref, box.IncidentRuntimeLost, now, open,
			fmt.Sprintf("the host of crew %s is gone (pid %s)", ref.Crew, a.meta[store.MetaCrewPID])); err != nil {
			return err
		}
		results[ref] = Health{Composer: send.StateUnknown, QuietFor: now.Sub(obs.changedAt), ObservedAt: now}
		return nil
	}
	if err := w.resolveIncident(ref, box.IncidentRuntimeLost, now, open,
		fmt.Sprintf("the host of crew %s answers again", ref.Crew)); err != nil {
		return err
	}

	composer, movedAt := send.StateUnknown, s.LastLineAt
	switch s.Health.Kind {
	case crewstate.HealthBusy:
		composer = send.StateBusy
	case crewstate.HealthIdle:
		composer, movedAt = send.StateEmpty, s.Since
	case crewstate.HealthNeeds:
		movedAt = s.Since
	}
	if movedAt.After(obs.changedAt) {
		obs.changedAt = movedAt
	}
	if obs.composerSince.IsZero() || composer != obs.composer {
		obs.composer, obs.composerSince = composer, now
	}
	quiet := max(0, now.Sub(obs.changedAt))
	if err := w.staleDirect(ref, obs, s, statusMoved, now.Sub(movedAt), quiet, now, open); err != nil {
		return err
	}
	results[ref] = Health{
		AgentPresent: true,
		Composer:     composer,
		Source:       s.Health.Source,
		QuietFor:     quiet,
		ComposerFor:  now.Sub(obs.composerSince),
		ObservedAt:   now,
	}
	return nil
}

// settled reports whether what a direct crew's host was found to be stands:
// nobody was stopping the crew or starting it again. Both hold its stop lock
// while they end the host, and rewrite the meta before they let it go: a free
// lock and then the meta the host was asked under say that neither was at
// work. Any other change of the meta costs a round.
func (w *Watcher) settled(ref CrewRef, was map[string]string) (bool, error) {
	if stopping, err := w.ws.CrewStopping(ref.Project, ref.Crew); err != nil || stopping {
		return false, err
	}
	meta, err := w.ws.ReadCrewMeta(ref.Project, ref.Crew)
	return err == nil && maps.Equal(meta, was), err
}

// silentHost begins the `stale` of a host that gives no answer.
const silentHost = "the crew's host does not answer"

// silentDirect opens `stale` for a direct crew whose host runs and has given
// no round an answer for the threshold. It is not dead, so nothing starts it
// again, and nobody else would ever hear of it. A round that was cut short
// adds nothing to the wait. The next answer resolves it (staleDirect).
func (w *Watcher) silentDirect(ref CrewRef, obs *observation, meta map[string]string, now time.Time, open map[incidentKey]bool) error {
	if settled, err := w.settled(ref, meta); err != nil || !settled {
		obs.silentAt, obs.silentFor = time.Time{}, 0
		return err
	}
	if !obs.silentAt.IsZero() {
		obs.silentFor += now.Sub(obs.silentAt)
	}
	obs.silentAt = now
	key := incidentKey{ref, box.IncidentStale}
	if obs.silentFor < w.deps.staleAfter() || open[key] && strings.HasPrefix(w.logs[ref.Project].text[key], silentHost) {
		return nil
	}
	if err := w.resolveIncident(ref, box.IncidentStale, now, open, "its host stopped answering"); err != nil {
		return err
	}
	return w.openIncident(ref, box.IncidentStale, now, open,
		fmt.Sprintf("%s: it runs (pid %s) but said nothing for %s; `mate crew relaunch %s %s` replaces it",
			silentHost, meta[store.MetaCrewPID], obs.silentFor.Round(time.Second), ref.Project, ref.Crew))
}

// staleDirect opens and resolves `stale` for a direct crew: one whose agent
// is stuck, or refused a message that its sender believes it will get. That
// is no guess from silence, so it waits for no threshold and stands whatever
// the crew's last verb is. still is how long the agent has not moved, and
// quiet how long neither it nor the status file has since the first look.
func (w *Watcher) staleDirect(ref CrewRef, obs *observation, s DirectState, statusMoved bool, still, quiet time.Duration,
	now time.Time, open map[incidentKey]bool) error {

	busy, needs := s.Health.Kind == crewstate.HealthBusy, s.Health.Kind == crewstate.HealthNeeds
	stuck := func(d time.Duration) bool {
		// An agent that needs somebody cannot take the answer its crew
		// waits for either.
		if d < w.deps.staleAfter() || waiting(obs.verb) && !needs {
			return false
		}
		return !busy || d >= w.staleWorkingAfter(ref.Project)
	}

	if key := (incidentKey{ref, box.IncidentStale}); open[key] {
		told, reason := w.logs[ref.Project].text[key], ""
		switch {
		case strings.HasPrefix(told, silentHost):
			reason = "its host answers again"
		case len(s.Refused) > 0:
			for _, refusal := range s.Refused {
				if !strings.Contains(told, refusal) {
					reason = "the agent refused another message"
				}
			}
		case statusMoved:
			reason = "the crew wrote a status line"
		case !stuck(still):
			reason = "the agent is no longer stuck"
		}
		if reason == "" {
			return nil
		}
		if err := w.resolveIncident(ref, box.IncidentStale, now, open, reason); err != nil {
			return err
		}
	}

	var text []string
	if stuck(quiet) {
		held := quiet.Round(time.Second)
		switch {
		case needs:
			text = append(text, fmt.Sprintf("the agent needs %s; nothing moved for %s", s.Health.Detail, held))
		case busy:
			text = append(text, fmt.Sprintf("the agent reads as busy (%s) but neither it nor the status file moved for %s; a background task or tool may be hung",
				s.Health.Detail, held))
		default:
			text = append(text, fmt.Sprintf("no status line and no turn for %s; %s", held, s.Health.Detail))
		}
	}
	text = append(text, s.Refused...)
	if len(text) == 0 {
		return nil
	}
	text = append(text, s.Notes...)
	if obs.verb != "" {
		text = append(text, "last status verb "+obs.verb)
	}
	return w.openIncident(ref, box.IncidentStale, now, open, strings.Join(text, "; "))
}
