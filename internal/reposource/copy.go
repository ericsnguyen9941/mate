package reposource

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/platform"
)

// The refusals of Copy.
var (
	// ErrNotFolder is a path that names no folder.
	ErrNotFolder = errors.New("not a folder")
	// ErrHoldsCopy is a folder the copy itself would land in.
	ErrHoldsCopy = errors.New("the copy would be inside the folder it is made from")
	// ErrWorktree is a checkout whose history is in another folder: what is
	// done in its copy would be done to that one.
	ErrWorktree = errors.New("a git worktree or submodule, whose history is in another folder")
	// ErrTaken is a destination that exists already.
	ErrTaken = errors.New("already exists")
)

// notCommitted is what a folder that was no repo keeps out of its first
// commit: secrets, and what a build makes again. It goes into the copy's own
// .git/info/exclude, so none of the folder's files change.
const notCommitted = `# written by mate when it made this copy a repo
.env
.env.*
!.env.example
*.pem
.DS_Store
node_modules/
.venv/
venv/
__pycache__/
`

// Copy copies the folder src to dir/<name> and makes the copy a repo a Crew
// can branch from. Everything comes along, what git ignores included, and
// src is only read. A folder with no history yet gets a first commit of its
// files. The copy is gone again when it fails.
func (g Git) Copy(ctx context.Context, src, dir, name string) (dest string, err error) {
	if info, err := os.Stat(src); err != nil {
		return "", err
	} else if !info.IsDir() {
		return "", fmt.Errorf("%s: %w", src, ErrNotFolder)
	}
	if info, err := os.Lstat(filepath.Join(src, ".git")); err == nil && !info.IsDir() {
		return "", fmt.Errorf("%s: %w", src, ErrWorktree)
	}
	dest = filepath.Join(dir, name)
	if _, err := os.Lstat(dest); err == nil {
		return "", fmt.Errorf("%s: %w", dest, ErrTaken)
	}
	if holds, err := contains(src, dest); err != nil {
		return "", err
	} else if holds {
		return "", fmt.Errorf("%s: %w", src, ErrHoldsCopy)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dest)
		}
	}()
	program, args := platform.TreeCopier()
	cmd := exec.CommandContext(ctx, program, append(args, src+"/.", dest)...)
	cmd.Env, cmd.WaitDelay = g.Env, 2*time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		said, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		return "", fmt.Errorf("copy %s: %w: %s", src, err, said)
	}
	return dest, g.adopt(ctx, dest)
}

// contains reports whether dir, which may not be there yet, is or would be
// inside folder, or is it.
func contains(folder, dir string) (bool, error) {
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return false, err
	}
	there, err := filepath.EvalSymlinks(dir)
	for os.IsNotExist(err) && dir != filepath.Dir(dir) {
		dir = filepath.Dir(dir)
		there, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		return false, err
	}
	dir = there
	rel, err := filepath.Rel(folder, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../"), nil
}

// adopt makes the folder at dir a repo of its own with a commit in it.
func (g Git) adopt(ctx context.Context, dir string) error {
	state := filepath.Join(dir, ".git")
	if _, err := os.Lstat(state); os.IsNotExist(err) {
		if _, err := g.run(ctx, dir, "init", "--quiet", "--initial-branch=main"); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(state, "info"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(state, "info", "exclude"), []byte(notCommitted), 0o644); err != nil {
			return err
		}
	}
	// The worktrees it lists are the original's: git here would take their
	// branches for checked out, and could remove them.
	if err := os.RemoveAll(filepath.Join(state, "worktrees")); err != nil {
		return err
	}
	empty, err := g.empty(ctx, dir)
	if err != nil || !empty {
		return err
	}
	if err := g.EnsureIdentity(ctx, dir); err != nil {
		return err
	}
	if _, err := g.run(ctx, dir, "add", "--all"); err != nil {
		return err
	}
	if _, err := g.run(ctx, dir, "commit", "--quiet", "--no-verify", "--allow-empty", "-m", "Initial commit"); err != nil {
		return fmt.Errorf("make the first commit: %w", err)
	}
	return nil
}

// EnsureIdentity gives the repo a name to commit under, its own, when git
// knows none for this person: a commit is refused without one.
func (g Git) EnsureIdentity(ctx context.Context, dir string) error {
	if _, err := g.run(ctx, dir, "var", "GIT_AUTHOR_IDENT"); err == nil || ctx.Err() != nil {
		return ctx.Err()
	}
	name, login := "mate", "mate"
	if me, err := user.Current(); err == nil {
		name, login = cmp.Or(me.Name, me.Username), me.Username
	}
	if _, err := g.run(ctx, dir, "config", "user.name", name); err != nil {
		return err
	}
	_, err := g.run(ctx, dir, "config", "user.email", login+"@localhost")
	return err
}
