package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/core"
	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/dashboard"
	"github.com/nguyenngocanh94/mate/internal/db"
	"github.com/nguyenngocanh94/mate/internal/gitx"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/node"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/ui/console"
)

// These tests run a hub and a node as two workspaces on this machine. `ssh`
// is a script that runs the command here, so the login shell, the quoting,
// `mate node serve` in a process of its own, the crew hosts it leaves behind,
// their sockets, and git over that ssh are real. The agent is crewtest's
// stand-in for Claude. No other machine and no Herdr is involved.

// fakeNodeDir is the directory of the test's node when this process is the
// node's mate, else empty: the test binary under the name `mate` in that
// directory. A name reaches every process the node starts, crew hosts too,
// which a variable does not. In the directory, `down` makes ssh fail, and
// `cut` breaks the connection of a spawn once the request is out; `no-core`
// keeps the node's core from starting; an executable `self` stands in for the
// mate a CLIRequest runs; `agent-env` is the environment of the last agent
// that started.
func fakeNodeDir() string {
	exe, err := os.Executable()
	if err != nil || filepath.Base(exe) != "mate" {
		return ""
	}
	return filepath.Dir(exe)
}

// fakeSSH is the script, with the node's directory for NODE.
const fakeSSH = `#!/bin/sh
if [ -e "NODE/down" ]; then echo "connect to host: Connection refused" >&2; exit 255; fi
while :; do
  case "$1" in
    -o) shift 2 ;;
    -T) shift ;;
    *) break ;;
  esac
done
shift
export SSH_CLIENT="10.0.0.1 50000 22" SSH_CONNECTION="10.0.0.1 50000 10.0.0.2 22"
case "$1" in *" spawn'")
  if [ -e "NODE/cut" ]; then
    # The node's side runs on, and what it says meets a closed pipe.
    cat >"NODE/request"
    { /bin/sh -c "$*" <"NODE/request" 2>&1 | :; } >/dev/null 2>&1 &
    echo "client_loop: send disconnect: Broken pipe" >&2
    exit 255
  fi ;;
esac
# A login shell greets; the plain one git gets does not.
case "$1" in *-lc*) echo "Welcome to the node" ;; esac
exec /bin/sh -c "$*"
`

func fakeNodeMain(dir string, args []string) int {
	if len(args) < 2 || args[0] != "node" || args[1] != "serve" {
		return testCLI().mainRun(args, os.Stdout, os.Stderr)
	}
	s := nodeServer{
		deps: func(*store.Workspace, io.Writer) spawn.Deps { return fakeNodeDeps(dir) },
		startCore: func(*store.Workspace) error {
			if exists(filepath.Join(dir, "no-core")) {
				return errors.New("no core today")
			}
			return nil
		},
		self: func() (string, error) {
			if self := filepath.Join(dir, "self"); exists(self) {
				return self, nil
			}
			return os.Executable()
		},
	}
	if err := s.serve(args[2:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		return 1
	}
	return 0
}

func fakeNodeDeps(dir string) spawn.Deps {
	rt := runtime.NewFake()
	return spawn.Deps{
		Harnesses: harnesses, Runtime: rt, Names: rt.Names,
		ConfigHome: filepath.Join(dir, "config"), Binary: filepath.Join(dir, "mate"),
		ReadinessTimeout: time.Second, StartupPromptTimeout: 50 * time.Millisecond, StartTimeout: 10 * time.Second,
		CrewHostTimeout: crewtest.Patience,
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

type clusterFixture struct {
	t   *testing.T
	hub *store.Workspace
	// dir is fakeNodeDir; root is the node's workspace.
	dir, root string
	repo      string
}

func newCluster(t *testing.T) *clusterFixture {
	t.Helper()
	hub, _ := consoleFixture(t, "shop")
	dir, err := filepath.EvalSymlinks(crewtest.ShortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	bin, agents := filepath.Join(dir, "bin"), filepath.Join(dir, "agents")
	for _, d := range []string{bin, agents} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linkTestBinary(t, filepath.Join(dir, "mate"))
	crewtest.WriteStandIn(t, agents, claude.KindClaude)
	for path, text := range map[string]string{
		filepath.Join(bin, "ssh"): strings.ReplaceAll(fakeSSH, "NODE", dir),
		// First on PATH, whatever /etc/profile does to it: no test may start
		// this machine's own.
		filepath.Join(bin, "claude"): "#!/bin/sh\nenv >'" + dir + "/agent-env'\nexec '" + agents + "/claude' \"$@\"\n",
		// Nothing asks for it.
		filepath.Join(bin, "herdr"): "#!/bin/sh\necho \"$*\" >>'" + dir + "/herdr-asked'\nexit 1\n",
		// What only an interactive login shell reads.
		filepath.Join(dir, ".profile"): "export ENV='" + dir + "/.shrc' PATH='" + bin + "':\"$PATH\"\n",
		filepath.Join(dir, ".shrc"):    "export FROM_LOGIN_SHELL=yes\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", dir)
	t.Setenv(claude.ClaudeConfigDirEnv, "")
	for _, flags := range []string{"-c", "-lc", "-lic"} {
		out, err := exec.Command("/bin/sh", flags, "command -v claude").Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != filepath.Join(bin, "claude") {
			t.Fatalf("sh %s finds the claude at %q, %v: a crew would run it", flags, got, err)
		}
	}
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
	f := &clusterFixture{t: t, hub: hub, dir: dir, root: filepath.Join(dir, "node ws"), repo: filepath.Join(hub.ProjectHome("shop"), "shop")}
	t.Cleanup(func() {
		f.endHosts()
		if asked := f.file("herdr-asked"); asked != "" {
			t.Errorf("herdr was asked:\n%s", asked)
		}
	})
	f.run("node", "add", "mini", "mini-host", "--root", "~/node ws", "--binary", filepath.Join(dir, "mate"))
	if err := hub.LoadConfig(); err != nil {
		t.Fatal(err)
	}
	return f
}

// linkTestBinary puts the test binary at path.
func linkTestBinary(t *testing.T, path string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if os.Link(exe, path) == nil {
		return
	}
	data, err := os.ReadFile(exe) // another file system
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

// try runs a mate command on the hub.
func (f *clusterFixture) try(args ...string) (string, error) {
	f.t.Helper()
	var out bytes.Buffer
	err := testCLI().run(append(args, "--workspace", f.hub.Root()), &out, &out)
	return out.String(), err
}

func (f *clusterFixture) run(args ...string) string {
	f.t.Helper()
	out, err := f.try(args...)
	if err != nil {
		f.t.Fatalf("mate %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (f *clusterFixture) spawn(crew string) string {
	f.t.Helper()
	path := filepath.Join(f.hub.Root(), crew+"-brief.md")
	if err := os.WriteFile(path, []byte(brieftest.Ship("do the thing")), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return f.run("crew", "spawn", "shop", crew, "--brief", path, "--node", "mini", "--harness", "claude")
}

// endHosts ends every crew host of the node.
func (f *clusterFixture) endHosts() {
	w, err := store.Open(f.root)
	if err != nil {
		return
	}
	ids, _ := w.CrewIDs("shop")
	for _, id := range ids {
		if _, err := crewhost.End(context.Background(), w.CrewDir("shop", id), time.Second); err != nil {
			f.t.Errorf("a host of crew %s stays behind: %v", id, err)
		}
	}
}

func (f *clusterFixture) nodeMeta(crew string) map[string]string {
	f.t.Helper()
	meta, err := f.node().ReadCrewMeta("shop", crew)
	if err != nil {
		f.t.Fatal(err)
	}
	return meta
}

// host is what the crew's host on the node answers, and whether one does.
func (f *clusterFixture) host(crew string) (crewhost.State, bool) {
	f.t.Helper()
	s, err := crewhost.Dial(f.node().CrewDir("shop", crew)).State(context.Background())
	return s, err == nil
}

// file is a file of the node's directory, empty when it is not there.
func (f *clusterFixture) file(name string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	return string(data)
}

// ran are the agents that ran on the node (crewtest.Hosts.Ran).
func (f *clusterFixture) ran() []string {
	f.t.Helper()
	var out []string
	for line := range strings.Lines(f.file("agents/ran")) {
		out = append(out, strings.TrimSpace(line))
	}
	return out
}

// touch makes or removes a switch in the node's directory.
func (f *clusterFixture) touch(name string, on bool) {
	f.t.Helper()
	path := filepath.Join(f.dir, name)
	err := os.Remove(path)
	if on {
		err = os.WriteFile(path, nil, 0o644)
	}
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *clusterFixture) node() *store.Workspace {
	f.t.Helper()
	w, err := store.Open(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	return w
}

// work is the crew on the node: a commit, a hand-back, a status line.
func (f *clusterFixture) work(crew, file, status string) string {
	f.t.Helper()
	w := f.node()
	wt := w.WorktreeDir("shop", crew)
	if err := os.WriteFile(filepath.Join(wt, file), []byte(status), 0o644); err != nil {
		f.t.Fatal(err)
	}
	f.git(wt, "add", file)
	f.git(wt, "commit", "-m", "add "+file)
	if err := os.WriteFile(w.CrewHandback("shop", crew), []byte("# Hand-back\n"+status+"\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
	f.say(crew, status)
	return f.git(wt, "rev-parse", "HEAD")
}

func (f *clusterFixture) say(crew, line string) {
	f.t.Helper()
	file, err := os.OpenFile(f.node().CrewStatus("shop", crew), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		f.t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(line + "\n"); err != nil {
		f.t.Fatal(err)
	}
}

func (f *clusterFixture) git(dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *clusterFixture) pull(crew string) {
	f.t.Helper()
	if _, err := spawn.PullCrew(context.Background(), f.hub, spawn.Deps{}, "shop", crew, "mini"); err != nil {
		f.t.Fatal(err)
	}
}

func (f *clusterFixture) status(crew string) string {
	f.t.Helper()
	data, err := os.ReadFile(f.hub.CrewStatus("shop", crew))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *clusterFixture) meta(crew string) map[string]string {
	f.t.Helper()
	meta, err := f.hub.ReadCrewMeta("shop", crew)
	if err != nil {
		f.t.Fatal(err)
	}
	return meta
}

// The whole life of a crew on a node: spawned there, its work and words
// copied here, merged here, closed on both.
func TestNodeCrewFromSpawnToMerge(t *testing.T) {
	f := newCluster(t)
	base := f.git(f.repo, "rev-parse", "main")
	if out := f.spawn("k3"); !strings.Contains(out, "spawned shop/k3: on node mini") {
		t.Fatalf("spawn printed %q", out)
	}
	meta := f.meta("k3")
	if meta[store.MetaNode] != "mini" || meta[spawn.MetaSessionID] != f.nodeMeta("k3")[spawn.MetaSessionID] {
		t.Fatalf("hub meta = %v", meta)
	}
	for _, key := range notTheHubs {
		if meta[key] != "" {
			t.Errorf("hub meta has %s=%s, which is the node's", key, meta[key])
		}
	}
	if got := f.git(f.node().WorktreeDir("shop", "k3"), "rev-parse", "HEAD"); got != base {
		t.Fatalf("the crew started from %s, want the hub's main %s", got, base)
	}
	if !exists(f.hub.CrewBrief("shop", "k3")) {
		t.Fatal("the hub has no copy of the brief")
	}

	head := f.work("k3", "a.txt", "wait-mate: ready")
	if err := f.hub.SetNodeError("mini", "make the next read ask", time.Now()); err != nil {
		t.Fatal(err)
	}
	if out := f.run("crew", "list", "shop", "--all"); !strings.Contains(out, "wait-mate") || !strings.Contains(out, "node mini") {
		t.Fatalf("crew list printed %q", out)
	}
	if got := f.git(f.repo, "rev-parse", "mate/k3"); got != head {
		t.Fatalf("the hub's branch is %s, want %s", got, head)
	}
	if data, _ := os.ReadFile(f.hub.CrewHandback("shop", "k3")); !strings.Contains(string(data), "ready") {
		t.Fatalf("hand-back = %q", data)
	}
	if out := f.run("diff", "shop", "k3"); !strings.Contains(out, "a.txt") {
		t.Fatalf("diff printed %q", out)
	}

	f.run("merge", "shop", "k3")
	if got := f.git(f.repo, "rev-parse", "main"); got != head {
		t.Fatalf("main is %s after the merge, want %s", got, head)
	}
	if state := f.meta("k3")[crewstate.MetaState]; state != spawn.CrewStateFinished {
		t.Fatalf("hub state = %q", state)
	}
	nodeMeta, err := f.node().ReadCrewMeta("shop", "k3")
	if err != nil || nodeMeta[crewstate.MetaState] != spawn.CrewStateFinished {
		t.Fatalf("node meta = %v, %v", nodeMeta, err)
	}
	if exists(f.node().WorktreeDir("shop", "k3")) {
		t.Fatal("the node kept the worktree")
	}

	// The id again: its old lines on the node are not this crew's.
	before := f.status("k3")
	f.spawn("k3")
	if got := f.git(f.node().WorktreeDir("shop", "k3"), "rev-parse", "HEAD"); got != head {
		t.Fatalf("the second crew started from %s, want the merged main %s", got, head)
	}
	if got := f.status("k3"); got != before {
		t.Fatalf("the hub copied old lines again: %q, had %q", got, before)
	}
}

// notTheHubs are the meta keys that say where a crew runs. On the hub's record
// of a crew on a node they would be read as this machine's.
var notTheHubs = []string{store.MetaCrewRunner, spawn.MetaAgent, store.MetaCrewPID, store.MetaCrewSocket,
	spawn.MetaPane, spawn.MetaTab, spawn.MetaSession, spawn.MetaWorktree}

// A crew on a node runs in a host there, whatever the settings of either
// machine say, and nothing on the hub takes that host for one of its own.
func TestNodeCrewRunsInAHostWhateverTheSettingsSay(t *testing.T) {
	f := newCluster(t)
	f.run("project", "crew-runner", "shop", "herdr")
	if out := f.spawn("k3"); strings.Contains(out, "pane") || strings.Contains(out, "Herdr") {
		t.Fatalf("spawn printed %q", out)
	}
	cfg, err := f.node().LoadProject("shop")
	if err != nil {
		t.Fatal(err)
	}
	cfg.CrewRunner = store.CrewRunnerHerdr
	if err := f.node().SaveProject("shop", cfg); err != nil {
		t.Fatal(err)
	}
	if err := f.node().SetCrewRunner(store.CrewRunnerHerdr); err != nil {
		t.Fatal(err)
	}
	f.spawn("k4")
	for _, crew := range []string{"k3", "k4"} {
		meta := f.nodeMeta(crew)
		if s, ok := f.host(crew); !ok || !store.CrewDirect(meta) || meta[store.MetaCrewPID] != strconv.Itoa(s.PID) || meta[spawn.MetaPane] != "" {
			t.Errorf("%s: host %+v, %v, node meta = %v", crew, s, ok, meta)
		}
		hub := f.meta(crew)
		for _, key := range notTheHubs {
			if v, ok := hub[key]; ok {
				t.Errorf("%s: the hub's meta has %s=%q", crew, key, v)
			}
		}
	}
	if asked := spawn.CrewHostLiveness(context.Background(), f.hub); len(asked) != 0 {
		t.Errorf("the hub asked for hosts of its own: %v", asked)
	}
}

// The ssh that starts a crew ends by itself, and the crew does not end with
// it: the host is in a session of its own, holds nothing of the connection,
// and gives the agent what the user's own login shell would.
func TestNodeCrewHostOutlivesTheConnectionThatStartedIt(t *testing.T) {
	f := newCluster(t)
	f.spawn("k1") // the repo is there, and the hub's base
	c, err := node.Dial(f.hub, "mini")
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(node.SpawnRequest{Project: "shop", Crew: "k3", Repo: "shop", ID: "1", Base: "main",
		Harness: "claude", Brief: brieftest.Ship("do the thing"), Task: "t", Delivery: crewstate.DeliveryLocal})
	if err != nil {
		t.Fatal(err)
	}
	req, err := json.Marshal(node.Request{Protocol: node.Protocol, Cluster: c.Cluster, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	// Not by node.Client, which hangs up once it has the answer. Wait returns
	// when nothing holds the connection's output any more.
	ssh := exec.Command("ssh", "-T", "mini-host", `exec "$SHELL" -lc '`+filepath.Join(f.dir, "mate")+` node serve --root "$HOME/node ws" spawn'`)
	ssh.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var out bytes.Buffer
	ssh.Stdin, ssh.Stdout, ssh.Stderr = bytes.NewReader(req), &out, &out
	if err := ssh.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- ssh.Wait() }()
	select {
	case err := <-ended:
		if err != nil || !strings.Contains(out.String(), `"brief_delivered":true`) {
			t.Fatalf("ssh = %v, %s", err, out.String())
		}
	case <-time.After(crewtest.Patience):
		_ = syscall.Kill(-ssh.Process.Pid, syscall.SIGKILL)
		t.Fatalf("the ssh of a spawn does not end: %s", out.String())
	}
	// What sshd's own end may do to those it started.
	_ = syscall.Kill(-ssh.Process.Pid, syscall.SIGHUP)
	s, ok := f.host("k3")
	if !ok || !s.Briefed {
		t.Fatalf("the crew's host went with the connection: %+v", s)
	}
	if group, err := syscall.Getpgid(s.PID); err != nil || group != s.PID {
		t.Errorf("the host %d is in group %d, %v; want its own", s.PID, group, err)
	}
	env := f.file("agent-env")
	if !strings.Contains(env, "FROM_LOGIN_SHELL=yes\n") {
		t.Errorf("the agent has not the environment of a login shell:\n%s", env)
	}
	if strings.Contains(env, "SSH_CLIENT=") || strings.Contains(env, "SSH_CONNECTION=") {
		t.Errorf("the agent's environment names the connection:\n%s", env)
	}
}

// A connection that breaks under a spawn leaves the hub not knowing. The node
// goes on, the hub finds the crew at its next look, and nobody starts another.
func TestNodeSpawnGoesOnWhenTheConnectionBreaks(t *testing.T) {
	f := newCluster(t)
	f.touch("cut", true)
	path := filepath.Join(f.hub.Root(), "brief.md")
	if err := os.WriteFile(path, []byte(brieftest.Ship("do the thing")), 0o644); err != nil {
		t.Fatal(err)
	}
	spawnAgain := []string{"crew", "spawn", "shop", "k3", "--brief", path, "--node", "mini", "--harness", "claude"}
	if out, err := f.try(spawnAgain...); err == nil || !strings.Contains(err.Error(), "may be running on node mini") {
		t.Fatalf("spawn = %v, %s", err, out)
	}
	f.touch("cut", false)
	if state := f.meta("k3")[crewstate.MetaState]; state != spawn.CrewStateSpawned {
		t.Fatalf("the hub calls the crew %q", state)
	}
	if out, err := f.try(spawnAgain...); err == nil || !strings.Contains(err.Error(), "runs on node mini; stop it first") {
		t.Fatalf("a second spawn = %v, %s", err, out)
	}
	waitForNode(t, "the node to finish the spawn", func() bool { return f.nodeMeta("k3")[store.MetaCrewPID] != "" })
	f.pull("k3")
	if hub := f.meta("k3"); hub[spawn.MetaSessionID] == "" || hub[spawn.MetaSessionID] != f.nodeMeta("k3")[spawn.MetaSessionID] {
		t.Errorf("hub meta = %v", hub)
	}
	f.say("k3", "working: on it")
	f.pull("k3")
	if got := f.status("k3"); !strings.Contains(got, "working: on it") {
		t.Errorf("status = %q", got)
	}
	if s, ok := f.host("k3"); !ok || !s.Briefed || len(f.ran()) != 1 {
		t.Errorf("host = %+v, %v; agents %q", s, ok, f.ran())
	}
}

// What the hub's commands say to a crew in the middle of a turn reaches its
// host on the node, and what they ask is answered there.
func TestNodeCrewIsSpokenToInTheMiddleOfATurn(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	dir := f.node().CrewDir("shop", "k3")
	crewtest.Say(t, dir, "work on", crewhost.StatusWorking)
	if out := f.run("state", "shop", "k3"); !strings.Contains(out, "host") || strings.Contains(out, "gone") {
		t.Errorf("state printed %q", out)
	}
	if out := f.run("send", "shop", "k3", "use blue", "--from", "mate"); !strings.Contains(out, "the agent has it") {
		t.Errorf("send printed %q", out)
	}
	if told := f.file("agents/told"); !strings.HasSuffix(told, "use blue\n") {
		t.Errorf("the agent was told %q", told)
	}
	if out := f.run("peek", "shop", "k3"); !strings.Contains(out, "> work on") || !strings.Contains(out, "use blue") || !strings.Contains(out, "now: ") {
		t.Errorf("peek printed %q", out)
	}
	var said bytes.Buffer
	if err := cmdBrief([]string{"append", "shop", "k3", "--workspace", f.hub.Root()}, strings.NewReader("Make it red."), &said, &said); err != nil ||
		!strings.Contains(said.String(), "the agent has it") {
		t.Errorf("brief append = %v, %q", err, said.String())
	}
	if data, _ := os.ReadFile(f.hub.CrewBrief("shop", "k3")); !strings.Contains(string(data), "Make it red.") {
		t.Errorf("the hub's brief = %q", data)
	}

	// A message to one that has handed back opens a fresh session there.
	f.say("k3", "wait-mate: ready")
	old, _ := f.host("k3")
	if out := f.run("send", "shop", "k3", "fix F1", "--from", "mate"); !strings.Contains(out, "fresh session 2 for shop/k3") {
		t.Errorf("send to a resting crew printed %q", out)
	}
	if s, ok := f.host("k3"); !ok || s.PID == old.PID || len(f.ran()) != 2 {
		t.Errorf("host = %+v, %v; agents %q", s, ok, f.ran())
	}
	if got := f.meta("k3")[spawn.MetaSessions]; got != "2" {
		t.Errorf("the hub counts %s sessions", got)
	}
}

// The node's own core starts a crew whose host was killed again, on its
// session. The hub has nothing to do with it: its core, which runs beside,
// starts nobody, and its copy follows.
func TestNodeCoreStartsAKilledCrewHostAgainAndTheHubFollows(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	first, ok := f.host("k3")
	if !ok {
		t.Fatal("no host")
	}
	launched := f.meta("k3")[spawn.MetaLaunchedAt]
	time.Sleep(time.Second) // launched_at has seconds
	for _, w := range []*store.Workspace{f.hub, f.node()} {
		e := core.New(core.Options{Workspace: w, Spawn: fakeNodeDeps(f.dir), Stderr: io.Discard})
		if err := e.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		defer e.Stop()
	}
	if err := syscall.Kill(first.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitForNode(t, "the crew to run again", func() bool {
		s, ok := f.host("k3")
		return ok && s.PID != first.PID && s.Briefed
	})
	waitForNode(t, "the hub's copy", func() bool {
		now := f.meta("k3")[spawn.MetaLaunchedAt]
		return now != launched && now == f.nodeMeta("k3")[spawn.MetaLaunchedAt]
	})
	hub := f.meta("k3")
	if hub[spawn.MetaSessions] != "1" || hub[spawn.MetaSessionID] != first.SessionID {
		t.Errorf("hub meta = %v, want session %s still", hub, first.SessionID)
	}
	for _, key := range notTheHubs {
		if v, ok := hub[key]; ok {
			t.Errorf("the hub's meta has %s=%q", key, v)
		}
	}
	if ran := f.ran(); len(ran) != 2 || ran[1] != ran[0]+" resumed" {
		t.Errorf("agents = %q, want the second on the first's session", ran)
	}
	if exists(crewhost.SocketPath(f.hub.CrewDir("shop", "k3"))) || exists(crewhost.OutputPath(f.hub.CrewDir("shop", "k3"))) {
		t.Error("the hub started a host")
	}
}

// A crew id used again: until the new crew is up the node still answers with
// the old, closed one, and the hub must not close the new one on its word.
func TestNodeRecordOfAnEarlierCrewIsNotTheNewOnes(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	f.run("crew", "stop", "shop", "k3")
	coming := map[string]string{
		store.MetaNode: "mini", store.MetaRepo: "shop", spawn.MetaBranch: "mate/k3", store.MetaHubSpawn: "the-next",
		crewstate.MetaState: spawn.CrewStateSpawned, spawn.MetaStartedAt: time.Now().Format(time.RFC3339),
	}
	if err := f.hub.WriteCrewMeta("shop", "k3", coming); err != nil {
		t.Fatal(err)
	}
	f.pull("k3")
	if state := f.meta("k3")[crewstate.MetaState]; state != spawn.CrewStateSpawned {
		t.Fatalf("the earlier crew's end closed the new one: state %q", state)
	}
	// Long after, a crew the node still does not have never came up.
	coming[spawn.MetaStartedAt] = time.Now().Add(-time.Hour).Format(time.RFC3339)
	if err := f.hub.WriteCrewMeta("shop", "k3", coming); err != nil {
		t.Fatal(err)
	}
	f.pull("k3")
	if state := f.meta("k3")[crewstate.MetaState]; state != spawn.CrewStateFailed {
		t.Fatalf("a spawn that never came up is still %q", state)
	}
}

// A crew the node closed by itself, as its budget daemon does, is closed on
// the hub, whose copy of the landed branch does not block the id.
func TestNodeClosingACrewClosesItOnTheHub(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	if _, err := spawn.ServeStop(context.Background(), f.node(), fakeNodeDeps(f.dir), node.StopRequest{
		Project: "shop", Crew: "k3", Head: f.git(f.repo, "rev-parse", "mate/k3"),
	}); err != nil {
		t.Fatal(err)
	}
	f.pull("k3")
	if state := f.meta("k3")[crewstate.MetaState]; state != spawn.CrewStateFinished {
		t.Fatalf("hub state = %q", state)
	}
	f.spawn("k3")
}

// A relaunched crew is still the one the hub spawned, and goes on speaking.
// Its earlier agent ends first.
func TestNodeCrewRelaunchKeepsTheRecord(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	old, _ := f.host("k3")
	f.touch("no-core", true)
	if out := f.run("crew", "relaunch", "shop", "k3"); !strings.Contains(out, "relaunched shop/k3: agent crew-k3 on node mini (") ||
		!strings.Contains(out, "the previous agent was stopped") || strings.Contains(out, "pane") ||
		!strings.Contains(out, "warning: the node's core did not start, so nothing watches the crew there: no core today") {
		t.Errorf("relaunch printed %q", out)
	}
	if s, ok := f.host("k3"); !ok || s.PID == old.PID || !s.Briefed || syscall.Kill(old.AgentPID, 0) == nil || len(f.ran()) != 2 {
		t.Errorf("host = %+v, %v after %+v; agents %q", s, ok, old, f.ran())
	}
	f.say("k3", "working: again")
	f.pull("k3")
	if got := f.status("k3"); !strings.Contains(got, "working: again") {
		t.Fatalf("status after the relaunch = %q", got)
	}
	if got := f.meta("k3"); got[spawn.MetaSessions] != "2" {
		t.Fatalf("hub meta after the relaunch = %v, want sessions=2", got)
	}
}

// A project is not dropped while a crew of it may still run on a node.
func TestRemoveProjectStopsItsNodeCrews(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	f.work("k3", "a.txt", "working: on it")
	remove := func() error {
		_, err := spawn.RemoveProject(context.Background(), f.hub, fakeNodeDeps(f.dir), "shop", spawn.RemoveProjectOptions{})
		return err
	}
	if err := remove(); err == nil {
		t.Fatal("the project was removed under a crew with unlanded work")
	}
	f.git(f.repo, "merge", "--ff-only", "mate/k3")
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	if exists(f.node().WorktreeDir("shop", "k3")) {
		t.Fatal("the crew on the node was left behind")
	}
}

// Work the node has and the hub has not merged is never thrown away unasked.
func TestNodeCrewStopRefusesUnlandedWork(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	f.work("k3", "a.txt", "working: on it")
	if out, err := f.try("crew", "stop", "shop", "k3"); err == nil || !strings.Contains(err.Error(), "nothing was stopped") {
		t.Fatalf("stop = %v, %s", err, out)
	}
	// Dirty alone is enough.
	f.git(f.repo, "merge", "--ff-only", "mate/k3")
	if err := os.WriteFile(filepath.Join(f.node().WorktreeDir("shop", "k3"), "b.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.try("crew", "stop", "shop", "k3"); err == nil || !strings.Contains(err.Error(), "1 dirty") {
		t.Fatalf("stop of a dirty worktree = %v", err)
	}
	// A crew that moved after the hub looked is not stopped either.
	if _, err := spawn.ServeStop(context.Background(), f.node(), spawn.Deps{}, node.StopRequest{Project: "shop", Crew: "k3", Head: "old"}); err == nil {
		t.Fatal("the node stopped a crew the hub's decision did not see")
	}
	host, ok := f.host("k3")
	if !ok || len(f.ran()) != 1 {
		t.Fatalf("a refused stop touched the agent: %+v, agents %q", host, f.ran())
	}
	// A line its agent never took is not lost without a word.
	f.touch("agents/hold", true)
	crewtest.Say(t, f.node().CrewDir("shop", "k3"), "work on", crewhost.StatusWorking)
	if out := f.run("send", "shop", "k3", "use blue"); !strings.Contains(out, "its host keeps it") {
		t.Errorf("send printed %q", out)
	}
	if out := f.run("crew", "stop", "shop", "k3", "--discard"); !strings.Contains(out, "1 line(s) its agent never took") || !strings.Contains(out, "use blue") || strings.Contains(out, "tab") {
		t.Errorf("stop printed %q", out)
	}
	if _, ok := f.host("k3"); ok || syscall.Kill(host.PID, 0) == nil || syscall.Kill(host.AgentPID, 0) == nil {
		t.Errorf("the host %d or its agent %d still runs", host.PID, host.AgentPID)
	}
	if exists(f.node().WorktreeDir("shop", "k3")) || f.meta("k3")[crewstate.MetaState] != spawn.CrewStateFailed {
		t.Fatalf("after --discard: meta %v", f.meta("k3"))
	}
	if exists, _ := gitx.New().BranchExists(context.Background(), f.repo, "mate/k3"); exists {
		t.Fatal("the hub kept the discarded branch")
	}
}

func TestUnreachableNodeRefusesAndSaysHowOldTheCopyIs(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	f.work("k3", "a.txt", "wait-mate: ready")
	f.pull("k3")
	f.touch("down", true)
	if err := f.hub.SetNodeError("mini", "gone", time.Now()); err != nil {
		t.Fatal(err)
	}
	if out := f.run("wake", "shop", "--peek"); !strings.Contains(out, "node mini could not be read") || !strings.Contains(out, "Connection refused") {
		t.Fatalf("wake printed %q", out)
	}
	for _, args := range [][]string{
		{"merge", "shop", "k3"},
		{"crew", "stop", "shop", "k3", "--discard"},
		{"crew", "relaunch", "shop", "k3"},
		{"send", "shop", "k3", "hello"},
		{"review", "shop", "k3", "--id", "r1"},
		{"node", "remove", "mini"},
	} {
		if out, err := f.try(args...); err == nil {
			t.Errorf("mate %v went through: %s", args, out)
		}
	}
	if state := f.meta("k3")[crewstate.MetaState]; state != spawn.CrewStateSpawned {
		t.Fatalf("an unreachable crew's state became %q", state)
	}
	f.run("node", "remove", "mini", "--abandon")
	if state := f.meta("k3")[crewstate.MetaState]; state != spawn.CrewStateFailed {
		t.Fatalf("after --abandon state = %q", state)
	}
	if exists, _ := gitx.New().BranchExists(context.Background(), f.repo, "mate/k3"); !exists {
		t.Fatal("--abandon threw the fetched branch away")
	}
}

// The core's loop brings each line once, across a lost connection, and never
// before the commit it speaks of.
func TestNodeLoopSurvivesALostConnection(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	loop := &node.Loop{WS: f.hub, Git: gitx.New()}
	if err := loop.Start(ctx); err != nil {
		t.Fatal(err)
	}
	stopped := false
	defer func() {
		if !stopped {
			loop.Stop()
		}
	}()
	start := f.status("k3")
	head := f.work("k3", "a.txt", "wait-mate: one")
	waitForNode(t, "the first line", func() bool { return f.status("k3") == start+"wait-mate: one\n" })
	if got := f.git(f.repo, "rev-parse", "mate/k3"); got != head {
		t.Fatalf("the line came before its commit: branch %s, want %s", got, head)
	}
	loop.Stop()
	f.touch("down", true)
	f.say("k3", "working: two")
	loop = &node.Loop{WS: f.hub, Git: gitx.New()}
	if err := loop.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitForNode(t, "the node to be unreachable", func() bool {
		st, _ := f.hub.ReadNodeState("mini")
		return st.Unreachable()
	})
	f.say("k3", "working: three")
	f.touch("down", false)
	waitForNode(t, "the lines written meanwhile", func() bool { return strings.Contains(f.status("k3"), "three") })
	f.pull("k3")
	if got, want := f.status("k3"), start+"wait-mate: one\nworking: two\nworking: three\n"; got != want {
		t.Fatalf("status = %q, want %q", got, want)
	}
	loop.Stop()
	stopped = true
}

func waitForNode(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited 30s for %s", what)
}

// What is said to a crew is typed by the node's own mate, word for word, and
// recorded on the hub, whose box then shows a question answered.
func TestSendReachesTheNodesMate(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >'" + f.dir + "/args'\necho \"role=$MATE_AGENT_ROLE\"\n"
	if err := os.WriteFile(filepath.Join(f.dir, "self"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	text := `it's "done"; $(touch x) -- go`
	if out := f.run("send", "shop", "k3", text, "--from", "mate"); !strings.Contains(out, "role=mate") {
		t.Fatalf("send printed %q", out)
	}
	args, err := os.ReadFile(filepath.Join(f.dir, "args"))
	if err != nil || !strings.HasSuffix(string(args), "\nshop\nk3\n"+text+"\n") {
		t.Fatalf("the node's mate got %q, %v", args, err)
	}
	sent, err := os.ReadFile(f.hub.SentLog("shop"))
	if err != nil || !strings.Contains(string(sent), "it's") {
		t.Fatalf("sent.log = %q, %v", sent, err)
	}
	if err := os.Remove(filepath.Join(f.dir, "self")); err != nil {
		t.Fatal(err)
	}
	if out := f.run("peek", "shop", "k3"); !strings.Contains(out, "> "+spawn.BriefPrompt(f.node().CrewBrief("shop", "k3"))) {
		t.Fatalf("peek printed %q", out)
	}
}

// A hub and a node of different versions refuse each other in one sentence,
// before either changes anything. A crew that is there stays open.
func TestHubAndNodeOfDifferentVersionsRefuseEachOther(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	before := f.meta("k3")

	// The node that an older hub meets.
	c, err := node.Dial(f.hub, "mini")
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{node.OpPrepare, node.OpRepo, node.OpSpawn, node.OpStop, node.OpRelaunch, node.OpCLI, node.OpSync, node.OpStream} {
		var out bytes.Buffer
		serve := exec.Command(filepath.Join(f.dir, "mate"), "node", "serve", "--root", f.root, op)
		serve.Stdin = strings.NewReader(`{"protocol":2,"cluster":"` + c.Cluster + `","body":{"project":"shop","crew":"k3","discard":true}}`)
		serve.Stdout = &out
		if err := serve.Run(); err != nil || !strings.Contains(out.String(), `"protocol":3,`) ||
			!strings.Contains(out.String(), "the hub speaks protocol 2 and this node 3: install the same mate on both") {
			t.Errorf("%s = %v, %s", op, err, out.String())
		}
	}

	// The hub that meets an older node, whose mate says what this one said
	// then.
	older := "#!/bin/sh\ncat >/dev/null\n" + `echo 'MATE-NODE {"protocol":2,"code":"state_conflict","error":"the hub speaks protocol 3 and this node 2: install the same mate on both"}'` + "\n"
	if err := os.Rename(filepath.Join(f.dir, "mate"), filepath.Join(f.dir, "mate-now")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "mate"), []byte(older), 0o755); err != nil {
		t.Fatal(err)
	}
	brief := filepath.Join(f.hub.Root(), "k3-brief.md")
	for _, args := range [][]string{
		{"node", "check", "mini"},
		{"crew", "spawn", "shop", "k4", "--brief", brief, "--node", "mini", "--harness", "claude"},
		{"crew", "stop", "shop", "k3", "--discard"},
		{"crew", "relaunch", "shop", "k3"},
		{"send", "shop", "k3", "hello"},
		{"peek", "shop", "k3"},
		{"state", "shop", "k3"},
		{"merge", "shop", "k3"},
	} {
		if out, err := f.try(args...); err == nil || !strings.Contains(err.Error(), "node mini speaks protocol 2 and this mate 3: install the same mate on both") {
			t.Errorf("mate %v = %v, %s", args, err, out)
		}
	}
	if after := f.meta("k3"); !maps.Equal(before, after) {
		t.Errorf("hub meta = %v, had %v", after, before)
	}
	if exists(f.hub.CrewMeta("shop", "k4")) {
		t.Error("a crew is recorded that the node never heard of")
	}
	if s, ok := f.host("k3"); !ok || len(f.ran()) != 1 {
		t.Errorf("host = %+v, %v; agents %q", s, ok, f.ran())
	}
}

// A machine without Herdr is a whole node.
func TestNodeCheckAsksForNoHerdr(t *testing.T) {
	f := newCluster(t)
	if err := os.Remove(filepath.Join(f.dir, "bin", "herdr")); err != nil {
		t.Fatal(err)
	}
	path := "export PATH='" + filepath.Join(f.dir, "bin") + ":/usr/bin:/bin'\n"
	if err := os.WriteFile(filepath.Join(f.dir, ".profile"), []byte(path), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/bin/sh", "-lc", "command -v herdr").Output(); err == nil {
		t.Fatalf("the node still finds herdr, at %s", out)
	}
	if out := f.run("node", "check", "mini"); strings.Contains(out, "missing") || !strings.Contains(out, "harnesses: claude\n") {
		t.Errorf("node check printed %q", out)
	}
}

// The console's stage has no pane for a crew on a node, and says what there
// is instead.
func TestConsoleStageOfANodeCrewNamesPeekAndSend(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	_, err := stageArgv(f.hub, "mate", console.StageTarget{Kind: console.StageCrew, ProjectID: "shop", ID: "k3"})
	if err == nil || !strings.Contains(err.Error(), "mate peek shop k3") || !strings.Contains(err.Error(), "mate send shop k3") || strings.Contains(err.Error(), "herdr") {
		t.Errorf("err = %v", err)
	}
}

func TestNodeServeRefusesAnotherHub(t *testing.T) {
	f := newCluster(t)
	cfg, err := f.hub.Node("mini")
	if err != nil {
		t.Fatal(err)
	}
	stranger := node.Client{Config: cfg, Cluster: "somebody-else"}
	for _, op := range []string{node.OpPrepare, node.OpSync, node.OpStop, node.OpCLI} {
		if err := stranger.Call(context.Background(), op, struct{}{}, nil); err == nil {
			t.Errorf("%s was answered to another hub", op)
		}
	}
	own, err := node.Dial(f.hub, "mini")
	if err != nil {
		t.Fatal(err)
	}
	if err := own.Call(context.Background(), node.OpCLI, node.CLIRequest{Args: []string{"node", "remove", "x"}}, nil); err == nil {
		t.Error("the hub ran a command outside the list")
	}
}

// A crew whose copy cannot be written holds up nobody else on its node, says
// so, and catches up by itself once it can.
func TestNodeCrewThatCannotBeCopiedHoldsUpNoOther(t *testing.T) {
	f := newCluster(t)
	f.spawn("a1")
	f.spawn("b2")
	f.git(f.repo, "checkout", "-q", "mate/a1") // git fetches into no branch checked out here
	f.work("a1", "a.txt", "wait-mate: a")
	f.work("b2", "b.txt", "wait-mate: b")
	loop := &node.Loop{WS: f.hub, Git: gitx.New()}
	if err := loop.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer loop.Stop()
	waitForNode(t, "the healthy crew's hand-back", func() bool { return strings.Contains(f.status("b2"), "wait-mate: b") })
	waitForNode(t, "the stuck copy's reason", func() bool {
		cur, _ := f.hub.ReadNodeCursor("shop", "a1")
		return strings.Contains(cur.Error, "checked out")
	})
	if strings.Contains(f.status("a1"), "wait-mate") {
		t.Fatal("a hand-back was shown without its commit")
	}
	if st, _ := f.hub.ReadNodeState("mini"); st.Unreachable() {
		t.Fatalf("the node is called unreachable for one crew: %s", st.Error)
	}
	if out := f.run("crew", "list", "shop"); !strings.Contains(out, "node mini answers") || !strings.Contains(out, "shop/a1") {
		t.Fatalf("crew list does not say the copy is old: %q", out)
	}
	f.git(f.repo, "checkout", "-q", "main")
	waitForNode(t, "the stuck crew's hand-back", func() bool { return strings.Contains(f.status("a1"), "wait-mate: a") })
	waitForNode(t, "the reason to clear", func() bool {
		cur, _ := f.hub.ReadNodeCursor("shop", "a1")
		return cur.Error == ""
	})
}

// The console's and Office's reply goes the way `mate send` does: a crew told
// to rebase finds the hub's main as it is now.
func TestTellNodeBringsTheDefaultBranchFirst(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	if err := os.WriteFile(filepath.Join(f.dir, "self"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.git(f.repo, "commit", "--allow-empty", "-m", "main moves on")
	e := core.New(core.Options{Workspace: f.hub, Spawn: fakeNodeDeps(f.dir)})
	if _, err := e.Act(context.Background(), coreapi.ActionRequest{
		Action: coreapi.ActionReply, Target: "shop", TargetKind: "project", Crew: "k3", Input: "rebase onto main",
	}); err != nil {
		t.Fatal(err)
	}
	want := f.git(f.repo, "rev-parse", "main")
	if got := f.git(filepath.Join(f.node().ProjectHome("shop"), "shop"), "rev-parse", "main"); got != want {
		t.Fatalf("the node's main is %s when the crew is told to rebase, want %s", got, want)
	}
	if sent, _ := os.ReadFile(f.hub.SentLog("shop")); strings.Count(string(sent), "rebase onto main") != 1 {
		t.Fatalf("sent.log = %q, want the reply once", sent)
	}
}

// What a node's crew spent is not known here, and is never shown as nothing.
func TestTokensOfANodeCrewAreUnknownNotZero(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	f.work("k3", "a.txt", "wait-mate: ready")
	f.run("merge", "shop", "k3")
	record, _ := os.ReadFile(f.hub.CrewLearning("shop", "k3"))
	if !strings.Contains(string(record), "unknown: k3 ran on node mini") {
		t.Errorf("learning record = %q", record)
	}
	f.run("reindex")
	out := f.run("usage", "shop")
	if !strings.Contains(out, "not in the total: 1 crew(s) that ran on a node") || !strings.Contains(out, "k3 (mini)") {
		t.Errorf("usage printed %q", out)
	}
	h, err := db.OpenRead(f.hub)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	s, err := dashboard.New(dashboard.Options{Workspace: f.hub, DB: h})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string, into any) {
		t.Helper()
		rec, req := httptest.NewRecorder(), httptest.NewRequest("GET", path, nil)
		req.Host = "127.0.0.1"
		s.Handler().ServeHTTP(rec, req)
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil || rec.Code != 200 {
			t.Fatalf("%s: %d %v %s", path, rec.Code, err, rec.Body)
		}
	}
	var page dashboard.ProjectResponse
	get("/api/projects/shop", &page)
	if len(page.Tasks) != 1 || page.Tasks[0].Node != "mini" || page.Tasks[0].Tokens != nil || page.Tasks[0].TokensWithReviews != nil {
		t.Errorf("tasks = %+v, want k3 on mini with no tokens", page.Tasks)
	}
	var board dashboard.BoardResponse
	get("/api/board", &board)
	if today := board.Total[len(board.Total)-1]; today.Closed["finished"] != 1 || today.DoneUnmeasured != 1 {
		t.Errorf("board = %+v, want one finished and it unmeasured", today)
	}
	var trend dashboard.BoardTrendResponse
	get("/api/board/trend", &trend)
	if b := trend.Buckets[len(trend.Buckets)-1]; b.Done != 1 || b.DoneUnmeasured != 1 || b.Started.DoneUnmeasured != 1 {
		t.Errorf("trend = %+v, want one done and it unmeasured", b)
	}
}
