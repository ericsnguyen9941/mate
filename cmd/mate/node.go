package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/nguyenngocanh94/mate/internal/config"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/node"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// `mate node` and what the hub's other commands do about a crew that runs on
// one (docs/plans/cluster-2026-12-28.md). The node's side is node_serve.go.

const (
	// defaultNodeRoot is a node's workspace when `node add` names none.
	defaultNodeRoot = "~/mate-node"
	// nodeCheckWait bounds `mate node check` and `add`.
	nodeCheckWait = 30 * time.Second
	// nodePullWait bounds the pull a reading command makes before it prints.
	nodePullWait = 15 * time.Second
	// nodeFresh is how old the last word of a node may be before a reading
	// command asks again: a core that holds a stream hears it more often.
	nodeFresh = 2 * node.HeartbeatEvery
)

// nodeDeps is what spawn's calls to a node take: git and nothing else. The
// pane, and so Herdr and the observer, are the node's.
var nodeDeps = spawn.Deps{}

const nodeUsage = "usage: mate node <add|list|check|remove> ..."

// cmdNode dispatches `mate node <add|list|check|remove>`; `serve` is what a
// hub runs over ssh.
func cmdNode(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return newUsageError(nodeUsage)
	}
	switch args[0] {
	case "add":
		return cmdNodeAdd(args[1:], stdout, stderr)
	case "list":
		return cmdNodeList(args[1:], stdout, stderr)
	case "check":
		return cmdNodeCheck(args[1:], stdout, stderr)
	case "remove":
		return cmdNodeRemove(args[1:], stdout, stderr)
	case "serve":
		return liveNodeServer().serve(args[1:], stdin, stdout, stderr)
	default:
		return newUsageErrorf("unknown node subcommand %q; %s", args[0], nodeUsage)
	}
}

// cmdNodeAdd implements `mate node add <name> <ssh-host> [--root <dir>]
// [--binary <path>]`: it makes the workspace on the machine, checks that its
// mate speaks to this one, and only then records the node.
func cmdNodeAdd(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("node add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: mate node add <name> <ssh-host> [--root <dir on the node>] [--binary <mate on the node>] [--workspace <dir>]")
	}
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	rootFlag := fs.String("root", defaultNodeRoot, "the node's own workspace, made if it is not there; absolute or ~/...")
	binaryFlag := fs.String("binary", "", "the mate the node runs (default: mate on the PATH of its login shell)")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return newUsageError("mate node add: want exactly 2 arguments: <name> <ssh-host>")
	}
	if !strings.HasPrefix(*rootFlag, "/") && !strings.HasPrefix(*rootFlag, "~/") {
		return newUsageErrorf("mate node add: --root %q is not absolute; the quotes keep ~ for the node: --root '~/dir'", *rootFlag)
	}
	w, err := resolveWorkspace(*workspaceFlag)
	if err != nil {
		return err
	}
	cfg := store.NodeConfig{Name: fs.Arg(0), SSH: fs.Arg(1), Root: *rootFlag, Binary: *binaryFlag}
	if old, err := w.Node(cfg.Name); err == nil && (old.SSH != cfg.SSH || old.Root != cfg.Root) {
		return observability.NewError(observability.CodeAlreadyExists,
			fmt.Sprintf("node %s is already %s:%s; remove it first", cfg.Name, old.SSH, old.Root))
	}
	if w.NodeOf() != "" {
		return observability.NewError(observability.CodeStateConflict, "this workspace is itself a node; add nodes on its hub")
	}
	cluster, err := w.EnsureCluster(newClusterID())
	if err != nil {
		return err
	}
	info, err := prepareNode(node.Client{Config: cfg, Cluster: cluster})
	if err != nil {
		return err
	}
	cfg.Root = info.Root
	if err := w.SetNode(cfg); err != nil {
		return err
	}
	if err := w.SetNodeSeen(cfg.Name, time.Now()); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "added node %s: %s:%s\n", cfg.Name, cfg.SSH, cfg.Root)
	writeNodeInfo(stdout, info)
	fmt.Fprintf(stdout, "run a crew there with: mate crew spawn <project> <id> --brief <file> --node %s\n", cfg.Name)
	return nil
}

func newClusterID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func prepareNode(c node.Client) (node.Info, error) {
	ctx, cancel := context.WithTimeout(context.Background(), nodeCheckWait)
	defer cancel()
	var info node.Info
	err := c.Call(ctx, node.OpPrepare, node.PrepareRequest{}, &info)
	return info, err
}

func writeNodeInfo(out io.Writer, info node.Info) {
	fmt.Fprintf(out, "  mate %s on %s; harnesses: %s\n", info.Version, info.OS, dashIfEmpty(strings.Join(info.Harnesses, ", ")))
	if info.Version != config.Version {
		fmt.Fprintf(out, "  warning: this mate is %s; keep the two the same\n", config.Version)
	}
	if len(info.Missing) > 0 {
		fmt.Fprintf(out, "  missing on its login shell's PATH: %s\n", strings.Join(info.Missing, ", "))
	}
	if !info.GitHub {
		fmt.Fprintln(out, "  gh is not logged in there: a crew with --deliver pr cannot open its pull request")
	}
}

// cmdNodeList implements `mate node list`: what is recorded; it reaches no
// machine.
func cmdNodeList(args []string, stdout, stderr io.Writer) error {
	w, _, err := nodeArgs("node list", "", args, 0, stderr)
	if err != nil {
		return err
	}
	nodes := w.Nodes()
	if len(nodes) == 0 {
		fmt.Fprintln(stdout, "no nodes; every crew runs on this machine (mate node add <name> <ssh-host>)")
		return nil
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tSSH\tROOT\tCREWS\tLAST HEARD\tERROR")
	for _, n := range nodes {
		crews, err := nodeCrews(w, n.Name)
		if err != nil {
			return err
		}
		st, err := w.ReadNodeState(n.Name)
		if err != nil {
			return err
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n", n.Name, n.SSH, n.Root, len(crews), nodeTime(st.Seen), dashIfEmpty(st.Error))
	}
	return tw.Flush()
}

func nodeTime(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

// cmdNodeCheck implements `mate node check <name>`.
func cmdNodeCheck(args []string, stdout, stderr io.Writer) error {
	w, name, err := nodeArgs("node check", "<name>", args, 1, stderr)
	if err != nil {
		return err
	}
	c, err := node.Dial(w, name)
	if err != nil {
		return err
	}
	info, err := prepareNode(c)
	if err != nil {
		if errors.Is(err, node.ErrUnreachable) {
			_ = w.SetNodeError(name, err.Error(), time.Now())
		}
		return err
	}
	if err := w.SetNodeSeen(name, time.Now()); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "node %s answers: %s:%s\n", name, c.Config.SSH, info.Root)
	writeNodeInfo(stdout, info)
	return nil
}

// nodeArgs parses the flags of a node subcommand that takes n names.
func nodeArgs(cmd, usage string, args []string, n int, stderr io.Writer) (*store.Workspace, string, error) {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return nil, "", &usageError{err}
	}
	if fs.NArg() != n {
		return nil, "", newUsageErrorf("usage: mate %s %s[--workspace <dir>]", cmd, strings.TrimLeft(usage+" ", " "))
	}
	w, err := resolveWorkspace(*workspaceFlag)
	return w, fs.Arg(0), err
}

// cmdNodeRemove implements `mate node remove <name> [--abandon]`. It changes
// nothing on the machine. --abandon is for one that is gone for good: it
// closes the crews there as failed, and each keeps the last branch this
// machine fetched.
func cmdNodeRemove(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("node remove", flag.ContinueOnError)
	fs.SetOutput(stderr)
	workspaceFlag := fs.String("workspace", "", "workspace directory")
	abandon := fs.Bool("abandon", false, "close the crews still open there as failed, without reaching the machine")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return &usageError{err}
	}
	if fs.NArg() != 1 {
		return newUsageError("usage: mate node remove <name> [--abandon] [--workspace <dir>]")
	}
	w, err := resolveWorkspace(*workspaceFlag)
	if err != nil {
		return err
	}
	name := fs.Arg(0)
	if _, err := w.Node(name); err != nil {
		return err
	}
	crews, err := nodeCrews(w, name)
	if err != nil {
		return err
	}
	if len(crews) > 0 && !*abandon {
		return observability.NewError(observability.CodeStateConflict, fmt.Sprintf(
			"node %s still runs %d open crew(s): %s; stop them first, or pass --abandon when the machine is gone for good", name, len(crews), joinCrews(crews)))
	}
	for _, id := range crews {
		if err := w.UpdateCrewMeta(id[0], id[1], map[string]string{
			crewstate.MetaState:     string(crewstate.StateFailed),
			crewstate.MetaStoppedAt: time.Now().UTC().Format(time.RFC3339),
			spawn.MetaFailedReason:  "node " + name + " was removed with --abandon",
		}); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "closed %s/%s as failed; its branch here is as the node last sent it\n", id[0], id[1])
	}
	if err := w.RemoveNode(name); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "removed node %s; nothing on the machine was changed\n", name)
	return nil
}

func joinCrews(crews [][2]string) string {
	var out []string
	for _, id := range crews {
		out = append(out, id[0]+"/"+id[1])
	}
	return strings.Join(out, ", ")
}

// nodeCrews are the open crews on a node, as project and crew.
func nodeCrews(w *store.Workspace, name string) ([][2]string, error) {
	var out [][2]string
	for _, ref := range w.Projects() {
		crews, err := spawn.ListCrews(w, ref.Name)
		if err != nil {
			return nil, err
		}
		for _, c := range crews {
			if !c.Closed && c.Node == name {
				out = append(out, [2]string{ref.Name, c.Crew})
			}
		}
	}
	return out, nil
}

// freshenProject brings the copies of project's remote crews up to date
// before a command prints them, and returns one line per node that could not
// be read. With a core running the copies are current and nothing is asked.
func freshenProject(w *store.Workspace, project string) []string {
	nodes := w.Nodes()
	if len(nodes) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), nodePullWait)
	defer cancel()
	notes := make([]string, len(nodes))
	var wg sync.WaitGroup
	for i, n := range nodes {
		wg.Go(func() {
			st, err := w.ReadNodeState(n.Name)
			if err == nil && !st.Unreachable() && time.Since(st.Seen) < nodeFresh && !oldCopies(w, n.Name, project) {
				return
			}
			err = spawn.PullProject(ctx, w, nodeDeps, n.Name, project)
			switch {
			case err == nil:
			case !errors.Is(err, node.ErrUnreachable):
				notes[i] = fmt.Sprintf("node %s answers, but not every crew's copy here could be brought up to date: %v", n.Name, err)
			default:
				notes[i] = fmt.Sprintf("node %s could not be read; its crews are shown as of %s: %v", n.Name, nodeTime(st.Seen), err)
			}
		})
	}
	wg.Wait()
	var out []string
	for _, note := range notes {
		if note != "" {
			out = append(out, note)
		}
	}
	return out
}

// oldCopies reports whether a crew of project on the node has a copy that
// could not be brought up to date: hearing the node says nothing of it.
func oldCopies(w *store.Workspace, on, project string) bool {
	crews, err := nodeCrews(w, on)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(crews, func(id [2]string) bool {
		cur, err := w.ReadNodeCursor(id[0], id[1])
		return id[0] == project && (err != nil || cur.Error != "")
	})
}

// freshenCrew brings one crew's copy up to date before a command decides
// something on it, and fails when its node cannot be read: a review or a
// merge of an old copy would be of the wrong commit. A crew of this machine
// is up to date.
func freshenCrew(ctx context.Context, w *store.Workspace, project, crew string) (node.CrewRecord, error) {
	if len(w.Nodes()) == 0 || store.ValidateProjectName(project) != nil || store.ValidateCrewID(crew) != nil {
		return node.CrewRecord{}, nil
	}
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return node.CrewRecord{}, err
	}
	on, open := node.OpenOn(meta)
	if on == "" || !open {
		return node.CrewRecord{}, nil
	}
	return spawn.PullCrew(ctx, w, nodeDeps, project, crew, on)
}

// onNode runs a command about a crew on the crew's node and prints what it
// printed there. ran is false when the crew runs on this machine and the
// caller goes on.
func onNode(w *store.Workspace, project, crew string, req node.CLIRequest, stdout, stderr io.Writer) (ran bool, err error) {
	if len(w.Nodes()) == 0 {
		return false, nil
	}
	on, reply, err := spawn.NodeCLI(context.Background(), w, nodeDeps, project, crew, req)
	if on == "" {
		return false, err
	}
	fmt.Fprint(stderr, reply.Stderr)
	fmt.Fprint(stdout, reply.Stdout)
	return true, err
}

// tellOnNode is onNode for a command that says something to the crew
// (spawn.TellNode). The commit last reviewed goes along: a fresh session's
// diff starts from it.
func tellOnNode(w *store.Workspace, project, crew, source, text string, req node.CLIRequest, stdout, stderr io.Writer) (ran bool, err error) {
	if len(w.Nodes()) == 0 {
		return false, nil
	}
	req.Reviewed, _ = latestReviewedCommit(w, project, crew)
	on, reply, err := spawn.TellNode(context.Background(), w, nodeDeps, project, crew, source, text, req)
	if on == "" {
		return false, err
	}
	fmt.Fprint(stderr, reply.Stderr)
	fmt.Fprint(stdout, reply.Stdout)
	return true, err
}

// nodeSourceArg is `--from` for a forwarded command.
func nodeSourceArg(source string) string { return "--from=" + source }

// errCrewOnNode is why the console has no pane to show for a crew on a node,
// and how to see it.
func errCrewOnNode(w *store.Workspace, project, crew, on string) error {
	host := on
	if n, err := w.Node(on); err == nil {
		host = n.SSH
	}
	meta, _ := w.ReadCrewMeta(project, crew)
	return observability.NewError(observability.CodeStateConflict, fmt.Sprintf(
		"crew %s of %s runs on node %s; `mate peek %s %s` reads its pane, and `ssh -t %s herdr --session %s agent attach %s` opens it",
		crew, project, on, project, crew, host, dashIfEmpty(meta[node.MetaNodeSession]), dashIfEmpty(meta[node.MetaNodeAgent])))
}

// expandHome is path with a leading ~/ in this user's home.
func expandHome(path string) (string, error) {
	rest, ok := strings.CutPrefix(path, "~/")
	if !ok {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return home + "/" + rest, nil
}
