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

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
)

// cmdCrewHost implements `mate crew host <project> <crew>`: the background
// process that holds one Crew's agent without a terminal
// (internal/crewhost, docs/plans/native-app-2026-12-30.md). spawn starts it
// in a session of its own with its output in the Crew's host.log; no usage
// text names it. It runs the launch spawn left in the Crew's directory until
// the agent ends, a stop on its socket ends it, or a signal does.
func cmdCrewHost(args []string, _, stderr io.Writer) error {
	fs := flag.NewFlagSet("crew host", flag.ContinueOnError)
	fs.SetOutput(stderr)
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() != 2 {
		return newUsageError("mate crew host: want exactly 2 arguments: <project> <crew>")
	}
	project, crew := fs.Arg(0), fs.Arg(1)
	w, err := resolveWorkspace(*workspaceFlag)
	if err != nil {
		return err
	}
	crewDir := w.CrewDir(project, crew)
	launch, err := crewhost.ReadLaunch(crewDir)
	if err != nil {
		return fmt.Errorf("mate crew host: %w (spawn or relaunch the crew, which prepares its launch)", err)
	}
	if launch.Project != project || launch.Crew != crew {
		return fmt.Errorf("mate crew host: the launch in %s is for %s/%s, not %s/%s", crewDir, launch.Project, launch.Crew, project, crew)
	}
	profile, err := harnesses.Lookup(harness.Kind(launch.Harness))
	if err != nil {
		return err
	}
	direct := profile.Capabilities().Direct
	if !direct.Verified() {
		return fmt.Errorf("mate crew host: the %s harness cannot run a crew without a terminal: %s", launch.Harness, direct.Reason)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	env, err := crewhost.LoginEnv(ctx, os.Environ())
	if err != nil {
		fmt.Fprintf(stderr, "%s mate crew host %s %s: %v; the agent gets this process's environment\n",
			time.Now().UTC().Format(time.RFC3339), project, crew, err)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("mate crew host: told to end before the agent of %s/%s started", project, crew)
	}
	host, err := crewhost.Start(crewhost.Options{CrewDir: crewDir, Launch: launch, Agent: direct.Impl, Env: env, Stderr: stderr})
	if err != nil {
		return err
	}
	return host.Run(ctx)
}

// cmdPrintEnv implements `mate __print-env`: a login shell runs it, for
// crewhost.LoginEnv, to say what environment the captain's profile makes.
func cmdPrintEnv(_ []string, stdout, _ io.Writer) error {
	_, err := io.WriteString(stdout, crewhost.PrintEnv())
	return err
}
