package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// cmdPeekFollow implements `mate peek --follow`: the crew's log as it grows,
// with how the crew is now on the last line. The Console's stage runs it for
// a crew that has no terminal of its own. It is for a person's terminal
// alone: it does not end by itself, so in a Mate's shell it would hold up
// the turn.
func cmdPeekFollow(w *store.Workspace, project, crew string, lines int, stdout io.Writer) error {
	f, ok := stdout.(*os.File)
	if !ok || !term.IsTerminal(f.Fd()) {
		return newUsageError("mate peek --follow needs a terminal; leave --follow out to read the last lines once")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	width := func() int {
		cols, _, err := term.GetSize(f.Fd())
		if err != nil || cols <= 0 {
			return 80
		}
		return cols
	}
	return followCrew(ctx, w, project, crew, lines, stdout, width)
}

// followCrew is cmdPeekFollow's core. The line that says how the crew is now
// is one row, rewritten in place under what the log says.
func followCrew(ctx context.Context, w *store.Workspace, project, crew string, lines int, out io.Writer, width func() int) error {
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return err
	}
	switch {
	case len(meta) == 0:
		return observability.NewError(observability.CodeNotFound, fmt.Sprintf("there is no crew %s in %s", crew, project))
	case meta[store.MetaNode] != "":
		return errors.New("mate peek --follow reads a crew on this machine; this one runs on node " + meta[store.MetaNode])
	case !store.CrewDirect(meta):
		return errors.New("mate peek --follow reads a crew that runs without a terminal; this one has a pane")
	}
	fmt.Fprintf(out, "crew %s of %s, read only; tell it something with: mate send %s %s \"...\"\n", crew, project, project, crew)
	last := ""
	err = spawn.FollowDirectCrew(ctx, w, project, crew, lines, func(text, now string) error {
		now = ansi.Truncate("now: "+now, max(width()-1, 1), "…")
		if text == "" && now == last {
			return nil
		}
		last = now
		_, err := fmt.Fprintf(out, "\r\x1b[K%s%s", text, now)
		return err
	})
	fmt.Fprintln(out)
	return err
}
