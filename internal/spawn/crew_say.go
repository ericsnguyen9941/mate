package spawn

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// crewSayWait is how long a line said to a direct crew waits to be taken. A
// working agent takes it at its next step, which may be later: its host
// keeps the line until then.
const crewSayWait = 3 * time.Second

// CrewLine is what a direct crew is told.
type CrewLine struct {
	// Text is one line from a Mate, whose long content goes in a file. The
	// captain's may have more: they write, and point at code, in a page.
	Text string
	// Prefix goes before Text to the agent and not into sent.log.
	Prefix string
	Source string
}

// CrewSaid is what became of a line said to a direct crew.
type CrewSaid struct {
	Agent    string
	Delivery crewhost.Delivery
	// Again is true when this finished an earlier attempt at the same line
	// whose answer was lost.
	Again bool
}

// How says it for a one-line report.
func (s CrewSaid) How() string {
	how := "the agent has it"
	if s.Delivery == crewhost.Kept {
		how = "its host keeps it, and the agent takes it at its next step"
	}
	if s.Again {
		how += "; this finished an earlier attempt, so it gets the line once"
	}
	return how
}

// sayAgainWithin is how long the same words are the retry they were asked to
// be. Later, an agent that has them is told them again: they are meant.
const sayAgainWithin = 10 * time.Minute

// maxOpenLines bounds the lines nobody came back for.
const maxOpenLines = 20

// SayToCrew gives a direct crew one line and records it in sent.log. An
// agent in the middle of a turn is no reason to refuse: the line goes to its
// host. The attempt is saved under an id of its own before the host hears of
// it, so after a lost answer the same line said again is given, and logged,
// once, whatever was said in between and whichever host has it by then.
func SayToCrew(ctx context.Context, w *store.Workspace, project, crew string, line CrewLine) (CrewSaid, error) {
	if strings.TrimSpace(line.Text) == "" || line.Source != store.SourceUser && strings.ContainsAny(line.Text, "\r\n") {
		return CrewSaid{}, observability.NewError(observability.CodeUsage,
			"a line for a crew is one non-empty line; long content goes in a file the agent is pointed at")
	}
	var said CrewSaid
	err := w.WithCrewSay(project, crew, func(open []store.CrewSayAttempt, save func([]store.CrewSayAttempt) error) error {
		var err error
		said, err = sayLocked(ctx, w, project, crew, line, open, save)
		return err
	})
	return said, err
}

func sayLocked(ctx context.Context, w *store.Workspace, project, crew string, line CrewLine, open []store.CrewSayAttempt, save func([]store.CrewSayAttempt) error) (CrewSaid, error) {
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return CrewSaid{}, err
	}
	said := CrewSaid{Agent: meta[MetaAgent]}
	if !store.CrewRecorded(meta) {
		return said, observability.NewError(observability.CodeStateConflict,
			fmt.Sprintf("crew %s/%s is stopped: crews/%s.meta names no agent", project, crew, crew))
	}
	alive, err := hostRunner{w: w}.live(ctx, project, crew)
	if err != nil {
		return said, err
	}
	if !alive {
		if stopping, err := w.CrewStopping(project, crew); err == nil && stopping {
			return said, observability.NewError(observability.CodeStateConflict, fmt.Sprintf(
				"crew %s/%s is being started or stopped, so nothing was sent; try again in a moment", project, crew))
		}
		core, given := "a running core", "`mate core status` says `not running` or `not restarting`"
		if w.NodeOf() != "" { // whoever reads this is on the hub, whose core is another
			core, given = "this node's core", "it does not"
		}
		return said, observability.NewError(observability.CodeRuntimeUnavailable, fmt.Sprintf(
			"the host of crew %s/%s is gone, so nothing was sent; %s starts it again within seconds, on the same session: send the line then. Only when %s, use `mate crew relaunch %s %s`, which starts a fresh session", project, crew, core, given, project, crew))
	}
	unknown := func(err error) error {
		return observability.WrapError(observability.CodeRuntimeUnavailable, fmt.Sprintf(
			"crew %s/%s may or may not have the line; send the same line again, and it gets it once", project, crew), err)
	}
	client := crewhost.Dial(w.CrewDir(project, crew))
	attempt := store.CrewSayAttempt{Text: line.Prefix + line.Text, Source: line.Source, At: time.Now()}
	prior := slices.IndexFunc(open, func(a store.CrewSayAttempt) bool { return a.Text == attempt.Text && a.Source == attempt.Source })
	if prior >= 0 {
		found, err := client.Find(ctx, open[prior].ID)
		if err != nil {
			return said, unknown(err)
		}
		// Neither here nor there is a line that never arrived, or one that
		// an earlier conversation took and this one knows nothing of.
		if found == crewhost.Kept || found == crewhost.Took && time.Since(open[prior].At) < sayAgainWithin {
			attempt, said.Again = open[prior], true
		}
		open = slices.Delete(open, prior, prior+1)
	}
	if !said.Again {
		attempt.ID = lineID(ctx, client, attempt.Text)
		if _, attempt.SentFrom, err = w.ReadSent(project, 0); err != nil {
			return said, err
		}
		if err := save(append(slices.Clone(open[max(0, len(open)-maxOpenLines+1):]), attempt)); err != nil {
			return said, err
		}
	}
	said.Delivery, err = client.Say(ctx, attempt.ID, attempt.Text, crewSayWait)
	switch {
	case crewhost.Refused(err):
		// Nothing of this call was kept. An earlier attempt may still have
		// been, so its id stays for the next one.
		if !said.Again {
			if err := save(open); err != nil {
				return said, err
			}
		}
		return said, observability.NewError(observability.CodeStateConflict,
			fmt.Sprintf("crew %s/%s did not take the line: %v", project, crew, err))
	case err != nil:
		return said, unknown(err)
	}
	entry := store.SentEntry{Source: line.Source, Target: store.CrewTarget(crew), Text: line.Text}
	if logged, err := sentSince(w, project, attempt.SentFrom, entry); err != nil {
		return said, err
	} else if !logged {
		if err := w.AppendSent(project, entry); err != nil {
			return said, err
		}
	}
	return said, save(open)
}

// lineID is the id a new line goes by: the one of a message with the same
// words that the agent refused after its sender had gone, so that it is
// offered again and not a second time beside the first, else its own.
func lineID(ctx context.Context, client crewhost.Client, text string) string {
	if s, err := client.State(ctx); err == nil {
		sum := crewhost.Sum(text)
		for _, m := range s.RefusedMessages {
			if m.Sum == sum {
				return m.ID
			}
		}
	}
	return crewhost.NewID()
}

// conversation names the conversation a direct crew's agent is in
// (crewhost.Launch.Conversation): a resume goes on with it, a fresh session
// is another. The harness's session id is not used, since some name it only
// after the first message.
func conversation(startedAt string, session int) string {
	return fmt.Sprintf("%s session %d", startedAt, session)
}

// sentSince reports whether sent.log has entry at or after offset from: an
// attempt that died between the log and its own end.
func sentSince(w *store.Workspace, project string, from int64, entry store.SentEntry) (bool, error) {
	entries, _, err := w.ReadSent(project, from)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.Source == entry.Source && e.Target == entry.Target && strings.Join(strings.Fields(e.Text), " ") == strings.Join(strings.Fields(entry.Text), " ") {
			return true, nil
		}
	}
	return false, nil
}
