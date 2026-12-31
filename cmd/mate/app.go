package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreclient"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/webapp"
)

// cmdApp is `mate app --ui <dir> [--workspace <dir>] [--port n] [--act]`: a
// trial of T3 Code's web app over the running core (internal/webapp). It
// binds loopback only, since the page has no sign-in, and only looks unless
// --act lets it send.
func cmdApp(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	fs.SetOutput(stderr)
	workspace := fs.String("workspace", "", "workspace directory")
	ui := fs.String("ui", "", "the page's built files")
	port := fs.Int("port", 7790, "port on 127.0.0.1")
	act := fs.Bool("act", false, "let the page send messages")
	if err := fs.Parse(args); err != nil {
		return &usageError{err}
	}
	if *ui == "" || fs.NArg() != 0 {
		return newUsageError("usage: mate app --ui <dir> [--workspace <dir>] [--port n] [--act]")
	}
	w, err := resolveWorkspace(*workspace)
	if err != nil {
		return err
	}
	core, err := coreclient.Dial(w.CoreSocket())
	if err != nil {
		return err
	}
	defer core.Close()
	opts := webapp.Options{Root: w.Root(), MateDir: w.MateDir, CrewDir: w.CrewDir, Snapshot: core.SnapshotNoBox,
		UI: os.DirFS(*ui), Log: func(line string) { fmt.Fprintln(stderr, "not answered:", line) }}
	opts.LandsByPR = func(project, crew string) bool {
		meta, _ := w.ReadCrewMeta(project, crew)
		return crewstate.LandsByPR(meta)
	}
	if *act {
		opts.Act = core.Act
		opts.StopTurn = func(ctx context.Context, project, crew string) (bool, error) {
			return crewhost.Dial(w.CrewDir(project, crew)).Interrupt(ctx)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := webapp.New(ctx, opts)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "mate app on http://%s (Ctrl+C to stop)\n", ln.Addr())
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
