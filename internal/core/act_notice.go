package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/notice"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// NoticeClassifier is Jev (internal/notice's Client): it names what one
// captured screen shows. The engine asks it for explain_notice alone, and
// only when Options.Notice is set.
type NoticeClassifier interface {
	Classify(context.Context, string) (notice.Result, error)
}

// explainNotice is explain_notice (CON-141): Jev's suggestion for what the
// last lines of the Mate's or a Crew's agent say. It ran in cmd/mate's
// consoleNoticeAction until CON-215's B5 (CON-232). It receives no observer
// health and writes no state. One explicit action produces one capture and
// one request, bounded by a shared deadline.
func (e *Engine) explainNotice(ctx context.Context, req coreapi.ActionRequest) (string, error) {
	ws, classifier := e.o.Workspace, e.o.Notice
	if classifier == nil {
		// A guard only: ownAction has no explain_notice without Jev.
		return "", errors.New("Jev is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, notice.Timeout)
	defer cancel()
	// Do not share Workspace's config cache with the periodic loader.
	fresh, err := store.Open(ws.Root())
	if err != nil {
		return "", err
	}
	var screen string
	switch {
	case req.TargetKind == "mate" && req.Crew == "":
		// A Mate's host has its last turns (CON-225).
		host, err := spawn.MateHost(fresh, req.Target)
		if err != nil {
			return "", err
		}
		if screen, err = hostScreen(ctx, host); err != nil {
			return "", fmt.Errorf("cannot read the headless Mate's host for notice explanation: %w", err)
		}
	case req.TargetKind == "crew" && req.Crew != "":
		var meta map[string]string
		if meta, err = fresh.ReadCrewMeta(req.Target, req.Crew); err != nil {
			return "", err
		}
		switch {
		case store.CrewInPane(meta):
			return "", fmt.Errorf("crew %s of %s has no host whose lines could be explained: an older mate started it in a Herdr pane; `mate crew relaunch %s %s` goes on without a terminal",
				req.Crew, req.Target, req.Target, req.Crew)
		case !store.CrewDirect(meta):
			return "", crewNotRunning(fresh, req.Target, req.Crew)
		}
		if screen, _, err = spawn.PeekDirectCrew(ctx, fresh, req.Target, req.Crew, notice.MaxLines); err != nil {
			return "", err
		}
	default:
		return "", errors.New("notice explanation needs a Mate or Crew")
	}
	captured := time.Now()
	result, err := classifier.Classify(ctx, screen)
	if err != nil {
		return "", err
	}
	label, ok := noticeLabels[result.Label]
	if !ok {
		return "", errors.New("unrecognized notice classification")
	}
	return fmt.Sprintf("Jev suggests: %s\n\nAdvisory only; look at the agent itself before acting.\nCaptured: %s\n\nModel confidence: %.2f (not measured accuracy)\nModel: %s\nInput tokens: %d\n\nNo automatic action is taken.",
		label, captured.Format(time.RFC3339), result.Confidence, notice.Model, result.InputTokens), nil
}

// hostScreenTurns is how many of a Mate's last turns are read.
const hostScreenTurns = 5

// hostScreen is what a Mate's host has of its last turns, as text: each
// turn's message, its reply and its error, the last notice.MaxLines lines. A
// quota or sign-in failure of `claude -p` is in a turn's error. A host with no
// turn yet has nothing to explain.
func hostScreen(ctx context.Context, host matehost.Client) (string, error) {
	items, err := host.History(ctx, hostScreenTurns)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, it := range items {
		lines = append(lines, "> "+it.Text)
		if it.Reply != "" {
			lines = append(lines, it.Reply)
		}
		if it.Error != "" {
			lines = append(lines, "error: "+it.Error)
		}
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	if text == "" {
		return "", errors.New("the headless Mate has run no turn yet")
	}
	if all := strings.Split(text, "\n"); len(all) > notice.MaxLines {
		text = strings.Join(all[len(all)-notice.MaxLines:], "\n")
	}
	return text, nil
}

var noticeLabels = map[string]string{
	"quota_warning":       "quota warning (may still continue)",
	"quota_exhausted":     "quota exhausted (requests appear blocked)",
	"auth_required":       "authentication required",
	"permission_required": "permission or trust requested",
	"update_notice":       "software update notice",
	"none":                "no current notice identified",
	"unknown":             "unclear notice; look at the agent itself",
}
