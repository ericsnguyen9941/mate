package harness

import (
	"context"
	"slices"
	"time"

	"github.com/nguyenngocanh94/mate/internal/capability"
)

// The harness contract (docs/plans/harness-registry-2026-09-30.md, section
// 3.2): everything the core may ask about a harness. A harness is a Profile
// in a Registry; the core asks the profile instead of comparing kinds.
//
// The required part is small: who the harness is and how it launches.
// Everything else is a capability with a named state, so
// a harness that lacks one says so, with a reason, and the core takes a
// named degraded path (plan section 3.7) instead of a silent default branch.

// Profile is everything the core may ask about one harness.
type Profile interface {
	Kind() Kind
	Info() Info
	Launcher() Launcher
	Capabilities() Capabilities
}

// Info is what a harness is called, to people and on disk.
type Info struct {
	// Name is the harness as people call it ("Claude Code"), for text a
	// Mate or the captain reads.
	Name string
	// Program is the harness's executable.
	Program string
	// ConfigDir, InstructionFile and EnvKeys are the names the harness reads
	// from a directory and the environment. Code outside internal/harness
	// that spells one of them knows this harness by name; the harness
	// ratchet (ratchet_test.go) counts those spellings from here, so a
	// harness enters the ratchet by being registered.
	ConfigDir       string
	InstructionFile string
	EnvKeys         []string
	// SkillsDir is where, relative to a Mate's cwd, its skills are written.
	// The manual names it for a harness that does not discover skills on
	// its own, so it is fixed before the manual is rendered.
	SkillsDir string
	// Icon is the harness's one-cell mark, as the Console draws it in each
	// glyph alphabet.
	Icon Icon
	// Documents are the files of a working tree, relative to its top, that
	// shape what the harness does there. A Crew's harness profile records
	// each under its role, for every registered harness: a repo may carry
	// files for a harness its Crew does not run on.
	Documents []Document
	// Efforts are the reasoning-effort levels the launch passes as a flag.
	// A requested effort outside them is recorded and left out of the argv.
	Efforts []Effort
	// Autocompact reports that a Crew launch passes AgentSpec.Autocompact
	// as a flag, so the workspace's crew autocompact threshold bounds that
	// Crew's context.
	Autocompact bool
	// AdapterNotes is the harness's section of the Mate's crew-recovery
	// skill: how it is launched and what its agent does differently, as
	// measured. Markdown with no heading of its own; the skill adds one.
	AdapterNotes string
}

// Icon is a harness's mark: a Nerd Font brand glyph, the Unicode stand-in a
// terminal without that font draws, and the ASCII one for a terminal that
// draws nothing else. Each is one cell.
type Icon struct {
	Nerd    string
	Unicode string
	ASCII   string
}

// Document is a file of a working tree a harness reads, slash-separated
// and relative to the tree's top, and the role a harness profile records it
// under.
type Document struct {
	Path string
	Role string
}

// SupportsEffort reports whether the harness takes e as a launch flag.
func (i Info) SupportsEffort(e Effort) bool {
	return e != "" && slices.Contains(i.Efforts, e)
}

// Launcher lays out and builds a harness's launch (launch.go). It never
// forks the harness; spawn writes the files Prepare names and puts
// Build's spec in the launch record of the agent's host.
type Launcher interface {
	// Prepare names the files the launch needs and the data Build reads
	// back. It reads the filesystem and writes nothing.
	Prepare(ctx context.Context, req PrepareRequest) (Prepared, error)
	// Build turns the role-generic request into a startable LaunchSpec, or
	// refuses it.
	Build(ctx context.Context, spec AgentSpec) (LaunchSpec, error)
	// PaneEnv is what a Mate's environment is given so that a launch of
	// this harness the Mate makes itself (`mate crew spawn`) runs where
	// mate's own launches of it do. Each key is one of Info().EnvKeys.
	PaneEnv() ([]EnvVar, error)
}

// Capabilities are the optional parts of the contract. Every field must be
// declared by every harness: the zero Cap is "undeclared", which the
// contract suite (internal/harness/catalog) refuses, so a new field forces
// every registered harness to answer it.
type Capabilities struct {
	// Session is how the harness names a session, so a stopped Mate can be
	// resumed. Without it every start is a fresh session, and says why.
	Session Cap[SessionIdentity]
	// Hooks are the hooks a Mate's memory and inbox rest on (docs/mvp.md
	// tasks 08 and 37). Without them the harness cannot run a Mate; a Crew
	// needs none.
	Hooks Cap[HookInstaller]
	// TurnEnd is evidence that a turn ended besides the host's word that the
	// agent is between turns. Without it that word is the only evidence.
	TurnEnd Cap[TurnEndEvidence]
	// Transcript is the harness's transcript, read into turns, tool calls
	// and usage. Without it the timeline records the agent as unobserved
	// and counts no token for it.
	Transcript Cap[TranscriptSource]
	// Quota names the quota-axi row that measures the harness. Without it
	// dispatch treats the harness as having its whole allowance left.
	Quota Cap[QuotaProvider]
	// MCPConfig is handing a Mate its plugins' MCP servers
	// (PrepareRequest.MCPServers, internal/plugin). Without it a launch
	// carrying any is refused with ErrMCPUnsupported (RefuseMCPServers),
	// and the Reason is what the dashboard shows as "harness unsupported".
	MCPConfig Cap[MCPConfigurer]
	// Direct is running a Crew without a terminal, over the harness's own
	// data channel (direct.go). Without it the harness runs no Crew.
	Direct Cap[DirectAgent]
}

// MCPConfigurer is how a harness is given MCP servers: the configuration
// document its launch reads them from.
type MCPConfigurer interface {
	// MCPConfig renders servers in the harness's own MCP configuration
	// format, refusing one it cannot be given as described.
	MCPConfig(servers []MCPServer) ([]byte, error)
}

// SessionIdentity is how a harness names its sessions. One names it at
// launch, another only once the first prompt opens it, so the core asks at
// stop instead of knowing which (plan section 3.3).
type SessionIdentity interface {
	// AtStop names the session an agent launched in cwd at launched is in,
	// read from what the harness wrote on disk while it stops. Empty means
	// the harness cannot say, and the caller keeps the id it recorded; a
	// harness that names its session at launch always answers empty.
	AtStop(cwd string, launched time.Time) string
	// Resumable is nil when the session id can be resumed, or says why not,
	// before anything is launched: a *NoSessionError when the harness
	// looked and holds no record of it.
	Resumable(id string) error
}

// SessionSlimmer is a SessionIdentity whose harness keeps in a resumed session
// what an earlier launch put there, whatever its launch says now.
type SessionSlimmer interface {
	// Slim is the prompt that takes it out of the session id of an agent that
	// runs in cwd, or "" when there is nothing worth a turn.
	Slim(cwd, id string) string
}

// NoSessionError is Resumable's answer when the harness looked for a
// session and holds no record of it. Session is how the harness names it
// ("the Codex session <id>"); Missing says, as a clause, what is missing
// where. The caller, which knows where the id came from, frames the two.
type NoSessionError struct {
	Session string
	Missing string
}

func (e *NoSessionError) Error() string { return e.Session + ": " + e.Missing }

// HookInstaller is the hooks a Mate's launch installs. Launcher.Prepare
// names their files; this is what the rest of the core asks about them.
type HookInstaller interface {
	// DigestMaxBytes bounds the session-start digest the hook prints, to
	// what the harness puts in context whole.
	DigestMaxBytes() int
	// Repoint rewrites the mate binary in the hook files of the Mate whose
	// cwd this is, when the binary they name no longer exists (exists
	// reports it): the shape a workspace copied to another machine takes. It
	// keeps every other hook and reports whether it changed anything. A
	// harness whose hook files a launch always rewrites changes nothing.
	Repoint(binary, cwd string, exists func(string) bool) (changed bool, err error)
	// BareSessionHook reports whether the harness's SessionStart hook runs
	// `mate hook mate-session` without --harness, so a hook that names no
	// harness is this one's. At most one registered harness says so.
	BareSessionHook() bool
}

// TurnEndEvidence is what, besides the host's word, shows that a turn of the
// harness ended.
type TurnEndEvidence interface {
	// LogsAnswers is true when mate's own Stop hook logs the agent's answer
	// to sent.log as the turn ends. An answer logged after a line proves
	// the turn on it ended; a missing one proves nothing, because the hook
	// does not fire on every turn.
	LogsAnswers() bool
	// EndsInTranscript is true when the harness's transcript records the
	// end of every turn. Once the agent's meta names that transcript,
	// TranscriptTurnEnded is then the only rule: a host that is between
	// turns is not the end of one.
	EndsInTranscript() bool
	// TranscriptTurnEnded reports whether the transcript records a turn
	// that ended after after.
	TranscriptTurnEnded(transcript []byte, after time.Time) bool
}

// QuotaProvider names the quota-axi (https://github.com/kunchenguid/axi)
// row that measures a harness's allowance.
type QuotaProvider interface {
	// QuotaProvider is quota-axi's provider name.
	QuotaProvider() string
	// QuotaLane is the account key a schema-6 snapshot files the harness
	// under; empty means the provider's default account.
	QuotaLane() string
}

// Cap, CapStatus and Evidence are internal/capability's, which the tool
// registry shares (docs/plans/workspace-layout-and-tools-2026-10-08.md,
// section 5.2). The names stay here so every harness and call site reads
// as it did.
type (
	// CapStatus is what is known about one capability of one harness.
	CapStatus = capability.CapStatus
	// Cap is one capability's declaration; Impl is set exactly when Status
	// is CapVerified.
	Cap[T any] = capability.Cap[T]
	// Evidence is what a verified capability rests on.
	Evidence = capability.Evidence
)

const (
	// CapUndeclared is the zero value: the harness never answered. It is
	// always a bug.
	CapUndeclared = capability.Undeclared
	// CapVerified means measured on a named harness version; Impl is set.
	CapVerified = capability.Verified
	// CapUnsupported means the harness does not have it; Reason says why.
	CapUnsupported = capability.Unsupported
	// CapUnknown means not measured yet; Reason says what is missing.
	CapUnknown = capability.Unknown
)

// QuotaRow is a QuotaProvider that names one row.
type QuotaRow struct{ Provider, Lane string }

// QuotaProvider implements QuotaProvider.
func (q QuotaRow) QuotaProvider() string { return q.Provider }

// QuotaLane implements QuotaProvider.
func (q QuotaRow) QuotaLane() string { return q.Lane }
