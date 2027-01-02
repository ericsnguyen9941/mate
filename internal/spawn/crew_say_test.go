package spawn_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

func (d *directCrews) say(ctx context.Context, text string) (spawn.CrewSaid, error) {
	return spawn.SayToCrew(ctx, d.w, "shop", "k3", spawn.CrewLine{Text: text, Source: store.SourceMate})
}

// sent are the lines sent.log has for the crew.
func (d *directCrews) sent(t *testing.T) []string {
	t.Helper()
	entries, _, err := d.w.ReadSent("shop", 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.Target == store.CrewTarget("k3") && e.Source == store.SourceMate {
			out = append(out, e.Text)
		}
	}
	return out
}

func (d *directCrews) attemptPath() string {
	return filepath.Join(d.w.CrewsDir("shop"), "k3.say.json")
}

func (d *directCrews) noAttempt(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(d.attemptPath()); !os.IsNotExist(err) {
		t.Errorf("an attempt is left: %v", err)
	}
}

func (d *directCrews) told(text string) int {
	n := 0
	for _, got := range d.Told() {
		if got == text {
			n++
		}
	}
	return n
}

func TestSayToADirectCrew(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	crewtest.AwaitStatus(t, d.dir, crewhost.StatusIdle)
	said, err := d.say(context.Background(), "work on")
	if err != nil || said.Delivery != crewhost.Took || said.Agent != "crew-k3" || said.How() != "the agent has it" {
		t.Fatalf("idle: %+v, %v", said, err)
	}
	crewtest.AwaitStatus(t, d.dir, crewhost.StatusWorking)
	if said, err = d.say(context.Background(), "and this"); err != nil || said.Delivery != crewhost.Took {
		t.Fatalf("busy: %+v, %v", said, err)
	}
	d.Set(crewtest.Hold)
	if said, err = d.say(context.Background(), "later"); err != nil || said.Delivery != crewhost.Kept || !strings.Contains(said.How(), "at its next step") {
		t.Fatalf("held: %+v, %v", said, err)
	}
	if want := []string{"work on", "and this", "later"}; !slices.Equal(d.sent(t), want) {
		t.Errorf("sent.log has %q, want %q", d.sent(t), want)
	}
	if d.told("work on") != 1 || d.told("and this") != 1 || d.told("later") != 0 {
		t.Errorf("told = %q", d.Told())
	}
	d.noAttempt(t)
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	crewtest.Eventually(t, "the next agent has the line", func() bool { return d.told("later") == 1 })

	if _, err := spawn.SayToCrew(context.Background(), d.w, "shop", "k3", spawn.CrewLine{Text: "stop", Prefix: "app: ", Source: store.SourceApp}); err != nil || d.told("app: stop") != 1 {
		t.Errorf("with a prefix: %v, told = %q", err, d.Told())
	}
	if _, err := d.say(context.Background(), "two\nlines"); err == nil {
		t.Error("two lines were taken")
	}
	// The captain's may have more, and the stand-in writes each on one line.
	if _, err := spawn.SayToCrew(context.Background(), d.w, "shop", "k3", spawn.CrewLine{Text: "two\nlines", Source: store.SourceUser}); err != nil || d.told(`two\nlines`) != 1 {
		t.Errorf("two lines of the captain's: %v, told = %q", err, d.Told())
	}
}

// lose says text to a crew that keeps it (crewtest.Hold), and loses the
// answer.
func (d *directCrews) lose(t *testing.T, text string) {
	t.Helper()
	before := d.state(t).Unsent
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer cancel()
		client := crewhost.Dial(d.dir)
		for deadline := time.Now().Add(crewtest.Patience); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if s, err := client.State(context.Background()); err == nil && s.Unsent > before {
				return
			}
		}
	}()
	if _, err := d.say(ctx, text); err == nil || !strings.Contains(err.Error(), "send the same line again") {
		t.Fatalf("err = %v", err)
	}
}

func TestSayAgainAfterALostAnswerIsGivenAndLoggedOnce(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	crewtest.Say(t, d.dir, "work on", crewhost.StatusWorking)
	d.Set(crewtest.Hold)
	d.lose(t, "once")
	if got := d.sent(t); len(got) != 0 {
		t.Fatalf("sent.log has %q of a line nobody knows was given", got)
	}
	attempt, err := os.ReadFile(d.attemptPath())
	if err != nil {
		t.Fatal(err)
	}
	// Its agent dies and is resumed before anybody tries again.
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	said, err := d.say(context.Background(), "once")
	if err != nil || !said.Again || said.Delivery != crewhost.Took {
		t.Fatalf("again: %+v, %v", said, err)
	}
	d.noAttempt(t)
	// The same when the caller died with the line already in sent.log.
	if err := os.WriteFile(d.attemptPath(), attempt, 0o600); err != nil {
		t.Fatal(err)
	}
	if said, err = d.say(context.Background(), "once"); err != nil || !said.Again {
		t.Fatalf("a third time: %+v, %v", said, err)
	}
	if d.told("once") != 1 || !slices.Equal(d.sent(t), []string{"once"}) {
		t.Errorf("told = %q, sent.log = %q", d.Told(), d.sent(t))
	}
	// Said on purpose, it is a line of its own.
	if said, err = d.say(context.Background(), "once"); err != nil || said.Again || d.told("once") != 2 || len(d.sent(t)) != 2 {
		t.Errorf("on purpose: %+v, %v; told = %q", said, err, d.Told())
	}
}

// Between a lost answer and the retry the error asks for, the crew may have
// lost its host and its conversation, and others may have spoken to it.
func TestARetryIsKnownWhateverHappenedSince(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	crewtest.Say(t, d.dir, "work on", crewhost.StatusWorking)
	d.Set(crewtest.Hold)
	d.lose(t, "add the index")
	if _, err := spawn.SayToCrew(context.Background(), d.w, "shop", "k3", spawn.CrewLine{Text: "captain here", Prefix: "app: ", Source: store.SourceApp}); err != nil {
		t.Fatal(err)
	}
	if said, err := d.say(context.Background(), "add the index"); err != nil || !said.Again || said.Delivery != crewhost.Kept {
		t.Fatalf("another line later: %+v, %v", said, err)
	}
	d.lose(t, "and the footer")
	d.relaunch(t, spawn.RelaunchOptions{})
	crewtest.Eventually(t, "the next session has both", func() bool { return d.told("add the index") == 1 && d.told("and the footer") == 1 })
	if said, err := d.say(context.Background(), "and the footer"); err != nil || !said.Again || said.Delivery != crewhost.Took {
		t.Fatalf("a session later: %+v, %v", said, err)
	}
	d.noAttempt(t)
	if d.told("add the index") != 1 || d.told("and the footer") != 1 || !slices.Equal(d.sent(t), []string{"add the index", "and the footer"}) {
		t.Errorf("told = %q, sent.log = %q", d.Told(), d.sent(t))
	}
}

// What an agent took and then forgot with its conversation, the next one is
// told.
func TestARetryIsGivenToAConversationThatLacksTheLine(t *testing.T) {
	t.Parallel()
	for name, next := range map[string]func(*testing.T, *directCrews){
		"fresh": func(t *testing.T, d *directCrews) { d.relaunch(t, spawn.RelaunchOptions{}) },
		"not found": func(t *testing.T, d *directCrews) {
			d.Set(crewtest.NoResume)
			d.relaunch(t, spawn.RelaunchOptions{Resume: true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDirectCrews(t)
			d.spawn(t)
			crewtest.Say(t, d.dir, "work on", crewhost.StatusWorking)
			d.Set(crewtest.Hold)
			d.lose(t, "add the index")
			d.relaunch(t, spawn.RelaunchOptions{Resume: true})
			crewtest.Eventually(t, "the session has it", func() bool { return d.told("add the index") == 1 })
			next(t, d)
			if said, err := d.say(context.Background(), "add the index"); err != nil || said.Again || d.told("add the index") != 2 {
				t.Fatalf("%+v, %v; told = %q", said, err, d.Told())
			}
			d.noAttempt(t)
		})
	}
}

func TestTheSameWordsLongAfterALostAnswerAreMeant(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	crewtest.Say(t, d.dir, "work on", crewhost.StatusWorking)
	d.Set(crewtest.Hold)
	d.lose(t, "continue")
	if err := d.w.WithCrewSay("shop", "k3", func(open []store.CrewSayAttempt, save func([]store.CrewSayAttempt) error) error {
		open[0].At = time.Now().Add(-11 * time.Minute)
		return save(open)
	}); err != nil {
		t.Fatal(err)
	}
	// Kept is kept, however long ago.
	said, err := d.say(context.Background(), "continue")
	if err != nil || !said.Again || said.Delivery != crewhost.Kept {
		t.Fatalf("while it is kept: %+v, %v", said, err)
	}
	d.lose(t, "go on")
	d.relaunch(t, spawn.RelaunchOptions{Resume: true})
	crewtest.Eventually(t, "the agent has it", func() bool { return d.told("go on") == 1 })
	if err := d.w.WithCrewSay("shop", "k3", func(open []store.CrewSayAttempt, save func([]store.CrewSayAttempt) error) error {
		open[0].At = time.Now().Add(-11 * time.Minute)
		return save(open)
	}); err != nil {
		t.Fatal(err)
	}
	if said, err = d.say(context.Background(), "go on"); err != nil || said.Again || d.told("go on") != 2 {
		t.Fatalf("%+v, %v; told = %q", said, err, d.Told())
	}
	d.noAttempt(t)
}

func TestSayToADirectCrewThatCannotHear(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	refused := func(want string) {
		t.Helper()
		if _, err := d.say(context.Background(), "hello"); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if got := d.sent(t); len(got) != 0 {
			t.Fatalf("sent.log has %q", got)
		}
		d.noAttempt(t)
	}

	// Stopping: the agent is given time to exit.
	d.Set(crewtest.Stay)
	client := crewhost.Dial(d.dir)
	if _, err := client.Say(context.Background(), crewhost.NewID(), "x", 0); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() {
		_, err := client.Stop(context.Background(), crewtest.Patience)
		stopped <- err
	}()
	crewtest.Eventually(t, "the host is stopping", func() bool {
		_, err := client.Say(context.Background(), crewhost.NewID(), "x", 0)
		return crewhost.Refused(err)
	})
	refused("the agent is stopping")
	d.Unset(crewtest.Stay)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}

	crewtest.Eventually(t, "the host is gone", func() bool { return !d.alive(t) })
	refused("a running core starts it again within seconds, on the same session: send the line then")

	if _, err := spawn.HaltCrew(context.Background(), d.w, d.deps, "shop", "k3"); err != nil {
		t.Fatal(err)
	}
	refused("names no agent")
}
