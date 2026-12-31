package spawn_test

import (
	"context"
	"errors"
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
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/claude"
	"github.com/nguyenngocanh94/mate/internal/harness/codex"
	"github.com/nguyenngocanh94/mate/internal/platform"
	"github.com/nguyenngocanh94/mate/internal/recovery"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// spawnLiveCrew starts Crew k9 of lab's project with a real agent. Whatever a
// test asserts, the lab is not left with it, its worktree or its branch.
func spawnLiveCrew(t *testing.T, ctx context.Context, lab liveMate, kind harness.Kind, words string) spawn.CrewResult {
	t.Helper()
	res, err := spawn.SpawnCrew(ctx, lab.w, lab.deps, spawn.SpawnCrewRequest{
		Project: "shop", Crew: "k9", Harness: kind, BriefText: brieftest.Ship(words),
	})
	if err != nil {
		t.Fatalf("SpawnCrew: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Minute)
		defer stopCancel()
		_, _ = spawn.StopCrew(stopCtx, lab.w, lab.deps, "shop", "k9", true)
	})
	t.Logf("spawned crew %s in host %s (branch %s)\nworktree %s\nbrief %s", res.Agent, res.PID, res.Branch, res.Worktree, res.BriefPath)
	if res.DeliveryWarning != "" {
		t.Logf("delivery warning: %s\n%s", res.DeliveryWarning, res.PaneTail)
	}
	return res
}

// TestLiveSpawnCrewCodex: a real Codex crew in its host and its own git
// worktree reads the brief mate pointed it at, commits in its branch, and
// reports `wait-mate:` through $MATE_STATUS. Its branch is ahead of main, so a
// stop without --discard refuses and changes nothing, and one with it removes
// the worktree and the branch, while the brief survives every step.
//
// It asserts the work, not the log: a new commit on the crew branch that
// touches README.md, and a status file the crew itself appended to.
func TestLiveSpawnCrewCodex(t *testing.T) {
	lab := newLiveMate(t)
	w := lab.w
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	base := liveGitOut(t, lab.repo, "rev-parse", "main")
	res := spawnLiveCrew(t, ctx, lab, codex.KindCodex, `Append the line "hello from crew" to README.md, commit it, `+
		`then append wait-mate: ready in branch to the status file`)
	t.Logf("status file:\n%s", waitForStatus(t, ctx, w, "k9", "wait-mate:", 120*time.Second))

	if head := liveGitOut(t, lab.repo, "rev-parse", res.Branch); head == base {
		t.Fatalf("branch %s is still at the base commit %s; the crew committed nothing", res.Branch, base)
	}
	if touched := liveGitOut(t, lab.repo, "diff", "--name-only", base, res.Branch); !strings.Contains(touched, "README.md") {
		t.Fatalf("the crew's commit does not touch README.md; changed files:\n%s", touched)
	}

	refused, err := spawn.StopCrew(ctx, w, lab.deps, "shop", "k9", false)
	if !errors.Is(err, spawn.ErrUnlandedWork) || refused.Ahead < 1 {
		t.Fatalf("StopCrew = %+v, %v; want ErrUnlandedWork", refused, err)
	}
	if !crewAlive(t, w, "shop", "k9") || !liveBranchExists(t, lab.repo, res.Branch) {
		t.Fatal("a refused stop must leave the crew running, and its branch")
	}
	if _, err := os.Stat(res.Worktree); err != nil {
		t.Fatalf("a refused stop must keep the worktree: %v", err)
	}

	discarded, err := spawn.StopCrew(ctx, w, lab.deps, "shop", "k9", true)
	if err != nil || discarded.Teardown != spawn.TeardownDiscarded {
		t.Fatalf("StopCrew --discard = %+v, %v", discarded, err)
	}
	if _, err := os.Stat(res.Worktree); !os.IsNotExist(err) || liveBranchExists(t, lab.repo, res.Branch) || crewAlive(t, w, "shop", "k9") {
		t.Fatalf("--discard must end the crew and remove its worktree (%v) and branch", err)
	}
	if _, err := os.Stat(w.CrewBrief("shop", "k9")); err != nil {
		t.Fatalf("brief.md must survive a discarded teardown: %v", err)
	}
}

// TestLiveCrewFreshSessionAfterFindings is CON-73's live proof: a real
// Codex crew is spawned, hands back (`pr-open`), and the Mate's findings
// open a fresh session for it - a new agent in the same worktree on the
// same branch, whose opening input on disk is exactly the four parts in
// order and whose first prompt points at that file.
func TestLiveCrewFreshSessionAfterFindings(t *testing.T) {
	lab := newLiveMate(t)
	w := lab.w
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	res := spawnLiveCrew(t, ctx, lab, codex.KindCodex, "Reply with the single word ok and do nothing else.")
	// The first session's work: a commit, a hand-back, a PR line.
	if err := os.WriteFile(filepath.Join(res.Worktree, "round1.txt"), []byte("first round\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	liveGit(t, res.Worktree, "add", "round1.txt")
	liveGit(t, res.Worktree, "-c", "user.email=k9@example.com", "-c", "user.name=k9", "commit", "-q", "-m", "round one")
	if err := os.WriteFile(w.CrewHandback("shop", "k9"), []byte("## For the next crew\n- round1.txt is the deliverable\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.AppendStatus("shop", "k9", "pr-open: https://github.com/example/shop/pull/1"); err != nil {
		t.Fatal(err)
	}

	findings := "Review: F1 round1.txt should end with a newline twice. Already tried: nothing, first round."
	again, err := spawn.RelaunchCrew(ctx, w, lab.deps, "shop", "k9", "Already tried: nothing, first round",
		spawn.RelaunchOptions{Fresh: &spawn.FreshSession{Message: findings}})
	if err != nil {
		t.Fatalf("RelaunchCrew (fresh): %v", err)
	}
	if !again.Stopped || again.PID == res.PID || again.SessionID == res.SessionID || again.Ordinal != 2 || !crewAlive(t, w, "shop", "k9") {
		t.Fatalf("fresh relaunch = %+v, want the resting agent stopped and a second session in a new host", again)
	}
	if got := liveGitOut(t, again.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); got != "mate/k9" {
		t.Fatalf("the fresh session moved the worktree off its branch: HEAD = %q", got)
	}

	data, err := os.ReadFile(again.InputPath)
	if err != nil {
		t.Fatalf("session input: %v", err)
	}
	text := string(data)
	briefText, _ := os.ReadFile(res.BriefPath)
	at := -1
	for _, part := range []string{
		"# Part 1: your brief", strings.TrimSpace(string(briefText)),
		"# Part 2: your last hand-back", "round1.txt is the deliverable",
		"# Part 3: the Mate's message", findings,
		"# Part 4: change since the last review (git diff --stat main...HEAD)", "round1.txt",
	} {
		i := strings.Index(text, part)
		if i < 0 || i < at {
			t.Fatalf("session input lacks %q or has it out of order:\n%s", part, text)
		}
		at = i
	}
	if meta := readCrewMeta(t, w, "k9"); meta[spawn.MetaAgent] != again.Agent || meta[spawn.MetaSessions] != "2" {
		t.Fatalf("meta agent %q sessions %q, want %q and 2", meta[spawn.MetaAgent], meta[spawn.MetaSessions], again.Agent)
	}
}

// TestLiveRecoverAfterTheHostDies: a real Claude crew has had a conversation,
// its host is killed, and recovery.Run - what the console runs when it opens -
// brings it back with resumed=true and the recorded session id.
func TestLiveRecoverAfterTheHostDies(t *testing.T) {
	lab := newLiveMate(t)
	w := lab.w
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	res := spawnLiveCrew(t, ctx, lab, claude.KindClaude, "Reply with the single word ok and do nothing else.")
	// Claude writes a session to disk with its first turn: the crew must have
	// answered once before there is a conversation to resume.
	host := crewhost.Dial(w.CrewDir("shop", "k9"))
	for {
		if st, err := host.State(ctx); err != nil {
			t.Fatal(err)
		} else if st.Status == crewhost.StatusIdle {
			break
		}
		time.Sleep(time.Second)
	}
	pid, err := strconv.Atoi(res.PID)
	if err != nil {
		t.Fatal(err)
	}
	if err := platform.Signal(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for crewAlive(t, w, "shop", "k9") {
		time.Sleep(100 * time.Millisecond)
	}

	run := recovery.Run(ctx, w, lab.deps, nil)
	if run.Err != nil || len(run.Items) != 1 {
		t.Fatalf("recovery.Run = %+v, %v; want the crew", run.Items, run.Err)
	}
	if it := run.Items[0]; it.Err != nil || !it.Resumed {
		t.Fatalf("%s: err %v resumed %v note %q, want it back with its conversation", it.Name(), it.Err, it.Resumed, it.Note)
	}
	if meta := readCrewMeta(t, w, "k9"); meta[spawn.MetaSessionID] != res.SessionID || meta[spawn.MetaResumed] != "true" {
		t.Fatalf("crew meta = %v, want session %s resumed", meta, res.SessionID)
	}
}

// waitForStatus polls crew's status file until it contains want. The failure
// carries both the status file and the end of the agent's log, because a crew
// that never reported is a question about what its agent does.
func waitForStatus(t *testing.T, ctx context.Context, w *store.Workspace, crew, want string, budget time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(budget)
	for {
		entries, _, err := w.ReadStatus("shop", crew, 0)
		if err != nil {
			t.Fatalf("ReadStatus: %v", err)
		}
		lines := make([]string, 0, len(entries))
		for _, e := range entries {
			lines = append(lines, e.Line)
		}
		text := strings.Join(lines, "\n")
		if strings.Contains(text, want) {
			return text
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(w.CrewDir("shop", crew), crewhost.LogName))
			t.Fatalf("crew %s did not report %q within %s\nstatus file:\n%s\nlog:\n%s", crew, want, budget, text, log[max(0, len(log)-4000):])
		}
		select {
		case <-ctx.Done():
			t.Fatalf("context cancelled while waiting for %q; status so far:\n%s", want, text)
		case <-time.After(2 * time.Second):
		}
	}
}

func liveBranchExists(t *testing.T, repo, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = repo
	return cmd.Run() == nil
}

func liveGitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}
