package onboard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/github"
	"github.com/nguyenngocanh94/mate/internal/reposource"
)

// onGitHub has git find https://github.com/ in a folder here, which it
// returns, and gh be a stand-in.
func onGitHub(t *testing.T) string {
	t.Helper()
	dir, bin := t.TempDir(), t.TempDir()
	write(t, filepath.Join(bin, "gh"), "#!/bin/sh\necho '[]'\n")
	if err := os.Chmod(filepath.Join(bin, "gh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+dir+"/.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/")
	return dir
}

func TestAGitHubRepoBecomesAProjectThatIsGreeted(t *testing.T) {
	l := newLab(t)
	there := onGitHub(t)
	src := filepath.Join(t.TempDir(), "src")
	write(t, filepath.Join(src, "main.go"), "package main\n")
	git(t, src, "init", "-q", "-b", "trunk")
	git(t, src, "add", ".")
	git(t, src, "commit", "-q", "-m", "first")
	git(t, src, "clone", "-q", "--bare", src, filepath.Join(there, "acme", "shop.git"))
	git(t, there, "init", "-q", "--bare", "-b", "trunk", filepath.Join(there, "acme", "empty.git"))

	for _, tc := range []struct{ repo, name, says string }{
		{"https://github.com/acme/shop/issues", "shop", "first"},
		{"acme/empty", "empty", "Initial commit"}, // a Crew needs a commit to branch from
	} {
		if err := l.Add(AddRequest{From: FromGitHub, Name: "my-" + tc.name, Repo: tc.repo}); err != nil {
			t.Fatal(err)
		}
		if got := l.ends(t); got.Error != "" || !got.Added {
			t.Fatalf("%s ended as %+v", tc.repo, got)
		}
		dir := filepath.Join(l.root, "my-"+tc.name, tc.name)
		if log := git(t, dir, "log", "--format=%s %D"); !strings.HasPrefix(log, tc.says+" HEAD -> trunk") {
			t.Errorf("%s has %q", tc.repo, log)
		}
		if url := git(t, dir, "config", "remote.origin.url"); url != github.CloneURL("acme/"+tc.name) {
			t.Errorf("%s comes from %q", tc.repo, url)
		}
		if ask := git(t, dir, "config", "--local", "--get-all", "credential.https://github.com.helper"); !strings.Contains(ask, "gh' auth git-credential") {
			t.Errorf("%s asks %q who it is", tc.repo, ask)
		}
	}
	if did := l.asked(); did[len(did)-1].Input != Greeting(FromGitHub) {
		t.Errorf("the Mate's first message is %+v", did[len(did)-1])
	}
}

func TestAFetchThatFailsSaysWhyAndLeavesNothing(t *testing.T) {
	l := newLab(t)
	onGitHub(t)
	if err := l.Add(AddRequest{From: FromGitHub, Name: "shop", Repo: "acme/gone"}); err != nil {
		t.Fatal(err)
	}
	if got := l.ends(t); got.Error == "" || got.Added {
		t.Errorf("it ended as %+v", got)
	}
	if err := l.Add(AddRequest{From: FromGitHub, Name: "shop", Repo: "https://example.com/acme/shop"}); err == nil || !strings.Contains(err.Error(), "acme/shop") {
		t.Errorf("a repo elsewhere = %v", err)
	}

	// Stopped while it fetches: git goes, and half a clone with it.
	bin, begun := t.TempDir(), filepath.Join(t.TempDir(), "begun")
	write(t, filepath.Join(bin, "git"), "#!/bin/sh\nfor dest; do :; done\nmkdir -p \"$dest\" && : > \"$dest/half\" && : > "+begun+"\nexec sleep 60\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	l.freshEnv()
	if err := l.Add(AddRequest{From: FromGitHub, Name: "shop", Repo: "acme/shop"}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(begun); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("git never ran")
		}
	}
	if !l.Now().Adding.Stoppable {
		t.Error("it cannot be stopped")
	}
	if err := l.Cancel(); err != nil {
		t.Fatal(err)
	}
	if got := l.ends(t); got.Error != "đã dừng" {
		t.Errorf("it ended as %+v", got)
	}
	if _, err := os.Stat(filepath.Join(l.root, "shop")); !os.IsNotExist(err) {
		t.Errorf("half a clone is still there: %v", err)
	}
	if did := l.asked(); len(did) != 0 {
		t.Errorf("the core was asked for %+v", did)
	}
}

func TestFailuresAreSaidInPlainWords(t *testing.T) {
	// The names are ones a careless look would take for a failure.
	git := func(said string) error {
		return fmt.Errorf("clone it: %w", &reposource.Error{Args: []string{"clone", "https://github.com/acme/saml-sso.git"}, Said: said})
	}
	for _, tc := range []struct {
		err  error
		says string
	}{
		{git("fatal: unable to access 'https://github.com/acme/saml-sso.git/': Could not resolve host: github.com"), "kiểm tra mạng"},
		{git("fatal: unable to access 'https://github.com/acme/shop.git/': Failed to connect to github.com port 443 after 75004 ms: Couldn't connect to server"), "kiểm tra mạng"},
		{git("error: RPC failed; curl 18 transfer closed with outstanding read data remaining\nfatal: early EOF"), "mạng bị ngắt"},
		{git("remote: Repository not found.\nfatal: repository 'https://github.com/acme/saml-sso.git/' not found"), "không có quyền đọc"},
		{git("remote: Write access to repository not granted.\nfatal: unable to access 'https://github.com/acme/shop.git/': The requested URL returned error: 403"), "không có quyền đọc"},
		{git("remote: The `acme' organization has enabled or enforced SAML SSO. To access this repository, you must re-authorize\nfatal: unable to access 'https://github.com/acme/shop.git/': The requested URL returned error: 403"), "SSO"},
		{git("fatal: could not read Username for 'https://github.com': terminal prompts disabled"), "Đăng nhập GitHub lại"},
		{git("git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository."), "SSH"},
		{git("warning: something\nfatal: something 'else'"), "something 'else'"},
		{errors.New("shop already exists in /ws/shop; add it by path"), "tên dự án khác"},
		{github.ErrOffline, "kiểm tra mạng"},
		{context.Canceled, "đã dừng"},
	} {
		if got := plain(tc.err).Error(); !strings.Contains(got, tc.says) {
			t.Errorf("%v\nis said as %q, want %q", tc.err, got, tc.says)
		}
	}
}

func TestAGreetingIsKnownAgain(t *testing.T) {
	for from, first := range map[string]string{FromGitHub: "Đã tải mã nguồn từ GitHub", FromFolder: "Đã chép mã nguồn vào thư mục làm việc", FromNone: "Đã tạo dự án, chưa có mã nguồn"} {
		if done, ok := Greeted(Greeting(from) + "\n"); !ok || !slices.Equal(done, []string{first, "Mate đã chạy"}) {
			t.Errorf("%s: %q, %v", from, done, ok)
		}
	}
	if _, ok := Greeted("Chào Mate"); ok {
		t.Error("a person's words were taken for the app's")
	}
}

func TestReposNeedsGh(t *testing.T) {
	l := newLab(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal(err)
	}
	onGitHub(t)
	if repos, err := l.Repos(t.Context()); err != nil || len(repos) != 0 {
		t.Errorf("got %v, %v", repos, err)
	}
	t.Setenv("PATH", t.TempDir())
	l.freshEnv()
	if _, err := l.Repos(t.Context()); err == nil || !strings.Contains(err.Error(), "chưa cài") {
		t.Errorf("with no gh: %v", err)
	}
}
