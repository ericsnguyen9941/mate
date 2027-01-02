package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// The three commands a Mate runs at the moments it is tempted to keep its
// turn open end with a line telling it to end the turn, in every mode
// (docs/mvp.md tasks 31 and 57): a Mate inside a turn locks the captain out
// whether or not a digest is coming.

const (
	wantTurnSpawnLine = "turn: end it now; when k3 speaks it reaches the captain's box, and you as a digest. Do not poll."
	wantTurnStateLine = "turn: do not poll; end it and a digest will wake you when a crew needs you."
	wantTurnSendLine  = "turn: end it now; a digest will tell you when k3 hands back."
)

func lastLine(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	return lines[len(lines)-1]
}

func setAuto(t *testing.T, w *store.Workspace, on bool) {
	t.Helper()
	if err := w.SetMode("shop", on); err != nil {
		t.Fatalf("SetAuto(%v): %v", on, err)
	}
}

func TestCrewSpawnEndsWithTheTurnLineInEveryMode(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	res := spawn.CrewResult{Project: "shop", Crew: "k3", Agent: "crew-k3", PID: "4242", Harness: "claude",
		BriefPath: w.CrewBrief("shop", "k3"), StatusPath: w.CrewStatus("shop", "k3")}
	for _, auto := range []bool{false, true} {
		setAuto(t, w, auto)
		var stdout, stderr bytes.Buffer
		writeCrewSpawnReport(&stdout, &stderr, w, res)
		out := stdout.String()
		if !strings.HasPrefix(out, "spawned shop/k3: ") {
			t.Fatalf("auto=%v: spawn output does not start with the spawned line:\n%s", auto, out)
		}
		if got := lastLine(out); got != wantTurnSpawnLine {
			t.Fatalf("auto=%v: last line = %q, want %q", auto, got, wantTurnSpawnLine)
		}
		if n := strings.Count(out, "\n"); n != 4 {
			t.Fatalf("auto=%v: spawn printed %d lines, want the three lines plus one:\n%s", auto, n, out)
		}
	}
}

func TestStateEndsWithTheTurnLineInEveryMode(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	recordCrew(t, w, "shop", "k3", nil)
	result, err := stateOfCrew(context.Background(), w, spawn.Deps{}, "shop", "k3")
	if err != nil {
		t.Fatalf("stateOfCrew: %v", err)
	}
	for _, auto := range []bool{false, true} {
		setAuto(t, w, auto)
		var out bytes.Buffer
		writeStateReport(&out, w, "shop", "k3", result)
		if got, want := out.String(), result.Line()+"\n"+wantTurnStateLine+"\n"; got != want {
			t.Fatalf("auto=%v: state printed %q, want the state line then %q", auto, got, wantTurnStateLine)
		}
	}
}

func TestMateSendEndsWithTheTurnLineInEveryMode(t *testing.T) {
	t.Parallel()
	w := liveCrewWorkspace(t, "shop")
	recordCrew(t, w, "shop", "k3", nil)
	if err := os.WriteFile(w.CrewBrief("shop", "k3"), []byte(brieftest.Ship("do the thing")), 0o644); err != nil {
		t.Fatal(err)
	}
	said := spawn.CrewSaid{Agent: "crew-k3", Delivery: crewhost.Took}
	trace := sendSummaryLine(said) + "\n"
	// k3 has its brief, so the Mate's send also carries the correction
	// nudge (nudge.go); the turn line stays last.
	mateTrace := trace + sendCorrectionNudge + "\n"
	for _, auto := range []bool{false, true} {
		setAuto(t, w, auto)
		var out bytes.Buffer
		writeSendReport(&out, w, "shop", "k3", store.SourceMate, said)
		if got, want := out.String(), mateTrace+wantTurnSendLine+"\n"; got != want {
			t.Fatalf("auto=%v: send printed %q, want the trace then %q", auto, got, wantTurnSendLine)
		}
	}

	// The captain sending from a shell is not the Mate answering a Crew.
	var captain bytes.Buffer
	writeSendReport(&captain, w, "shop", "k3", store.SourceUser, said)
	if got := captain.String(); got != trace {
		t.Fatalf("captain's send: printed %q, want the trace alone %q", got, trace)
	}
}
