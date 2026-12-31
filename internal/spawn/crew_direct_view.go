package spawn

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// CrewHostSource names a crew's own host as what its health was read from.
const CrewHostSource = "host"

// CrewHostState asks a direct crew's host how its agent is. alive is false
// when no host runs, and s is then empty. An error says nothing about how
// the agent is; alive beside one is a host that has the crew and does not
// answer.
func CrewHostState(ctx context.Context, w *store.Workspace, project, crew string) (s crewhost.State, alive bool, err error) {
	client := crewhost.Dial(w.CrewDir(project, crew))
	client.Timeout = hostPingTimeout
	s, err = client.State(ctx)
	if err == nil {
		return s, true, nil
	}
	running, asked := CrewHostAlive(ctx, w, project, crew)
	if asked && !running {
		return crewhost.State{}, false, nil
	}
	return crewhost.State{}, running, observability.WrapError(observability.CodeRuntimeUnavailable,
		fmt.Sprintf("the host of crew %s/%s did not say how its agent is", project, crew), err)
}

// quietAfter is how long an agent at work writes nothing before a health
// line says so.
const quietAfter = time.Minute

// CrewHostHealth is the health half of a direct crew's state line.
func CrewHostHealth(s crewhost.State, now time.Time) crewstate.Health {
	h := crewstate.Health{Source: CrewHostSource}
	switch s.Status {
	case crewhost.StatusWorking:
		h.Kind, h.Detail = crewstate.HealthBusy, "a turn runs"
		if s.Step != "" {
			h.Detail = flat(s.Step)
		}
	case crewhost.StatusBackground:
		h.Kind, h.Detail = crewstate.HealthBusy, fmt.Sprintf("%d background task(s) running", s.Background)
	case crewhost.StatusNeeds:
		h.Kind, h.Detail = crewstate.HealthNeeds, needWords(s)
	case crewhost.StatusIdle:
		h.Kind, h.Detail = crewstate.HealthIdle, "its last turn ended"
		if s.Failed != "" {
			h.Detail = "its last turn failed: " + flat(s.Failed)
		}
	default:
		h.Kind, h.Detail = crewstate.HealthUnrecognised, "the agent is starting"
	}
	if h.Kind == crewstate.HealthBusy && !s.LastLineAt.IsZero() {
		if quiet := now.Sub(s.LastLineAt); quiet >= quietAfter {
			h.Detail += fmt.Sprintf("; it wrote nothing for %s", quiet.Truncate(time.Minute))
		}
	}
	return h
}

// needWords is what a direct crew's agent waits for, in its own words.
func needWords(s crewhost.State) string {
	words := string(s.Need)
	switch s.Need {
	case harness.NeedSignIn:
		words = "sign-in"
	case harness.NeedAnswer:
		words = "an answer"
	}
	if s.NeedText != "" {
		words += ": " + flat(s.NeedText)
	}
	return words
}

func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

// CrewHostNotes are what a reader of a direct crew's state must know beside
// its health: the messages its agent has not taken.
func CrewHostNotes(s crewhost.State) []string {
	var out []string
	for _, m := range s.RefusedMessages {
		out = append(out, fmt.Sprintf("refused by the agent: %q (%s); the same line sent again is offered to it again", m.Text, flat(m.Why)))
	}
	if n := s.Unsent - len(s.RefusedMessages); n > 0 {
		out = append(out, fmt.Sprintf("%d message(s) wait for the agent to take them", n))
	}
	return out
}

// PeekDirectCrew is what a look at a direct crew shows in place of a pane:
// what its agent was told, said and ran, the last lines lines, and how it is
// now. A host that is gone leaves its log, and running is false. What an
// earlier crew of the same id left is not shown.
func PeekDirectCrew(ctx context.Context, w *store.Workspace, project, crew string, lines int) (text string, running bool, err error) {
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return "", false, err
	}
	started, _ := time.Parse(time.RFC3339, meta[MetaStartedAt])
	items, err := tailSince(w.CrewDir(project, crew), 1000, started)
	if err != nil {
		return "", false, err
	}
	text = crewhost.Text(items, lines)
	if text == "" {
		text = "(its agent has said nothing yet)\n"
	}
	s, running, err := CrewHostState(ctx, w, project, crew)
	if err != nil {
		return text, running, err
	}
	if running {
		text += "now: " + CrewHostHealth(s, time.Now()).String() + "\n"
		for _, note := range CrewHostNotes(s) {
			text += note + "\n"
		}
	}
	return text, running, nil
}

// followEvery is how often FollowDirectCrew looks at the crew.
const followEvery = 500 * time.Millisecond

// FollowDirectCrew is PeekDirectCrew that goes on: show gets the last lines
// lines, then what the crew's agent is told, says and runs as it does, each
// time with how it is now. It goes on over a relaunch, and returns when the
// crew is closed, ctx ends or show fails.
func FollowDirectCrew(ctx context.Context, w *store.Workspace, project, crew string, lines int, show func(text, now string) error) error {
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return err
	}
	started, _ := time.Parse(time.RFC3339, meta[MetaStartedAt])
	log := crewhost.LogReader{Dir: w.CrewDir(project, crew)}
	var printer crewhost.Printer
	tick := time.NewTicker(followEvery)
	defer tick.Stop()
	for {
		// Read before the log, so what a closing crew wrote last is shown.
		meta, err := w.ReadCrewMeta(project, crew)
		if err != nil {
			return err
		}
		closed := crewstate.Declare(crewstate.Declaration{Meta: meta}).Closed()
		now := "the crew is stopped"
		if !closed {
			now = directCrewNow(ctx, w, project, crew)
		}
		items, err := log.Next()
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if err := show(printer.Text(itemsSince(items, started), lines), now); err != nil || closed {
			return err
		}
		lines = 0
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// directCrewNow is how a direct crew is, in one line.
func directCrewNow(ctx context.Context, w *store.Workspace, project, crew string) string {
	s, running, err := CrewHostState(ctx, w, project, crew)
	switch {
	case err != nil:
		return flat(err.Error())
	case !running:
		return "its agent does not run"
	}
	return strings.Join(append([]string{CrewHostHealth(s, time.Now()).String()}, CrewHostNotes(s)...), "; ")
}
