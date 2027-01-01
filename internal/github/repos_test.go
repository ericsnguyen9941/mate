package github_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/github"
)

func TestReposAreTheAccountsOwn(t *testing.T) {
	const list = "repo list --no-archived --limit 300 --json nameWithOwner,description,isPrivate,pushedAt"
	repos, err := github.Client{Runner: &fakeRunner{results: map[string]github.Result{list: {Stdout: `[
		{"nameWithOwner":"acme/shop","description":"A shop","isPrivate":true,"pushedAt":"2026-12-30T08:00:00Z"},
		{"nameWithOwner":"acme/empty","description":"","isPrivate":false,"pushedAt":null}]`}}}}.Repos(t.Context())
	if err != nil || len(repos) != 2 || repos[0].Name != "acme/shop" || !repos[0].Private || repos[0].PushedAt.IsZero() || !repos[1].PushedAt.IsZero() {
		t.Errorf("got %+v, %v", repos, err)
	}
	for said, want := range map[string]error{
		"To get started with GitHub CLI, please run:  gh auth login": github.ErrNotSignedIn,
		"error connecting to api.github.com":                         github.ErrOffline,
	} {
		exit := 1
		if want == github.ErrNotSignedIn {
			exit = 4
		}
		if _, err := (github.Client{Runner: &fakeRunner{results: map[string]github.Result{list: {ExitCode: exit, Stderr: said}}}}).Repos(t.Context()); !errors.Is(err, want) {
			t.Errorf("%q = %v", said, err)
		}
	}
}

func TestARepoIsNamedOrLinked(t *testing.T) {
	for _, said := range []string{"acme/shop", " acme/shop ", "https://github.com/acme/shop", "github.com/acme/shop/", "https://www.github.com/acme/shop.git",
		"https://github.com/acme/shop/tree/main/src?tab=readme#top", "git@github.com:acme/shop.git", "ssh://git@github.com/acme/shop.git"} {
		if name, ok := github.ParseRepo(said); !ok || name != "acme/shop" {
			t.Errorf("%q = %q, %v", said, name, ok)
		}
	}
	for _, said := range []string{"", "shop", "https://github.com/acme", "https://example.com/acme/shop", "https://github.com.example.com/acme/shop",
		"-o/x", "acme/..", "acme/.git", "acme/a b", "acme/$(id)", "../shop", "file:///tmp/shop", "https://github.com@example.com/acme/shop"} {
		if name, ok := github.ParseRepo(said); ok {
			t.Errorf("%q = %q", said, name)
		}
	}
}

func TestACloneAsksGhWhoItIs(t *testing.T) {
	want := []string{"credential.https://github.com.helper=", `credential.https://github.com.helper=!'/opt/it'\''s here/gh' auth git-credential`}
	if got := github.CredentialConfig("/opt/it's here/gh"); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
