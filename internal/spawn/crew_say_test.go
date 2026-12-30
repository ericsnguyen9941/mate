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
	return filepath.Join(d.w.CrewsDir("shop"), "k3.send.json")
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
	noHerdr(t, d.rt, 0)

	if _, err := spawn.SayToCrew(context.Background(), d.w, "shop", "k3", spawn.CrewLine{Text: "stop", Prefix: "app: ", Source: store.SourceApp}); err != nil || d.told("app: stop") != 1 {
		t.Errorf("with a prefix: %v, told = %q", err, d.Told())
	}
	if _, err := d.say(context.Background(), "two\nlines"); err == nil {
		t.Error("two lines were taken")
	}
}

func TestSayAgainAfterALostAnswerIsGivenAndLoggedOnce(t *testing.T) {
	d := newDirectCrews(t)
	d.spawn(t)
	crewtest.Say(t, d.dir, "work on", crewhost.StatusWorking)
	d.Set(crewtest.Hold)
	// The host has the line and the caller does not hear so.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer cancel()
		client := crewhost.Dial(d.dir)
		for deadline := time.Now().Add(crewtest.Patience); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if s, err := client.State(context.Background()); err == nil && s.Unsent > 0 {
				return
			}
		}
	}()
	if _, err := d.say(ctx, "once"); err == nil || !strings.Contains(err.Error(), "send the same line again") {
		t.Fatalf("err = %v", err)
	}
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

func TestSayToADirectCrewThatCannotHear(t *testing.T) {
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
	refused("mate crew relaunch shop k3")

	if _, err := spawn.HaltCrew(context.Background(), d.w, d.deps, "shop", "k3"); err != nil {
		t.Fatal(err)
	}
	refused("names no agent")
}
