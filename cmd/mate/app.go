package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreclient"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/onboard"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/webapp"
)

const appUsage = "usage: mate app --ui <dir> [--workspace <dir>] [--port n] [--act] [--window]"

// cmdApp is `mate app --ui <dir> [--workspace <dir>] [--port n] [--act]
// [--window]`: T3 Code's web app over the running core (internal/webapp). It
// binds loopback only, since the page has no sign-in, and only looks unless
// --act lets it send. --window is how mate.app runs it (scripts/macapp): it
// starts the core when none runs, and ends when stdin does, as it does
// however the app ends.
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
	w, err := resolveWorkspace(*workspace)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *window {
		go func() { _, _ = io.Copy(io.Discard, stdin); stop() }()
		if err := coreForWindow(ctx, w, stderr); err != nil {
			return err
		}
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
	opts.OpenedAt = func(project, crew string) time.Time {
		meta, _ := w.ReadCrewMeta(project, crew)
		at, _ := time.Parse(time.RFC3339, meta["started_at"])
		return at
	}
	if *act {
		opts.Act = core.Act
		opts.StopTurn = func(ctx context.Context, project, crew string) (bool, error) {
			return crewhost.Dial(w.CrewDir(project, crew)).Interrupt(ctx)
		}
	}
	setup := onboard.New(ctx, onboard.Options{Tell: func(root string) {
		notifyCore(store.Change{Socket: w.CoreSocket(), Kind: store.ChangeWorkspace})
	}})
	defer setup.Wait()
	opts.Setup = setup
	s, err := webapp.New(ctx, opts)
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
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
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
	for _, kv := range env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			if installed := findIn(path, "mate"); installed != "" {
				mate = installed
			}
		}
	}
	cmd := exec.CommandContext(ctx, mate, "core", "start", "--workspace", w.Root())
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s core start: %w\n%s", mate, err, bytes.TrimSpace(out))
	}
	return nil
}

// findIn is the program name in the directories of path, or "".
func findIn(path, name string) string {
	for _, dir := range filepath.SplitList(path) {
		file := filepath.Join(dir, name)
		if fi, err := os.Stat(file); filepath.IsAbs(file) && err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return file
		}
	}
	return ""
}
