package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
)

// The account of this machine on GitHub, for the app page (internal/onboard):
// who gh is signed in as, and gh's own sign-in. mate never sees what gh
// keeps of it, and repeats nothing gh says while signing in, which holds
// the one-time code.

const (
	// Host is the one GitHub the page knows.
	Host = "github.com"
	// DeviceURL is where a person gives gh's one-time code.
	DeviceURL = "https://github.com/login/device"
)

var (
	// ErrOffline is GitHub out of reach.
	ErrOffline = errors.New("github: cannot reach GitHub")
	// ErrTooOld is a gh that lacks what mate asks of it.
	ErrTooOld = errors.New("github: this gh is too old")
	// ErrNotSignedIn is a sign-in that ended without one.
	ErrNotSignedIn = errors.New("github: not signed in")
)

var signedInAs = regexp.MustCompile(`Logged in to github\.com (?:account|as) (\S+)`)

// Account is the login gh is signed in to github.com as, "" when it is not.
func (c Client) Account(ctx context.Context) (string, error) {
	res, err := c.runner().Run(ctx, Command{Args: []string{"auth", "status", "--hostname", Host, "--json", "hosts"}})
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 { // one without --json, or with nobody signed in
		if res, err = c.runner().Run(ctx, Command{Args: []string{"auth", "status", "--hostname", Host}}); err != nil {
			return "", err
		}
		m := signedInAs.FindStringSubmatch(res.Stdout + "\n" + res.Stderr)
		if res.ExitCode != 0 || m == nil {
			return "", nil
		}
		return m[1], nil
	}
	var all struct {
		Hosts map[string][]struct {
			State, Login string
			Active       bool
		}
	}
	if err := json.Unmarshal([]byte(res.Stdout), &all); err != nil {
		return "", err
	}
	for _, a := range all.Hosts[Host] {
		switch {
		case !a.Active:
		case a.State == "success":
			return a.Login, nil
		case a.State == "timeout":
			return "", ErrOffline
		}
	}
	return "", nil
}

// SignIn runs gh's own sign-in, which ends once the person has given GitHub
// the one-time code. gh puts that on the clipboard; then open is called with
// the page that asks for it.
func (c Client) SignIn(ctx context.Context, open func(url string)) error {
	var once sync.Once
	res, err := c.runner().Run(ctx, Command{
		Args: []string{"auth", "login", "--web", "--clipboard", "--hostname", Host, "--git-protocol", "https", "--skip-ssh-key"},
		Heard: func(said []byte) {
			if bytes.Contains(said, []byte("copied to clipboard")) {
				once.Do(func() { open(DeviceURL) })
			}
		}})
	switch {
	case err != nil:
		return err
	case res.ExitCode == 0:
		return nil
	case strings.Contains(res.Stderr, "unknown flag"):
		return ErrTooOld
	case offline(res.Stderr):
		return ErrOffline
	}
	return ErrNotSignedIn
}

// offline reports whether gh says it cannot reach GitHub.
func offline(said string) bool {
	said = strings.ToLower(said)
	for _, s := range []string{"error connecting to", "dial tcp", "no such host", "timeout", "network is unreachable", "connection refused"} {
		if strings.Contains(said, s) {
			return true
		}
	}
	return false
}
