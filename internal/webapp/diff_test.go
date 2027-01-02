package webapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nguyenngocanh94/mate/internal/query"
)

// diffLab is a Server over a Crew that committed one change to a.txt in its
// worktree and left a new file beside it. It returns the worktree.
func diffLab(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	repo, tree := filepath.Join(root, "repo"), filepath.Join(root, "tree")
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(repo, "a.txt"), "one\n")
	write(filepath.Join(root, "secret.txt"), "not the page's\n")
	write(filepath.Join(root, "mate", "notes.md"), "the Mate's\n")
	git(repo, "init", "-q", "-b", "main")
	git(repo, "add", ".")
	git(repo, "commit", "-qm", "Start")
	git(repo, "worktree", "add", "-q", "-b", "mate/c", tree)
	write(filepath.Join(tree, "a.txt"), "one\ntwo\n")
	git(tree, "commit", "-qam", "Two")
	write(filepath.Join(tree, "docs", "new.md"), "new\n")
	write(filepath.Join(tree, "pic.png"), "\x89PNG\x00")
	if err := os.Symlink(filepath.Join(root, "secret.txt"), filepath.Join(tree, "link.txt")); err != nil {
		t.Fatal(err)
	}
	s, err := New(t.Context(), Options{Root: root, Log: func(string) {},
		MateDir: func(string) string { return filepath.Join(root, "mate") },
		CrewDir: func(string, string) string { return filepath.Join(root, "crew") },
		UI:      fstest.MapFS{"index.html": {Data: []byte("page")}},
		Snapshot: func(context.Context) (query.Snapshot, error) {
			of := query.RepoValue{Path: "repo", DefaultBranch: "main"}
			c := query.CrewNode{CrewID: "c", HarnessKind: "claude", Status: query.CrewWorking}
			c.Repo.Value, c.Repo.State = of, query.Known
			c.Worktree.Value, c.Worktree.State = query.WorktreeValue{Path: "tree", Branch: "mate/c"}, query.Known
			p := query.ProjectNode{ProjectID: "p", Name: "p", Crews: []query.CrewNode{c}}
			p.Repos.Value, p.Repos.State = []query.RepoValue{of}, query.Known
			return query.Snapshot{Projects: []query.ProjectNode{p}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv, tree
}

// answer is what the page is told: the value, or the error, of one call.
func answer(t *testing.T, srv *httptest.Server, method string, in map[string]any) (value map[string]any, failed string) {
	t.Helper()
	payload, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	exit := ask(t, srv, method, string(payload))()["exit"].(map[string]any)
	if exit["_tag"] != "Success" {
		out, _ := json.Marshal(exit)
		return nil, string(out)
	}
	return exit["value"].(map[string]any), ""
}

func TestACrewsDiffHasWhatIsNotCommittedYet(t *testing.T) {
	srv, tree := diffLab(t)
	patch := func(in map[string]any) string {
		t.Helper()
		v, failed := answer(t, srv, "review.getDiffPreview", in)
		if failed != "" {
			t.Fatal(failed)
		}
		return v["sources"].([]any)[0].(map[string]any)["diff"].(string)
	}
	all := patch(map[string]any{"cwd": tree, "sourceKind": "branch-range"})
	if !strings.Contains(all, "+two\n") || !strings.Contains(all, "b/docs/new.md") {
		t.Errorf("Changes misses some:\n%s", all)
	}
	if now := patch(map[string]any{"cwd": tree, "sourceKind": "working-tree"}); strings.Contains(now, "+two\n") || !strings.Contains(now, "b/docs/new.md") {
		t.Errorf("Uncommitted has:\n%s", now)
	}
	v, failed := answer(t, srv, "review.getBranchCommits", map[string]any{"cwd": tree})
	if failed != "" || len(v["commits"].([]any)) != 1 {
		t.Fatalf("commits = %v %s", v, failed)
	}
	commit := v["commits"].([]any)[0].(map[string]any)
	if one := patch(map[string]any{"cwd": tree, "sourceKind": "commit", "commitSha": commit["sha"]}); commit["subject"] != "Two" || !strings.Contains(one, "+two\n") || strings.Contains(one, "new.md") {
		t.Errorf("%v has:\n%s", commit, one)
	}
	v, failed = answer(t, srv, "review.getDiffFileContents", map[string]any{"cwd": tree, "sourceKind": "branch-range", "changeType": "change", "oldPath": "a.txt", "newPath": "a.txt"})
	if v["oldContents"] != "one\n" || v["newContents"] != "one\ntwo\n" {
		t.Errorf("contents = %v %s", v, failed)
	}
	st := ask(t, srv, "subscribeVcsStatus", `{"cwd":"`+tree+`"}`)()["values"].([]any)[0].(map[string]any)["local"].(map[string]any)
	if st["isRepo"] != true || st["refName"] != "mate/c" || st["hasWorkingTreeChanges"] != true {
		t.Errorf("status = %v", st)
	}

	// Git answers about a Crew's worktree and nothing else, and takes no
	// option for a commit.
	for _, in := range []map[string]any{
		{"cwd": filepath.Dir(tree), "sourceKind": "working-tree"},
		{"cwd": tree, "sourceKind": "commit", "commitSha": "--output=/tmp/x"},
	} {
		if v, failed := answer(t, srv, "review.getDiffPreview", in); failed == "" {
			t.Errorf("%v was answered: %v", in, v)
		}
	}
}

func TestThePageReadsOnlyWhereAgentsWork(t *testing.T) {
	srv, tree := diffLab(t)
	root := filepath.Dir(tree)
	for _, c := range []struct{ cwd, name, want string }{
		{tree, "a.txt", "one\ntwo\n"},
		{tree, filepath.Join(tree, "docs", "new.md"), "new\n"},
		{filepath.Join(root, "mate"), "notes.md", "the Mate's\n"},
		{filepath.Join(root, "mate"), "a.txt", "one\n"}, // the project's repo
		{tree, "../secret.txt", ""},
		{tree, filepath.Join(root, "secret.txt"), ""},
		{tree, "link.txt", ""},
		{root, "secret.txt", ""},
		{tree, "docs", ""},
		{tree, "pic.png", ""},
	} {
		v, failed := answer(t, srv, "projects.readFile", map[string]any{"cwd": c.cwd, "relativePath": c.name})
		if got, _ := v["contents"].(string); got != c.want || (failed == "") != (c.want != "") {
			t.Errorf("%s in %s = %q %s, want %q", c.name, c.cwd, got, failed, c.want)
		}
	}
	v, _ := answer(t, srv, "filesystem.getMetadata", map[string]any{"paths": []string{filepath.Join(tree, "docs"), filepath.Join(root, "secret.txt")}})
	if e := v["entries"].([]any); e[0].(map[string]any)["kind"] != "directory" || e[1] != nil {
		t.Errorf("metadata = %v", e)
	}
	v, _ = answer(t, srv, "projects.listEntries", map[string]any{"cwd": tree, "directoryPath": "docs"})
	if e := v["entries"].([]any); len(e) != 1 || e[0].(map[string]any)["path"] != "docs/new.md" {
		t.Errorf("list = %v", e)
	}
	v, _ = answer(t, srv, "projects.searchEntries", map[string]any{"cwd": tree, "query": "NEW", "limit": 5})
	if e := v["entries"].([]any); len(e) != 1 || e[0].(map[string]any)["path"] != "docs/new.md" {
		t.Errorf("search = %v", e)
	}

	get := func(url string) (int, http.Header, string) {
		t.Helper()
		res, err := srv.Client().Get(srv.URL + url)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header, string(body)
	}
	v, failed := answer(t, srv, "assets.createUrl", map[string]any{"resource": map[string]any{"_tag": "workspace-file", "threadId": "crew.p.c", "path": "pic.png"}})
	if failed != "" {
		t.Fatal(failed)
	}
	url := v["relativeUrl"].(string)
	if code, h, body := get(url); code != 200 || h.Get("Content-Type") != "image/png" || !strings.HasPrefix(body, "\x89PNG") {
		t.Errorf("image: %d %v %q", code, h, body)
	}
	if code, _, _ := get(strings.Replace(url, "/api/assets/", "/api/assets/x", 1)); code != http.StatusNotFound {
		t.Errorf("an address of another's making: %d", code)
	}
}

func TestNotesOnLinesGoAsWords(t *testing.T) {
	note := json.RawMessage(`{"contextId":"a","kind":"review-comment","filePath":"a.go","rangeLabel":"L3","text":" Why? ","diff":"+x := 1\n"}`)
	got, ok := withComments("See [a.go L3](t3-context://v1/review-comment/a) please", []json.RawMessage{note})
	want := "See a.go L3 please\n\na.go, L3:\n```diff\n+x := 1\n```\nWhy?"
	if !ok || got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, ok := withComments("x", []json.RawMessage{json.RawMessage(`{"kind":"image"}`)}); !ok || got != "x" {
		t.Errorf("a picture, which goes as a file: %q, %v", got, ok)
	}
	if got, _ := withComments("[a.go L3](t3-context://v1/review-comment/a) ", []json.RawMessage{note}); !strings.HasPrefix(got, "a.go, L3:") {
		t.Errorf("a note alone: %q", got)
	}
	if _, ok := withComments("x", []json.RawMessage{note, json.RawMessage(`{"kind":"terminal"}`)}); ok {
		t.Error("something mate cannot send was passed over")
	}
}
