package github_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/github"
)

const (
	statusJSON = "auth status --hostname github.com --json hosts"
	statusText = "auth status --hostname github.com"
)

func TestAccountIsWhoGhIsSignedInAs(t *testing.T) {
	for name, tc := range map[string]struct {
		results map[string]github.Result
		want    string
		err     error
	}{
		"the active one": {map[string]github.Result{statusJSON: {Stdout: `{"hosts":{"github.com":[{"state":"success","active":false,"login":"old"},{"state":"success","active":true,"login":"acme"}]}}`}}, "acme", nil},
		"nobody":         {map[string]github.Result{statusJSON: {Stdout: `{"hosts":{}}`}}, "", nil},
		"a dead token":   {map[string]github.Result{statusJSON: {Stdout: `{"hosts":{"github.com":[{"state":"error","active":true,"login":"acme"}]}}`}}, "", nil},
		"no network":     {map[string]github.Result{statusJSON: {Stdout: `{"hosts":{"github.com":[{"state":"timeout","active":true,"login":"acme"}]}}`}}, "", github.ErrOffline},
		"an older gh": {map[string]github.Result{statusJSON: {ExitCode: 1, Stderr: "unknown flag: --json"},
			statusText: {Stdout: "github.com\n  ✓ Logged in to github.com account acme (keyring)\n"}}, "acme", nil},
		"an older gh, nobody": {map[string]github.Result{statusJSON: {ExitCode: 1}, statusText: {ExitCode: 1, Stderr: "You are not logged in"}}, "", nil},
	} {
		got, err := github.Client{Runner: &fakeRunner{results: tc.results}}.Account(t.Context())
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: %q, %v; want %q, %v", name, got, err, tc.want, tc.err)
		}
	}
}

// signInRunner is a gh whose sign-in writes said, then ends.
type signInRunner struct {
	said string
	exit int
	args []string
}

func (r *signInRunner) Run(_ context.Context, cmd github.Command) (github.Result, error) {
	r.args = cmd.Args
	for _, line := range strings.SplitAfter(r.said, "\n") {
		cmd.Heard([]byte(line))
	}
	return github.Result{ExitCode: r.exit, Stderr: r.said}, nil
}

func TestSignInOpensThePageOnceTheCodeIsReady(t *testing.T) {
	var opened []string
	open := func(url string) { opened = append(opened, url) }
	gh := &signInRunner{said: "! One-time code (ABCD-1234) copied to clipboard\nOpen this URL\n"}
	if err := (github.Client{Runner: gh}).SignIn(t.Context(), open); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(opened, []string{github.DeviceURL}) || !slices.Contains(gh.args, "--clipboard") {
		t.Errorf("opened %v with %v", opened, gh.args)
	}
	for said, want := range map[string]error{
		"unknown flag: --clipboard":                                             github.ErrTooOld,
		"error connecting to api.github.com":                                    github.ErrOffline,
		"! One-time code (ABCD-1234) copied to clipboard\nthe code has expired": github.ErrNotSignedIn,
	} {
		err := github.Client{Runner: &signInRunner{said: said, exit: 1}}.SignIn(t.Context(), open)
		if !errors.Is(err, want) || strings.Contains(err.Error(), "ABCD") {
			t.Errorf("%q = %v, want %v", said, err, want)
		}
	}
}
