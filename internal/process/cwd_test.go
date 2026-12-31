package process

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestWorkingDirsReadsLsof(t *testing.T) {
	run := &FakeRunner{Default: Result{Stdout: []byte("p12\ncclaude\nfcwd\nn/w/.mate/projects/shop/mate\np34\nczsh\nfcwd\nn/w dir\n")}}
	got, err := WorkingDirs(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	want := []InDir{{PID: 12, Name: "claude", Dir: "/w/.mate/projects/shop/mate"}, {PID: 34, Name: "zsh", Dir: "/w dir"}}
	if !slices.Equal(got, want) {
		t.Fatalf("processes = %+v, want %+v", got, want)
	}
	if got[0].Interactive() || !got[1].Interactive() {
		t.Fatal("an agent is not a program a person has open in any directory; a shell is")
	}
	if len(run.Calls) != 1 || run.Calls[0].Name != "lsof" {
		t.Fatalf("ran %+v, want lsof once", run.Calls)
	}
}

func TestWorkingDirsSaysWhenLsofCannotRun(t *testing.T) {
	missing := errors.New("lsof: not found")
	run := &FakeRunner{Handler: func(context.Context, Spec) (Result, error) { return Result{}, missing }}
	if got, err := WorkingDirs(context.Background(), run); !errors.Is(err, missing) || got != nil {
		t.Fatalf("processes = %v, %v; want the error", got, err)
	}
}
