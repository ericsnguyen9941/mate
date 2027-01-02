package spawn

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/box"
	"github.com/nguyenngocanh94/mate/internal/brief"
	"github.com/nguyenngocanh94/mate/internal/crewhost"
	"github.com/nguyenngocanh94/mate/internal/crewstate"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// RelaunchResult is what `mate crew relaunch` established. It is the
// spawn-side facts of the new agent plus what happened to the old one.
type RelaunchResult struct {
	Project string
	Crew    string
	Harness harness.Kind
	Model   string
	Effort  harness.Effort
	Agent   string
	// Node, PID and Omitted are as in CrewResult.
	Node string
	// Note is a problem that did not stop the start.
	Note      string
	PID       string
	Omitted   []string
	SessionID string
	Repo      string
	Branch    string
	Worktree  string
	BriefPath string
	// Stopped is true when a live agent was found and stopped before the
	// new one was started: a restart of a working crew, not a recovery from
	// a dead one.
	Stopped bool
	// AlreadyGone is true when the recorded agent ran no more before this
	// call: the shape a crash leaves behind.
	AlreadyGone bool
	// FromPane is true for a crew an older mate had left in a Herdr pane
	// (PaneTabNote).
	FromPane bool
	// Resumed is true when the new agent picked up the harness conversation
	// recorded in the crew's meta; ResumedFrom is that session id.
	// ResumeNote says why a resume that was asked for did not happen, and
	// the first prompt carries it to the fresh agent.
	Resumed     bool
	ResumedFrom string
	ResumeNote  string
	// BriefDelivered is true when the agent was seen to take the prompt.
	// DeliveryWarning is the honest report of one that was not, with
	// PaneTail behind it.
	BriefDelivered  bool
	DeliveryWarning string
	PaneTail        string

	// Ordinal is which session of the crew this is (MetaSessions after the
	// relaunch): unchanged by a resume, one more otherwise. InputPath is
	// the composed opening input of a fresh session (CON-73), empty for a
	// relaunch that pointed at the brief alone.
	Ordinal   int
	InputPath string

	// launchedAt is when the harness process was started, for the meta's
	// launched_at= key. Unexported: it is a recording detail, not part of
	// what a caller reads.
	launchedAt time.Time
}

// RelaunchOptions are the choices of a relaunch beyond which crew it is.
type RelaunchOptions struct {
	// Resume continues the harness conversation recorded in the crew's meta
	// (`session_id=`) instead of starting a new one.
	Resume bool
	// Fresh composes the new session's opening input out of the brief, the
	// last hand-back, its Message and the diff since its Reviewed commit
	// (CON-73). It is a new conversation by definition, so Resume is
	// ignored with it.
	Fresh *FreshSession
	// Lost starts the crew again only when its host is dead and nobody else
	// sees to it, and is ErrCrewNotLost otherwise. A crew an older mate left
	// in a Herdr pane is started only when its agent is known to run no
	// more: a PaneCrewLeft otherwise, and nothing is ended.
	Lost bool
	// Keep starts the crew again where it stands, for a restart somebody
	// asked for: in its conversation, and still waiting if it waited. It is
	// what Lost does for a dead host, but a live agent is ended first.
	Keep bool
	// NewChat puts what the crew's agent said so far away (store.PutChatAway)
	// once it has ended, so the UIs begin at this start. What the agent
	// remembers is for Resume and Keep to say. A crew on a node keeps its log.
	NewChat bool
	// Autocompact, when not nil, is the crew's own compaction threshold from
	// this start on, 0 for the workspace's.
	Autocompact *int
}

// minAutocompact is the least threshold a harness takes: Claude Code ends at
// launch over a smaller one.
const minAutocompact = 100_000

// RelaunchCrew starts an agent for an existing crew in the worktree it
// already has (docs/mvp.md, "Đợt 2 sau M7"; firstmate's `relaunch --note`).
//
// It is the recovery path for a crew whose host or agent is gone - after a
// machine restart, or after the harness process died - while its branch,
// worktree and `.status` file are all still on disk, and the way out of a
// Herdr pane for one an older mate left there: its agent is ended first
// (endPaneCrew). `crew spawn` cannot be used for that: the branch already
// exists and the worktree is already there, and a spawn would refuse both.
// Relaunch reuses them and starts the crew's recorded harness again.
//
// The new agent is a fresh harness session unless the caller asks to resume
// (RelaunchOptions.Resume): the brief on disk - plus whatever the crew already
// wrote to its `.status` file - is the durable instruction, and firstmate's
// relaunch deliberately does not trust a harness-private conversation to
// survive a crash. The console's own recovery does ask, because a machine
// restart leaves the conversation on disk; a resume that cannot be made, or
// that does not come up, goes fresh once with the brief pointer and a note
// saying the earlier conversation is gone. note, when non-empty, is one extra
// line of progress carried into the first prompt, so a replacement does not
// repeat work that is only described in a conversation that is gone.
//
// A crew that is already closed (`state=finished|failed`) is refused: the
// task is over, and starting an agent for it would resurrect a decision
// nobody made. A crew whose worktree is gone is refused too - there is
// nothing to relaunch into, and a new spawn is the right answer.
func RelaunchCrew(ctx context.Context, w *store.Workspace, deps Deps, project, crew, note string, opts ...RelaunchOptions) (RelaunchResult, error) {
	var opt RelaunchOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if w == nil {
		return RelaunchResult{}, errUsage("spawn: a workspace is required")
	}
	if err := store.ValidateProjectName(project); err != nil {
		return RelaunchResult{}, err
	}
	if err := store.ValidateCrewID(crew); err != nil {
		return RelaunchResult{}, err
	}
	if _, ok := w.Project(project); !ok {
		return RelaunchResult{}, fmt.Errorf("%w: %s", store.ErrNoProject, project)
	}
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return RelaunchResult{}, err
	}
	if len(meta) > 0 && meta[store.MetaNode] == "" {
		// Held from before the old agent is ended until the new one is in the
		// meta: a relaunch beside this one waits, and the observer does not
		// call the agent in between `runtime_lost`.
		wait, cancel := context.WithCancel(ctx)
		defer cancel()
		if opt.Lost {
			cancel() // whoever has the lock sees to the crew: one try
		}
		unlock, err := w.LockCrewStop(wait, project, crew)
		if opt.Lost && errors.Is(err, context.Canceled) {
			return RelaunchResult{}, fmt.Errorf("%w: crew %s/%s is being stopped or started", ErrCrewNotLost, project, crew)
		}
		if err != nil {
			return RelaunchResult{}, err
		}
		defer unlock()
		if meta, err = w.ReadCrewMeta(project, crew); err != nil {
			return RelaunchResult{}, err
		}
		// The project may have been removed while this waited, by another
		// process. A file that cannot be read says no such thing.
		_ = w.LoadConfig()
		if opt.Lost {
			if err := checkLost(ctx, w, project, crew, meta); err != nil {
				return RelaunchResult{}, err
			}
		}
		if _, ok := w.Project(project); !ok {
			return RelaunchResult{}, fmt.Errorf("%w: %s", store.ErrNoProject, project)
		}
	}
	if len(meta) == 0 {
		return RelaunchResult{}, observability.NewError(observability.CodeNotFound,
			fmt.Sprintf("no crew %s is recorded for project %s; %s is empty", crew, project, w.CrewMeta(project, crew)))
	}
	if state := meta[MetaState]; crewstate.State(state).Closed() {
		return RelaunchResult{}, observability.NewError(observability.CodeStateConflict,
			fmt.Sprintf("crew %s of %s is %s; a closed crew is not relaunched - spawn a new one if the task is not over",
				crew, project, state))
	}
	return placeOf(w, deps, meta[store.MetaNode]).relaunch(ctx, project, crew, note, meta, opt)
}

// relaunch is RelaunchCrew for an open crew of this machine, under its stop
// lock.
func (h thisMachine) relaunch(ctx context.Context, project, crew, note string, meta map[string]string, opt RelaunchOptions) (_ RelaunchResult, err error) {
	w, deps := h.w, h.deps
	inPane := store.CrewInPane(meta)
	if inPane && opt.Fresh != nil {
		// Somebody has something to say to the crew's agent, which may run.
		return RelaunchResult{}, PaneCrewRefusal(project, crew)
	}
	opt.Resume = opt.Resume || opt.Keep
	if store.CrewDirect(meta) {
		meta[MetaSessionID] = CrewHostSession(ctx, w, project, crew, meta)
	}
	cfg, err := w.LoadProject(project)
	if err != nil {
		return RelaunchResult{}, err
	}
	repoCfg, err := cfg.CrewRepo(meta)
	if err != nil {
		return RelaunchResult{}, observability.WrapError(observability.CodeStateConflict,
			fmt.Sprintf("crew relaunch %s/%s refused, nothing was started (meta %s)", project, crew, w.CrewMeta(project, crew)), err)
	}
	worktree := ""
	if rel := meta[MetaWorktree]; rel != "" {
		worktree = filepath.Join(w.Root(), filepath.FromSlash(rel))
	}
	if worktree == "" {
		return RelaunchResult{}, observability.NewError(observability.CodeStateConflict,
			fmt.Sprintf("crew %s of %s records no worktree; there is nothing to relaunch into - spawn a new crew", crew, project))
	}
	if _, err := os.Stat(worktree); err != nil {
		return RelaunchResult{}, observability.NewError(observability.CodeStateConflict,
			fmt.Sprintf("the worktree of crew %s is gone (%s); there is nothing to relaunch into - spawn a new crew", crew, worktree))
	}
	briefPath := w.CrewBrief(project, crew)
	if _, err := os.ReadFile(briefPath); err != nil {
		return RelaunchResult{}, observability.NewError(observability.CodeNeedsRepair,
			fmt.Sprintf("crew %s has no readable brief at %s; a relaunch would start an agent with nothing to do", crew, briefPath))
	}
	kind, err := relaunchHarness(w, deps, meta)
	if err != nil {
		return RelaunchResult{}, err
	}
	profile, err := deps.Harnesses.Lookup(kind)
	if err != nil {
		return RelaunchResult{}, err
	}
	if err := checkCrewHarness(kind, profile); err != nil {
		return RelaunchResult{}, observability.WrapError(observability.CodeUsage,
			fmt.Sprintf("crew relaunch %s/%s refused, nothing was started or stopped", project, crew), err)
	}
	if opt.Autocompact != nil {
		if !profile.Info().Autocompact {
			return RelaunchResult{}, errUsage(fmt.Sprintf("crew %s/%s runs on %s, which decides for itself when it compacts", project, crew, kind))
		}
		if n := *opt.Autocompact; n != 0 && n < minAutocompact {
			return RelaunchResult{}, errUsage(fmt.Sprintf("a crew compacts at %d tokens or more, not at %d", minAutocompact, n))
		}
		store.SetCrewAutocompact(meta, *opt.Autocompact)
	}
	plan := crewPlan{
		project: project,
		crew:    crew,
		kind:    kind,
		profile: profile,
		model:   meta[MetaModel],
		effort:  harness.Effort(strings.TrimSpace(meta[MetaEffort])),
		// size is kept for the harness profile only: the brief on disk
		// already has the shape it chose.
		size:        brief.Size(strings.TrimSpace(meta[MetaSize])),
		branch:      meta[MetaBranch],
		worktree:    worktree,
		repoCfg:     repoCfg,
		autocompact: cmp.Or(store.CrewAutocompact(meta), w.CrewAutocompact()),
	}

	if opt.Fresh != nil {
		opt.Resume = false
	}
	decision := crewResumeDecision(deps, plan, meta, opt)
	plan.resumeID = decision.SessionID
	ordinal := SessionOrdinal(meta)
	if !decision.Resume {
		ordinal++
	}
	inputPath, running := "", false
	if opt.Fresh != nil {
		inputPath = w.CrewSessionInput(project, crew, ordinal)
		if err := writeSessionInput(ctx, w, deps, project, crew, ordinal, briefPath, worktree, repoCfg, *opt.Fresh); err != nil {
			return RelaunchResult{}, err
		}
		// Whoever asked is told that it failed and asks again: no later start
		// may name this input beside the new one.
		defer func() {
			if err != nil && !running {
				_ = os.Remove(inputPath)
			}
		}()
	}

	// 1. Everything that can be refused without touching the old agent:
	// the harness files and the argv. Claude gets a fresh settings file and
	// session id; Codex's discovery file is refreshed from the brief
	// currently on disk, so a `brief append` made after the crash is picked
	// up. The settings file is rewritten with the same content and Codex
	// reads its discovery file when a session starts, so writing them while
	// the old agent lives changes nothing for it, and a refusal here leaves
	// a live crew running.
	prep, err := prepareCrewLaunch(ctx, w, deps, deps.git(), plan)
	if err != nil {
		return RelaunchResult{}, err
	}
	launch, err := buildCrewLaunchSpec(ctx, plan, prep)
	if err != nil {
		return RelaunchResult{}, err
	}
	runner, err := h.newRunner(plan, launch)
	if err != nil {
		return RelaunchResult{}, err
	}

	// 2. The old agent, if there still is one, is ended first: two never
	// share the worktree or the conversation. For a crew left in a pane this
	// is where it is established that none runs, so nothing but reading files
	// comes between it and the start; and nobody ends such an agent unasked.
	var stopped crewStopped
	if inPane && opt.Lost {
		err = checkPaneCrewGone(ctx, w, deps, project, crew, meta)
	} else {
		stopped, err = h.endAgent(ctx, project, crew, meta)
	}
	if err != nil {
		return RelaunchResult{}, err
	}

	place, startNote := runner.place(plan), ""
	// Read now: the launch to come replaces it.
	untaken, unread, err := untakenOrders(w, project, crew, ordinal+1, inputPath)
	if err != nil {
		startNote = "may have missed the first line of its last start: " + oneLineErr(err)
	}
	if opt.NewChat {
		if err := store.PutChatAway(filepath.Join(w.CrewDir(project, crew), crewhost.LogName), deps.now()); err != nil && startNote == "" {
			startNote = "still shows its chat so far: " + oneLineErr(err)
		}
	}
	waiting, asked := "", ""
	if (opt.Lost || opt.Keep) && len(untaken) == 0 {
		waiting = waitingLine(w, project, crew, meta)
	}
	if path := lastInput(w, project, crew, meta); !slices.Contains(untaken, path) {
		asked = path
	}

	// record is the crew's meta with an agent that runs where run says.
	// Everything that said where the old agent ran is replaced; the task,
	// branch, worktree and repo are kept. `state=spawned` is not an override
	// (mvp.md section 4b): the crew's own last status verb, or an open
	// incident, still decides what the console shows.
	record := func(run map[string]string, sessionID string, launchedAt time.Time) map[string]string {
		next := make(map[string]string, len(meta)+4)
		for k, v := range meta {
			next[k] = v
		}
		for _, key := range runnerMetaKeys {
			delete(next, key)
		}
		maps.Copy(next, run)
		next[MetaSessionID] = sessionID
		next[MetaTranscript] = ""
		next[MetaLaunchedAt] = launchedAt.Format(time.RFC3339)
		next[MetaState] = CrewStateSpawned
		if strings.TrimSpace(next[MetaStartedAt]) == "" {
			next[MetaStartedAt] = deps.now().Format(time.RFC3339)
		}
		delete(next, MetaResumed)
		delete(next, MetaResumedFrom)
		if decision.Resume {
			next[MetaResumed] = "true"
			next[MetaResumedFrom] = decision.SessionID
		}
		next[MetaSessions] = strconv.Itoa(ordinal)
		if !decision.Resume && waiting == "" {
			// A new conversation: a hand-back written before this byte belongs
			// to the session that is gone, and the crew is not resting on it.
			next[MetaSessionStatusOffset] = strconv.FormatInt(statusSize(w.CrewStatus(project, crew)), 10)
		}
		delete(next, MetaStoppedAt)
		delete(next, MetaTeardown)
		delete(next, MetaFailedReason)
		return next
	}
	write := func(next map[string]string) error { return writeStartMeta(w, project, crew, next) }

	// 3. The new agent.
	start := func() (crewStarted, error) {
		var prompt string
		switch {
		case opt.Fresh != nil:
			prompt = FreshSessionPrompt(inputPath, ordinal, note)
		case waiting != "":
			prompt = stillWaitingPrompt(briefPath, asked, waiting, decision.Note)
		case decision.Resume && (opt.Lost || opt.Keep) && !unread:
			prompt = goOnPrompt(briefPath)
		case decision.Note != "":
			prompt = withAsked(resumeLostPrompt(briefPath, note, decision.Note), asked)
		default:
			prompt = RelaunchPrompt(briefPath, note)
		}
		s := crewStart{plan: plan, prep: prep, launch: launch, prompt: withInputs(prompt, untaken), conversation: conversation(meta[MetaStartedAt], ordinal)}
		// As a spawn does: a mate that dies while it waits leaves the record of
		// the conversation that its agent is in.
		if err := write(record(place, prep.SessionID, deps.now())); err != nil {
			return crewStarted{}, err
		}
		started, err := startCrewAgent(ctx, w, runner, s)
		if err != nil {
			if werr := write(meta); werr != nil {
				err = errors.Join(err, werr)
			}
		}
		return started, err
	}
	started, err := start()
	if err != nil {
		var nowhere *noPlaceError
		if !decision.Resume || ctx.Err() != nil || errors.As(err, &nowhere) {
			return RelaunchResult{}, err
		}
		// A resume that did not come up is not a reason to leave the crew
		// without an agent: the conversation is a convenience, the brief
		// and `.status` are the memory. One fresh attempt, and the prompt
		// says the earlier conversation is gone.
		decision = resumeDecision{Note: fmt.Sprintf(
			"resuming the %s session %s failed (%v); started a fresh session instead",
			kind, decision.SessionID, oneLineErr(err))}
		plan.resumeID = ""
		if prep, err = prepareCrewLaunch(ctx, w, deps, deps.git(), plan); err != nil {
			return RelaunchResult{}, err
		}
		if launch, err = buildCrewLaunchSpec(ctx, plan, prep); err != nil {
			return RelaunchResult{}, err
		}
		ordinal++ // its host tells one conversation from the next by it
		if started, err = start(); err != nil {
			return RelaunchResult{}, err
		}
	}
	running = true
	result := RelaunchResult{
		Agent:           started.meta[MetaAgent],
		PID:             started.meta[store.MetaCrewPID],
		Note:            startNote,
		FromPane:        inPane,
		Omitted:         started.omitted,
		SessionID:       started.sessionID,
		BriefDelivered:  started.delivered,
		DeliveryWarning: started.warning,
		PaneTail:        started.tail,
		launchedAt:      started.launchedAt,
	}
	result.Resumed, result.ResumeNote = decision.Resume, decision.Note
	if decision.Resume {
		result.ResumedFrom = decision.SessionID
	}
	result.Project, result.Crew, result.Harness = project, crew, kind
	result.Model, result.Effort = plan.model, plan.effort
	result.Stopped, result.AlreadyGone = stopped.live, !stopped.live
	result.Repo, result.Branch, result.Worktree, result.BriefPath = repoCfg.Name, meta[MetaBranch], worktree, briefPath
	result.Ordinal, result.InputPath = ordinal, inputPath

	// 4. The meta, written last.
	if err := write(record(started.meta, result.SessionID, result.launchedAt)); err != nil {
		return RelaunchResult{}, err
	}
	return result, nil
}

// writeSessionInput composes and writes a fresh session's opening input
// (ComposeSessionInput) for session n. The diff is `git diff --stat
// <reviewed>...HEAD` in the worktree, from the commit the latest review
// saw or the base branch when there is none; a diff that cannot be taken
// is said in the file rather than refusing the relaunch, because the three
// other parts are still what the crew needs.
func writeSessionInput(ctx context.Context, w *store.Workspace, deps Deps, project, crew string, n int, briefPath, worktree string, repoCfg store.RepoConfig, fresh FreshSession) error {
	briefText, err := os.ReadFile(briefPath)
	if err != nil {
		return err
	}
	handback, err := os.ReadFile(w.CrewHandback(project, crew))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	from := strings.TrimSpace(fresh.Reviewed)
	if from == "" {
		from = repoCfg.DefaultBranch
	}
	diffRange := from + "...HEAD"
	stat, err := deps.git().Diff(ctx, worktree, from, "HEAD", true)
	if err != nil {
		stat = fmt.Sprintf("(git diff --stat %s failed: %s)", diffRange, oneLineErr(err))
	}
	text := ComposeSessionInput(crew, n, string(briefText), string(handback), fresh.Message, diffRange, stat)
	return w.WriteCrewSessionInput(project, crew, n, []byte(text))
}

// statusSize is the size of a crew's status file, 0 when it has none yet.
func statusSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// relaunchHarness is the harness a relaunch launches: the one the crew was
// spawned with, or the workspace's crew default for a record old enough to
// have no harness= key.
func relaunchHarness(w *store.Workspace, deps Deps, meta map[string]string) (harness.Kind, error) {
	if raw := strings.TrimSpace(meta[MetaHarness]); raw != "" {
		return deps.Harnesses.Parse(raw)
	}
	return deps.defaultHarness(w.Defaults().CrewHarness, harness.RoleCrew)
}

// RelaunchPrompt is the one line a relaunched crew is sent. It is the
// spawn-time brief pointer, with a note threaded in when the caller carried
// one: the fresh agent has no conversation, so the note is how "what was
// already tried" reaches it without a hand-written brief.
func RelaunchPrompt(briefPath, note string) string {
	note = strings.Join(strings.Fields(note), " ")
	if note == "" {
		return BriefPrompt(briefPath)
	}
	return fmt.Sprintf("Read and follow the brief at %s. Progress so far: %s. Start now.", briefPath, note)
}

// resumeLostPrompt is RelaunchPrompt for a relaunch that asked to resume and
// could not: the same brief pointer, plus the sentence that tells the fresh
// agent its earlier conversation is not coming back, so it reads `.status`
// and the worktree for what is already done instead of waiting for it.
func resumeLostPrompt(briefPath, note, why string) string {
	base := strings.TrimSuffix(RelaunchPrompt(briefPath, note), " Start now.")
	return fmt.Sprintf("%s Note: %s; your earlier conversation is not available, so check the status file and the worktree for what is already done. Start now.",
		base, strings.Join(strings.Fields(why), " "))
}

// goOnPrompt is the first line of an agent started again by mate's own hand
// in the conversation it was in. The brief is no order there: an agent takes
// the newest one for the one that counts, and Codex, told to follow the brief
// after a later session's input, found the brief done, reported it, and never
// did what the Mate had asked last.
func goOnPrompt(briefPath string) string {
	return fmt.Sprintf("Your process ended and was started again. This is the same conversation; the command you were running ended with the process. Go on where you were, with everything you were asked, the last message included. Your task is written at %s, and what you were asked after it still counts.", briefPath)
}

// stillWaitingPrompt is the first line of an agent started again by mate's
// own hand for a crew that waits for somebody: line, its last status, asked
// for an answer, and a start must not read as one. why, when not empty, is
// why its conversation is gone, and asked that conversation's input.
func stillWaitingPrompt(briefPath, asked, line, why string) string {
	gone := ""
	if why != "" {
		if asked != "" {
			asked = " what that conversation was asked after it at " + asked + ","
		}
		gone = fmt.Sprintf(" Note: %s; your earlier conversation is not available, so read the brief at %s,%s the status file and the worktree to know what is already done.",
			strings.Join(strings.Fields(why), " "), briefPath, asked)
	}
	return fmt.Sprintf("Your process ended and was started again.%s Keep waiting for the answer to your last status line: change nothing and do nothing until a message comes. That line is: %s",
		gone, strings.Join(strings.Fields(line), " "))
}

// waitingLine is the status line on which the crew waits for somebody, empty
// when it does not: when its last one asks for nothing, is an earlier
// session's, or somebody has spoken to the crew since.
func waitingLine(w *store.Workspace, project, crew string, meta map[string]string) string {
	since, _ := strconv.ParseInt(strings.TrimSpace(meta[MetaSessionStatusOffset]), 10, 64)
	lines, _, err := w.ReadStatus(project, crew, since)
	if err != nil {
		return ""
	}
	for _, l := range slices.Backward(lines) {
		state := box.ParseStatus(l.Line).State
		if state == box.StateUnknown {
			continue
		}
		if state != box.StateNeedsDecision && state != box.StateWaitMate {
			return ""
		}
		info, err := os.Stat(w.CrewStatus(project, crew))
		if err != nil {
			return ""
		}
		asked := info.ModTime().Truncate(time.Second)
		// A line whose sender died before it logged it is an answer too, and
		// so is one on its way. Read before sent.log: a line leaves here only
		// once it is there.
		answered := false
		if err := w.WithCrewSay(project, crew, func(open []store.CrewSayAttempt, _ func([]store.CrewSayAttempt) error) error {
			answered = slices.ContainsFunc(open, func(a store.CrewSayAttempt) bool { return !a.At.Before(asked) })
			return nil
		}); err != nil || answered {
			return ""
		}
		sent, _, err := w.ReadSent(project, 0)
		if err != nil || slices.ContainsFunc(sent, func(e store.SentEntry) bool {
			return e.Target == store.CrewTarget(crew) && !e.Time.Before(asked)
		}) {
			return ""
		}
		return l.Line
	}
	return ""
}

// crewResumeDecision is whether a relaunch can resume, and the note that says
// why not when it was asked to and cannot. The id is the crew's `session_id=`;
// a harness that names its session only after the first prompt (Codex) left
// none at spawn, so the rollout it wrote in the worktree after launch is asked
// for, the way a Mate's stop does.
func crewResumeDecision(deps Deps, plan crewPlan, meta map[string]string, opt RelaunchOptions) resumeDecision {
	if !opt.Resume {
		return resumeDecision{}
	}
	if strings.TrimSpace(meta[MetaSessionID]) == "" && !store.CrewDirect(meta) {
		meta = withKey(meta, MetaSessionID, sessionAtStop(deps, plan.kind, plan.worktree, meta))
	}
	decision := decideResume(meta, plan.kind, StartRequest{Resume: true})
	if !decision.Resume && decision.Note == "" {
		return resumeDecision{Note: fmt.Sprintf("the crew's meta records no %s session to resume; started a fresh session instead", plan.kind)}
	}
	return checkResume(plan.profile, decision)
}

// untakenOrders are what the first line of the crew's last start named when no
// agent took it: the inputs of fresh sessions, up to session last, since what
// opened such a session is written nowhere else, and whether it was the line
// that points at the brief. A line lost again names them again. The input of
// the start to come, current, is not one.
func untakenOrders(w *store.Workspace, project, crew string, last int, current string) (inputs []string, brief bool, err error) {
	prompt, err := crewhost.UntakenPrompt(w.CrewDir(project, crew))
	if err != nil || prompt == "" {
		return nil, false, err
	}
	for n := 2; n <= last; n++ {
		path := w.CrewSessionInput(project, crew, n)
		if _, err := os.Stat(path); err == nil && path != current && strings.Contains(prompt, path) {
			inputs = append(inputs, path)
		}
	}
	return inputs, strings.HasPrefix(prompt, strings.TrimSuffix(BriefPrompt(w.CrewBrief(project, crew)), " Start now.")), nil
}

// lastInput is the input of the newest session that had one, empty when the
// brief is all the crew was opened with. A conversation that stands in for a
// lost one has none of its own, and may be lost too. One from before the crew
// began is an earlier crew's of the same id.
func lastInput(w *store.Workspace, project, crew string, meta map[string]string) string {
	began, err := time.Parse(time.RFC3339, meta[MetaStartedAt])
	if err != nil {
		return ""
	}
	for n := SessionOrdinal(meta); n >= 2; n-- {
		path := w.CrewSessionInput(project, crew, n)
		if info, err := os.Stat(path); err == nil && !info.ModTime().Before(began) {
			return path
		}
	}
	return ""
}

// withAsked points the first line of a crew whose conversation is gone at
// what that one was asked: beside the brief it is written nowhere else.
func withAsked(prompt, asked string) string {
	if asked == "" {
		return prompt
	}
	return fmt.Sprintf("%s Read and follow %s too: it is what you were asked after the brief. Start now.",
		strings.TrimSuffix(prompt, " Start now."), asked)
}

// withInputs points a first line at inputs as well.
func withInputs(prompt string, inputs []string) string {
	if len(inputs) == 0 {
		return prompt
	}
	return fmt.Sprintf("%s Read and follow %s too: no session of yours has seen it. Start now.",
		strings.TrimSuffix(prompt, " Start now."), strings.Join(inputs, " and "))
}

func withKey(meta map[string]string, key, value string) map[string]string {
	out := make(map[string]string, len(meta)+1)
	for k, v := range meta {
		out[k] = v
	}
	out[key] = value
	return out
}
