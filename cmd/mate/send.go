package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/nguyenngocanh94/mate/internal/deliver"
	"github.com/nguyenngocanh94/mate/internal/node"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// cmdSend implements `mate send <project> <crew> "<one line>"`
// (docs/mvp.md task 13, section 4 "Mate -> Crew"): give one line to the host
// of a crew, which has it for the agent whatever the agent is doing. --queue
// is taken for the callers that pass it, and changes nothing.
func cmdSend(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, `usage: mate send <project> <crew> "<one line>" [--workspace <dir>] [--marker] [--queue] [--same-session] [--from user|mate]`)
	}
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	markerFlag := fs.Bool("marker", false, "prefix the app-sent sentinel "+strconv.Quote(deliver.Marker))
	queueFlag := fs.Bool("queue", false, "changes nothing: a line for a busy crew waits at its host either way")
	fromFlag := fs.String("from", "", "who is sending: user or mate (default: mate when MATE_AGENT_ROLE=mate, else user)")
	sameSession := fs.Bool("same-session", false, "give the line to the session of a crew that has handed back instead of opening a fresh one for it")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() != 3 {
		fs.Usage()
		return newUsageError("mate send: want exactly 3 arguments: <project> <crew> \"<one line>\"")
	}
	source, err := resolveSendSource(*fromFlag, os.Getenv)
	if err != nil {
		return &usageError{err}
	}
	w, err := resolveWorkspace(*workspaceFlag)
	if err != nil {
		return err
	}
	project, crew := fs.Arg(0), fs.Arg(1)
	nodeArgs := []string{"send", nodeSourceArg(source), fmt.Sprintf("--marker=%t", *markerFlag),
		fmt.Sprintf("--queue=%t", *queueFlag), fmt.Sprintf("--same-session=%t", *sameSession), "--", project, crew, fs.Arg(2)}
	if ran, err := tellOnNode(w, project, crew, source, fs.Arg(2), node.CLIRequest{Args: nodeArgs}, stdout, stderr); ran || err != nil {
		return err
	}
	if !*sameSession {
		meta, err := w.ReadCrewMeta(project, crew)
		if err != nil {
			return err
		}
		resting, verb, err := restingCrew(w, project, crew, meta)
		if err != nil {
			return err
		}
		if resting {
			// CON-73: a message to a crew that handed back is a fix
			// round, and it runs in a fresh session, never in the one
			// that has already read everything.
			res, err := freshSession(context.Background(), w, baseDeps(), project, crew, fs.Arg(2), source)
			if err != nil {
				return err
			}
			writeFreshSessionReport(stdout, project, crew, verb, source, res)
			return nil
		}
	}
	said, err := sendToCrew(context.Background(), w, project, crew, fs.Arg(2), source, *markerFlag)
	if err != nil {
		return err
	}
	writeSendReport(stdout, w, project, crew, source, said)
	return nil
}

// writeSendReport prints the send trace and, when the Mate sent it, the
// correction nudge (nudge.go) and the line telling it to end
// its turn (auto_turn.go), which stays last. A line the captain sends from a
// shell is not the Mate answering a Crew, so it gets the trace alone.
func writeSendReport(stdout io.Writer, w *store.Workspace, project, crew, source string, said spawn.CrewSaid) {
	fmt.Fprintln(stdout, sendSummaryLine(said))
	printSendCorrectionNudge(stdout, w, project, crew, source)
	if source == store.SourceMate {
		printTurnEnd(stdout, turnSendLine(crew))
	}
}

// resolveSendSource applies docs/mvp.md task 13's default: Source is mate
// when its own environment carries MATE_AGENT_ROLE=mate (a Mate's shell),
// user otherwise. An explicit --from (the console's own call) always
// wins over the environment.
func resolveSendSource(fromFlag string, getenv func(string) string) (string, error) {
	switch fromFlag {
	case "":
		if getenv("MATE_AGENT_ROLE") == "mate" {
			return store.SourceMate, nil
		}
		return store.SourceUser, nil
	case store.SourceUser, store.SourceMate:
		return fromFlag, nil
	default:
		return "", fmt.Errorf("mate send: --from must be %q or %q, got %q", store.SourceUser, store.SourceMate, fromFlag)
	}
}

// sendToCrew is send's core: one line for a crew through its host, recorded in
// sent.log for the box view (task 14) once the host has it. A refusal records
// nothing.
func sendToCrew(ctx context.Context, w *store.Workspace, project, crew, text, source string, marker bool) (spawn.CrewSaid, error) {
	line := spawn.CrewLine{Text: text, Source: source}
	if marker {
		line.Prefix = deliver.Marker
	}
	return spawn.TellCrew(ctx, w, project, crew, line)
}

// sendSummaryLine is the one line docs/mvp.md task 13 asks for: who has the
// line, and how.
func sendSummaryLine(said spawn.CrewSaid) string {
	return fmt.Sprintf("sent to %s (%s)", said.Agent, said.How())
}
