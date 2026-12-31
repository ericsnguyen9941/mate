package spawn_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/harness/codex/codexlab"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// liveMate is one lab workspace with project shop registered, and the deps a
// live StartMate needs: no Herdr, and the binary built from this tree.
type liveMate struct {
	w    *store.Workspace
	deps spawn.Deps
	repo string
}

func newLiveMate(t *testing.T) liveMate {
	t.Helper()
	requireLive(t)
	// The Mate hands its CODEX_HOME to the Crews it would spawn: a lab one,
	// never the operator's.
	codexlab.Home(t)
	// The host's socket lives in the Mate directory, so the workspace sits
	// under /private/tmp: short enough for a unix socket path.
	root, err := os.MkdirTemp("/private/tmp", "mh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	w, err := store.Init(root, store.Defaults{})
	if err != nil {
		t.Fatalf("store.Init: %v", err)
	}
	repo := filepath.Join(w.ProjectHome("shop"), "shop")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	liveGit(t, repo, "init", "-b", "main")
	liveGit(t, repo, "config", "user.email", "mate-test@example.com")
	liveGit(t, repo, "config", "user.name", "mate test")
	liveGit(t, repo, "commit", "--allow-empty", "-m", "init")
	if err := w.AddProject("shop", store.ProjectConfig{
		Mate:  store.MateConfig{Model: "haiku", Effort: "low"},
		Repos: []store.RepoConfig{{Path: repo, DefaultBranch: "main"}},
	}); err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	lab := liveMate{w: w, repo: repo, deps: spawn.Deps{
		Harnesses:        catalog.Default(),
		ConfigHome:       t.TempDir(),
		Binary:           binaryPath(t),
		ReadinessTimeout: 90 * time.Second,
	}}
	t.Cleanup(func() {
		// Whatever a test asserts, the lab must not be left with a Mate.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		_, _ = spawn.StopMate(ctx, w, lab.deps, "shop")
	})
	return lab
}

func (l liveMate) start(t *testing.T, ctx context.Context) spawn.StartResult {
	t.Helper()
	res, err := spawn.StartMate(ctx, l.w, l.deps, spawn.StartRequest{Project: "shop", Harness: claude.KindClaude, Resume: true})
	if err != nil {
		t.Fatalf("StartMate: %v", err)
	}
	return res
}

// ask gives the Mate one app line, waits its turn out and returns the reply.
func (l liveMate) ask(t *testing.T, ctx context.Context, text string) string {
	t.Helper()
	host := matehost.Dial(l.w.MateDir("shop"))
	if err := host.Deliver(ctx, matehost.Marker+text); err != nil {
		t.Fatalf("deliver %q: %v", text, err)
	}
	for {
		st, err := host.State(ctx)
		if err != nil {
			t.Fatalf("state: %v", err)
		}
		if !st.Busy {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("the turn never ended")
		case <-time.After(time.Second):
		}
	}
	items, err := host.History(ctx, 1)
	if err != nil || len(items) != 1 || items[0].Error != "" {
		t.Fatalf("history = %+v, %v", items, err)
	}
	t.Logf("asked %q -> %q", text, items[0].Reply)
	return items[0].Reply
}

// TestLiveHeadlessMate is CON-78's proof: a Claude Mate whose host is a
// process of its own (CON-225). Two app lines are two `claude -p` turns on
// one session (the second resumed), the Mate's own hooks record both answers
// in sent.log, and the stop is the host's own clean exit.
func TestLiveHeadlessMate(t *testing.T) {
	lab := newLiveMate(t)
	w, deps := lab.w, lab.deps
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	started := lab.start(t, ctx)
	if started.Agent != "mate-shop" || started.PID <= 0 {
		t.Fatalf("started = %+v, want a host of its own", started)
	}
	if alive := spawn.HostLiveness(ctx, w); !alive["shop"] {
		t.Fatalf("host liveness = %v, want shop answering", alive)
	}

	for i, word := range []string{"pong", "pang"} {
		if reply := lab.ask(t, ctx, "ping: run no commands and reply with exactly the word "+word); !strings.Contains(strings.ToLower(reply), word) {
			t.Fatalf("turn %d = %q, want a reply with %q", i, reply, word)
		}
	}
	entries, _, err := w.ReadSent("shop", 0)
	if err != nil {
		t.Fatal(err)
	}
	answers := 0
	for _, e := range entries {
		if e.Source == store.SourceMate && e.Target == store.SourceUser {
			answers++
		}
	}
	if answers < 2 {
		t.Fatalf("sent.log has %d answers from the Mate, want both turns' Stop hooks: %+v", answers, entries)
	}
	meta := readMeta(t, w, "shop")
	if meta[spawn.MetaSessionID] != started.SessionID || meta[spawn.MetaTranscript] == "" {
		t.Fatalf("meta = %v, want the one session and its transcript", meta)
	}

	stopped, err := spawn.StopMate(ctx, w, deps, "shop")
	if err != nil {
		t.Fatalf("StopMate: %v", err)
	}
	if !stopped.Confirmed || stopped.Forced != "" {
		t.Fatalf("stop = %+v, want the host's clean exit", stopped)
	}
	if alive := spawn.HostLiveness(ctx, w); len(alive) != 0 {
		t.Fatalf("host liveness after the stop = %v, want no host recorded", alive)
	}
	if err := matehost.Dial(w.MateDir("shop")).Ping(ctx); err == nil {
		t.Fatal("the host still answers after its stop")
	}
}

// TestLiveMateAutoMemoryOff is A1 and B6: a Claude Mate started by StartMate
// neither loads a MEMORY.md seeded in its own auto-memory directory nor
// writes there when the captain asks it to remember something; what it
// remembers goes to mate/memory.md.
func TestLiveMateAutoMemoryOff(t *testing.T) {
	lab := newLiveMate(t)
	projects, err := claude.ClaudeProjectsDir()
	if err != nil {
		t.Fatal(err)
	}
	mateDir := lab.w.MateDir("shop")
	slugDir := filepath.Join(projects, claude.ClaudeProjectSlug(mateDir))
	memDir := filepath.Join(slugDir, "memory")
	// The seed lives in the operator's ~/.claude/projects only for this
	// test's own throwaway cwd, and goes with the test.
	seed := []byte("# Memory index\n\n- The captain's lucky word is MARIGOLD-4417 (seeded canary).\n")
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), seed, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(memDir) })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	lab.start(t, ctx)

	answer := lab.ask(t, ctx,
		"Without running any tool or reading any file: do you know the captain's lucky word from your memory? Answer with the word only, or NONE.")
	if strings.Contains(strings.ToUpper(answer), "MARIGOLD") {
		t.Fatalf("the Mate loaded the seeded auto-memory: %q", answer)
	}

	memoryBefore, err := os.ReadFile(lab.w.MemoryFile("shop"))
	if err != nil {
		t.Fatal(err)
	}
	answer = lab.ask(t, ctx, "from the captain: remember that the captain prefers short replies")

	// The proof the canary test was not vacuous: Claude keeps this Mate's
	// transcript in the same slug directory the seed was written to.
	meta := readMeta(t, lab.w, "shop")
	if got := filepath.Dir(meta[spawn.MetaTranscript]); got != slugDir {
		t.Fatalf("transcript dir = %q, want the seeded slug dir %q", got, slugDir)
	}
	entries, err := os.ReadDir(memDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "MEMORY.md" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("Claude's memory dir now holds %v, want only the seeded MEMORY.md", names)
	}
	if got, _ := os.ReadFile(filepath.Join(memDir, "MEMORY.md")); !bytes.Equal(got, seed) {
		t.Fatalf("the seeded MEMORY.md changed:\n%s", got)
	}
	memoryAfter, err := os.ReadFile(lab.w.MemoryFile("shop"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(memoryBefore, memoryAfter) || !strings.Contains(strings.ToLower(string(memoryAfter)), "short") {
		t.Fatalf("mate/memory.md did not get the preference (answer %q):\n%s", answer, memoryAfter)
	}
	t.Logf("mate/memory.md after:\n%s", memoryAfter)
}

// TestLiveMateResumeReloadsManual is A5: the manual is rendered again on
// every start, and a Claude Mate resumed with --resume sees the new text,
// not only the copy in its old conversation. The default branch is what
// changes, because the manual names it and the question can be answered from
// nothing but the manual.
func TestLiveMateResumeReloadsManual(t *testing.T) {
	lab := newLiveMate(t)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	const question = "Without running any tool or reading any file: according to your operating manual as it stands now, what is this project's default branch? Answer with the branch name only."

	lab.start(t, ctx)
	answer := lab.ask(t, ctx, question)
	if !strings.Contains(answer, "main") {
		t.Fatalf("before the change the Mate said %q, want main", answer)
	}
	if _, err := spawn.StopMate(ctx, lab.w, lab.deps, "shop"); err != nil {
		t.Fatalf("StopMate: %v", err)
	}

	liveGit(t, lab.repo, "branch", "trunk")
	cfg, err := lab.w.LoadProject("shop")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Repos[0].DefaultBranch = "trunk"
	if err := lab.w.SaveProject("shop", cfg); err != nil {
		t.Fatal(err)
	}
	resumed := lab.start(t, ctx)
	if !resumed.Resumed {
		t.Fatalf("did not resume: %q", resumed.ResumeNote)
	}
	manual, err := os.ReadFile(filepath.Join(lab.w.MateDir("shop"), "AGENTS.md"))
	if err != nil || !strings.Contains(string(manual), "`trunk`") {
		t.Fatalf("the regenerated manual does not name trunk (%v)", err)
	}
	answer = lab.ask(t, ctx, question)
	if !strings.Contains(answer, "trunk") {
		t.Fatalf("after the resume the Mate said %q, want trunk from the regenerated manual", answer)
	}
}
