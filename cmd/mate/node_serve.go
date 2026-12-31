package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/config"
	"github.com/nguyenngocanh94/mate/internal/gitx"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/node"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/platform"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// nodeServer is a node's side of one request: `mate node serve --root <dir>
// <op>`, run by the hub over ssh with the request on standard input. Who may
// run it is ssh's question; the cluster id only keeps two hubs, or a hub and
// somebody's own workspace, from being mixed up.
type nodeServer struct {
	deps func(w *store.Workspace, stderr io.Writer) spawn.Deps
	// startCore makes sure the node's core runs: its observer and its
	// budget daemon are what watch the crews here.
	startCore func(w *store.Workspace) error
	// self is the mate a CLIRequest runs.
	self func() (string, error)
}

func liveNodeServer() nodeServer {
	return nodeServer{
		deps:      liveDeps,
		startCore: func(w *store.Workspace) error { return liveCoreControl().startCurrent(w, io.Discard) },
		self:      os.Executable,
	}
}

func (s nodeServer) serve(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("node serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", "", "the node's workspace")
	if err := fs.Parse(args); err != nil {
		return &usageError{err}
	}
	if fs.NArg() != 1 || *root == "" {
		return newUsageError("mate node serve is run by a hub over ssh")
	}
	op := fs.Arg(0)
	// They name the hub's connection, which the core and the crews' hosts
	// started here outlive.
	for _, key := range []string{"SSH_CLIENT", "SSH_CONNECTION", "SSH_TTY"} {
		_ = os.Unsetenv(key)
	}
	ctx := context.Background()
	if op == node.OpStream {
		return s.stream(ctx, *root, stdin, stdout, stderr)
	}
	body, err := s.answer(ctx, *root, op, stdin, stderr)
	return node.WriteResponse(stdout, body, err)
}

func (s nodeServer) answer(ctx context.Context, root, op string, stdin io.Reader, stderr io.Writer) (any, error) {
	switch op {
	case node.OpPrepare:
		req, err := node.ReadRequest(stdin, nil)
		if err != nil {
			return nil, err
		}
		return s.prepare(ctx, root, req.Cluster)
	case node.OpRepo:
		return serveOp(s, ctx, root, stdin, stderr, serveRepo)
	case node.OpSpawn:
		return serveOp(s, ctx, root, stdin, stderr, s.spawn)
	case node.OpStop:
		return serveOp(s, ctx, root, stdin, stderr, spawn.ServeStop)
	case node.OpRelaunch:
		return serveOp(s, ctx, root, stdin, stderr, s.relaunch)
	case node.OpCLI:
		return serveOp(s, ctx, root, stdin, stderr, s.cli)
	case node.OpSync:
		return serveOp(s, ctx, root, stdin, stderr, serveSync)
	}
	return nil, newUsageErrorf("this node knows no request %q", op)
}

// serveOp reads the request, opens the workspace and checks that it is the
// asking hub's before fn sees either.
func serveOp[Req, Reply any](s nodeServer, ctx context.Context, root string, stdin io.Reader, stderr io.Writer,
	fn func(context.Context, *store.Workspace, spawn.Deps, Req) (Reply, error)) (any, error) {
	var body Req
	w, err := openNode(root, stdin, &body)
	if err != nil {
		return nil, err
	}
	return fn(ctx, w, s.deps(w, stderr), body)
}

func openNode(root string, stdin io.Reader, body any) (*store.Workspace, error) {
	req, err := node.ReadRequest(stdin, body)
	if err != nil {
		return nil, err
	}
	w, err := store.Open(root)
	if err != nil {
		return nil, err
	}
	if w.NodeOf() != req.Cluster {
		return nil, observability.NewError(observability.CodePermission, fmt.Sprintf("%s is not a node of this hub", root))
	}
	return w, nil
}

func (s nodeServer) prepare(ctx context.Context, root, cluster string) (node.Info, error) {
	root, err := expandHome(root)
	if err != nil {
		return node.Info{}, err
	}
	if !filepath.IsAbs(root) {
		return node.Info{}, newUsageErrorf("the node's workspace %q is not an absolute path", root)
	}
	w, err := store.Open(root)
	if err != nil {
		// Only a directory that is not there yet, or an empty one, becomes
		// a workspace; anything else is somebody's.
		entries, rerr := os.ReadDir(root)
		if rerr != nil && !os.IsNotExist(rerr) || len(entries) > 0 {
			return node.Info{}, fmt.Errorf("%s holds something other than a node's workspace: %w", root, err)
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			return node.Info{}, err
		}
		if w, err = store.Init(root, store.Defaults{}); err != nil {
			return node.Info{}, err
		}
	}
	if err := w.SetNodeOf(cluster); err != nil {
		return node.Info{}, observability.WrapError(observability.CodeStateConflict, "becoming a node", err)
	}
	info := node.Info{Root: w.Root(), Version: config.Version, OS: platform.System()}
	for _, kind := range harnesses.Kinds() {
		if p, err := harnesses.Lookup(kind); err == nil && p.Capabilities().Direct.Verified() {
			if _, err := exec.LookPath(p.Info().RuntimeKind); err == nil {
				info.Harnesses = append(info.Harnesses, string(kind))
			}
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		info.Missing = append(info.Missing, "git")
	}
	ghCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	info.GitHub = exec.CommandContext(ghCtx, "gh", "auth", "status").Run() == nil
	return info, nil
}

// serveRepo registers the Project and the repo, and makes the clone the hub
// pushes to.
func serveRepo(ctx context.Context, w *store.Workspace, _ spawn.Deps, req node.RepoRequest) (node.RepoReply, error) {
	repo := store.RepoConfig{Name: req.Name, Path: req.Path, DefaultBranch: req.DefaultBranch, Teardown: req.Teardown}
	dir, err := w.Resolve(filepath.Join(w.Root(), filepath.FromSlash(req.Path)))
	if err != nil {
		return node.RepoReply{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return node.RepoReply{}, err
	}
	if err := gitx.New().InitClone(ctx, dir, req.DefaultBranch, req.Origin); err != nil {
		return node.RepoReply{}, err
	}
	if _, ok := w.Project(req.Project); !ok {
		return node.RepoReply{Dir: dir}, w.AddProject(req.Project, store.ProjectConfig{Repos: []store.RepoConfig{repo}})
	}
	cfg, err := w.LoadProject(req.Project)
	if err != nil {
		return node.RepoReply{}, err
	}
	i := slices.IndexFunc(cfg.Repos, func(r store.RepoConfig) bool { return r.Name == repo.Name })
	switch {
	case i < 0:
		cfg.Repos = append(cfg.Repos, repo)
	case cfg.Repos[i] == repo:
		return node.RepoReply{Dir: dir}, nil
	default:
		cfg.Repos[i] = repo
	}
	return node.RepoReply{Dir: dir}, w.SaveProject(req.Project, cfg)
}

func (s nodeServer) spawn(ctx context.Context, w *store.Workspace, deps spawn.Deps, req node.SpawnRequest) (node.SpawnReply, error) {
	res, err := spawn.SpawnCrew(ctx, w, deps, spawn.SpawnCrewRequest{
		Project: req.Project, Crew: req.Crew, Repo: req.Repo, Base: req.Base, HubSpawn: req.ID,
		Harness: harness.Kind(req.Harness), Model: req.Model, Effort: harness.Effort(req.Effort),
		BriefText: req.Brief, Task: req.Task, Scout: req.Scout, Delivery: req.Delivery,
		Budget: req.Budget, Size: req.Size,
		Rules: &spawn.CrewRules{Workspace: req.WorkspaceRules, Project: req.ProjectRules},
	})
	if err != nil {
		return node.SpawnReply{}, err
	}
	reply := node.SpawnReply{
		Worktree: res.Worktree, BriefDelivered: res.BriefDelivered, DeliveryWarning: res.DeliveryWarning, Tail: res.PaneTail,
		EffortOmitted: res.EffortOmitted, Omitted: res.Omitted,
	}
	reply.Note = s.coreNote(w)
	return reply, nil
}

// coreNote starts the node's core for an agent that has just started, and is
// what the hub's reader is told when that fails.
func (s nodeServer) coreNote(w *store.Workspace) string {
	if err := s.startCore(w); err != nil {
		return "the node's core did not start, so nothing watches the crew there: " + err.Error()
	}
	return ""
}

func (s nodeServer) relaunch(ctx context.Context, w *store.Workspace, deps spawn.Deps, req node.RelaunchRequest) (node.RelaunchReply, error) {
	res, err := spawn.RelaunchCrew(ctx, w, deps, req.Project, req.Crew, req.Note, spawn.RelaunchOptions{Resume: req.Resume})
	if err != nil {
		return node.RelaunchReply{}, err
	}
	return node.RelaunchReply{Stopped: res.Stopped, Worktree: res.Worktree, DeliveryWarning: res.DeliveryWarning, Tail: res.PaneTail,
		Omitted: res.Omitted, Note: s.coreNote(w)}, nil
}

func serveSync(ctx context.Context, w *store.Workspace, _ spawn.Deps, req node.SyncRequest) (node.SyncReply, error) {
	return node.SyncReply{Records: node.CollectAll(ctx, w, gitx.New(), req.Crews)}, nil
}

// nodeCommands are the commands a hub may run by CLIRequest: those that act
// on one crew's agent or brief.
var nodeCommands = []string{"send", "peek", "state", "brief append", "brief revise", "crew budget"}

func (s nodeServer) cli(ctx context.Context, w *store.Workspace, _ spawn.Deps, req node.CLIRequest) (node.CLIReply, error) {
	if !slices.ContainsFunc(nodeCommands, func(c string) bool {
		words := strings.Fields(c)
		return len(req.Args) >= len(words) && slices.Equal(req.Args[:len(words)], words)
	}) {
		return node.CLIReply{}, newUsageError("a hub may not run that command on its node")
	}
	meta, err := w.ReadCrewMeta(req.Project, req.Crew)
	if err != nil {
		return node.CLIReply{}, err
	}
	if req.Reviewed != "" && len(meta) > 0 && meta[store.MetaHubReviewed] != req.Reviewed {
		if err := w.UpdateCrewMeta(req.Project, req.Crew, map[string]string{store.MetaHubReviewed: req.Reviewed}); err != nil {
			return node.CLIReply{}, err
		}
	}
	args := slices.Clone(req.Args)
	if len(req.Files) > 0 {
		dir, err := os.MkdirTemp("", "mate-node-")
		if err != nil {
			return node.CLIReply{}, err
		}
		defer os.RemoveAll(dir)
		for i, text := range req.Files {
			if i < 0 || i >= len(args) {
				return node.CLIReply{}, newUsageErrorf("the request has no argument %d", i)
			}
			args[i] = filepath.Join(dir, fmt.Sprintf("arg-%d.md", i))
			if err := os.WriteFile(args[i], []byte(text), 0o600); err != nil {
				return node.CLIReply{}, err
			}
		}
	}
	self, err := s.self()
	if err != nil {
		return node.CLIReply{}, err
	}
	cmd := exec.CommandContext(ctx, self, args...)
	cmd.Dir = w.Root()
	cmd.Stdin = strings.NewReader(req.Stdin)
	role := ""
	if req.Mate {
		role = "mate"
	}
	cmd.Env = append(os.Environ(), "MATE_WORKSPACE="+w.Root(), "MATE_AGENT_ROLE="+role)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		// What it printed is the reason; mainRun's own prefix is the hub's
		// to put on.
		why := strings.TrimSpace(strings.TrimSpace(stdout.String()) + "\n" + strings.TrimSpace(stderr.String()))
		return node.CLIReply{}, observability.NewError(observability.CodeStateConflict, strings.TrimPrefix(why, "mate: "))
	}
	return node.CLIReply{Stdout: stdout.String(), Stderr: stderr.String()}, err
}

func (s nodeServer) stream(ctx context.Context, root string, stdin io.Reader, stdout, stderr io.Writer) error {
	var req node.SyncRequest
	w, err := openNode(root, stdin, &req)
	if err != nil {
		return node.WriteResponse(stdout, nil, err)
	}
	if err := s.startCore(w); err != nil {
		// The files are still worth sending; the crews' own lines need no
		// core.
		fmt.Fprintln(stderr, "mate node: core not started:", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		// The hub keeps this open for as long as it listens.
		_, _ = io.Copy(io.Discard, stdin)
		cancel()
	}()
	return node.ServeStream(ctx, w, req.Crews, stdout)
}
