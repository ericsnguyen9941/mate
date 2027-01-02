package gitx

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// patchArgs is a `git <command>` whose patch any reader of patches takes,
// whatever the user's own git config makes of one: a/ and b/ names, no
// colour, no outside diff program, and a file past 2 MB as binary.
func patchArgs(command string, ignoreSpace bool, more ...string) []string {
	args := []string{"-c", "core.quotePath=false", "-c", "core.bigFileThreshold=2m", "-c", "diff.suppressBlankEmpty=false",
		command, "--find-renames", "--no-color", "--no-ext-diff", "--no-textconv", "--submodule=short",
		"--src-prefix=a/", "--dst-prefix=b/"}
	if ignoreSpace {
		args = append(args, "--ignore-all-space")
	}
	return append(args, more...)
}

// WorkingPatch is what the files of dir, a working tree's root, change from
// rev: commits since, uncommitted changes and new files alike. New files are
// in a patch only once an index names them, so it reads a copy of dir's
// index that does; dir's own index, refs and files stay as they are.
func (g Git) WorkingPatch(ctx context.Context, dir, rev string, ignoreSpace bool) (string, error) {
	index, err := g.GitPath(ctx, dir, "index")
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(index)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "mate-patch-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	own := filepath.Join(tmp, "index")
	if data != nil {
		if err := os.WriteFile(own, data, 0o600); err != nil {
			return "", err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + own, "GIT_OPTIONAL_LOCKS=0"}
	if _, err := g.runEnv(ctx, dir, env, "add", "--intent-to-add", "--", "."); err != nil {
		return "", err
	}
	return g.runEnv(ctx, dir, env, patchArgs("diff", ignoreSpace, rev, "--")...)
}

// CommitPatch is what one commit changed; for a merge, from its first parent.
func (g Git) CommitPatch(ctx context.Context, dir, sha string, ignoreSpace bool) (string, error) {
	return g.run(ctx, dir, patchArgs("show", ignoreSpace, "--format=", "--diff-merges=first-parent", sha, "--")...)
}

// FileAt is the file at path, from the repository's root, as rev has it.
func (g Git) FileAt(ctx context.Context, dir, rev, path string) (string, error) {
	return g.run(ctx, dir, "cat-file", "blob", rev+":"+path)
}

// Change is a path `git status` lists.
type Change struct {
	Path string
	// Code is git's two letters for it, "??" for a new file.
	Code string
}

// Changes are the uncommitted changes of a working tree, new files one by
// one. It writes nothing (IsDirty).
func (g Git) Changes(ctx context.Context, worktree string) ([]Change, error) {
	out, err := g.runEnv(ctx, worktree, []string{"GIT_OPTIONAL_LOCKS=0"}, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var changes []Change
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		if len(entries[i]) < 4 {
			continue
		}
		c := Change{Code: entries[i][:2], Path: entries[i][3:]}
		changes = append(changes, c)
		if strings.ContainsAny(c.Code, "RC") {
			i++ // the name it had
		}
	}
	return changes, nil
}

// Files are the files of a working tree, from dir: those git tracks and new
// ones it does not ignore.
func (g Git) Files(ctx context.Context, dir string) ([]string, error) {
	out, err := g.run(ctx, dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--deduplicate")
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 }), nil
}
