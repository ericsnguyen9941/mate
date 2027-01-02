package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nguyenngocanh94/mate/internal/host"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/panerun"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/ui/console"
)

// consoleColumns are the Console's surfaces (docs/mvp.md M13): the stage
// column, which shows the agent of the row Enter was pressed on, and a tab
// for each configured terminal command. A tool opens in a tab in the same window: a column
// left the editor about half the window, and a separate window covered the
// console. Each surface runs `mate pane serve` for its whole life; the
// Console tells it what to show over its socket, and the host never
// re-splits a column or opens a second tab of a role.
type consoleColumns struct {
	h host.Host
	// cols is the stage column.
	cols []host.Column
	// tabs are planned for configured terminal commands. Missing binaries
	// are reported when the configured key is pressed.
	tabs  map[string]commandTab
	dir   string
	stage string
	// mate is this binary, which the stage runs as a Mate's REPL or as what
	// follows a crew.
	mate string
	// findTool is a tool binary's absolute path, "" when it is not
	// installed.
	findTool func(string) string
	// env is what every column's program gets over the pane's own: the
	// Console's PATH.
	env         []string
	commandDirs []string
	// startWait is how long a new column's runner has to open its socket;
	// zero is columnStartWait. A test sets less so it need not wait it out.
	startWait time.Duration
}

// commandTab is one configured command tab: the program the host runs in it, and the
// socket that program listens on.
type commandTab struct {
	col    host.Column
	socket string
}

// newConsoleColumns plans the surfaces for this Console: the stage column,
// with no default application tabs. addCommandTabs plans configured tabs.
func newConsoleColumns(h host.Host, getenv func(string) string) (*consoleColumns, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the mate binary: %w", err)
	}
	// A short directory: a unix socket path is limited to about 100 bytes.
	dir, err := panerun.SocketDir("mate-cols-", roleStage+".sock")
	if err != nil {
		return nil, err
	}
	c := &consoleColumns{
		h: h, dir: dir, stage: filepath.Join(dir, roleStage+".sock"), mate: exe,
		tabs: map[string]commandTab{},
		findTool: func(name string) string {
			if p := findTool(getenv, name); filepath.IsAbs(p) {
				return p
			}
			return ""
		},
	}
	if path := getenv("PATH"); path != "" {
		c.env = []string{"PATH=" + path}
	}
	owner := strconv.Itoa(os.Getpid())
	column := func(role, socket string) host.Column {
		return host.Column{Role: role, Argv: []string{exe, "pane", "serve", "--role", role, "--socket", socket, "--owner", owner}}
	}
	c.cols = []host.Column{column(roleStage, c.stage)}
	return c, nil
}

// toolDirs are where installers put a CLI when a pane's PATH, which
// starts from login's, may not reach it: ~/.local/bin (or $XDG_BIN_HOME),
// and Homebrew's two.
func toolDirs(getenv func(string) string) []string {
	dirs := []string{getenv("XDG_BIN_HOME")}
	if home := getenv("HOME"); home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	return append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
}

// findTool is name as an absolute path: on PATH, else in toolDirs. Not
// found, it is the bare name, so a failure still says what was looked for.
func findTool(getenv func(string) string, name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return host.ResolveExec(p)
	}
	for _, d := range toolDirs(getenv) {
		if d == "" {
			continue
		}
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return name
}

// layout makes the stage, or makes it again if the captain closed it.
func (c *consoleColumns) layout(ctx context.Context) error { return c.h.Layout(ctx, c.cols) }

// show tells a column what to run. A column that is gone - never made, or
// closed - is made, and asked again. cols is the layout the column belongs
// to.
func (c *consoleColumns) show(ctx context.Context, cols []host.Column, socket string, cmd panerun.Command) error {
	err := panerun.Send(ctx, socket, cmd)
	if !errors.Is(err, panerun.ErrGone) {
		return err
	}
	if err := c.h.Layout(ctx, cols); err != nil {
		return err
	}
	err = c.waitSend(ctx, socket, cmd)
	if !errors.Is(err, panerun.ErrGone) {
		return err
	}
	// The pane is there but its runner is not: a column that died under
	// a pane the host keeps. Nothing else can revive it, so the columns
	// are made afresh.
	if err := c.h.Close(ctx); err != nil {
		return err
	}
	if err := c.h.Layout(ctx, cols); err != nil {
		return err
	}
	return c.waitSend(ctx, socket, cmd)
}

// waitSend retries a send while a column just made is still starting its
// runner.
func (c *consoleColumns) waitSend(ctx context.Context, socket string, cmd panerun.Command) error {
	wait := c.startWait
	if wait == 0 {
		wait = columnStartWait
	}
	deadline := time.Now().Add(wait)
	for {
		err := panerun.Send(ctx, socket, cmd)
		if !errors.Is(err, panerun.ErrGone) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// columnStartWait is how long a new column's runner has to open its socket.
const columnStartWait = 5 * time.Second

// close ends every column and tab, and with them their panes: the next
// Console lays out its own.
func (c *consoleColumns) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sockets := []string{c.stage}
	for _, t := range c.tabs {
		sockets = append(sockets, t.socket)
	}
	for _, s := range sockets {
		if s != "" {
			_ = panerun.Send(ctx, s, panerun.Command{Exit: true})
		}
	}
	_ = c.h.Close(ctx)
	_ = os.RemoveAll(c.dir)
	for _, dir := range c.commandDirs {
		_ = os.RemoveAll(dir)
	}
}

// consoleStage is the Console's Enter seam: the stage shows the row's
// agent and stays there. Configured commands have their own keys. A nil columns
// yields a nil StageFunc, which the Console reads as "no next pane".
func consoleStage(ws *store.Workspace, c *consoleColumns) console.StageFunc {
	if c == nil {
		return nil
	}
	return func(ctx context.Context, target console.StageTarget) error {
		argv, err := stageArgv(ws, c.mate, target)
		if err != nil {
			return err
		}
		return c.show(ctx, c.cols, c.stage, panerun.Command{Argv: argv, Env: c.env})
	}
}

// stageArgv is what the stage runs to show target, or why it has nothing to
// show.
//
// A Mate is shown by its REPL, run in the stage as a client of the Mate's
// host (CON-224): it has no TUI to attach to. Its news and work requests
// (open_news and open_work, which internal/core runs) reach that REPL through
// the host. A crew is shown by `mate peek --follow`, which reads its log.
//
// The meta is re-read on every open rather than captured from the Console's
// snapshot, which can be a refresh old.
func stageArgv(ws *store.Workspace, mate string, target console.StageTarget) ([]string, error) {
	project, crew := target.ProjectID, target.ID
	if project == "" {
		return nil, observability.NewError(observability.CodeUsage, "the stage target names no Project")
	}
	switch target.Kind {
	case console.StageMate:
		meta, err := ws.ReadMateMeta(project)
		if err != nil {
			return nil, err
		}
		if !store.MateHosted(meta) {
			return nil, errMateStopped(project)
		}
		return host.REPLArgv(mate, ws.Root(), project), nil
	case console.StageCrew:
		if crew == "" {
			return nil, observability.NewError(observability.CodeUsage, "the stage target names no crew")
		}
		meta, err := ws.ReadCrewMeta(project, crew)
		if err != nil {
			return nil, err
		}
		switch {
		case meta[store.MetaNode] != "":
			return nil, errCrewOnNode(project, crew, meta[store.MetaNode])
		case store.CrewInPane(meta):
			return nil, errCrewInPane(project, crew)
		case !store.CrewDirect(meta) || !store.CrewRecorded(meta):
			return nil, errCrewStopped(project, crew)
		}
		return host.FollowArgv(mate, ws.Root(), project, crew), nil
	}
	return nil, observability.NewError(observability.CodeUsage,
		fmt.Sprintf("there is no stage target of kind %q", target.Kind))
}

// showRoleTab tells the tab of col's role what to run, leaving other tabs
// and the agent stage intact. A tab that is gone - never opened, or closed
// - is opened, and asked again. A tab whose runner died under a pane the
// host keeps is closed and opened again; that does not touch the stage
// column. A tab already showing is brought to the front after what it
// shows changes.
func (c *consoleColumns) showRoleTab(ctx context.Context, col host.Column, socket string, cmd panerun.Command) error {
	err := panerun.Send(ctx, socket, cmd)
	if !errors.Is(err, panerun.ErrGone) {
		if err != nil {
			return err
		}
		return c.h.Front(ctx, col.Role)
	}
	if err := c.h.Tab(ctx, col); err != nil {
		return err
	}
	err = c.waitSend(ctx, socket, cmd)
	if !errors.Is(err, panerun.ErrGone) {
		return err
	}
	if err := c.h.Close(ctx, col.Role); err != nil {
		return err
	}
	if err := c.h.Tab(ctx, col); err != nil {
		return err
	}
	return c.waitSend(ctx, socket, cmd)
}

// reviewReport is what a crew key opens its tool on: the crew's own folder
// (`crews/<id>/`, the one that crew worked in), and report.md inside it
// when the crew has written one. The folder stays after the crew stops.
func reviewReport(ws *store.Workspace, target console.StageTarget) (dir, file string, err error) {
	dir = ws.CrewDir(target.ProjectID, target.ID)
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return "", "", fmt.Errorf("crew %s has no folder", target.ID)
	}
	report := ws.CrewReport(target.ProjectID, target.ID)
	if st, err := os.Stat(report); err == nil && !st.IsDir() {
		return dir, report, nil
	}
	return dir, "", nil
}

// errMateStopped is the stopped state, not a failure: a Project whose Mate
// has never been started (or has been stopped) has nothing to show, and
// the reader's next move is the 's' key. It is coded CodeStateConflict
// rather than CodeUnknown so nothing downstream treats it as a transport
// fault.
func errMateStopped(project string) error {
	return observability.NewError(observability.CodeStateConflict,
		fmt.Sprintf("the Mate of %s is stopped; press s to start it", project))
}

// errCrewInPane is a crew an older mate left in a Herdr pane: there is no log
// to follow.
func errCrewInPane(project, crew string) error {
	return observability.NewError(observability.CodeStateConflict,
		fmt.Sprintf("crew %s of %s was started in a Herdr pane by an older mate, and nothing here can show it; `mate crew relaunch %s %s` goes on without a terminal", crew, project, project, crew))
}

// errCrewStopped is the crew counterpart. A stopped crew is not restarted
// from the Console - the Mate spawns a new one - so there is no key to
// offer, only the record that remains.
func errCrewStopped(project, crew string) error {
	return observability.NewError(observability.CodeStateConflict,
		fmt.Sprintf("crew %s of %s is stopped; its record stays in crews/%s", crew, project, crew))
}
