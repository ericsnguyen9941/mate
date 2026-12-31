package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/core"
	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/dashboard"
	"github.com/nguyenngocanh94/mate/internal/db"
	"github.com/nguyenngocanh94/mate/internal/gitx"
	"github.com/nguyenngocanh94/mate/internal/node"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// These tests run a hub and a node as two workspaces on this machine. `ssh`
// is a script that runs the command here, so the login shell, the quoting,
// `mate node serve` in a process of its own, and git over that ssh are real.
// The node's Herdr is the fake one, new in each process: an agent spawned in
// one request is gone in the next. No other machine is involved.

// fakeNodeEnv names the directory of the test's node: its presence makes the
// test binary the node's mate, `down` in it makes ssh fail, and an executable
// `self` in it stands in for the mate a CLIRequest runs.
const fakeNodeEnv = "MATE_TEST_NODE"

const fakeSSH = `#!/bin/sh
if [ -e "$MATE_TEST_NODE/down" ]; then echo "connect to host: Connection refused" >&2; exit 255; fi
while :; do
  case "$1" in
    -o) shift 2 ;;
    -T) shift ;;
    *) break ;;
  esac
done
shift
# A login shell greets; the plain one git gets does not.
case "$1" in *-lc*) echo "Welcome to the node" ;; esac
exec /bin/sh -c "$*"
`

func fakeNodeMain(args []string) int {
	dir := os.Getenv(fakeNodeEnv)
	if len(args) < 2 || args[0] != "node" || args[1] != "serve" {
		return testCLI().mainRun(args, os.Stdout, os.Stderr)
	}
	s := nodeServer{
		deps:      func(*store.Workspace, io.Writer) spawn.Deps { return fakeNodeDeps(dir) },
		startCore: func(*store.Workspace) error { return nil },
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
		Sleep: func(context.Context, time.Duration) error { return nil },
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

type clusterFixture struct {
	t   *testing.T
	hub *store.Workspace
	// dir is fakeNodeEnv's; root is the node's workspace.
	dir, root string
	repo      string
}

func newCluster(t *testing.T) *clusterFixture {
	t.Helper()
	hub, _ := consoleFixture(t, "shop")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(fakeSSH), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", dir)
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
	t.Setenv(fakeNodeEnv, dir)
	f := &clusterFixture{t: t, hub: hub, dir: dir, root: filepath.Join(dir, "node ws"), repo: filepath.Join(hub.ProjectHome("shop"), "shop")}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f.run("node", "add", "mini", "mini-host", "--root", "~/node ws", "--binary", exe)
	if err := hub.LoadConfig(); err != nil {
		t.Fatal(err)
	}
	return f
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
	return f.run("crew", "spawn", "shop", crew, "--brief", path, "--node", "mini")
}

func (f *clusterFixture) node() *store.Workspace {
	f.t.Helper()
	w, err := store.Open(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	return w
}

func (f *clusterFixture) down(down bool) {
	f.t.Helper()
	path := filepath.Join(f.dir, "down")
	if !down {
		if err := os.Remove(path); err != nil {
			f.t.Fatal(err)
		}
		return
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		f.t.Fatal(err)
	}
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
	if meta[store.MetaNode] != "mini" || meta[node.MetaNodeAgent] == "" {
		t.Fatalf("hub meta = %v", meta)
	}
	for _, key := range []string{spawn.MetaAgent, spawn.MetaPane, spawn.MetaWorktree, spawn.MetaSession} {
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

// A direct crew needs its host on the machine that watches it, so one on a
// node runs in a pane there, whatever the settings of either machine say.
func TestNodeCrewRunsInAPaneAndSaysSo(t *testing.T) {
	f := newCluster(t)
	f.run("project", "crew-runner", "shop", "direct")
	if out := f.spawn("k3"); !strings.Contains(out, "crew_runner is for the crews of this machine") {
		t.Fatalf("spawn printed %q", out)
	}
	cfg, err := f.node().LoadProject("shop")
	if err != nil {
		t.Fatal(err)
	}
	cfg.CrewRunner = store.CrewRunnerDirect
	if err := f.node().SaveProject("shop", cfg); err != nil {
		t.Fatal(err)
	}
	if err := f.node().SetCrewRunner(store.CrewRunnerDirect); err != nil {
		t.Fatal(err)
	}
	f.spawn("k4")
	for _, crew := range []string{"k3", "k4"} {
		meta, err := f.node().ReadCrewMeta("shop", crew)
		if err != nil || meta[spawn.MetaPane] == "" || store.CrewDirect(meta) || store.CrewDirect(f.meta(crew)) {
			t.Errorf("%s: node meta = %v, %v", crew, meta, err)
		}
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
func TestNodeCrewRelaunchKeepsTheRecord(t *testing.T) {
	f := newCluster(t)
	f.spawn("k3")
	f.run("crew", "relaunch", "shop", "k3")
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
	f.run("crew", "stop", "shop", "k3", "--discard")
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
	f.down(true)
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
	f.down(true)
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
	f.down(false)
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
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >\"$MATE_TEST_NODE/args\"\necho \"role=$MATE_AGENT_ROLE\"\n"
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
	f.say("k3", "working: here")
	if out := f.run("peek", "shop", "k3"); !strings.Contains(out, "working: here") {
		t.Fatalf("peek printed %q", out)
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
