package onboard

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// lab is a Service over a new workspace, and the core it asks.
type lab struct {
	*Service
	root string

	mu  sync.Mutex
	did []coreapi.ActionRequest
	// says is the core's answer to an action, nil for none.
	says func(coreapi.ActionRequest) error
}

func newLab(t *testing.T) *lab {
	t.Helper()
	for k, v := range map[string]string{"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null",
		"GIT_AUTHOR_NAME": "mate test", "GIT_COMMITTER_NAME": "mate test",
		"GIT_AUTHOR_EMAIL": "mate-test@example.com", "GIT_COMMITTER_EMAIL": "mate-test@example.com"} {
		t.Setenv(k, v)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := &lab{Service: New(t.Context(), Options{Env: func(context.Context) []string { return os.Environ() }}), root: filepath.Join(dir, "ws")}
	if _, err := store.Init(l.root, store.Defaults{MateHarness: "m", CrewHarness: "c"}); err != nil {
		t.Fatal(err)
	}
	l.Use(l.root, l.core)
	t.Cleanup(l.Wait)
	return l
}

func (l *lab) core(_ context.Context, r coreapi.ActionRequest) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.did = append(l.did, r)
	if l.says != nil {
		return "", l.says(r)
	}
	return "", nil
}

func (l *lab) asked() []coreapi.ActionRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.did)
}

// ends is how the Project being added ends.
func (l *lab) ends(t *testing.T) Adding {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if a := l.Now().Adding; a != nil && a.Done {
			return *a
		}
		if time.Now().After(end) {
			t.Fatalf("it never ends: %+v", l.Now().Adding)
		}
	}
}

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestAFolderBecomesAProjectWhoseMateRuns(t *testing.T) {
	l := newLab(t)
	src := filepath.Join(t.TempDir(), "backend")
	write(t, filepath.Join(src, "main.go"), "package main\n")
	// The core does not know the new Project at once.
	late := 1
	l.says = func(r coreapi.ActionRequest) error {
		if r.Action == coreapi.ActionResume && late > 0 {
			late--
			return errors.New(store.ErrNoProject.Error() + ": shop")
		}
		return nil
	}
	if err := l.Add(AddRequest{From: FromFolder, Name: "shop", Path: src}); err != nil {
		t.Fatal(err)
	}
	if err := l.Add(AddRequest{From: FromNone, Name: "other"}); err == nil || !strings.Contains(err.Error(), "shop") {
		t.Errorf("a second Project at the same time = %v", err)
	}
	got := l.ends(t)
	if got.Error != "" || !got.Added || got.Project != "shop" || len(got.Steps) != 3 || slices.ContainsFunc(got.Steps, func(s Step) bool { return !s.Done }) {
		t.Fatalf("it ended as %+v", got)
	}
	repo := filepath.Join(l.root, "shop", "backend")
	if text := git(t, repo, "log", "--format=%s"); text != "Initial commit" {
		t.Errorf("the copy's commits are %q", text)
	}
	if _, err := os.Stat(filepath.Join(src, ".git")); !os.IsNotExist(err) {
		t.Errorf("the folder itself was touched: %v", err)
	}
	want := []coreapi.ActionRequest{
		{Action: coreapi.ActionOnboard, TargetKind: "workspace", Input: "shop", Repo: repo},
		{Action: coreapi.ActionResume, TargetKind: "project", Target: "shop"},
		{Action: coreapi.ActionResume, TargetKind: "project", Target: "shop"},
		{Action: coreapi.ActionSay, TargetKind: "project", Target: "shop", Input: Greeting(FromFolder)},
	}
	if did := l.asked(); !slices.Equal(did, want) {
		t.Errorf("the core was asked for %+v", did)
	}
}

func TestAProjectTheCoreRefusesLeavesNoCopy(t *testing.T) {
	l := newLab(t)
	l.says = func(coreapi.ActionRequest) error { return errors.New("the core says no\nat length") }
	src := filepath.Join(t.TempDir(), "backend")
	write(t, filepath.Join(src, "a"), "a")
	if err := l.Add(AddRequest{From: FromFolder, Name: "shop", Path: src}); err != nil {
		t.Fatal(err)
	}
	if got := l.ends(t); got.Added || got.Error != "the core says no" {
		t.Errorf("it ended as %+v", got)
	}
	if _, err := os.Stat(filepath.Join(l.root, "shop")); !os.IsNotExist(err) {
		t.Errorf("its copy is still there: %v", err)
	}
	// Nothing is in the way of another try.
	l.says = nil
	if err := l.Add(AddRequest{From: FromFolder, Name: "shop", Path: src}); err != nil {
		t.Fatal(err)
	}
	if got := l.ends(t); got.Error != "" {
		t.Errorf("the second try ended as %+v", got)
	}
}

func TestACopyTheCoreTookIsKeptWhenItFailsAfter(t *testing.T) {
	l := newLab(t)
	src := filepath.Join(t.TempDir(), "backend")
	write(t, filepath.Join(src, "main.go"), "package main\n")
	l.says = func(r coreapi.ActionRequest) error {
		if r.Action != coreapi.ActionOnboard {
			return nil
		}
		w, err := store.Open(l.root)
		if err == nil {
			err = w.AddProject(r.Input, store.ProjectConfig{Repos: []store.RepoConfig{{Name: "backend", Path: r.Repo, DefaultBranch: "main"}}})
		}
		if err != nil {
			t.Error(err)
		}
		return errors.New("the disk went away")
	}
	if err := l.Add(AddRequest{From: FromFolder, Name: "shop", Path: src}); err != nil {
		t.Fatal(err)
	}
	if got := l.ends(t); got.Error == "" || !got.Added {
		t.Errorf("it ended as %+v", got)
	}
	if _, err := os.Stat(filepath.Join(l.root, "shop", "backend", "main.go")); err != nil {
		t.Errorf("the Project lost its source: %v", err)
	}
}

func TestAMateThatDoesNotStartLeavesItsProject(t *testing.T) {
	l := newLab(t)
	l.says = func(r coreapi.ActionRequest) error {
		if r.Action == coreapi.ActionResume {
			return errors.New("no harness")
		}
		return nil
	}
	if err := l.Add(AddRequest{From: FromNone, Name: "shop"}); err != nil {
		t.Fatal(err)
	}
	if got := l.ends(t); !got.Added || got.Error != "no harness" || got.Steps[0].Done != true || got.Steps[1].Done {
		t.Errorf("it ended as %+v", got)
	}
}

func TestWhatCannotBeAddedIsRefusedInPlainWords(t *testing.T) {
	l := newLab(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	file := filepath.Join(home, "file")
	write(t, file, "x")
	tree := filepath.Join(home, "tree")
	write(t, filepath.Join(tree, ".git"), "gitdir: /elsewhere\n")
	write(t, filepath.Join(l.root, "mine", "a"), "x")
	ws, err := store.Open(l.root)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.AddProject("taken", store.ProjectConfig{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		req  AddRequest
		says string
	}{
		{AddRequest{From: FromNone, Name: "Shop"}, "chữ thường"},
		{AddRequest{From: FromNone, Name: "taken"}, "đã có dự án tên taken"},
		{AddRequest{From: "elsewhere", Name: "shop"}, "chưa chọn"},
		{AddRequest{From: FromFolder, Name: "shop", Path: "code/shop"}, "đường dẫn đầy đủ"},
		{AddRequest{From: FromFolder, Name: "shop", Path: "~/nowhere"}, "không có thư mục ~/nowhere"},
		{AddRequest{From: FromFolder, Name: "shop", Path: "~/file"}, "không phải là thư mục"},
		{AddRequest{From: FromFolder, Name: "shop", Path: "~"}, "thư mục nhà"},
		{AddRequest{From: FromFolder, Name: "shop", Path: filepath.Join(l.root, "mine")}, "đã nằm trong"},
	} {
		if err := l.Add(tc.req); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%+v = %v, want %q", tc.req, err, tc.says)
		}
	}
	for path, says := range map[string]string{"~/tree": "worktree", filepath.Dir(l.root): "chứa cả thư mục làm việc"} {
		if err := l.Add(AddRequest{From: FromFolder, Name: "shop", Path: path}); err != nil {
			t.Fatal(err)
		}
		if got := l.ends(t); !strings.Contains(got.Error, says) {
			t.Errorf("%s ended as %+v, want %q", path, got, says)
		}
	}
	if did := l.asked(); len(did) != 0 {
		t.Errorf("the core was asked for %+v", did)
	}
}
