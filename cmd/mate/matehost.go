package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// newsPoll is how often the host looks for news the Mate wrote.
const newsPoll = 700 * time.Millisecond

// cmdMateHost implements `mate mate-agent host <project>` (CON-78): the Mate's
// host. spawn.StartMate starts it as a background process of its own, with no
// terminal and its output in host.log (CON-225); run by hand in a terminal it
// works the same.
//
// The host runs until it is told to stop: the socket's stop op, SIGTERM or
// SIGHUP. A REPL is a client of its socket (CON-223), in a process of its own
// (`mate mate-agent repl`).
func cmdMateHost(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("mate-agent host", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mate mate-agent host <project> [--workspace <dir>]")
	}
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	fs.Bool("no-repl", false, "changes nothing: a host runs no REPL; an older mate passes it")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return newUsageError("mate mate-agent host: want exactly 1 argument: <project>")
	}
	project := fs.Arg(0)
	w, err := resolveWorkspace(*workspaceFlag)
	if err != nil {
		return err
	}
	release, ok, err := tryHostLock(w, project)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("mate mate-agent host: the Mate of %s already has a host running", project)
	}
	defer release()
	mateDir := w.MateDir(project)
	launch, err := matehost.ReadLaunch(mateDir)
	if err != nil {
		return fmt.Errorf("mate mate-agent host: %w (start it with `mate mate-agent start %s`, which prepares the launch)", err, project)
	}
	profile, err := harnesses.Lookup(harness.Kind(launch.Harness))
	if err != nil {
		return err
	}
	turns, ok := profile.(harness.HeadlessTurns)
	if !ok {
		return fmt.Errorf("mate mate-agent host: the %s harness cannot run a headless Mate", launch.Harness)
	}
	runner := &matehost.Runner{
		Launch: launch,
		Turns:  turns,
		Lock:   func() (func(), bool, error) { return w.TryMateLock(project, matehost.TurnLock) },
	}
	opts := matehost.Options{History: matehost.HistoryPath(mateDir), News: matehost.NewsPath(mateDir), Topics: matehost.TopicsPath(mateDir), PID: os.Getpid(),
		Paused: hostPaused(w, project)}
	bin, _ := os.Executable()
	if forks, ok := profile.(harness.ForkTurns); ok {
		// A topic's session (CON-104) runs the binary the Mate's manual
		// names, which is this one.
		opts.Forks, opts.MateBin, opts.Allow = forks, bin, matehost.ForkAllow(bin, project)
	}
	host := matehost.New(runner, opts)
	// spawn starts the host as a process of its own with this output in
	// host.log (CON-225): a line per start says which run the lines below it
	// belong to.
	fmt.Fprintf(stderr, "%s mate mate-agent host %s: pid %d, session %s, socket %s\n",
		time.Now().UTC().Format(time.RFC3339), project, os.Getpid(), launch.SessionID, matehost.SocketPath(mateDir))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGHUP)
	return host.Live(ctx, matehost.LiveOptions{Socket: matehost.SocketPath(mateDir), NewsPoll: newsPoll, Signals: sigs})
}

// hostPaused is a host's Options.Paused: true while this Mate's session is
// open in the harness's TUI (CON-227), so the host runs no turn until it
// closes. Another Mate's TUI leaves this host running; it holds back only
// the UIs.
func hostPaused(w *store.Workspace, project string) func() bool {
	return func() bool {
		h, held, err := w.TUIRunning()
		return err == nil && held && h.Project == project
	}
}

// hostLockWait is how long a host tries for its lock: a stop, a start or
// a snapshot asks whether a host runs by taking the lock for an instant
// (spawn's hostLockHeld), which must not turn a host away.
const hostLockWait = 2 * time.Second

func tryHostLock(w *store.Workspace, project string) (func(), bool, error) {
	deadline := time.Now().Add(hostLockWait)
	for {
		release, ok, err := w.TryMateLock(project, matehost.HostLock)
		if err != nil || ok || time.Now().After(deadline) {
			return release, ok, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// cmdMateREPL implements `mate mate-agent repl <project>` (CON-223): the Mate's
// REPL as a client of its host's socket, in this terminal. The console's
// stage runs one in its column (--in-pane, CON-224); another terminal can
// open one beside it, and all show the same chat and the same draft.
func cmdMateREPL(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("mate-agent repl", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mate mate-agent repl <project> [--workspace <dir>]")
	}
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	inPane := fs.Bool("in-pane", false, "run in a pane mate keeps open, which ^C never closes (the console's stage passes it)")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return newUsageError("mate mate-agent repl: want exactly 1 argument: <project>")
	}
	project := fs.Arg(0)
	w, err := resolveWorkspace(*workspaceFlag)
	if err != nil {
		return err
	}
	if _, ok := w.Project(project); !ok {
		return fmt.Errorf("mate mate-agent repl: no project %s in %s", project, w.Root())
	}
	mateDir := w.MateDir(project)
	launch, err := matehost.ReadLaunch(mateDir)
	if err != nil {
		return fmt.Errorf("mate mate-agent repl: the Mate of %s has no headless host: %w", project, err)
	}
	cfg := replConfig(w, project, launch)
	cfg.Quit = !*inPane
	return matehost.RunREPL(context.Background(), matehost.REPLConn(matehost.Dial(mateDir)), cfg)
}

// replConfig is what the REPL shows of the Mate besides its chat.
func replConfig(w *store.Workspace, project string, launch matehost.Launch) matehost.Config {
	return matehost.Config{
		Project: project,
		Model:   launchFlag(launch.Args, "--model"),
		Crews: func() (int, error) {
			crews, err := spawn.ListCrews(w, project)
			open := 0
			for _, c := range crews {
				if !c.Closed {
					open++
				}
			}
			return open, err
		},
	}
}

// launchFlag is the value after flag in a launch's args, or "".
func launchFlag(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}
