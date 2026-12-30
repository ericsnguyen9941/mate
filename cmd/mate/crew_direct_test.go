package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/spawn"
)

func TestReportsOfADirectCrewNameItsHostAndNoPane(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	writeCrewSpawnReport(&out, &errw, nil, spawn.CrewResult{Project: "shop", Crew: "k3", Agent: "crew-k3", PID: "4242", Harness: "claude",
		Omitted: []string{"--x: it needs a terminal"}, DeliveryWarning: "not taken", PaneTail: "tail"})
	if got := out.String(); !strings.Contains(got, "spawned shop/k3: agent crew-k3 with no terminal, host pid 4242 (") || strings.Contains(got, "pane") {
		t.Errorf("stdout = %q", got)
	}
	if got := errw.String(); !strings.Contains(got, "without --x: it needs a terminal\n") || strings.Contains(got, "pane") {
		t.Errorf("stderr = %q", got)
	}
	out.Reset()
	writeCrewRelaunchReport(&out, spawn.RelaunchResult{Project: "shop", Crew: "k3", Agent: "crew-k3", PID: "4243", Harness: "claude"})
	if got := out.String(); !strings.Contains(got, "relaunched shop/k3: agent crew-k3 with no terminal, host pid 4243 (") {
		t.Errorf("relaunch = %q", got)
	}
}

func TestSpawnReportSaysWhyADirectProjectGotAPane(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	writeCrewSpawnReport(&out, &errw, nil, spawn.CrewResult{Project: "shop", Crew: "k3", Agent: "crew-k3", Pane: "p1", Harness: "pi",
		RunnerNote: "runs in a Herdr pane: no channel"})
	if !strings.Contains(out.String(), "in pane p1") || !strings.Contains(errw.String(), "note: the crew runs in a Herdr pane: no channel\n") {
		t.Errorf("stdout = %q, stderr = %q", out.String(), errw.String())
	}
}
