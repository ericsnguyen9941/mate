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
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/reposource"
)

// Options are what a Service is made of.
type Options struct {
	// Git fetches repos.
	Git reposource.Git
	// Tell has the core of the workspace at root look at its Projects now:
	// one just added is not in the list it keeps until it does.
	Tell func(root string)
}

// Service is the one setup of a page's server.
type Service struct {
	o   Options
	ctx context.Context // what it runs ends with

	running sync.WaitGroup

	mu     sync.Mutex
	root   string
	act    coreapi.ActionFunc
	adding *Adding
	stop   context.CancelFunc // what Cancel ends, nil when nothing can be
}

// New makes a Service whose steps end with ctx.
func New(ctx context.Context, o Options) *Service { return &Service{o: o, ctx: ctx} }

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
	// Adding is the Project being added, or the last one.
	Adding *Adding `json:"adding,omitempty"`
}

// Workspace is where the Projects go.
type Workspace struct {
	// Path is the directory, with ~ for the home directory.
	Path string `json:"path"`
}

// Now is the setup's state.
func (s *Service) Now() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := State{Workspace: Workspace{Path: short(s.root)}}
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
	if rel, err := filepath.Rel(home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
		return filepath.Join("~", rel)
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
