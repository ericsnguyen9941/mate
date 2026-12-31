package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/memory"
	"github.com/nguyenngocanh94/mate/internal/spawn"
)

// `mate mate-agent stop` stows first only for the captain, and only into an
// empty composer (docs/mvp.md task 37, B7).
func TestMateStopStowsOnlyForTheCaptain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		caller string
		noStow bool
		state  matehost.State
		want   string
		sent   int
	}{
		{"captain, empty composer", spawn.CallerUser, false, matehost.State{}, "; stowed\n", 1},
		{"captain, unsent text", spawn.CallerUser, false, matehost.State{Draft: "half typed"}, "; not stowed: the composer holds unsent text\n", 0},
		{"captain, --no-stow", spawn.CallerUser, true, matehost.State{}, "; not stowed: --no-stow\n", 0},
		{"the Mate itself", spawn.CallerMate, false, matehost.State{}, "; not stowed: the Mate stopped itself\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBoxFixture(t)
			host := f.host()
			host.Set(tc.state)
			var out, errw bytes.Buffer
			if err := mateStop(context.Background(), f.ws, f.deps, "shop", tc.caller, tc.noStow, &out, &errw); err != nil {
				t.Fatalf("mateStop: %v (%s)", err, errw.String())
			}
			if !strings.HasPrefix(out.String(), "shop: stopped (agent ") || !strings.HasSuffix(out.String(), tc.want) {
				t.Fatalf("stdout = %q, want it to end %q", out.String(), tc.want)
			}
			lines := host.Lines()
			if len(lines) != tc.sent {
				t.Fatalf("delivered %q, want %d line(s)", lines, tc.sent)
			}
			if tc.sent == 1 && !strings.HasSuffix(lines[0], memory.StowLine) {
				t.Fatalf("delivered %q, want the stow line", lines[0])
			}
			if status, err := spawn.MateStatus(context.Background(), f.ws, f.deps, "shop"); err != nil || status.State == spawn.StateRunning {
				t.Fatalf("after mate stop: %+v, %v", status, err)
			}
		})
	}
}
