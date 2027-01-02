package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/brief/brieftest"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/recovery"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/spawn/crewtest"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// A workspace lives its whole life - made, given a project, a Mate and a crew
// that is relaunched, lost, recovered and stopped - with a `herdr` on PATH that
// says when it is called, and nobody calls it. mate is this test binary under
// that name (fakeNodeDir), each command, and each host it leaves behind, a
// process of its own with the dependencies the released one builds. The agent
// is crewtest's stand-in.
// Not parallel: recovery runs in this process, over its environment.
func TestNothingCallsHerdr(t *testing.T) {
	dir, err := filepath.EvalSymlinks(crewtest.ShortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	bin, root, called := filepath.Join(dir, "bin"), filepath.Join(dir, "ws"), filepath.Join(dir, "herdr-called")
	repo := filepath.Join(root, "shop", "shop")
	for _, d := range []string{bin, repo} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mate := filepath.Join(dir, "mate")
	linkTestBinary(t, mate)
	crewtest.WriteStandIn(t, bin, claude.KindClaude)
	for path, text := range map[string]string{
		filepath.Join(bin, "herdr"): "#!/bin/sh\necho \"$*\" >>'" + called + "'\nexit 1\n",
		// Every login shell of the test finds these first.
		filepath.Join(dir, ".profile"): "export PATH='" + bin + "':\"$PATH\"\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	initGitRepo(t, repo)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv(claude.ClaudeConfigDirEnv, "")
	for _, program := range []string{"herdr", "claude"} {
		out, err := exec.Command("/bin/sh", "-lc", "command -v "+program).Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != filepath.Join(bin, program) {
			t.Fatalf("the %s found is %q, %v", program, got, err)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(mate, args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("mate %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}

	run("init", root)
	run("project", "add", "shop", repo)
	w, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	pids := func() (mateHost, crewHost int) {
		t.Helper()
		m, err := w.ReadMateMeta("shop")
		if err != nil {
			t.Fatal(err)
		}
		c, err := w.ReadCrewMeta("shop", "k3")
		if err != nil {
			t.Fatal(err)
		}
		mateHost, _ = strconv.Atoi(m[spawn.MetaPID])
		crewHost, _ = strconv.Atoi(c[store.MetaCrewPID])
		return mateHost, crewHost
	}
	t.Cleanup(func() {
		_, _ = crewhost.End(context.Background(), w.CrewDir("shop", "k3"), time.Second)
		_, _ = matehost.Dial(w.MateDir("shop")).Stop(context.Background(), 5*time.Second, true)
	})
	run("mate-agent", "start", "shop", "--harness", "claude")
	brief := filepath.Join(root, "brief.md")
	if err := os.WriteFile(brief, []byte(brieftest.Ship("do the thing")), 0o644); err != nil {
		t.Fatal(err)
	}
	run("crew", "spawn", "shop", "k3", "--brief", brief, "--harness", "claude")
	_, first := pids()
	run("crew", "relaunch", "shop", "k3")
	mateHost, crewHost := pids()
	if crewHost == first || syscall.Kill(first, 0) == nil {
		t.Fatalf("crew hosts %d and %d: the relaunch gave no new one", first, crewHost)
	}

	// Both hosts die, as with the machine, and the core's recovery finds them.
	for _, pid := range []int{mateHost, crewHost} {
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return syscall.Kill(mateHost, 0) != nil && syscall.Kill(crewHost, 0) != nil })
	deps := baseDeps()
	deps.Binary = mate
	res := recovery.Run(context.Background(), w, deps, nil)
	if res.Err != nil || len(res.Items) != 2 || res.Recovered() != 2 {
		t.Fatalf("recovery = %+v, want the Mate and the crew back", res)
	}
	if again, crew := pids(); again == mateHost || crew == crewHost {
		t.Errorf("hosts after recovery: %d, %d", again, crew)
	}

	var out bytes.Buffer
	if err := testCLI().run([]string{"state", "shop", "k3", "--workspace", root}, &out, &out); err != nil {
		t.Errorf("state: %v", err)
	}
	run("crew", "stop", "shop", "k3", "--discard")
	run("mate-agent", "stop", "shop")
	if data, err := os.ReadFile(called); err == nil {
		t.Errorf("herdr was called with:\n%s", data)
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
