package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/brief"
	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

func TestBriefRevisionTellsTheCrewToRereadTheTask(t *testing.T) {
	t.Parallel()
	w, deps, hosts, _ := directCrew(t)
	for _, captainWords := range []string{"", "Only show reachable states."} {
		before, _ := os.ReadFile(w.CrewBrief("shop", "k3"))
		task, _ := brief.ExtractTask(string(before))
		added := "- Only reachable states" + strings.Repeat("!", len(captainWords)) + "."
		revision := strings.Replace(task, "## Build\n", "## Build\n"+added+"\n", 1)
		heard := len(hosts.Told())
		got, err := briefUpdate(context.Background(), w, deps, "shop", "k3", captainWords, revision, store.SourceMate, time.Now(), false)
		if err != nil || !got.Revised || got.Appended != (captainWords != "") || got.Said.Delivery != crewhost.Took {
			t.Fatalf("result = %+v, %v", got, err)
		}
		if told := hosts.Told()[heard:]; !slices.Equal(told, []string{got.Line}) {
			t.Fatalf("told = %q, want %q alone", told, got.Line)
		}
		data, _ := os.ReadFile(w.CrewBrief("shop", "k3"))
		if !strings.Contains(string(data), added) {
			t.Fatalf("the revision was not saved:\n%s", data)
		}
		beforeWords, _ := brief.SectionText(string(before), brief.CaptainsWords)
		afterWords, _ := brief.SectionText(string(data), brief.CaptainsWords)
		if captainWords == "" && beforeWords != afterWords {
			t.Fatal("Mate decision changed captain words")
		}
		if !strings.Contains(afterWords, captainWords) {
			t.Fatalf("the captain's answer was not saved: %q", afterWords)
		}
		if !strings.Contains(got.Line, "whole # Task") || len(brief.CheckFile(string(data), brief.Ship)) != 0 {
			t.Fatalf("bad revised brief or notification: %s\n%s", got.Line, data)
		}
	}

	// One that handed back reads the revised contract in a fresh session.
	if err := w.AppendStatus("shop", "k3", "wait-mate: ready"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(w.CrewBrief("shop", "k3"))
	task, _ := brief.ExtractTask(string(data))
	revision := strings.Replace(task, "## Build\n", "## Build\n- Keep retry manual.\n", 1)
	got, err := briefUpdate(context.Background(), w, deps, "shop", "k3", "", revision, store.SourceMate, time.Now(), false)
	if err != nil || got.Fresh == nil {
		t.Fatalf("fresh revision: %+v, %v", got, err)
	}
	input, err := os.ReadFile(got.Fresh.InputPath)
	if err != nil || !strings.Contains(string(input), "- Keep retry manual.") || !strings.Contains(string(input), got.Line) {
		t.Fatalf("fresh session did not receive the revision: %s, %v", input, err)
	}
}

// A revision is checked before the brief changes, and the brief is changed
// before anybody is told: a crew that cannot be told after all leaves the
// change saved, and the exact line to send by hand.
func TestBriefRevisionRefusalAndRecovery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"stopped", "malformed", "stale", "unheard"} {
		t.Run(mode, func(t *testing.T) {
			w := liveCrewWorkspace(t, "shop")
			holdCrew(t, w)
			before := []byte(brief.RoleHeading + "\nWorker identity.\n" + brief.TaskHeading + "\n" + brieftest.Ship("do the thing") + "\n# Setup\nKeep isolation.\n")
			if err := os.WriteFile(w.CrewBrief("shop", "k3"), before, 0o644); err != nil {
				t.Fatal(err)
			}
			revision, _ := brief.ExtractTask(string(before))
			switch mode {
			case "stopped":
				recordCrew(t, w, "shop", "k3", map[string]string{spawn.MetaAgent: ""})
			case "malformed":
				revision = "## Build\nDo more."
			case "stale":
				revision = strings.Replace(revision, "do the thing", "changed captain words", 1)
			}
			got, err := briefUpdate(context.Background(), w, spawn.Deps{}, "shop", "k3", "Keep retry manual.", revision, store.SourceMate, time.Now(), false)
			if err == nil {
				t.Fatal("expected refusal")
			}
			after, _ := os.ReadFile(w.CrewBrief("shop", "k3"))
			if mode != "unheard" {
				if got.Appended || got.Revised || !bytes.Equal(before, after) {
					t.Fatal("failed validation changed the brief")
				}
				return
			}
			if !got.Appended || !got.Revised || !strings.Contains(string(after), "Keep retry manual.") {
				t.Fatalf("send refusal lost the saved change: %+v, %v", got, err)
			}
			var out, errw bytes.Buffer
			reportBriefUpdate(&out, &errw, "shop", "k3", store.SourceMate, got, err)
			if want := fmt.Sprintf("the update is in the brief but the crew was not told; once it is free, run: mate send shop k3 %q\n", got.Line); errw.String() != want || !strings.Contains(got.Line, got.BriefPath) {
				t.Fatalf("stderr = %q, want %q", errw.String(), want)
			}
			if entries, _, err := w.ReadSent("shop", 0); err != nil || len(entries) != 0 {
				t.Fatalf("sent.log = %+v, %v; want nothing the crew did not hear", entries, err)
			}
		})
	}
}

func TestBriefRevisionCLIRejectsEmptyFile(t *testing.T) {
	t.Parallel()
	file := writeTemp(t, "\n")
	for _, args := range [][]string{
		{"brief", "revise", "shop", "k3", file},
		{"brief", "append", "shop", "k3", "--revision", file},
	} {
		var out, errw bytes.Buffer
		err := cmdBrief(args[1:], strings.NewReader("new words"), &out, &errw)
		if err == nil || !strings.Contains(err.Error(), "file is empty") {
			t.Fatalf("%v: %v", args, err)
		}
	}
}
