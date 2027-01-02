// Package crewtest runs Crews in tests: it plays `mate crew host` in the
// test's own process, over a stand-in for the Claude CLI that speaks its
// stream-json, so a test needs no login shell and no model.
package crewtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// Switches a test sets on the stand-in (Hosts.Set).
const (
	// NoResume: a session named by --resume is not there, and the agent
	// exits as Claude does.
	NoResume = "no-resume"
	// NoStart: the agent exits at once.
	NoStart = "no-start"
	// Deaf: the agent lets every message lie.
	Deaf = "deaf"
	// Hold: the agent lets a message lie that comes while it works.
	Hold = "hold"
	// Stay: the agent reads no further than the next line, not even to see
	// that it is to exit.
	Stay = "stay"
)

// standIn is the agent. It keeps each message's id under its session, as
// Claude does, so one that is there already is echoed and starts no turn. A
// message is a verb: "work ..." starts a turn that only an interrupt ends,
// "background ..." leaves work behind, "quota ..." runs into the account's
// limit; any other is answered at once.
const standIn = `#!/bin/sh
home='%s'
session=none resumed= prev= working=
for a in "$@"; do
  case "$prev" in
  --session-id) session=$a ;;
  --resume) session=$a resumed=resumed ;;
  esac
  prev=$a
done
echo "$session $resumed" >>"$home/ran"
if [ -e "$home/no-start" ] || { [ -n "$resumed" ] && [ -e "$home/no-resume" ]; }; then
  echo "No conversation found with session ID: $session" >&2
  exit 1
fi
while IFS= read -r line; do
  while [ -e "$home/stay" ]; do sleep 0.1; done
  case "$line" in
  *'"type":"control_request"'*)
    if [ -n "$working" ]; then
      working=
      echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"interrupted"}'
    fi
    continue
    ;;
  esac
  id=${line##*\"uuid\":\"} id=${id%%%%\"*}
  text=${line##*\"content\":\"} text=${text%%%%\"*}
  if [ -e "$home/deaf" ] || { [ -n "$working" ] && [ -e "$home/hold" ]; }; then continue; fi
  again=
  [ -e "$home/$session.$id" ] && again=1
  if [ -z "$working" ] && [ -z "$again" ]; then
    echo '{"type":"system","subtype":"init","session_id":"'"$session"'","model":"stand-in"}'
  fi
  if [ -z "$again" ]; then # before the echo: who reads it may look at once
    : >"$home/$session.$id"
    printf '%%s\n' "$text" >>"$home/told"
  fi
  echo '{"type":"user","uuid":"'"$id"'","isReplay":true,"message":{"role":"user","content":"x"}}'
  if [ -n "$again" ]; then continue; fi
  if [ -n "$working" ]; then continue; fi
  case "$text" in
  work*) working=1 ;;
  background*)
    echo '{"type":"system","subtype":"background_tasks_changed","tasks":[{"id":"b1"}]}'
    echo '{"type":"result","subtype":"success","is_error":false,"result":"ok"}'
    ;;
  quota*) echo '{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"You have hit your limit"}' ;;
  *)
    echo '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"did as told"}]}}'
    echo '{"type":"result","subtype":"success","is_error":false,"result":"ok"}'
    ;;
  esac
done
`

// Hosts plays the hosts of a test's Crews.
type Hosts struct {
	t         *testing.T
	home      string
	harnesses harness.Registry

	mu     sync.Mutex
	starts []spawn.HostSpec
	held   map[string]held
	// onStart, when set, runs before a host starts.
	onStart func(crewDir string)
}

type held struct {
	end    context.CancelFunc
	exited chan struct{}
}

// Play makes deps start its Crews' hosts in this process, with the
// stand-in as the agent of kind, which must be Claude's: its lines are the
// ones the stand-in speaks. Pauses are real, since the hosts are. Workspaces
// need a path short enough for a socket (ShortDir). A Mate's host goes on
// being whatever deps had for it: play that first.
func Play(t *testing.T, deps *spawn.Deps, kind harness.Kind) *Hosts {
	t.Helper()
	h := &Hosts{t: t, home: ShortDir(t), harnesses: deps.Harnesses, held: map[string]held{}}
	WriteStandIn(t, h.home, kind)
	mates := deps.Hosts
	if mates == nil {
		mates = spawn.HostFuncs{Start: func(spec spawn.HostSpec) (int, <-chan struct{}, error) {
			return 0, nil, fmt.Errorf("nobody plays the host of %q", spec.Argv)
		}}
	}
	deps.Hosts = spawn.HostFuncs{Signal: mates.SignalHost, Start: func(spec spawn.HostSpec) (int, <-chan struct{}, error) {
		if len(spec.Argv) > 1 && spec.Argv[1] == "crew" {
			return h.start(spec)
		}
		return mates.StartHost(spec)
	}}
	deps.Sleep = func(ctx context.Context, d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(d, 10*time.Millisecond)):
			return nil
		}
	}
	if deps.CrewHostTimeout == 0 {
		deps.CrewHostTimeout = Patience
	}
	t.Cleanup(h.endAll)
	return h
}

// PlayAll is Play for a Crew of any harness that can run one: its launch is
// made and checked by the harness itself, and its agent is the stand-in, which
// speaks the lines of kind, as Play's does.
func PlayAll(t *testing.T, deps *spawn.Deps, kind harness.Kind) *Hosts {
	t.Helper()
	spoken, err := deps.Harnesses.Lookup(kind)
	if err != nil {
		t.Fatal(err)
	}
	stand := spoken.Capabilities().Direct.Impl
	defaults := map[harness.AgentRole]harness.Kind{}
	for _, role := range []harness.AgentRole{harness.RoleMate, harness.RoleCrew} {
		if kind, err := deps.Harnesses.Default(role); err == nil {
			defaults[role] = kind
		}
	}
	var profiles []harness.Profile
	for _, other := range deps.Harnesses.Kinds() {
		profile, err := deps.Harnesses.Lookup(other)
		if err != nil {
			t.Fatal(err)
		}
		if other != kind {
			profile = played{profile, stand}
		}
		profiles = append(profiles, profile)
	}
	if deps.Harnesses, err = harness.NewRegistry(defaults, profiles...); err != nil {
		t.Fatal(err)
	}
	h := Play(t, deps, kind)
	for _, profile := range profiles {
		WriteStandIn(t, h.home, profile.Kind())
	}
	return h
}

// played is a harness whose Crews' agent is the stand-in.
type played struct {
	harness.Profile
	stand harness.DirectAgent
}

func (p played) Capabilities() harness.Capabilities {
	caps := p.Profile.Capabilities()
	if caps.Direct.Verified() {
		caps.Direct.Impl = playedAgent{caps.Direct.Impl, p.stand}
	}
	return caps
}

type playedAgent struct {
	harness.DirectAgent
	stand harness.DirectAgent
}

// Direct is what the harness makes of the launch, with the stand-in's own argv
// and lines. The session is the one the launch resumes, or a new one: such a
// harness names it, not mate.
func (a playedAgent) Direct(spec harness.DirectSpec) (harness.DirectLaunch, error) {
	launch, err := a.DirectAgent.Direct(spec)
	if err != nil {
		return launch, err
	}
	session := []string{"--session-id", uuid.NewString()}
	for _, arg := range spec.Launch {
		if id := arg[strings.LastIndex(arg, "=")+1:]; uuid.Validate(id) == nil {
			session = []string{"--resume", id}
		}
	}
	spec.Launch = session
	stand, err := a.stand.Direct(spec)
	launch.Args, launch.Conn = stand.Args, stand.Conn
	return launch, err
}

// WriteStandIn puts the stand-in in dir as kind's program, with dir as its
// home.
func WriteStandIn(t *testing.T, dir string, kind harness.Kind) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, string(kind)), fmt.Appendf(nil, standIn, dir), 0o755); err != nil {
		t.Fatal(err)
	}
}

// ShortDir is a temporary directory whose path leaves room for a socket's:
// t.TempDir's does not on macOS.
func ShortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// Workspace is a workspace on a path short enough for a socket, with one
// project whose repo has a commit to branch from.
func Workspace(t *testing.T, project string) *store.Workspace {
	t.Helper()
	w, err := store.Init(ShortDir(t), store.Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(w.ProjectHome(project), project)
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch", "main"},
		{"config", "user.email", "crew-test@example.com"},
		{"config", "user.name", "crew test"},
		{"commit", "--quiet", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", args[0], err, out)
		}
	}
	if err := w.AddProject(project, store.ProjectConfig{Repos: []store.RepoConfig{{Path: repo, DefaultBranch: "main"}}}); err != nil {
		t.Fatal(err)
	}
	return w
}

// Spawn starts a Crew of kind.
func Spawn(t *testing.T, w *store.Workspace, deps spawn.Deps, project, crew string, kind harness.Kind) spawn.CrewResult {
	t.Helper()
	res, err := spawn.SpawnCrew(context.Background(), w, deps, spawn.SpawnCrewRequest{
		Project: project, Crew: crew, Harness: kind, BriefText: brieftest.Ship("work"),
	})
	if err != nil {
		t.Fatalf("spawn %s/%s: %v", project, crew, err)
	}
	return res
}

func (h *Hosts) start(spec spawn.HostSpec) (int, <-chan struct{}, error) {
	h.mu.Lock()
	h.starts = append(h.starts, spec)
	onStart := h.onStart
	h.mu.Unlock()
	if onStart != nil {
		onStart(spec.Dir)
	}
	log, err := os.OpenFile(spec.Log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644) // as ExecHosts does
	if err != nil {
		return 0, nil, err
	}
	exited := make(chan struct{})
	host, err := h.host(spec, log)
	if err != nil {
		// The process would have said so and exited.
		fmt.Fprintln(log, err)
		log.Close()
		close(exited)
		return os.Getpid(), exited, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(exited)
		defer log.Close()
		_ = host.Run(ctx)
	}()
	h.mu.Lock()
	h.held[spec.Dir] = held{end: cancel, exited: exited}
	h.mu.Unlock()
	return os.Getpid(), exited, nil
}

func (h *Hosts) host(spec spawn.HostSpec, log *os.File) (*crewhost.Host, error) {
	l, err := crewhost.ReadLaunch(spec.Dir)
	if err != nil {
		return nil, err
	}
	profile, err := h.harnesses.Lookup(harness.Kind(l.Harness))
	if err != nil {
		return nil, err
	}
	env := slices.DeleteFunc(slices.Clone(spec.Env), func(kv string) bool { return strings.HasPrefix(kv, "PATH=") })
	return crewhost.Start(crewhost.Options{CrewDir: spec.Dir, Launch: l, Agent: profile.Capabilities().Direct.Impl,
		Env: append(env, "PATH="+h.home+":/usr/bin:/bin"), Stderr: log})
}

// OnStart has fn run before each host starts, given its Crew's directory.
func (h *Hosts) OnStart(fn func(crewDir string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onStart = fn
}

// Starts are the hosts that were started, oldest first.
func (h *Hosts) Starts() []spawn.HostSpec {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.starts)
}

// Kill ends the host of the Crew in crewDir as a signal does: nobody asked
// its socket and nobody is told.
func (h *Hosts) Kill(crewDir string) {
	h.t.Helper()
	h.mu.Lock()
	host, ok := h.held[crewDir]
	h.mu.Unlock()
	if !ok {
		h.t.Fatalf("no host was started in %s", crewDir)
	}
	host.end()
	<-host.exited
}

func (h *Hosts) endAll() {
	h.mu.Lock()
	hosts := make([]held, 0, len(h.held))
	for _, host := range h.held {
		hosts = append(hosts, host)
	}
	h.mu.Unlock()
	for _, host := range hosts {
		host.end()
		<-host.exited
	}
}

// Set turns a switch of the stand-in on.
func (h *Hosts) Set(name string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.home, name), nil, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// Unset turns it off.
func (h *Hosts) Unset(name string) {
	h.t.Helper()
	if err := os.Remove(filepath.Join(h.home, name)); err != nil {
		h.t.Fatal(err)
	}
}

// Told are the messages the agents took, oldest first.
func (h *Hosts) Told() []string { return h.lines("told") }

// Ran are the agents that ran, oldest first: the session id, and "resumed"
// for one that was to go on with it.
func (h *Hosts) Ran() []string { return h.lines("ran") }

func (h *Hosts) lines(name string) []string {
	h.t.Helper()
	data, err := os.ReadFile(filepath.Join(h.home, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		h.t.Fatal(err)
	}
	var out []string
	for line := range strings.Lines(string(data)) {
		out = append(out, strings.TrimSpace(line))
	}
	return out
}

// Patience outlasts a machine that is busy with something else: a test waits
// this long only when it is about to fail.
const Patience = 90 * time.Second

// Eventually waits for cond.
func Eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(Patience); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still not after %s: %s", Patience, what)
		}
	}
}

// Say gives the Crew in crewDir a message past everything mate does around
// one, and waits until the agent is in status.
func Say(t *testing.T, crewDir, text string, status crewhost.Status) {
	t.Helper()
	if _, err := crewhost.Dial(crewDir).Say(context.Background(), crewhost.NewID(), text, Patience); err != nil {
		t.Fatalf("say %q: %v", text, err)
	}
	AwaitStatus(t, crewDir, status)
}

// AwaitStatus waits until the agent of the Crew in crewDir is in status.
func AwaitStatus(t *testing.T, crewDir string, status crewhost.Status) {
	t.Helper()
	Eventually(t, "the agent is "+string(status), func() bool {
		s, err := crewhost.Dial(crewDir).State(context.Background())
		return err == nil && s.Status == status
	})
}
