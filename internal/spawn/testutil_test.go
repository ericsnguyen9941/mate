package spawn_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/harness/codex"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// newWorkspace creates a workspace with one registered git project. It is
// the fixture every test in this package starts from: `store.Init`, a real
// `git init` repository under the project's directory (`<root>/<p>/<p>`), and
// the registration between them.
func newWorkspace(t *testing.T, project string) *store.Workspace {
	t.Helper()
	return newWorkspaceIn(t, t.TempDir(), project)
}

func newWorkspaceIn(t *testing.T, root, project string) *store.Workspace {
	t.Helper()
	w, err := store.Init(root, store.Defaults{})
	if err != nil {
		t.Fatalf("store.Init: %v", err)
	}
	repo := filepath.Join(w.ProjectHome(project), project)
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInit(t, repo)
	if err := w.AddProject(project, store.ProjectConfig{Repos: []store.RepoConfig{{Path: repo, DefaultBranch: "main"}}}); err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	return w
}

// TestMain keeps the launches of every test off the config directory that the
// harness this suite runs under names, so that tests need not set it and may
// run beside each other. A live test's agent is logged in there.
func TestMain(m *testing.M) {
	if os.Getenv("MATE_LIVE") != "1" {
		os.Unsetenv(claude.ClaudeConfigDirEnv)
	}
	os.Exit(m.Run())
}

func gitInit(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("git", "init", "--quiet")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
}

// fakeDeps has instant sleeps and a frozen clock, so a test that starts
// nothing runs at memory speed and writes a byte-identical meta. The process
// list holds this test alone.
func fakeDeps(t *testing.T) spawn.Deps {
	t.Helper()
	return spawn.Deps{
		Harnesses:        catalog.Default(),
		Processes:        processes(),
		Binary:           filepath.Join(t.TempDir(), "mate"),
		ReadinessTimeout: time.Second,
		Sleep:            func(context.Context, time.Duration) error { return nil },
		Now:              func() time.Time { return time.Date(2026, 9, 17, 10, 0, 0, 0, time.UTC) },
		NewSessionID:     func() string { return "11111111-2222-3333-4444-555555555555" },
	}
}

// crewDeps is fakeDeps with crews that run: of every harness, in hosts in this
// process, on a stand-in for the agent. Their workspace needs a short path
// (crewWorkspace).
func crewDeps(t *testing.T) (spawn.Deps, *crewtest.Hosts) {
	t.Helper()
	deps := fakeDeps(t)
	hosts := playCrews(t, &deps)
	return deps, hosts
}

// playCrews makes deps run its crews so. Each Claude crew gets the next
// session id (session).
func playCrews(t *testing.T, deps *spawn.Deps) *crewtest.Hosts {
	t.Helper()
	var n atomic.Int64
	deps.NewSessionID = func() string { return session(int(n.Add(1))) }
	return crewtest.PlayAll(t, deps, claude.KindClaude)
}

// session is the nth session id the test's crews were given.
func session(n int) string { return fmt.Sprintf("11111111-2222-3333-4444-%012d", n) }

// lastLaunch is the launch the crew's host was started with last.
func lastLaunch(t *testing.T, w *store.Workspace, project, crew string) crewhost.Launch {
	t.Helper()
	launch, err := crewhost.ReadLaunch(w.CrewDir(project, crew))
	if err != nil {
		t.Fatal(err)
	}
	return launch
}

// crewAlive reports whether the crew's host runs.
func crewAlive(t *testing.T, w *store.Workspace, project, crew string) bool {
	t.Helper()
	alive, asked := crewhost.Alive(context.Background(), w.CrewDir(project, crew))
	if !asked {
		t.Fatal("the host could not be asked")
	}
	return alive
}

// inDir is one more process of a list processes makes.
type inDir struct {
	pid       int
	name, dir string
}

// processes is an lsof whose list of working directories holds this test and
// more.
func processes(more ...inDir) *process.FakeRunner {
	out := fmt.Sprintf("p%d\ncspawn.test\nfcwd\nn/\n", os.Getpid())
	for _, p := range more {
		out += fmt.Sprintf("p%d\nc%s\nfcwd\nn%s\n", p.pid, p.name, p.dir)
	}
	return &process.FakeRunner{Default: process.Result{Stdout: []byte(out)}}
}

// codexSessionsIn is catalog.Default() with Codex reading its rollouts from
// sessions, so a test that resumes or stops a Codex Mate never reads the
// operator's ~/.codex.
func codexSessionsIn(t *testing.T, sessions string) harness.Registry {
	t.Helper()
	cat := catalog.Default()
	defaults := map[harness.AgentRole]harness.Kind{}
	for _, role := range []harness.AgentRole{harness.RoleMate, harness.RoleCrew} {
		if k, err := cat.Default(role); err == nil {
			defaults[role] = k
		}
	}
	var profiles []harness.Profile
	for _, k := range cat.Kinds() {
		p, err := cat.Lookup(k)
		if err != nil {
			t.Fatal(err)
		}
		if codex, ok := p.(codex.Codex); ok {
			codex.SessionsDir = sessions
			p = codex
		}
		profiles = append(profiles, p)
	}
	reg, err := harness.NewRegistry(defaults, profiles...)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func readMeta(t *testing.T, w *store.Workspace, project string) map[string]string {
	t.Helper()
	meta, err := w.ReadMateMeta(project)
	if err != nil {
		t.Fatalf("ReadMateMeta: %v", err)
	}
	return meta
}
