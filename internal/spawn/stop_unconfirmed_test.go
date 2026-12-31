package spawn_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/runtime/herdr"
	"github.com/nguyenngocanh94/mate/internal/spawn"
)

// These tests pin what StopResult.Confirmed means for a Crew in a pane: the
// agent was proved absent by `agent get` and the session inventory. A stop
// that only inferred absence because Herdr's session list did not report the
// session running must not say Confirmed.

func TestStopCrewConfirmsAStoppedAgent(t *testing.T) {
	for _, tc := range []struct {
		name string
		// gone removes the agent before the stop, so the stop finds the
		// record stale while the session is still running.
		gone bool
	}{
		{name: "live agent stopped"},
		{name: "agent already gone from a running session", gone: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := crewWorkspace(t, "shop")
			rt := runtime.NewFake()
			deps := fakeDeps(t, rt)
			deliveredCrew(t, w, deps, claude.KindClaude)
			if tc.gone {
				handle, _, err := spawn.CrewHandle(context.Background(), w, deps, "shop", "k3")
				if err != nil {
					t.Fatalf("CrewHandle: %v", err)
				}
				if err := rt.StopAgent(context.Background(), handle, runtime.StopForce); err != nil {
					t.Fatalf("StopAgent: %v", err)
				}
			}
			res, err := spawn.StopCrew(context.Background(), w, deps, "shop", "k3", false)
			if err != nil {
				t.Fatalf("StopCrew: %v", err)
			}
			if !res.Confirmed || res.AlreadyGone != tc.gone {
				t.Fatalf("confirmed=%v alreadyGone=%v, want confirmed=true alreadyGone=%v", res.Confirmed, res.AlreadyGone, tc.gone)
			}
		})
	}
}

// The fake's SessionNotRunning leaves the agent in place: `agent get` would
// still find it, and StopCrew never asks.
func TestStopCrewDoesNotConfirmWhenTheSessionIsNotRunning(t *testing.T) {
	w := crewWorkspace(t, "shop")
	rt := runtime.NewFake()
	deps := fakeDeps(t, rt)
	deliveredCrew(t, w, deps, claude.KindClaude)
	handle, _, err := spawn.CrewHandle(context.Background(), w, deps, "shop", "k3")
	if err != nil {
		t.Fatalf("CrewHandle: %v", err)
	}
	rt.SessionNotRunning = true
	rt.Calls = nil

	res, err := spawn.StopCrew(context.Background(), w, deps, "shop", "k3", false)
	if err != nil {
		t.Fatalf("StopCrew: %v", err)
	}
	if res.Confirmed || !res.AlreadyGone {
		t.Fatalf("confirmed=%v alreadyGone=%v, want an unconfirmed already-gone stop", res.Confirmed, res.AlreadyGone)
	}
	if !slices.Equal(rt.Calls, []string{"LookupSession"}) {
		t.Fatalf("calls = %v, want LookupSession alone", rt.Calls)
	}
	if _, err := rt.InspectAgent(context.Background(), handle); err != nil {
		t.Fatalf("the scenario needs `agent get` to still find the agent: %v", err)
	}
}

// The same answers through the real Herdr adapter, with `herdr` itself
// scripted: the session missing from `session list`, listed but not running,
// and `session list` failing. Any other command would mean StopCrew asked
// about the agent, which nothing can answer on these branches.
func TestStopCrewThroughHerdrWhenTheSessionIsNotRunning(t *testing.T) {
	errUnreachable := errors.New("herdr: connection refused")
	for _, tc := range []struct {
		name    string
		list    func(session string) ([]byte, error)
		wantErr bool
	}{
		{name: "session missing", list: func(string) ([]byte, error) { return []byte(`{"sessions":[]}`), nil }},
		{name: "session listed not running", list: func(s string) ([]byte, error) {
			return []byte(`{"sessions":[{"default":false,"name":"` + s + `","running":false,"socket_path":""}]}`), nil
		}},
		{name: "herdr unreachable", list: func(string) ([]byte, error) { return nil, errUnreachable }, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := crewWorkspace(t, "shop")
			fake := runtime.NewFake()
			deps := fakeDeps(t, fake)
			started := deliveredCrew(t, w, deps, claude.KindClaude)
			runner := &process.FakeRunner{Handler: func(_ context.Context, spec process.Spec) (process.Result, error) {
				if strings.HasPrefix(strings.Join(spec.Args, " "), "session list --json") {
					out, err := tc.list(w.Session())
					return process.Result{Stdout: out}, err
				}
				t.Errorf("StopCrew ran %v; nothing beyond `session list` can answer here", spec.Args)
				return process.Result{}, errors.New("unexpected herdr command")
			}}
			deps.Runtime = herdr.NewHerdr(runner)

			res, err := spawn.StopCrew(context.Background(), w, deps, "shop", "k3", false)
			if tc.wantErr {
				if !errors.Is(err, errUnreachable) {
					t.Fatalf("err = %v, want the session list failure", err)
				}
				if res.Confirmed {
					t.Fatal("a failed stop reported Confirmed")
				}
				assertCrewNotTornDown(t, w, fake, started)
				return
			}
			if err != nil {
				t.Fatalf("StopCrew: %v", err)
			}
			if res.Confirmed || !res.AlreadyGone {
				t.Fatalf("confirmed=%v alreadyGone=%v, want an unconfirmed already-gone stop", res.Confirmed, res.AlreadyGone)
			}
		})
	}
}
