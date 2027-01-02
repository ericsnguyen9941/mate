package onboard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/github"
	"github.com/nguyenngocanh94/mate/internal/names"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// Where a Project's source comes from.
const (
	FromGitHub = "github" // cloned from a repo there
	FromFolder = "folder" // copied from one on this machine
	FromNone   = "none"   // there is none yet
)

// AddRequest is the Project the page asks for.
type AddRequest struct {
	From string
	Name string
	// Path is the folder, for FromFolder.
	Path string
	// Repo is the repo, for FromGitHub: owner/name, or a link to it.
	Repo string
}

// Adding is how adding a Project goes.
type Adding struct {
	Project string `json:"project"`
	Steps   []Step `json:"steps"`
	// Added says the Project is in the workspace, whatever came after.
	Added bool `json:"added"`
	// Stoppable says Cancel would end it, and leave nothing behind.
	Stoppable bool `json:"stoppable,omitempty"`
	// Done says it is over, well or with Error.
	Done  bool   `json:"done"`
	Error string `json:"error,omitempty"`
}

// Step is one of them. Steps are done in order.
type Step struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

func (a *Adding) clone() *Adding {
	c := *a
	c.Steps = slices.Clone(a.Steps)
	return &c
}

// known is how long a new Project may take to reach the core's own list:
// its re-read of workspace.yaml, were Tell not heard.
const known = 40 * time.Second

// listWait bounds asking GitHub for the account's repos.
const listWait = 30 * time.Second

// Add starts adding a Project and returns once it is known to make sense.
func (s *Service) Add(req AddRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	root := s.root
	switch {
	case s.act == nil || root == "":
		return errors.New("chưa có thư mục làm việc để thêm dự án")
	case s.adding != nil && !s.adding.Done:
		return fmt.Errorf("đang thêm dự án %s, chờ xong đã", s.adding.Project)
	case !names.ValidProject(req.Name):
		return errors.New("tên dự án chỉ gồm chữ thường không dấu, số và dấu gạch ngang, bắt đầu bằng chữ, dài tối đa 32")
	}
	ws, err := store.Open(root)
	if err != nil {
		return plain(err)
	}
	if ws.RequireProject(req.Name) == nil {
		return fmt.Errorf("đã có dự án tên %s, chọn tên khác", req.Name)
	}
	job := Adding{Project: req.Name}
	fetch := func(context.Context) (string, error) { return "", nil }
	switch req.From {
	case FromGitHub:
		repo, ok := github.ParseRepo(req.Repo)
		if !ok {
			return errors.New("đây không phải là repo trên GitHub. Ghi kiểu chủ/tên, ví dụ acme/shop, hoặc dán link của repo")
		}
		home := ws.ProjectHome(req.Name)
		job.Steps = append(job.Steps, Step{Text: "Tải mã nguồn từ GitHub"})
		fetch = func(ctx context.Context) (string, error) { return s.clone(ctx, repo, home) }
	case FromFolder:
		src, err := folder(root, req.Path)
		if err != nil {
			return err
		}
		home := ws.ProjectHome(req.Name)
		job.Steps = append(job.Steps, Step{Text: "Chép mã nguồn vào thư mục làm việc"})
		fetch = func(ctx context.Context) (string, error) {
			return s.git().Copy(ctx, src, home, folderName(src, req.Name))
		}
	case FromNone:
	default:
		return errors.New("chưa chọn mã nguồn ở đâu")
	}
	job.Steps = append(job.Steps, Step{Text: "Thêm dự án"}, Step{Text: "Bật Mate"})
	ctx, stop := context.WithCancel(s.ctx)
	s.adding, s.stop = &job, stop
	act := s.act
	s.running.Go(func() {
		defer stop()
		err := s.add(ctx, act, root, req, fetch)
		s.mu.Lock()
		defer s.mu.Unlock()
		job.Done, s.stop = true, nil
		if err != nil {
			job.Error = plain(err).Error()
		}
	})
	return nil
}

// add runs the steps. Only fetching can be stopped: what comes after is the
// core's, and a Project that is half there helps nobody.
func (s *Service) add(ctx context.Context, act coreapi.ActionFunc, root string, req AddRequest, fetch func(context.Context) (string, error)) error {
	repo, err := fetch(ctx)
	if err != nil {
		if ws, openErr := store.Open(root); openErr == nil {
			_ = os.Remove(ws.ProjectHome(req.Name)) // empty, if it was made for this
		}
		return err
	}
	s.mu.Lock()
	s.stop = nil
	s.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	if repo != "" {
		s.stepDone()
	}
	if _, err := act(ctx, coreapi.ActionRequest{Action: coreapi.ActionOnboard, TargetKind: "workspace", Input: req.Name, Repo: repo}); err != nil {
		ws, openErr := store.Open(root)
		switch {
		case openErr != nil: // whose the copy is now cannot be told
		case ws.RequireProject(req.Name) == nil: // the core failed after it had added it
			s.mu.Lock()
			s.adding.Added = true
			s.mu.Unlock()
		case repo != "": // made here, and nobody's yet
			_ = os.RemoveAll(repo)
			_ = os.Remove(filepath.Dir(repo))
		}
		return err
	}
	s.mu.Lock()
	s.adding.Added = true
	s.mu.Unlock()
	s.stepDone()
	if err := s.start(ctx, act, root, req.Name); err != nil {
		return err
	}
	s.greet(ctx, act, req)
	s.stepDone()
	return nil
}

// Repos lists the repos of the account gh is signed in to.
func (s *Service) Repos(ctx context.Context) ([]github.AccountRepo, error) {
	env := s.toolEnv()
	gh := crewhost.Program(env, ghProgram)
	if gh == "" {
		return nil, plain(github.ErrNotInstalled)
	}
	ctx, cancel := context.WithTimeout(ctx, listWait)
	defer cancel()
	repos, err := github.Client{Runner: github.ExecRunner{Binary: gh, Env: env}}.Repos(ctx)
	if err != nil {
		return nil, plain(err)
	}
	return repos, nil
}

// clone clones the GitHub repo owner/name into a Project's directory, as the
// account gh is signed in to. Nobody is at a terminal to answer a question,
// so git asks none, and gives up on a network that went silent.
func (s *Service) clone(ctx context.Context, name, home string) (string, error) {
	git := s.git()
	git.Env = append(git.Env, "GIT_TERMINAL_PROMPT=0", "GIT_HTTP_LOW_SPEED_LIMIT=1", "GIT_HTTP_LOW_SPEED_TIME=120")
	if gh := crewhost.Program(s.toolEnv(), ghProgram); gh != "" {
		git.CloneConfig = github.CredentialConfig(gh)
	}
	dir, err := git.Clone(ctx, home, github.CloneURL(name), "")
	if err != nil {
		return "", err
	}
	// A repo with nothing in it yet needs a commit for a Crew to branch from.
	if err = git.EnsureIdentity(ctx, dir); err == nil {
		_, err = git.EnsureFirstCommit(ctx, dir, git.Branch(ctx, dir))
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func (s *Service) stepDone() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.adding.Steps, func(st Step) bool { return !st.Done }); i >= 0 {
		s.adding.Steps[i].Done = true
	}
}

// start starts the new Project's Mate once the core knows the Project.
func (s *Service) start(ctx context.Context, act coreapi.ActionFunc, root, project string) error {
	for end := time.Now().Add(known); ; {
		if s.o.Tell != nil {
			s.o.Tell(root)
		}
		_, err := act(ctx, Start(project))
		if err == nil || !strings.Contains(err.Error(), store.ErrNoProject.Error()) || time.Now().After(end) {
			return err
		}
		select {
		case <-s.ctx.Done():
			return s.ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Start is the request that turns a Project's Mate on. It brings back the
// talk the Mate was in, and starts one when there is none.
func Start(project string) coreapi.ActionRequest {
	return coreapi.ActionRequest{Action: coreapi.ActionResume, Target: project, TargetKind: "project"}
}

// folder is the folder a person named to copy, if mate should copy it.
func folder(root, named string) (string, error) {
	path := long(named)
	if path == "" {
		return "", errors.New("ghi đường dẫn đầy đủ của thư mục, ví dụ ~/code/shop")
	}
	info, err := os.Stat(path)
	switch {
	case os.IsNotExist(err):
		return "", fmt.Errorf("không có thư mục %s", short(path))
	case err != nil:
		return "", plain(err)
	case !info.IsDir():
		return "", fmt.Errorf("%s không phải là thư mục", short(path))
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", plain(err)
	}
	if home, err := os.UserHomeDir(); err == nil && sameDir(home, real) || real == "/" {
		return "", errors.New("đây là cả thư mục nhà, chọn đúng thư mục chứa mã nguồn")
	}
	if ws, err := filepath.EvalSymlinks(root); err == nil {
		if rel, err := filepath.Rel(ws, real); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return "", errors.New("thư mục này đã nằm trong thư mục làm việc của mate, chọn một thư mục ở ngoài")
		}
	}
	return real, nil
}

func sameDir(a, b string) bool {
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}

// plainName is a folder name that needs no quoting anywhere.
var plainName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// folderName is what the copy of src is called: as src is, or as the
// Project when that holds spaces or marks a command line trips over.
func folderName(src, project string) string {
	if name := filepath.Base(src); plainName.MatchString(name) {
		return name
	}
	return project
}
