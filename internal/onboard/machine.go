package onboard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/github"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/platform"
)

// What a tool is found to be.
const (
	Ready     = "ready"
	SignedOut = "signedout"
	Missing   = "missing"
	// Unsure is a tool that did not say: nothing to do about it here.
	Unsure = "unsure"
)

// Tool is one program mate needs on this machine, as it was last found.
type Tool struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Why says what mate has it for.
	Why      string `json:"why"`
	Required bool   `json:"required"`
	State    string `json:"state"`
	// Says is the state in words.
	Says string `json:"says"`
	// Account is who is signed in, where the tool says.
	Account string `json:"account,omitempty"`
	// Help is the page that says how to get it, for one that is missing;
	// Install says mate can have the system do it.
	Help    string `json:"help,omitempty"`
	Install bool   `json:"install,omitempty"`
}

// SigningIn is a sign-in that waits for the person, or how the last ended.
type SigningIn struct {
	Tool string `json:"tool"`
	// Hint is what the person is to do.
	Hint  string `json:"hint,omitempty"`
	Done  bool   `json:"done"`
	Error string `json:"error,omitempty"`
}

const (
	// checkWait bounds asking one tool.
	checkWait = 15 * time.Second
	// signInWait bounds how long a sign-in waits for the person.
	signInWait = 10 * time.Minute

	gitID, githubID = "git", "github"
	ghProgram       = "gh"
)

// tool is how one is looked at and signed in to.
type tool struct {
	Tool
	program string
	// look fills in State, Says and Account of a tool that is installed.
	look func(ctx context.Context, env []string, path string, t *Tool)
	// signIn is nil for a tool with no account. hint tells the person what
	// to do, once there is something.
	signIn func(ctx context.Context, env []string, path string, hint func(string)) error
}

// tools are the four lines of the check, the Mate's harness first.
func (s *Service) tools() []tool {
	mate, crew := s.harness(harness.RoleMate), s.harness(harness.RoleCrew)
	var all []tool
	add := func(p harness.Profile, why string, required bool) {
		if p == nil {
			return
		}
		name := p.Info().Name
		t := tool{Tool: Tool{ID: string(p.Kind()), Name: name, Why: why, Required: required}, program: p.Info().Program}
		if in, ok := p.(harness.SignIn); ok {
			t.Help = in.InstallURL()
			t.look = func(ctx context.Context, env []string, path string, t *Tool) {
				var out bytes.Buffer
				exit, err := run(ctx, env, path, &out, in.SignedInArgs()...)
				switch {
				case err != nil:
					t.State, t.Says = Unsure, "Không hỏi được"
				case in.SignedIn(exit, out.Bytes()):
					t.State, t.Says = Ready, "Đã đăng nhập"
				default:
					t.State, t.Says = SignedOut, "Chưa đăng nhập"
				}
			}
			t.signIn = func(ctx context.Context, env []string, path string, hint func(string)) error {
				hint("Đăng nhập trong trang vừa mở ở trình duyệt, rồi quay lại đây.")
				exit, err := runOnTerminal(ctx, env, path, in.SignInArgs()...)
				if err == nil && exit != 0 {
					err = fmt.Errorf("chưa đăng nhập được %s, bấm “Đăng nhập” để thử lại", name)
				}
				return err
			}
		}
		all = append(all, t)
	}
	if mate != nil {
		add(mate, "Mate chạy bằng "+mate.Info().Name, true)
	}
	if crew != nil && mate != nil && crew.Kind() != mate.Kind() {
		add(crew, "Crew chạy bằng "+crew.Info().Name, false)
	}
	return append(all,
		tool{Tool: Tool{ID: githubID, Name: "GitHub", Why: "Để tải mã nguồn và mở pull request", Help: "https://cli.github.com"}, program: ghProgram,
			look: func(ctx context.Context, env []string, path string, t *Tool) {
				account, err := github.Client{Runner: github.ExecRunner{Binary: path, Env: env}}.Account(ctx)
				switch {
				case errors.Is(err, github.ErrOffline):
					t.State, t.Says = Unsure, "Không nối được GitHub"
				case err != nil:
					t.State, t.Says = Unsure, "Không hỏi được"
				case account == "":
					t.State, t.Says = SignedOut, "Chưa đăng nhập"
				default:
					t.State, t.Says, t.Account = Ready, "Đã đăng nhập", account
				}
			},
			signIn: func(ctx context.Context, env []string, path string, hint func(string)) error {
				hint("Đang hỏi GitHub…")
				return github.Client{Runner: github.ExecRunner{Binary: path, Env: env}}.SignIn(ctx, func(url string) {
					hint("Mã đã nằm sẵn trong bộ nhớ tạm. Dán vào trang GitHub vừa mở, rồi quay lại đây.")
					name, args := platform.URLOpener()
					if opener := crewhost.Program(env, name); opener != "" {
						if exit, err := run(ctx, env, opener, io.Discard, append(args, url)...); err == nil && exit == 0 {
							return
						}
					}
					hint("Mã đã nằm sẵn trong bộ nhớ tạm. Mở " + url + " rồi dán vào.")
				})
			}},
		tool{Tool: Tool{ID: gitID, Name: "git", Why: "Để lưu các thay đổi", Required: true, Help: "https://git-scm.com/downloads"}, program: "git",
			look: func(ctx context.Context, env []string, path string, t *Tool) {
				t.State, t.Says = Ready, "Có sẵn"
				if program, check, _ := platform.DevTools(); program != "" && path == "/usr/bin/git" {
					if exit, err := run(ctx, env, program, io.Discard, check...); err != nil || exit != 0 {
						t.State = Missing
					}
				}
			}})
}

// harness is the one a role runs on when nobody picks, nil when there is none.
func (s *Service) harness(role harness.AgentRole) harness.Profile {
	kind, err := s.o.Harnesses.Default(role)
	if err != nil {
		return nil
	}
	p, err := s.o.Harnesses.Lookup(kind)
	if err != nil {
		return nil
	}
	return p
}

// Check looks at the machine again. The person's shell is read anew, since a
// tool just installed may have changed it.
func (s *Service) Check() {
	s.checking.Lock()
	defer s.checking.Unlock()
	env := s.freshEnv()
	tools := s.tools()
	found := make([]Tool, len(tools))
	var looks sync.WaitGroup
	for i, t := range tools {
		looks.Go(func() {
			ctx, cancel := context.WithTimeout(s.ctx, checkWait)
			defer cancel()
			found[i] = t.Tool
			if path := crewhost.Program(env, t.program); path == "" {
				found[i].State = Missing
			} else if t.look != nil {
				t.look(ctx, env, path, &found[i])
			}
			if found[i].State != Missing {
				return
			}
			found[i].Says = "Chưa cài"
			if program, _, _ := platform.DevTools(); program != "" && t.ID == gitID {
				found[i].Install, found[i].Help = true, ""
			}
		})
	}
	looks.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.found = found
}

// freshEnv is what the tools run in, read again and kept for the steps that
// follow.
func (s *Service) freshEnv() []string {
	env := s.o.Env(s.ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.env = env
	return env
}

// toolEnv is the environment of the last check.
func (s *Service) toolEnv() []string {
	s.mu.Lock()
	env := s.env
	s.mu.Unlock()
	if env == nil {
		return s.freshEnv()
	}
	return env
}

// SignIn starts the tool's own sign-in, which the person ends in their
// browser. mate runs the tool's command and looks at nothing it says.
func (s *Service) SignIn(id string) error {
	env := s.toolEnv()
	for _, t := range s.tools() {
		if t.ID != id || t.signIn == nil {
			continue
		}
		path := crewhost.Program(env, t.program)
		if path == "" {
			return fmt.Errorf("%s chưa cài trên máy này", t.Name)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.signing != nil && !s.signing.Done {
			return errors.New("đang chờ một lần đăng nhập khác, làm xong hoặc hủy nó đã")
		}
		ctx, cancel := context.WithTimeout(s.ctx, signInWait)
		job := &SigningIn{Tool: id}
		s.signing, s.endSignIn = job, cancel
		s.running.Go(func() {
			defer cancel()
			err := t.signIn(ctx, env, path, func(hint string) {
				s.mu.Lock()
				defer s.mu.Unlock()
				job.Hint = hint
			})
			if s.ctx.Err() == nil {
				s.Check() // the tool says how it went
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			job.Done, job.Hint = true, ""
			if err != nil && !errors.Is(ctx.Err(), context.Canceled) && !s.ready(id) {
				job.Error = plain(err).Error()
			}
		})
		return nil
	}
	return errors.New("mate has no such sign-in")
}

// ready reports whether the last check found the tool ready. s.mu is held.
func (s *Service) ready(id string) bool {
	for _, t := range s.found {
		if t.ID == id {
			return t.State == Ready
		}
	}
	return false
}

// StopSignIn ends the sign-in that waits.
func (s *Service) StopSignIn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.endSignIn != nil {
		s.endSignIn()
	}
}

// Install has the system offer the tools it installs itself: git, on a Mac.
func (s *Service) Install() error {
	program, _, install := platform.DevTools()
	if program == "" {
		return errors.New("mate has no such step")
	}
	ctx, cancel := context.WithTimeout(s.ctx, checkWait)
	defer cancel()
	// It opens Apple's window and ends; a refusal is that the window is
	// open or the tools are there, which the next check finds.
	_, err := run(ctx, s.toolEnv(), program, io.Discard, install...)
	return err
}

// run runs a tool to its end and returns how it ended. What it writes to
// stderr is dropped.
func run(ctx context.Context, env []string, program string, stdout io.Writer, args ...string) (int, error) {
	cmd := exec.Command(program, args...)
	cmd.Env, cmd.Stdout, cmd.WaitDelay = env, stdout, time.Second
	if err := platform.StartNewSession(cmd); err != nil {
		return 0, err
	}
	return toItsEnd(ctx, cmd)
}

// runOnTerminal is run for a tool's sign-in, which is made for a person at a
// terminal: it may refuse to run with none. All it writes is dropped, since
// it may say there what is nobody else's.
func runOnTerminal(ctx context.Context, env []string, program string, args ...string) (int, error) {
	cmd := exec.Command(program, args...)
	cmd.Env = append(slices.Clone(env), "TERM=xterm-256color")
	screen, err := platform.StartOnNewTerminal(cmd)
	if err != nil {
		return 0, err
	}
	defer screen.Close()
	go func() { _, _ = io.Copy(io.Discard, screen) }()
	return toItsEnd(ctx, cmd)
}

// toItsEnd waits for cmd, the leader of its own session, and ends it and
// what it started with ctx: some tools are a wrapper around the program that
// waits for the person.
func toItsEnd(ctx context.Context, cmd *exec.Cmd) (int, error) {
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-ended:
		case <-ctx.Done():
			_ = platform.SignalGroup(cmd.Process.Pid, syscall.SIGTERM)
			select {
			case <-ended:
			case <-time.After(2 * time.Second):
				_ = platform.SignalGroup(cmd.Process.Pid, syscall.SIGKILL)
			}
		}
	}()
	err := cmd.Wait()
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if errors.Is(err, exec.ErrWaitDelay) { // something it left holds its output
		err = nil
	}
	return 0, err
}

// crewInstead says in words that Crews run on the Mate's harness for now.
func (s *Service) crewInstead(t *Tool) {
	mate, crew := s.harness(harness.RoleMate), s.harness(harness.RoleCrew)
	if mate != nil && crew != nil && t.ID == string(crew.Kind()) && mate.Kind() != crew.Kind() && (t.State == SignedOut || t.State == Missing) {
		t.Why = strings.TrimSuffix(t.Says, ".") + ". Crew tạm chạy bằng " + mate.Info().Name
	}
}
