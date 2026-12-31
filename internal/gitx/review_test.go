package gitx_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/gitx"
)

func TestWorkingPatchHasNewFilesAndLeavesTheIndexAlone(t *testing.T) {
	repo, git, ctx := newRepo(t), gitx.New(), context.Background()
	run(t, repo, "config", "diff.noprefix", "true") // a user's taste is not the patch's
	from := strings.TrimSpace(run(t, repo, "rev-parse", "HEAD"))
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("done.txt", "committed\n")
	run(t, repo, "add", "done.txt")
	run(t, repo, "commit", "-qm", "Done")
	write("done.txt", "committed\nthen more\n")
	write("mới.txt", "new\n")
	before := run(t, repo, "status", "--porcelain")

	patch, err := git.WorkingPatch(ctx, repo, from, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"diff --git a/done.txt b/done.txt", "+committed\n+then more\n", "diff --git a/mới.txt b/mới.txt", "+new\n"} {
		if !strings.Contains(patch, want) {
			t.Errorf("the patch has no %q:\n%s", want, patch)
		}
	}
	if after := run(t, repo, "status", "--porcelain"); after != before {
		t.Errorf("status went from %q to %q", before, after)
	}

	changes, err := git.Changes(ctx, repo)
	if err != nil || len(changes) != 2 || changes[0] != (gitx.Change{Path: "done.txt", Code: " M"}) || changes[1] != (gitx.Change{Path: "mới.txt", Code: "??"}) {
		t.Errorf("Changes = %+v, %v", changes, err)
	}
}

func TestCommitPatchOfAMergeIsWhatItBrought(t *testing.T) {
	repo, git := newRepo(t), gitx.New()
	run(t, repo, "checkout", "-qb", "side")
	if err := os.WriteFile(filepath.Join(repo, "side.txt"), []byte("side\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "add", "side.txt")
	run(t, repo, "commit", "-qm", "Side")
	run(t, repo, "checkout", "-q", "-")
	run(t, repo, "merge", "-q", "--no-ff", "-m", "Merge side", "side")
	head := strings.TrimSpace(run(t, repo, "rev-parse", "HEAD"))
	patch, err := git.CommitPatch(context.Background(), repo, head, false)
	if err != nil || !strings.HasPrefix(patch, "diff --git a/side.txt b/side.txt") {
		t.Fatalf("CommitPatch = %q, %v", patch, err)
	}
}
