// Package onboard takes somebody new to mate to a Project whose Mate runs,
// with no command typed (docs/plans/app-design.md, section 4.3). The app
// page (internal/webapp) asks for a step and looks at how it goes: a step
// runs here, whatever the page does meanwhile, and says what went wrong in
// the page's language.
//
// What changes the workspace goes through the core, as it does from any
// other page. Only fetching a repo does not: no core action clones or
// copies.
package onboard

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/reposource"
)

// Options are what a Service is made of.
type Options struct {
	// Harnesses are those agents run on.
	Harnesses harness.Registry
	// Env is the environment the person's tools are found and run in, read
	// anew at each call.
	Env func(context.Context) []string
	// Place is where a workspace is made unless the person names another
	// place, and Open serves the one that was made: its core runs when it
	// returns. Open nil is a page that had its workspace from the start.
	Place string
	Open  func(ctx context.Context, root string) error
	// Tell has the core of the workspace at root look at its Projects now:
	// one just added is not in the list it keeps until it does.
	Tell func(root string)
}

// Service is the one setup of a page's server.
type Service struct {
	o   Options
	ctx context.Context // what it runs ends with

	running sync.WaitGroup
	// checking and making hold the one check and the one workspace at a time.
	checking, making sync.Mutex

	mu        sync.Mutex
	root      string
	act       coreapi.ActionFunc
	env       []string // as the last check read it
	found     []Tool   // as the last check found them
	signing   *SigningIn
	endSignIn context.CancelFunc
	adding    *Adding
	stop      context.CancelFunc // what Cancel ends, nil when nothing can be
}

// New makes a Service whose steps end with ctx.
func New(ctx context.Context, o Options) *Service { return &Service{o: o, ctx: ctx} }

// git fetches repos, with the person's own git.
func (s *Service) git() reposource.Git {
	env := s.toolEnv()
	// In English, which is what the page's words are looked up by (plain).
	return reposource.Git{Program: crewhost.Program(env, "git"), Env: append(slices.Clone(env), "LC_ALL=C")}
}

// Wait returns once what the service runs is over, which it is soon after its
// ctx: a fetch cut off takes away what it made.
func (s *Service) Wait() { s.running.Wait() }

// Use names the workspace the steps work on, and its core's actions.
func (s *Service) Use(root string, act coreapi.ActionFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.root, s.act = root, act
}

// State is where the setup stands, as the page reads it.
type State struct {
	Workspace Workspace `json:"workspace"`
	// Tools are as the last check found them, null before the first.
	Tools     []Tool     `json:"tools"`
	SigningIn *SigningIn `json:"signingIn,omitempty"`
	// Adding is the Project being added, or the last one.
	Adding *Adding `json:"adding,omitempty"`
}

// Workspace is where the Projects go.
type Workspace struct {
	// Path is the directory, with ~ for the home directory.
	Path string `json:"path"`
	// Ready says it is there; before that Path is where it would be made.
	Ready bool `json:"ready"`
}

// Now is the setup's state.
func (s *Service) Now() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := State{Workspace: Workspace{Path: short(cmp.Or(s.root, s.o.Place)), Ready: s.root != ""}, Tools: slices.Clone(s.found)}
	for i := range st.Tools {
		s.crewInstead(&st.Tools[i])
	}
	if s.signing != nil {
		now := *s.signing
		if s.ready(now.Tool) { // signed in some other way since
			now.Error = ""
		}
		st.SigningIn = &now
	}
	if s.adding != nil {
		st.Adding = s.adding.clone()
		st.Adding.Stoppable = s.stop != nil
	}
	return st
}

// Cancel ends the step that runs, when it can be undone.
func (s *Service) Cancel() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop == nil {
		return errors.New("không có gì đang chạy để dừng")
	}
	s.stop()
	return nil
}

// short is path as a person reads it.
func short(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || path == "" {
		return path
	}
	// A workspace's path has its links followed, a home's may have some.
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		real = home
	}
	for _, home := range []string{home, real} {
		if rel, err := filepath.Rel(home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return filepath.Join("~", rel)
		}
	}
	return path
}

// long is the path a person named, "" when it says no place.
func long(path string) string {
	path = strings.TrimSpace(path)
	if home, err := os.UserHomeDir(); err == nil && (path == "~" || strings.HasPrefix(path, "~/")) {
		path = home + path[1:]
	}
	if !filepath.IsAbs(path) {
		return ""
	}
	return filepath.Clean(path)
}
