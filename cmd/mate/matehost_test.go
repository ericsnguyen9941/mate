package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// `mate mate-agent repl` is a subcommand of `mate mate-agent`, with a project.
func TestMateREPLWantsAProject(t *testing.T) {
	t.Parallel()
	var out, errw bytes.Buffer
	err := testCLI().run([]string{"mate-agent", "repl"}, &out, &errw)
	var usage *usageError
	if !errors.As(err, &usage) || !strings.Contains(err.Error(), "mate mate-agent repl: want exactly 1 argument") {
		t.Fatalf("mate mate-agent repl with no project: %v", err)
	}
	if !strings.Contains(errw.String(), "usage: mate mate-agent repl <project>") {
		t.Fatalf("usage = %q", errw.String())
	}
	err = testCLI().run([]string{"mate-agent"}, &out, &errw)
	if err == nil || !strings.Contains(err.Error(), "host|repl") {
		t.Fatalf("mate mate-agent alone: %v", err)
	}
}
