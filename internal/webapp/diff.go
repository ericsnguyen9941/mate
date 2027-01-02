package webapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/gitx"
	"github.com/nguyenngocanh94/mate/internal/query"
)

// What a Crew changed, for the page's diff panel. "Changes" there is all the
// Crew has done since its branch left the default one, committed or not;
// `mate diff` shows the committed part.

// checkout is a Crew's worktree, where the page may ask git things.
type checkout struct {
	dir, branch, base string
	crewDir           string
}

// worktree is a Crew's worktree on this machine, "" when it has none here.
func (s *Server) worktree(c query.CrewNode) string {
	if c.Worktree.State != query.Known {
		return ""
	}
	dir := filepath.Join(s.Root, filepath.FromSlash(c.Worktree.Value.Path))
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

// checkout finds the open Crew whose worktree is cwd: the page names a
// folder, and git answers about no other.
func (s *Server) checkout(ctx context.Context, cwd string) (checkout, error) {
	snap, err := s.Snapshot(ctx)
	if err != nil {
		return checkout{}, err
	}
	for _, p := range snap.Projects {
		for _, c := range p.Crews {
			if dir := s.worktree(c); dir != "" && dir == cwd {
				return checkout{dir: dir, branch: c.Worktree.Value.Branch, base: c.Repo.Value.DefaultBranch,
					crewDir: s.CrewDir(p.ProjectID, c.CrewID)}, nil
			}
		}
	}
	return checkout{}, errors.New("no open Crew works there")
}

// from is the commit the Crew's branch left the default one at.
func (c checkout) from(ctx context.Context) (string, error) {
	if c.base == "" {
		return "", errors.New("the Crew's repo has no default branch to compare with")
	}
	return gitx.New().MergeBase(ctx, c.dir, "HEAD", c.base)
}

func gitError(cwd string, err error) obj {
	return obj{"_tag": "GitCommandError", "operation": "mate", "command": "git", "cwd": cwd, "detail": err.Error()}
}

// commitID is what a commit may be called here: never an option, or a range.
var commitID = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// patchLimit is how much of a patch the page is given.
const patchLimit = 4 << 20

// source is one comparison as the page takes it. A patch past the limit ends
// with the last file that is whole.
func source(kind, title, patch string, base, head any) obj {
	cut := len(patch) > patchLimit
	if cut {
		patch = patch[:patchLimit]
		patch = patch[:strings.LastIndex(patch, "\ndiff --git ")+1]
	}
	sum := sha256.Sum256([]byte(patch))
	return obj{"id": kind, "kind": kind, "title": title, "baseRef": base, "headRef": head,
		"diff": patch, "diffHash": hex.EncodeToString(sum[:]), "truncated": cut}
}

type previewInput struct {
	Cwd, CommitSha, SourceKind string
	IgnoreWhitespace           bool
}

func (s *Server) preview(ctx context.Context, in previewInput) (obj, error) {
	c, err := s.checkout(ctx, in.Cwd)
	if err != nil {
		return nil, err
	}
	git, sources := gitx.New(), []any{}
	switch in.SourceKind {
	case "working-tree":
		patch, err := git.WorkingPatch(ctx, c.dir, "HEAD", in.IgnoreWhitespace)
		if err != nil {
			return nil, err
		}
		sources = append(sources, source("working-tree", "Uncommitted", patch, "HEAD", nil))
	case "branch-range":
		from, err := c.from(ctx)
		if err != nil {
			return nil, err
		}
		patch, err := git.WorkingPatch(ctx, c.dir, from, in.IgnoreWhitespace)
		if err != nil {
			return nil, err
		}
		of := source("branch-range", "Changes", patch, c.base, c.branch)
		of["mergeBase"] = from
		sources = append(sources, of)
	default:
		if !commitID.MatchString(in.CommitSha) {
			return nil, errors.New("no such commit")
		}
		about, err := git.Log(ctx, c.dir, in.CommitSha, "--max-count=1", "--format=%s%x00%P")
		if err != nil {
			return nil, err
		}
		patch, err := git.CommitPatch(ctx, c.dir, in.CommitSha, in.IgnoreWhitespace)
		if err != nil {
			return nil, err
		}
		subject, parents, _ := strings.Cut(strings.TrimSpace(about), "\x00")
		var parent any
		if all := strings.Fields(parents); len(all) > 0 {
			parent = all[0]
		}
		of := source("commit", "Commit", patch, parent, in.CommitSha)
		if subject != "" {
			of["title"], of["commitSubject"] = subject, subject
		}
		sources = append(sources, of)
	}
	return obj{"cwd": c.dir, "generatedAt": stamp(time.Now()), "sources": sources}, nil
}

// commitLimit is how many commits the page lists.
const commitLimit = 100

// commits are the Crew's own, newest first.
func (s *Server) commits(ctx context.Context, cwd string) (obj, error) {
	c, err := s.checkout(ctx, cwd)
	if err != nil {
		return nil, err
	}
	from, err := c.from(ctx)
	if err != nil {
		return nil, err
	}
	out, err := gitx.New().Log(ctx, c.dir, from+"..HEAD", fmt.Sprintf("--max-count=%d", commitLimit+1), "--format=%H%x00%cI%x00%s")
	if err != nil {
		return nil, err
	}
	list := []any{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.SplitN(line, "\x00", 3); len(f) == 3 {
			list = append(list, obj{"sha": f[0], "committedAt": f[1], "subject": f[2]})
		}
	}
	return obj{"commits": list[:min(len(list), commitLimit)], "truncated": len(list) > commitLimit}, nil
}

type contentsInput struct {
	Cwd, SourceKind, ChangeType, HeadRef, OldPath, NewPath string
}

// contents are both sides of a file in a comparison, for the lines around
// its changes.
func (s *Server) contents(ctx context.Context, in contentsInput) (obj, error) {
	c, err := s.checkout(ctx, in.Cwd)
	if err != nil {
		return nil, err
	}
	git, was, now, old := gitx.New(), "", "", "HEAD"
	switch in.SourceKind {
	case "branch-range":
		if old, err = c.from(ctx); err != nil {
			return nil, err
		}
	case "commit":
		if !commitID.MatchString(in.HeadRef) {
			return nil, errors.New("no such commit")
		}
		old = in.HeadRef + "^"
	}
	if in.ChangeType != "new" {
		if was, err = git.FileAt(ctx, c.dir, old, in.OldPath); err != nil {
			return nil, err
		}
	}
	switch {
	case in.ChangeType == "deleted":
	case in.SourceKind == "commit":
		now, err = git.FileAt(ctx, c.dir, in.HeadRef, in.NewPath)
	default:
		var data []byte
		data, _, err = readIn(c.dir, in.NewPath, patchLimit)
		now = string(data)
	}
	if err != nil {
		return nil, err
	}
	return obj{"oldContents": was, "newContents": now}, nil
}

const (
	// statusEvery is how often git may be asked what changed while a Crew
	// works, and statusIdle how often it is asked when the Crew is still.
	statusEvery = 3 * time.Second
	statusIdle  = 30 * time.Second
)

// followStatus tells the page each time the files of cwd are no longer the
// same, which has it read the comparison it shows again.
func (s *Server) followStatus(ctx context.Context, k call, cwd string) {
	var last any
	var asked time.Time
	seen := ""
	for {
		log := ""
		c, err := s.checkout(ctx, cwd)
		if err == nil {
			if info, err := os.Stat(filepath.Join(c.crewDir, crewhost.LogName)); err == nil {
				log = fmt.Sprint(info.Size())
			}
		}
		if since := time.Since(asked); since >= statusIdle || since >= statusEvery && log != seen {
			asked, seen = time.Now(), log
			if now := status(ctx, c); !reflect.DeepEqual(now, last) {
				last = now
				if k.chunk(ctx, obj{"_tag": "snapshot", "local": now, "remote": nil}) != nil {
					return
				}
			}
		}
		if !s.wait(ctx, nil) {
			return
		}
	}
}

// status is what git says of a checkout, and of a folder that is none, as a
// Mate's own is, that it is no repository.
func status(ctx context.Context, c checkout) obj {
	tree := obj{"files": []any{}, "insertions": 0, "deletions": 0}
	st := obj{"isRepo": false, "hasPrimaryRemote": false, "isDefaultRef": false, "refName": nil,
		"hasWorkingTreeChanges": false, "workingTree": tree}
	if c.dir == "" {
		return st
	}
	git := gitx.New()
	head, err := git.HeadCommit(ctx, c.dir, "HEAD")
	if err != nil {
		return st
	}
	changes, err := git.Changes(ctx, c.dir)
	if err != nil {
		return st
	}
	st["isRepo"], st["headSha"], st["hasWorkingTreeChanges"] = true, head, len(changes) > 0
	if c.branch != "" {
		st["refName"] = c.branch
	}
	sum := sha256.New()
	for _, ch := range changes {
		fmt.Fprint(sum, ch, "\x00")
		if info, err := os.Lstat(filepath.Join(c.dir, filepath.FromSlash(ch.Path))); err == nil {
			fmt.Fprint(sum, info.Size(), info.ModTime().UnixNano(), "\x00")
		}
	}
	tree["rootPath"], tree["filesOmitted"], tree["fileCount"], tree["filesDigest"] = c.dir, true, len(changes), hex.EncodeToString(sum.Sum(nil))
	return st
}

// comment is a note the captain left on lines of a diff or a file.
type comment struct {
	Kind, ContextID, FilePath, RangeLabel, Text, Diff, FenceLanguage string
}

// contextLink is how the page's message names what goes with it.
var contextLink = regexp.MustCompile(`!?\[((?:[^\]\\]|\\.)*)\]\(t3-context:[^)\s]*\)`)

// withComments is a message's words with the notes on lines that go with it
// written out, since an agent of mate's is given text. ok is false when
// something else goes with it.
func withComments(text string, records []json.RawMessage) (string, bool) {
	if len(records) == 0 {
		return text, true
	}
	var parts []string
	if strings.TrimSpace(contextLink.ReplaceAllString(text, "")) != "" { // else there are only the notes
		parts = append(parts, strings.TrimSpace(contextLink.ReplaceAllString(text, "$1")))
	}
	for _, raw := range records {
		var c comment
		if json.Unmarshal(raw, &c) != nil {
			return "", false
		}
		if c.Kind == "file" || c.Kind == "image" {
			continue // it is among the message's files too
		}
		if c.Kind != "review-comment" {
			return "", false
		}
		fence := "```"
		for strings.Contains(c.Diff, fence) {
			fence += "`"
		}
		lang := c.FenceLanguage
		if lang == "" {
			lang = "diff"
		}
		part := fmt.Sprintf("%s, %s:\n%s%s\n%s\n%s", c.FilePath, c.RangeLabel, fence, lang, strings.TrimRight(c.Diff, "\n"), fence)
		if note := strings.TrimSpace(c.Text); note != "" {
			part += "\n" + note
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "\n\n"), true
}
