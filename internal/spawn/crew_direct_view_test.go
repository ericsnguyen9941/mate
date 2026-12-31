package spawn_test

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

func TestCrewHostHealth(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		state crewhost.State
		want  string
	}{
		{crewhost.State{Status: crewhost.StatusStarting}, "unrecognised (the agent is starting)"},
		{crewhost.State{Status: crewhost.StatusWorking, LastLineAt: now.Add(-10 * time.Second)}, "busy (a turn runs)"},
		{crewhost.State{Status: crewhost.StatusWorking, Step: "Bash go test\n./...", LastLineAt: now.Add(-7*time.Minute - 9*time.Second)},
			"busy (Bash go test ./...; it wrote nothing for 7m0s)"},
		{crewhost.State{Status: crewhost.StatusBackground, Background: 2, LastLineAt: now}, "busy (2 background task(s) running)"},
		{crewhost.State{Status: crewhost.StatusIdle, LastLineAt: now.Add(-time.Hour)}, "idle (its last turn ended)"},
		{crewhost.State{Status: crewhost.StatusIdle, Failed: "interrupted"}, "idle (its last turn failed: interrupted)"},
		{crewhost.State{Status: crewhost.StatusNeeds, Need: harness.NeedQuota, NeedText: "You have hit your limit"}, "needs (quota: You have hit your limit)"},
		{crewhost.State{Status: crewhost.StatusNeeds, Need: harness.NeedSignIn}, "needs (sign-in)"},
	} {
		if got := spawn.CrewHostHealth(tt.state, now); got.String() != tt.want || got.Source != "host" {
			t.Errorf("%+v: %q via %q, want %q", tt.state, got, got.Source, tt.want)
		}
	}
}

// refusingHost answers for the crew's host: its agent refused a message
// after the sender was told that it was kept.
type refusingHost struct {
	mu   sync.Mutex
	said []string
}

func serveRefusingHost(t *testing.T, crewDir string, refused crewhost.RefusedMessage) *refusingHost {
	t.Helper()
	if err := os.MkdirAll(crewDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", crewhost.SocketPath(crewDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	h := &refusingHost{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var req struct{ Op, ID string }
			_ = json.NewDecoder(conn).Decode(&req)
			answer := map[string]any{"ok": true}
			switch req.Op {
			case "state":
				answer["state"] = crewhost.State{Version: crewhost.ProtocolVersion, PID: os.Getpid(), Status: crewhost.StatusIdle,
					SessionID: "s1", Briefed: true, Unsent: 2, RefusedMessages: []crewhost.RefusedMessage{refused}}
			case "say":
				h.mu.Lock()
				h.said = append(h.said, req.ID)
				h.mu.Unlock()
				answer["delivery"] = crewhost.Took
			}
			_ = json.NewEncoder(conn).Encode(answer)
			conn.Close()
		}
	}()
	return h
}

func TestALineTheAgentRefusedIsOfferedAgainUnderItsOwnID(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	id := crewhost.NewID()
	// The state cuts a long message short.
	refused := "use blue" + strings.Repeat(" and more blue", 40)
	host := serveRefusingHost(t, d.dir, crewhost.RefusedMessage{ID: id, Text: "use blue", Sum: crewhost.Sum(refused), Why: "not signed\nin"})
	if err := d.w.WriteCrewMeta("shop", "k3", map[string]string{
		"runner": "direct", spawn.MetaAgent: "crew-k3", "pid": strconv.Itoa(os.Getpid()), spawn.MetaHarness: "claude", spawn.MetaSessions: "1",
	}); err != nil {
		t.Fatal(err)
	}
	text, running, err := spawn.PeekDirectCrew(context.Background(), d.w, "shop", "k3", 40)
	if err != nil || !running {
		t.Fatalf("peek = %v, %v", running, err)
	}
	for _, want := range []string{"now: idle", `refused by the agent: "use blue" (not signed in)`, "1 message(s) wait for the agent"} {
		if !strings.Contains(text, want) {
			t.Errorf("peek lacks %q:\n%s", want, text)
		}
	}
	for _, text := range []string{refused, "use blue"} {
		if _, err := spawn.SayToCrew(context.Background(), d.w, "shop", "k3", spawn.CrewLine{Text: text, Source: store.SourceMate}); err != nil {
			t.Fatal(err)
		}
	}
	if len(host.said) != 2 || host.said[0] != id || host.said[1] == id {
		t.Errorf("said under %q; the refused one is %s", host.said, id)
	}
}

func TestPeekDirectCrewOutlivesItsHost(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.spawn(t)
	peek := func() (string, bool) {
		t.Helper()
		text, running, err := spawn.PeekDirectCrew(context.Background(), d.w, "shop", "k3", 40)
		if err != nil {
			t.Fatal(err)
		}
		return text, running
	}
	if text, running := peek(); !running || !strings.Contains(text, "> Read and follow the brief") || !strings.Contains(text, "now: ") {
		t.Errorf("alive = %v:\n%s", running, text)
	}
	d.Kill(d.dir)
	if text, running := peek(); running || !strings.Contains(text, "> Read and follow the brief") || strings.Contains(text, "now: ") {
		t.Errorf("alive = %v:\n%s", running, text)
	}
}

// The log of a crew's directory goes on when its id is used again, and a look
// shows the crew that has the id now.
func TestPeekDirectCrewShowsNothingOfAnEarlierCrewOfTheID(t *testing.T) {
	t.Parallel()
	d := newDirectCrews(t)
	d.deps.Now = time.Now // as the hosts' logs
	d.spawn(t)
	crewtest.Say(t, d.dir, "the first crew hears this", crewhost.StatusIdle)
	if _, err := spawn.StopCrew(context.Background(), d.w, d.deps, "shop", "k3", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // started_at is kept to the second
	d.spawn(t)
	text, running, err := spawn.PeekDirectCrew(context.Background(), d.w, "shop", "k3", 40)
	if err != nil || !running || strings.Contains(text, "first crew") || !strings.Contains(text, "brief.md") {
		t.Errorf("running = %v, %v:\n%s", running, err, text)
	}
}
