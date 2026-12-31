package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// A cluster (docs/plans/cluster-2026-12-28.md) is one hub, the workspace
// with the Mates, and nodes, other machines that run Crews for it. The hub
// lists its nodes in workspace.yaml; a node's own workspace says whose node
// it is. The hub keeps a copy of each remote Crew's files under its own
// `.mate/`, so whatever reads a Crew reads local files, wherever it runs.

// MetaNode is the crew `.meta` key naming the node a Crew runs on. Absent is
// this machine. Such a meta names no agent, host, pane or worktree: they are
// the node's, and here they would be read as this machine's.
const MetaNode = "node"

// MetaHubReviewed is the crew `.meta` key, on a node, of the commit the
// hub's latest review of the Crew saw: where a fresh session's diff starts.
const MetaHubReviewed = "hub_reviewed"

// MetaHubSpawn is the crew `.meta` key, on both sides, of the spawn a record
// belongs to. A crew id may be used again: with it the hub does not take the
// node's record of the earlier Crew for the one now coming up.
const MetaHubSpawn = "hub_spawn"

// ErrNoNode is a node name workspace.yaml does not list.
var ErrNoNode = errors.New("store: no such node")

// NodeConfig is one row of `nodes:` in workspace.yaml.
type NodeConfig struct {
	Name string `yaml:"name"`
	// SSH is the destination ssh takes: a Host of ~/.ssh/config or
	// user@host.
	SSH string `yaml:"ssh"`
	// Root is the absolute path of the node's own workspace.
	Root string `yaml:"root"`
	// Binary is the mate the node runs; empty is "mate" on its PATH.
	Binary string `yaml:"binary,omitempty"`
}

// Nodes are the workspace's nodes, in the order they were added.
func (w *Workspace) Nodes() []NodeConfig { return slices.Clone(w.snapshot().Nodes) }

// Node is the node registered under name.
func (w *Workspace) Node(name string) (NodeConfig, error) {
	for _, n := range w.snapshot().Nodes {
		if n.Name == name {
			return n, nil
		}
	}
	return NodeConfig{}, fmt.Errorf("%w: %s; `mate node list` shows them", ErrNoNode, name)
}

// SetNode adds n, or replaces the node of the same name.
func (w *Workspace) SetNode(n NodeConfig) error {
	if err := ValidateCrewID(n.Name); err != nil {
		return fmt.Errorf("store: invalid node name %q: want a kebab-case name", n.Name)
	}
	if n.SSH == "" || strings.HasPrefix(n.SSH, "-") || strings.ContainsAny(n.SSH, " \t\r\n:") {
		return fmt.Errorf("store: invalid ssh destination %q: want a Host of ~/.ssh/config or user@host", n.SSH)
	}
	return w.updateConfig(func(next *WorkspaceConfig) error {
		for i := range next.Nodes {
			if next.Nodes[i].Name == n.Name {
				next.Nodes[i] = n
				return nil
			}
		}
		next.Nodes = append(next.Nodes, n)
		return nil
	})
}

// RemoveNode drops a node from workspace.yaml and touches nothing on it.
func (w *Workspace) RemoveNode(name string) error {
	return w.updateConfig(func(next *WorkspaceConfig) error {
		i := slices.IndexFunc(next.Nodes, func(n NodeConfig) bool { return n.Name == name })
		if i < 0 {
			return fmt.Errorf("%w: %s", ErrNoNode, name)
		}
		next.Nodes = slices.Delete(next.Nodes, i, i+1)
		return nil
	})
}

// EnsureCluster is this hub's cluster id, recorded as fresh when the
// workspace has none yet. A node refuses a hub with another id.
func (w *Workspace) EnsureCluster(fresh string) (string, error) {
	id := w.snapshot().Cluster
	if id != "" {
		return id, nil
	}
	err := w.updateConfig(func(next *WorkspaceConfig) error {
		if next.Cluster == "" {
			next.Cluster = fresh
		}
		id = next.Cluster
		return nil
	})
	return id, err
}

// NodeOf is the cluster id of the hub this workspace is a node of, "" for a
// workspace that is nobody's node.
func (w *Workspace) NodeOf() string { return w.snapshot().NodeOf }

// SetNodeOf makes this workspace a node of the hub with that cluster id. A
// workspace that already has a project of its own, or another hub, is
// refused: a hub overwrites the default branch of its node's repos.
func (w *Workspace) SetNodeOf(cluster string) error {
	if cluster == "" {
		return errors.New("store: a node needs its hub's cluster id")
	}
	return w.updateConfig(func(next *WorkspaceConfig) error {
		switch {
		case next.NodeOf == cluster:
			return nil
		case next.NodeOf != "":
			return fmt.Errorf("store: %s is already the node of another hub", w.root)
		case len(next.Projects) > 0 || len(next.Nodes) > 0:
			return fmt.Errorf("store: %s is a workspace in use, with projects or nodes of its own; give the node a directory of its own", w.root)
		}
		next.NodeOf = cluster
		return nil
	})
}

// NodeState is `.mate/nodes/<node>.json`: what the hub last heard of a node.
type NodeState struct {
	// Seen is when the node last answered or sent a heartbeat.
	Seen time.Time `json:"seen"`
	// Error is why the hub cannot hear it now; empty while it can.
	Error string `json:"error,omitempty"`
	// Since is when Error began.
	Since time.Time `json:"since,omitzero"`
}

// Unreachable reports whether the last try to reach the node failed.
func (s NodeState) Unreachable() bool { return s.Error != "" }

// ReadNodeState is what the hub last heard of a node; zero for one it has
// never heard.
func (w *Workspace) ReadNodeState(node string) (NodeState, error) {
	var st NodeState
	if err := ValidateCrewID(node); err != nil {
		return st, err
	}
	data, err := os.ReadFile(w.NodeStateFile(node))
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(data, &st)
}

// SetNodeSeen records that the node answered at now.
func (w *Workspace) SetNodeSeen(node string, now time.Time) error {
	return w.writeNodeState(node, NodeState{Seen: now.UTC()})
}

// SetNodeError records that the node could not be heard. The first error's
// time stays until the node answers again.
func (w *Workspace) SetNodeError(node, why string, now time.Time) error {
	st, err := w.ReadNodeState(node)
	if err != nil {
		st = NodeState{}
	}
	if st.Error == "" {
		st.Since = now.UTC()
	}
	st.Error = oneLine(why)
	return w.writeNodeState(node, st)
}

func (w *Workspace) writeNodeState(node string, st NodeState) error {
	if err := ValidateCrewID(node); err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return w.writeFile(w.NodeStateFile(node), data, 0o644)
}

// NodeCursor is how far the hub's copy of one remote Crew has come. The
// offsets are the node's own: the hub appends lines of its own to its copy
// of the status file, so the two files' sizes differ.
type NodeCursor struct {
	Status    int64  `json:"status"`
	Incidents int64  `json:"incidents"`
	Head      string `json:"head,omitempty"`
	// Pending is an append to the hub's status file that was begun: with
	// it, an append cut off by a crash is told from one that landed.
	Pending *PendingStatus `json:"pending,omitempty"`
	// Error is why the copy could not be brought up to date when last
	// tried, though the node answered; empty once it could.
	Error string `json:"error,omitempty"`
}

// PendingStatus is the text being appended, the size the hub's status file
// had before it, and the node offset it brings the copy to.
type PendingStatus struct {
	Text string `json:"text"`
	At   int64  `json:"at"`
	Next int64  `json:"next"`
}

// ReadNodeCursor is the cursor of one remote Crew, without its lock.
func (w *Workspace) ReadNodeCursor(project, crew string) (NodeCursor, error) {
	var cur NodeCursor
	if err := validatePair(project, crew); err != nil {
		return cur, err
	}
	data, err := os.ReadFile(w.CrewNodeCursor(project, crew))
	if os.IsNotExist(err) {
		return cur, nil
	}
	if err != nil {
		return cur, err
	}
	return cur, json.Unmarshal(data, &cur)
}

// WithNodeCursor runs fn holding the lock on one remote Crew's copy: the
// core's stream and a command's own pull apply through it, so neither
// writes a line the other wrote. An append a crash cut off is finished
// before fn runs. fn saves the cursor as it goes.
func (w *Workspace) WithNodeCursor(project, crew string, fn func(cur NodeCursor, save func(NodeCursor) error) error) error {
	if err := validatePair(project, crew); err != nil {
		return err
	}
	path := w.CrewNodeCursor(project, crew)
	if _, err := w.resolve(path); err != nil {
		return err
	}
	if err := w.mkdirAll(w.CrewsDir(project)); err != nil {
		return err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lockFile(f, true); err != nil {
		return err
	}
	defer unlockFile(f)
	cur, err := w.ReadNodeCursor(project, crew)
	if err != nil {
		return err
	}
	save := func(next NodeCursor) error {
		data, err := json.Marshal(next)
		if err != nil {
			return err
		}
		return w.writeFile(path, data, 0o644)
	}
	if cur.Pending != nil {
		if cur, err = w.finishStatus(project, crew, cur, save); err != nil {
			return err
		}
	}
	return fn(cur, save)
}

// SetNodeCopyError records why one remote Crew's copy could not be brought up
// to date, "" once it could.
func (w *Workspace) SetNodeCopyError(project, crew, why string) error {
	why = oneLine(why)
	if cur, err := w.ReadNodeCursor(project, crew); err != nil || cur.Error == why {
		return err
	}
	return w.WithNodeCursor(project, crew, func(cur NodeCursor, save func(NodeCursor) error) error {
		cur.Error = why
		return save(cur)
	})
}

// AppendNodeStatus appends whole status lines of a remote Crew, text, to
// the hub's copy, and returns the cursor moved to next. Called under
// WithNodeCursor with its save.
func (w *Workspace) AppendNodeStatus(project, crew string, cur NodeCursor, text string, next int64, save func(NodeCursor) error) (NodeCursor, error) {
	if text == "" {
		cur.Status = next
		return cur, save(cur)
	}
	if !strings.HasSuffix(text, "\n") {
		return cur, errors.New("store: a node's status lines must be whole")
	}
	size, err := fileSize(w.CrewStatus(project, crew))
	if err != nil {
		return cur, err
	}
	cur.Pending = &PendingStatus{Text: text, At: size, Next: next}
	if err := save(cur); err != nil {
		return cur, err
	}
	return w.finishStatus(project, crew, cur, save)
}

// finishStatus appends cur.Pending unless it is already in the file past
// where it was to go, then clears it. The hub's own lines may have landed
// in between, so it is looked for, not expected at one offset.
func (w *Workspace) finishStatus(project, crew string, cur NodeCursor, save func(NodeCursor) error) (NodeCursor, error) {
	path := w.CrewStatus(project, crew)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return cur, err
	}
	p := cur.Pending
	landed := int64(len(data)) >= p.At && strings.Contains(string(data[p.At:]), p.Text)
	if !landed {
		if err := w.appendLine(path, strings.TrimSuffix(p.Text, "\n")); err != nil {
			return cur, err
		}
	}
	cur.Status, cur.Pending = p.Next, nil
	return cur, save(cur)
}

func fileSize(path string) (int64, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// NodeDocs are the files of a Crew's directory a node sends to its hub.
var NodeDocs = []string{briefFileName, reportFileName, handbackFileName}

// WriteNodeDoc writes the hub's copy of one of NodeDocs, unless it already
// says the same.
func (w *Workspace) WriteNodeDoc(project, crew, name string, data []byte) error {
	if err := validatePair(project, crew); err != nil {
		return err
	}
	var path string
	switch name {
	case briefFileName:
		path = w.CrewBrief(project, crew)
	case reportFileName:
		path = w.CrewReport(project, crew)
	case handbackFileName:
		path = w.CrewHandback(project, crew)
	default:
		return fmt.Errorf("store: %q is not a file a node sends", name)
	}
	if old, err := os.ReadFile(path); err == nil && string(old) == string(data) {
		return nil
	}
	return w.writeFile(path, data, 0o644)
}
