package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/coreclient"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/onboard"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/webapp"
)

const appUsage = "usage: mate app --ui <dir> [--workspace <dir>] [--port n] [--act] [--window]"

// cmdApp is `mate app --ui <dir> [--workspace <dir>] [--port n] [--act]
// [--window]`: T3 Code's web app over the running core (internal/webapp). It
// binds loopback only, since the page has no sign-in, and only looks unless
// --act lets it send. --window is how mate.app runs it (scripts/macapp): it
// starts the core when none runs, and ends when stdin does, as it does
// however the app ends. With no workspace there yet it serves the page that
// makes one (internal/onboard), and says on stdout where that is.
func cmdApp(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	fs.SetOutput(stderr)
	workspace := fs.String("workspace", "", "workspace directory")
	ui := fs.String("ui", "", "the page's built files")
	port := fs.Int("port", 7790, "port on 127.0.0.1")
	act := fs.Bool("act", false, "let the page send messages")
	window := fs.Bool("window", false, "serve mate.app: start the core if none runs, end when stdin does")
	if err := fs.Parse(args); err != nil {
		return &usageError{err}
	}
	if *ui == "" || fs.NArg() != 0 {
		return newUsageError(appUsage)
	}
	dir, err := findWorkspaceDir(*workspace)
	if err != nil && *window { // where mate.app makes one
		var home string
		home, err = os.UserHomeDir()
		dir = filepath.Join(home, "workspace")
	}
	if err != nil {
		return err
	}
	w, err := store.Open(dir)
	none := *window && (errors.Is(err, store.ErrNotWorkspace) || errors.Is(err, os.ErrNotExist))
	if err != nil && !none {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *window {
		go func() { _, _ = io.Copy(io.Discard, stdin); stop() }()
	}
	p := &appPage{ctx: ctx, ui: os.DirFS(*ui), act: *act, window: *window, stderr: stderr}
	defer p.close()
	setup := onboard.Options{Harnesses: harnesses, Env: p.env, Tell: func(root string) {
		if w, err := store.Open(root); err == nil {
			notifyCore(store.Change{Socket: w.CoreSocket(), Kind: store.ChangeWorkspace})
		}
	}}
	if none {
		if setup.Place, err = filepath.Abs(dir); err != nil {
			return err
		}
		setup.Open = func(_ context.Context, root string) error {
			w, err := store.Open(root)
			if err == nil {
				err = p.serve(w)
			}
			if err == nil {
				fmt.Fprintf(stdout, "mate app workspace %s\n", w.Root())
			}
			return err
		}
	}
	p.setup = onboard.New(ctx, setup)
	defer p.setup.Wait()
	if none {
		err = p.serveNone()
	} else {
		err = p.serve(w)
	}
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil && *window {
		// The page keeps its drafts by port, so the usual one comes first.
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "mate app on http://%s (Ctrl+C to stop)\n", ln.Addr())
	srv := &http.Server{Handler: p, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// appPage serves one workspace's page, or the one that makes a workspace
// until there is one.
type appPage struct {
	ctx         context.Context
	ui          fs.FS
	act, window bool
	stderr      io.Writer
	setup       *onboard.Service
	now         atomic.Pointer[webapp.Server]
	core        atomic.Pointer[coreclient.Client]
}

func (p *appPage) ServeHTTP(w http.ResponseWriter, r *http.Request) { p.now.Load().ServeHTTP(w, r) }

func (p *appPage) close() {
	if core := p.core.Load(); core != nil {
		core.Close()
	}
}

func (p *appPage) options() webapp.Options {
	return webapp.Options{UI: p.ui, Setup: p.setup, Log: func(line string) { fmt.Fprintln(p.stderr, "not answered:", line) }}
}

// serve has the page show w, whose core it starts first under mate.app.
func (p *appPage) serve(w *store.Workspace) error {
	if p.window {
		if err := coreForWindow(p.ctx, w, p.stderr); err != nil {
			return err
		}
	}
	core, err := coreclient.Dial(w.CoreSocket())
	if err != nil {
		return err
	}
	p.core.Store(core)
	opts := p.options()
	opts.Root, opts.MateDir, opts.CrewDir, opts.Snapshot = w.Root(), w.MateDir, w.CrewDir, core.SnapshotNoBox
	opts.LandsByPR = func(project, crew string) bool {
		meta, _ := w.ReadCrewMeta(project, crew)
		return crewstate.LandsByPR(meta)
	}
	opts.CompactsAt = func(project, crew string) (int, int, bool) {
		meta, _ := w.ReadCrewMeta(project, crew)
		_ = w.LoadConfig()
		h, err := harnesses.Lookup(harness.Kind(meta[spawn.MetaHarness]))
		return store.CrewAutocompact(meta), w.CrewAutocompact(), err == nil && h.Info().Autocompact && meta[store.MetaNode] == ""
	}
	opts.Away = func(project, crew string) bool {
		meta, _ := w.ReadCrewMeta(project, crew)
		return meta[store.MetaNode] != ""
	}
	opts.OpenedAt = func(project, crew string) time.Time {
		meta, _ := w.ReadCrewMeta(project, crew)
		at, _ := time.Parse(time.RFC3339, meta["started_at"])
		return at
	}
	if p.act {
		opts.Act, opts.Uploads = core.Act, w.UploadsDir()
		opts.StopTurn = func(ctx context.Context, project, crew string) (bool, error) {
			return crewhost.Dial(w.CrewDir(project, crew)).Interrupt(ctx)
		}
	}
	return p.show(opts)
}

// serveNone has the page show that there is no workspace yet.
func (p *appPage) serveNone() error {
	opts := p.options()
	opts.Snapshot = func(context.Context) (query.Snapshot, error) { return query.Snapshot{}, nil }
	if p.act {
		opts.Act = func(context.Context, coreapi.ActionRequest) (string, error) {
			return "", errors.New("there is no workspace yet")
		}
	}
	return p.show(opts)
}

func (p *appPage) show(opts webapp.Options) error {
	s, err := webapp.New(p.ctx, opts)
	if err == nil {
		p.now.Store(s)
	}
	return err
}

// env is what the captain's own tools run in: this process's environment
// from a terminal, the login shell's under mate.app.
func (p *appPage) env(ctx context.Context) []string {
	if !p.window {
		return os.Environ()
	}
	env, err := crewhost.LoginEnv(ctx, os.Environ())
	if err != nil {
		fmt.Fprintln(p.stderr, err)
	}
	return env
}

// coreForWindow starts w's core when none runs. An app opened from the Dock
// has launchd's bare environment, and what the core starts takes the core's:
// so the core gets the login shell's. It is the installed mate that runs it,
// the one the agents call and `mate core restart` replaces, and the app's own
// copy only where none is installed.
func coreForWindow(ctx context.Context, w *store.Workspace, stderr io.Writer) error {
	if _, held, err := w.CoreRunning(); err != nil || held {
		return err
	}
	env, err := crewhost.LoginEnv(ctx, os.Environ())
	if err != nil {
		fmt.Fprintln(stderr, err)
	}
	mate, err := os.Executable()
	if err != nil {
		return err
	}
	if installed := crewhost.Program(env, "mate"); installed != "" {
		mate = installed
	}
	cmd := exec.CommandContext(ctx, mate, "core", "start", "--workspace", w.Root())
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s core start: %w\n%s", mate, err, bytes.TrimSpace(out))
	}
	return nil
}
