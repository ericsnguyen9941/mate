package node

import (
	"encoding/json"

	"github.com/nguyenngocanh94/mate/internal/store"
)

// Protocol is the version of everything in this file. Hub and node must
// speak the same one; it goes up with any change either could misread.
const Protocol = 3

// marker starts every line a node means for its hub. A login shell may print
// lines of its own before mate runs.
const marker = "MATE-NODE "

// The operations of `mate node serve <op>`.
const (
	OpPrepare  = "prepare"  // PrepareRequest -> Info
	OpRepo     = "repo"     // RepoRequest -> RepoReply
	OpSpawn    = "spawn"    // SpawnRequest -> SpawnReply
	OpStop     = "stop"     // StopRequest -> StopReply
	OpRelaunch = "relaunch" // RelaunchRequest -> RelaunchReply
	OpCLI      = "cli"      // CLIRequest -> CLIReply
	OpSync     = "sync"     // SyncRequest -> SyncReply
	OpStream   = "stream"   // SyncRequest -> Frame, until the hub hangs up
)

// Request is what a hub writes on the node's standard input.
type Request struct {
	Protocol int             `json:"protocol"`
	Cluster  string          `json:"cluster"`
	Body     json.RawMessage `json:"body,omitempty"`
}

// Response is the one marked line that answers a Request.
type Response struct {
	Protocol int             `json:"protocol"`
	Code     string          `json:"code,omitempty"`
	Error    string          `json:"error,omitempty"`
	Body     json.RawMessage `json:"body,omitempty"`
}

// PrepareRequest makes the node's workspace this hub's, creating it when it
// is not there.
type PrepareRequest struct{}

// Info is what a node says about itself.
type Info struct {
	Root    string `json:"root"`
	Version string `json:"version"`
	OS      string `json:"os"`
	// Harnesses are the ones that run a Crew without a terminal and whose
	// program the node finds.
	Harnesses []string `json:"harnesses"`
	// Missing are the programs a Crew needs and the node does not find.
	Missing []string `json:"missing,omitempty"`
	GitHub  bool     `json:"github"`
}

// RepoRequest registers a Project and one repo of it on the node.
type RepoRequest struct {
	Project string `json:"project"`
	// Path is the repo's path relative to the workspace root, the same on
	// the hub and the node.
	Path          string `json:"path"`
	Name          string `json:"name"`
	DefaultBranch string `json:"default_branch"`
	Teardown      string `json:"teardown,omitempty"`
	Origin        string `json:"origin,omitempty"`
}

// RepoReply is where the hub pushes the repo's branches.
type RepoReply struct {
	Dir string `json:"dir"`
}

// SpawnRequest is a `mate crew spawn` the hub has already checked.
type SpawnRequest struct {
	Project string `json:"project"`
	Crew    string `json:"crew"`
	Repo    string `json:"repo"`
	// ID tells this spawn from another of the same crew id
	// (store.MetaHubSpawn).
	ID string `json:"id"`
	// Base is the commit the Crew starts from.
	Base     string `json:"base"`
	Harness  string `json:"harness"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Brief    string `json:"brief"`
	Task     string `json:"task"`
	Scout    bool   `json:"scout,omitempty"`
	Delivery string `json:"delivery"`
	Budget   int64  `json:"budget,omitempty"`
	Size     string `json:"size,omitempty"`
	// WorkspaceRules and ProjectRules are the hub's CREW.md files.
	WorkspaceRules string `json:"workspace_rules,omitempty"`
	ProjectRules   string `json:"project_rules,omitempty"`
}

// SpawnReply is what the hub reports of a spawn.
type SpawnReply struct {
	Worktree        string `json:"worktree"`
	BriefDelivered  bool   `json:"brief_delivered"`
	DeliveryWarning string `json:"delivery_warning,omitempty"`
	// Tail is what the agent and its host last said, behind a
	// DeliveryWarning.
	Tail          string `json:"tail,omitempty"`
	EffortOmitted bool   `json:"effort_omitted,omitempty"`
	// Omitted names what of the launch the Crew runs without.
	Omitted []string `json:"omitted,omitempty"`
	// Note is a problem that did not stop the start.
	Note string `json:"note,omitempty"`
}

// StopRequest closes a Crew on the node. The hub decides whether its work
// landed. With Discard false the node still refuses when the branch is not
// at Head or the worktree is dirty: the Crew has done something the hub's
// decision did not see.
type StopRequest struct {
	Project string `json:"project"`
	Crew    string `json:"crew"`
	Head    string `json:"head"`
	Discard bool   `json:"discard"`
}

// StopReply is what the stop did.
type StopReply struct {
	AlreadyGone     bool   `json:"already_gone"`
	Forced          string `json:"forced,omitempty"`
	WorktreeRemoved bool   `json:"worktree_removed"`
	Cleanup         string `json:"cleanup,omitempty"`
	// Untaken are the lines the Crew's agent never took.
	Untaken []string `json:"untaken,omitempty"`
}

// RelaunchRequest is a `mate crew relaunch`.
type RelaunchRequest struct {
	Project string `json:"project"`
	Crew    string `json:"crew"`
	Note    string `json:"note,omitempty"`
	Resume  bool   `json:"resume,omitempty"`
	// Keep is spawn.RelaunchOptions.Keep.
	Keep bool `json:"keep,omitempty"`
}

// RelaunchReply is what the relaunch established.
type RelaunchReply struct {
	Stopped  bool   `json:"stopped"`
	Worktree string `json:"worktree"`
	// DeliveryWarning, Tail, Omitted and Note are as in SpawnReply.
	DeliveryWarning string   `json:"delivery_warning,omitempty"`
	Tail            string   `json:"tail,omitempty"`
	Omitted         []string `json:"omitted,omitempty"`
	Note            string   `json:"note,omitempty"`
}

// CLIRequest runs one of the mate commands that act on a Crew's agent, on the
// node. Files replaces the arguments at its keys by files with that text.
type CLIRequest struct {
	Args  []string       `json:"args"`
	Stdin string         `json:"stdin,omitempty"`
	Files map[int]string `json:"files,omitempty"`
	// Mate is whether the Mate asks, rather than the captain.
	Mate bool `json:"mate,omitempty"`
	// Project, Crew and Reviewed name the commit the hub's latest review
	// of the Crew saw (store.MetaHubReviewed); Reviewed is empty for none.
	Project  string `json:"project"`
	Crew     string `json:"crew"`
	Reviewed string `json:"reviewed,omitempty"`
}

// CLIReply is what the command printed. A command that failed is an error
// Response instead.
type CLIReply struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

// CrewFrom is one Crew the hub follows and how far its copy has come.
type CrewFrom struct {
	Project   string `json:"project"`
	Crew      string `json:"crew"`
	Status    int64  `json:"status"`
	Incidents int64  `json:"incidents"`
}

// SyncRequest asks for what is new of each Crew.
type SyncRequest struct {
	Crews []CrewFrom `json:"crews"`
}

// SyncReply is one record per Crew asked for.
type SyncReply struct {
	Records []CrewRecord `json:"records"`
}

// Frame is one line of a stream. A frame with no record is a heartbeat.
type Frame struct {
	Record *CrewRecord `json:"record,omitempty"`
}

// CrewRecord is one Crew as the node has it. Everything after the status is
// read after it, so a `wait-mate` never arrives ahead of its hand-back.
type CrewRecord struct {
	Project string `json:"project"`
	Crew    string `json:"crew"`
	// Error is why the node could not read this Crew. Nothing else of the
	// record is then to be used.
	Error string `json:"error,omitempty"`
	// Missing is a Crew the node has no record of.
	Missing bool `json:"missing,omitempty"`
	// Status are the whole lines from StatusFrom to StatusNext.
	Status     string `json:"status,omitempty"`
	StatusFrom int64  `json:"status_from"`
	StatusNext int64  `json:"status_next"`

	Incidents     []store.IncidentEntry `json:"incidents,omitempty"`
	IncidentsNext int64                 `json:"incidents_next"`

	Meta map[string]string `json:"meta,omitempty"`
	// Docs are store.NodeDocs by name; one that does not exist is absent.
	Docs map[string]string `json:"docs,omitempty"`
	// Head is the commit of the Crew's branch, empty once it is gone.
	Head string `json:"head,omitempty"`
	// Dirty is how many files of the worktree are uncommitted.
	Dirty int `json:"dirty,omitempty"`
}
