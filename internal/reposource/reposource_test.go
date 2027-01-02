package reposource

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitURLRecognisesRemotesNotPaths(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{
		"git@github.com:acme/shopbackend.git": true,
		"https://github.com/org/repo.git":     true,
		"ssh://git@host/org/repo":             true,
		"file:///tmp/repo.git":                true,
		"./services/api":                      false,
		"/home/an/work/api":                   false,
		"api":                                 false,
		"C:dir":                               false,
	} {
		if got := IsURL(in); got != want {
			t.Errorf("IsURL(%q) = %v, want %v", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"git@github.com:acme/shopbackend.git": "shopbackend",
		"https://github.com/org/repo":         "repo",
		"file:///tmp/backend.git/":            "backend",
	} {
		if got := NameFromURL(in); got != want {
			t.Errorf("NameFromURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// gitLab keeps git off this machine's own configuration.
func gitLab(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null",
		"GIT_AUTHOR_NAME": "mate test", "GIT_COMMITTER_NAME": "mate test",
		"GIT_AUTHOR_EMAIL": "mate-test@example.com", "GIT_COMMITTER_EMAIL": "mate-test@example.com"} {
		t.Setenv(k, v)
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

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestACloneKeepsTheSettingsItWasMadeWith(t *testing.T) {
	gitLab(t)
	home := filepath.Join(t.TempDir(), "shop")
	remote := filepath.Join(t.TempDir(), "backend.git")
	git(t, "", "init", "--quiet", "--bare", "-b", "main", remote)

	g := Git{CloneConfig: []string{"credential.https://git.example.com.helper=!helper get"}}
	dest, err := g.Clone(t.Context(), home, "file://"+remote, "")
	if err != nil || dest != filepath.Join(home, "backend") {
		t.Fatalf("cloned into %q, %v", dest, err)
	}
	if got := git(t, dest, "config", "--local", "credential.https://git.example.com.helper"); got != "!helper get" {
		t.Errorf("the clone's own setting is %q", got)
	}
	if made, err := g.EnsureFirstCommit(t.Context(), dest, "main"); err != nil || !made {
		t.Errorf("an empty clone got a first commit: %v, %v", made, err)
	}
	if made, err := g.EnsureFirstCommit(t.Context(), dest, "main"); err != nil || made {
		t.Errorf("a repo with a commit got another: %v, %v", made, err)
	}
	if _, err := g.Clone(t.Context(), home, "file://"+remote, ""); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("cloning over it = %v, want a refusal", err)
	}
	if _, err := g.Clone(t.Context(), home, "file://"+remote, "../out"); err == nil {
		t.Error("a name that leaves the project's directory was taken")
	}
}
