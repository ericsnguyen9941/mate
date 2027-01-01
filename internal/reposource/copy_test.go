package reposource

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPlainFolderIsCopiedIntoARepo(t *testing.T) {
	gitLab(t)
	src, home := filepath.Join(t.TempDir(), "Cửa hàng"), filepath.Join(t.TempDir(), "shop")
	for file, text := range map[string]string{"main.go": "package main\n", ".env": "KEY=1\n", ".env.example": "KEY=\n",
		"node_modules/x/index.js": "x\n", "docs/a.md": "a\n"} {
		write(t, filepath.Join(src, file), text)
	}
	if err := os.Symlink("docs/a.md", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	dest, err := Git{}.Copy(t.Context(), src, home, "shop")
	if err != nil || dest != filepath.Join(home, "shop") {
		t.Fatalf("copied to %q, %v", dest, err)
	}
	if got, want := git(t, dest, "ls-files"), ".env.example\ndocs/a.md\nlink\nmain.go"; got != want {
		t.Errorf("committed:\n%s\nwant:\n%s", got, want)
	}
	if got := git(t, dest, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Errorf("on branch %s", got)
	}
	// What is not committed came along all the same.
	for _, file := range []string{".env", "node_modules/x/index.js"} {
		if _, err := os.Stat(filepath.Join(dest, file)); err != nil {
			t.Error(err)
		}
	}
	if to, _ := os.Readlink(filepath.Join(dest, "link")); to != "docs/a.md" {
		t.Errorf("the link points to %q", to)
	}
	if _, err := os.Stat(filepath.Join(src, ".git")); !os.IsNotExist(err) {
		t.Errorf("the folder itself was made a repo: %v", err)
	}
}

func TestACopiedRepoKeepsItsHistoryAndLetsGoOfItsWorktrees(t *testing.T) {
	gitLab(t)
	src := filepath.Join(t.TempDir(), "backend")
	write(t, filepath.Join(src, "a"), "1\n")
	git(t, src, "init", "--quiet", "-b", "trunk")
	git(t, src, "add", "a")
	git(t, src, "commit", "--quiet", "-m", "One")
	git(t, src, "remote", "add", "origin", "https://git.example.com/acme/backend.git")
	tree := filepath.Join(t.TempDir(), "tree")
	git(t, src, "worktree", "add", "--quiet", "-b", "side", tree)
	write(t, filepath.Join(src, "a"), "2\n") // not committed yet

	dest, err := Git{}.Copy(t.Context(), src, filepath.Join(t.TempDir(), "shop"), "backend")
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, dest, "log", "--format=%s", "--all"); got != "One" {
		t.Errorf("its commits are %q", got)
	}
	if got := git(t, dest, "status", "--short"); got != "M a" {
		t.Errorf("its changes are %q", got)
	}
	if got := git(t, dest, "remote", "get-url", "origin"); got != "https://git.example.com/acme/backend.git" {
		t.Errorf("its origin is %q", got)
	}
	if got := git(t, dest, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Errorf("the copy knows of other worktrees:\n%s", got)
	}
	if got := git(t, src, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 2 {
		t.Errorf("the original lost its worktree:\n%s", got)
	}

	if _, err := (Git{}).Copy(t.Context(), tree, t.TempDir(), "x"); !errors.Is(err, ErrWorktree) {
		t.Errorf("copying a worktree = %v, want ErrWorktree", err)
	}
}

func TestCopyRefusesWhatItCannotCopy(t *testing.T) {
	gitLab(t)
	outer := t.TempDir()
	home := filepath.Join(outer, "ws", "shop")
	if _, err := (Git{}).Copy(t.Context(), outer, home, "x"); !errors.Is(err, ErrHoldsCopy) {
		t.Errorf("copying a folder into itself = %v", err)
	}
	if _, err := os.Stat(filepath.Join(outer, "ws")); !os.IsNotExist(err) {
		t.Errorf("the refusal left something behind: %v", err)
	}
	file := filepath.Join(t.TempDir(), "file")
	write(t, file, "x")
	if _, err := (Git{}).Copy(t.Context(), file, home, "x"); !errors.Is(err, ErrNotFolder) {
		t.Errorf("copying a file = %v", err)
	}
	src := filepath.Dir(file)
	write(t, filepath.Join(home, "x", "mine"), "x")
	if _, err := (Git{}).Copy(t.Context(), src, home, "x"); !errors.Is(err, ErrTaken) {
		t.Errorf("copying over something = %v", err)
	}
}

func TestACopyIsCommittedWhereGitKnowsNoName(t *testing.T) {
	for k, v := range map[string]string{"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null",
		"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "user.useConfigOnly", "GIT_CONFIG_VALUE_0": "true"} {
		t.Setenv(k, v)
	}
	src := t.TempDir()
	write(t, filepath.Join(src, "a"), "1\n")
	dest, err := Git{}.Copy(t.Context(), src, t.TempDir(), "shop")
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, dest, "config", "--local", "user.email"); !strings.HasSuffix(got, "@localhost") {
		t.Errorf("the copy commits as %q", got)
	}
}
