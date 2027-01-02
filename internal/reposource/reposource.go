// Package reposource gets a repo into a Project's directory: cloned from a
// URL, or copied from a folder on this machine. `mate project repo add` and
// the app page's add-a-Project step (internal/onboard) use it. None of it
// ever pushes, and none of it registers anything: that is the store's.
package reposource

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// A repo can be added to a Project by URL as well as by path (docs/mvp.md
// task 59), so a Mate sets up its own Project with mate commands alone: the
// clone lands in the project's directory, `<root>/<project>/` (docs/mvp.md
// section 3), and a repo with no commit at all is
// given an empty first one, which `crew spawn` needs to branch from.

// scpLikeURL is git's `user@host:path` remote form. A drive letter or a bare
// `name:path` without the `user@` is not one, so a path is never cloned.
var scpLikeURL = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[^/]`)

// IsURL reports whether a repo argument names a remote to clone rather
// than a directory on this machine.
func IsURL(s string) bool {
	if scpLikeURL.MatchString(s) {
		return true
	}
	for _, scheme := range []string{"https://", "http://", "ssh://", "git://", "file://"} {
		if strings.HasPrefix(s, scheme) {
			return true
		}
	}
	return false
}

// NameFromURL is the directory git itself would clone url into: the last
// path element, without a trailing `.git`.
func NameFromURL(url string) string {
	path := strings.TrimRight(url, "/")
	if i := strings.LastIndexAny(path, "/:"); i >= 0 {
		path = path[i+1:]
	}
	return strings.TrimSuffix(path, ".git")
}

// Git is how this package runs git. The zero value runs it as the command
// line does, in this process's environment.
type Git struct {
	// Program is the git to run, "" for the one on PATH.
	Program string
	// Env replaces this process's environment, nil for that one.
	Env []string
	// CloneConfig are the key=value settings a clone is made with and keeps
	// as its own.
	CloneConfig []string
}

// Clone clones url into dir/<name>, dir being the project's directory, and
// returns that directory. It refuses a destination that already exists,
// whatever is in it: a repo the captain keeps there is theirs, and cloning
// beside it under another name is the caller's choice to make with --name.
func (g Git) Clone(ctx context.Context, dir, url, name string) (string, error) {
	if name == "" {
		name = NameFromURL(url)
	}
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, filepath.Separator) {
		return "", fmt.Errorf("cannot name a clone of %s; pass --name", url)
	}
	dest := filepath.Join(dir, name)
	if _, err := os.Lstat(dest); err == nil {
		return "", fmt.Errorf("%s already exists in %s; add it by path, or pass --name to clone under another name", name, dir)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	args := []string{"clone", "--quiet"}
	for _, kv := range g.CloneConfig {
		args = append(args, "--config", kv)
	}
	// git makes dir if the captain removed it since `project add`; running
	// from its parent, the workspace root, works either way.
	if _, err := g.run(ctx, filepath.Dir(dir), append(args, "--", url, dest)...); err != nil {
		_ = os.RemoveAll(dest) // git's own, unless it was cut off
		return "", fmt.Errorf("clone %s: %w", url, err)
	}
	return dest, nil
}

// Branch is the one the repo at dir has checked out, with a commit on it or
// none yet, and "main" when it has none checked out.
func (g Git) Branch(ctx context.Context, dir string) string {
	branch, err := g.run(ctx, dir, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "main"
	}
	return branch
}

// EnsureFirstCommit gives a repo with no commit on any ref an empty first
// commit on branch, and reports whether it did. A repo with any history at
// all - a local branch, a remote-tracking one - is left exactly as it is.
func (g Git) EnsureFirstCommit(ctx context.Context, dir, branch string) (bool, error) {
	empty, err := g.empty(ctx, dir)
	if err != nil || !empty {
		return false, err
	}
	if _, err := g.run(ctx, dir, "symbolic-ref", "HEAD", "refs/heads/"+branch); err != nil {
		return false, err
	}
	if _, err := g.run(ctx, dir, "commit", "--quiet", "--allow-empty", "-m", "Initial commit"); err != nil {
		return false, fmt.Errorf("make the first commit: %w", err)
	}
	return true, nil
}

// empty reports whether the repo has no commit on any ref.
func (g Git) empty(ctx context.Context, dir string) (bool, error) {
	out, err := g.run(ctx, dir, "rev-list", "-n", "1", "--all")
	return out == "", err
}

// Error is git ending badly.
type Error struct {
	Args []string
	// Said is what git wrote to stderr, or how it ended when it said nothing.
	Said string
}

func (e *Error) Error() string { return fmt.Sprintf("git %s: %s", strings.Join(e.Args, " "), e.Said) }

func (g Git) run(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, cmp.Or(g.Program, "git"), args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, g.Env, 2*time.Second
	// Asked to end, git ends what it runs too, and takes half a clone away.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", &Error{Args: args, Said: msg}
	}
	return strings.TrimSpace(stdout.String()), nil
}
