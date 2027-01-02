package core

import (
	"context"
	"fmt"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nguyenngocanh94/mate/internal/loopstat"
	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/notifications"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// NativeNotifier is this machine's notifier, asked once: nil on a machine
// that cannot notify (Linux without notify-send, a system mate has no
// notifier for), which then runs no notification loop at all.
func NativeNotifier() notifications.Sender {
	if notifications.Supported() {
		return notifications.Native{}
	}
	return nil
}

// notifyLoop sends the captain a native notification for news waiting on
// them, and reports recorded state every 10 minutes without news
// (internal/notifications), for as long as the engine runs, including while
// the console's terminal is backgrounded.
//
// It reads the engine's shared snapshot rather than loading the workspace
// itself: a second query.Load every five seconds cost as much again as the
// snapshot, which the console, Office and City already keep fresh
// (CON-256). The snapshot's questions to hosts are bounded (livenessBound), so
// a host that hangs delays no notification past them. It never waits on
// the Mate to deliver a notification.
//
// It ticks on a change rather than every five seconds (CON-270): once as it
// starts, then after any notice of the change feed (Wake) or a snapshot
// computed for another reader (computed), no sooner than notifyGap after
// its last tick; when the 10-minute report falls due
// (notifications.NextReport); and every notifySafety at the latest, for a
// change no notice told of. A tick that failed waits a minute, whatever
// wakes it.
type notifyLoop struct {
	root     string
	snapshot func(context.Context) (query.Snapshot, uint64, error)
	sender   notifications.Sender
	// gap, safety and retry are notifyGap, notifySafety and notifyRetry;
	// a test shortens them.
	gap, safety, retry time.Duration
	// wake holds one pending change (Wake, computed).
	wake chan struct{}
	// seen is the count of the last snapshot a tick read (snapshotCache's
	// seq): a snapshot computed is a change only when it is another.
	seen atomic.Uint64
	// reading is set while a tick reads the snapshot: one computed then is
	// the one it reads, or older.
	reading atomic.Bool
	// url is the dashboard's, read as the loop starts: a click opens the
	// captain's desk there.
	url func() string
	// stat records each tick past the shared snapshot it waits for, which
	// is the snapshot's own cost (CON-263); nil records nothing.
	stat *loopstat.Loop
	// replies reads the Mates' reports for each tick.
	replies replyReader

	// cancel and done are set by Start and read by Stop: the engine calls
	// each once, Stop on a goroutine it starts after Start has returned.
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	err    error
	status string
}

// Start begins the loop. It never fails the engine: a workspace whose
// `.mate/.env` says MATE_NOTIFICATIONS=off runs no loop and says nothing,
// and one that cannot run it keeps the reason for Engine.Notifications.
func (n *notifyLoop) Start(ctx context.Context) error {
	err := n.start(ctx)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.err = err
	return nil
}

// notificationsOn is `.mate/.env`'s MATE_NOTIFICATIONS: on unless it says
// off.
func notificationsOn(ws *store.Workspace) (bool, error) {
	env, err := ws.LoadEnv()
	if err != nil {
		return false, err
	}
	switch value := strings.ToLower(strings.TrimSpace(env["MATE_NOTIFICATIONS"])); value {
	case "off", "false", "0", "no":
		return false, nil
	case "", "on", "true", "1", "yes":
		return true, nil
	default:
		return false, fmt.Errorf("MATE_NOTIFICATIONS must be on or off")
	}
}

func (n *notifyLoop) start(ctx context.Context) error {
	ws, err := store.Open(n.root)
	if err != nil {
		return err
	}
	if on, err := notificationsOn(ws); err != nil || !on {
		return err
	}
	path, err := ws.Resolve(filepath.Join(ws.StateDir(), "notifications.json"))
	if err != nil {
		return err
	}
	if _, err := ws.Resolve(path + ".lock"); err != nil {
		return err
	}
	dashboardURL := n.url()
	ctx, cancel := context.WithCancel(ctx)
	// The goroutine closes the channel made here, never n.done (the
	// CON-207 race).
	done := make(chan struct{})
	n.cancel, n.done = cancel, done
	go func() {
		defer close(done)
		n.run(ctx, ws, path, dashboardURL)
	}()
	return nil
}

const (
	// notifyGap is the least time between two ticks a change brought: a
	// burst of notices costs one tick, and never more than the five-second
	// poll it replaced.
	notifyGap = 5 * time.Second
	// notifySafety is the longest the loop goes without a tick.
	notifySafety = time.Minute
	// notifyRetry is the wait after a tick that failed.
	notifyRetry = time.Minute
)

// Wake is a change: the loop ticks once notifyGap has passed since its
// last tick. It never blocks.
func (n *notifyLoop) Wake() {
	if n.wake == nil {
		return
	}
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// computed is the engine's snapshot cache keeping snapshot seq: a change
// unless the loop's own last tick read it.
func (n *notifyLoop) computed(seq uint64) {
	if !n.reading.Load() && n.seen.Load() != seq {
		n.Wake()
	}
}

func (n *notifyLoop) durations() (gap, safety, retry time.Duration) {
	gap, safety, retry = notifyGap, notifySafety, notifyRetry
	if n.gap > 0 {
		gap = n.gap
	}
	if n.safety > 0 {
		safety = n.safety
	}
	if n.retry > 0 {
		retry = n.retry
	}
	return gap, safety, retry
}

// run ticks at once, then on a change or a deadline until ctx ends.
func (n *notifyLoop) run(ctx context.Context, ws *store.Workspace, path, dashboardURL string) {
	gap, safety, retry := n.durations()
	timer := time.NewTimer(0)
	defer timer.Stop()
	// next is when the next tick runs; earliest is the soonest a change
	// may bring it.
	next, earliest := time.Now(), time.Time{}
	for {
		timer.Reset(time.Until(next))
		select {
		case <-ctx.Done():
			return
		case <-n.wake:
			if at := later(earliest, time.Now()); at.Before(next) {
				next = at
			}
			continue
		case <-timer.C:
		}
		n.reading.Store(true)
		snap, seq, err := n.snapshot(ctx)
		n.seen.Store(seq)
		n.reading.Store(false)
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		if err == nil {
			start := n.stat.Begin()
			err = notifications.Tick(ctx, path, notificationSnapshot(ctx, ws, snap, dashboardURL, &n.replies, now), n.sender, now)
			n.stat.End(start)
		}
		n.setStatus(err)
		now = time.Now()
		if err != nil {
			earliest = now.Add(retry)
			next = earliest
			continue
		}
		earliest = now.Add(gap)
		next = now.Add(safety)
		// The report's deadline; one already past is a report that could
		// not go (no project to report on), which the safety tick retries.
		if due, ok := notifications.NextReport(path); ok && due.After(now) && due.Before(next) {
			next = due
		}
		next = later(next, earliest)
	}
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Stop ends the loop and waits for a tick in flight.
func (n *notifyLoop) Stop() {
	if n.cancel == nil {
		return
	}
	n.cancel()
	<-n.done
	n.cancel, n.done = nil, nil
}

func (n *notifyLoop) setStatus(err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.status = ""
	if err != nil {
		n.status = "notifications: " + err.Error()
	}
}

func (n *notifyLoop) read() (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.status, n.err
}

func notificationSnapshot(ctx context.Context, ws *store.Workspace, snap query.Snapshot, dashboardURL string, replies *replyReader, now time.Time) notifications.Snapshot {
	out := notifications.Snapshot{Complete: true}
	// The dashboard's URL can be the loopback one followed by the LAN one
	// (dashboardPart); the click opens on this machine, so loopback.
	office := ""
	if fields := strings.Fields(dashboardURL); len(fields) > 0 {
		office = strings.TrimRight(fields[0], "/") + "/office/"
		out.URL = office + "#captain"
	}
	for _, p := range snap.Projects {
		np := notifications.Project{Name: p.Name}
		if p.Mate.News.State == query.Unknown {
			out.Complete = false
		}
		for _, n := range p.Mate.OwedNews() {
			np.News = append(np.News, notifications.News{Key: fmt.Sprintf("%s/news/%d", p.ProjectID, n.ID), Revision: n.At.UTC().Format(time.RFC3339Nano), Title: fmt.Sprintf("#%d · %s", n.ID, n.Title)})
		}
		np.Work = workMoves(p, office)
		if ws.MateHeadless(p.ProjectID) {
			np.Replies = replies.replies(ws.MateDir(p.ProjectID), office, p.ProjectID)
		}
		np.Summary = notificationSummary(ctx, ws, p, now)
		out.Projects = append(out.Projects, np)
	}
	return out
}

// workMoves is each open work row's latest move the captain hears about
// (CON-158): put on the board, done for the captain to OK, or reopened. A
// progress line does not alert, nor does a wait: the topic it waits on is
// news, which alerts on its own. A click opens the Mate's Work tab.
func workMoves(p query.ProjectNode, office string) []notifications.Work {
	if !p.Mate.Work.IsKnown() {
		return nil
	}
	url := ""
	if office != "" {
		url = office + "#mate/" + neturl.PathEscape(p.ProjectID) + "/work"
	}
	var out []notifications.Work
	for _, w := range p.Mate.Work.Value {
		if !w.Open() {
			continue
		}
		var move query.WorkNote
		for _, n := range w.Notes {
			if n.Op == "add" || n.Op == "done" || n.Op == "reopen" {
				move = n
			}
		}
		if move.Op == "" {
			continue
		}
		var title string
		switch {
		case move.Op == "done":
			title = fmt.Sprintf("Xong #%d · %s, chờ anh OK", w.ID, w.Title)
		case move.Op == "reopen":
			title = fmt.Sprintf("Mở lại #%d · %s", w.ID, w.Title)
		case w.Kind == "proposed":
			title = fmt.Sprintf("Mate đề xuất #%d · %s", w.ID, w.Title)
		default:
			title = fmt.Sprintf("Nhận việc #%d · %s", w.ID, w.Title)
		}
		body := "Mở Mate, nhấn Ctrl+L để xem bảng Work."
		if line := strings.TrimSpace(move.Text); line != "" {
			body = line + "\n" + body
		}
		out = append(out, notifications.Work{Key: fmt.Sprintf("%s/work/%d", p.ProjectID, w.ID), At: move.At, Title: title, Body: body, URL: url})
	}
	return out
}

// replyTail is how much of the end of a Mate's history replyReader reads:
// a reply the Mate wrote longer ago than that much history is not news.
const replyTail = 256 << 10

// replyRunes bounds the opening of a reply a notification carries.
const replyRunes = 240

// replyReader reads a headless Mate's reports (matehost.Item.Report) off
// its host's history (CON-280): the manual has the Mate tell the captain
// what an app line brought in its reply, and a notification is how the
// captain hears it. It reads a history again only when the file changed.
type replyReader struct {
	mu   sync.Mutex
	read map[string]replyFile
}

type replyFile struct {
	size    int64
	mod     time.Time
	reports []matehost.Item
}

// replies are the reports in the history under mateDir, oldest first. A
// click opens the Mate's chat.
func (r *replyReader) replies(mateDir, office, project string) []notifications.Reply {
	url := ""
	if office != "" {
		url = office + "#mate/" + neturl.PathEscape(project)
	}
	var out []notifications.Reply
	for _, it := range r.reports(matehost.HistoryPath(mateDir)) {
		out = append(out, notifications.Reply{At: it.At.Add(time.Duration(it.MS) * time.Millisecond), Text: replyText(it.Reply), URL: url})
	}
	return out
}

func (r *replyReader) reports(path string) []matehost.Item {
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if f, ok := r.read[path]; ok && f.size == st.Size() && f.mod.Equal(st.ModTime()) {
		return f.reports
	}
	var reports []matehost.Item
	for _, it := range matehost.Recent(path, replyTail) {
		if it.Report() {
			reports = append(reports, it)
		}
	}
	if r.read == nil {
		r.read = map[string]replyFile{}
	}
	r.read[path] = replyFile{size: st.Size(), mod: st.ModTime(), reports: reports}
	return reports
}

// replyText is the opening of a reply in plain words, for a notification:
// its lines joined without markdown marks, at most replyRunes runes.
func replyText(reply string) string {
	unmark := strings.NewReplacer("**", "", "__", "", "`", "")
	var lines []string
	for _, l := range strings.Split(reply, "\n") {
		l = strings.TrimSpace(unmark.Replace(strings.TrimLeft(strings.TrimSpace(l), "-*#>• ")))
		if l != "" {
			lines = append(lines, l)
		}
	}
	text := strings.Join(lines, " ")
	if r := []rune(text); len(r) > replyRunes {
		text = strings.TrimSpace(string(r[:replyRunes-1])) + "…"
	}
	return text
}

func notificationSummary(ctx context.Context, ws *store.Workspace, p query.ProjectNode, now time.Time) string {
	counts := map[query.CrewStatus]int{}
	for _, c := range p.Crews {
		counts[c.Status]++
	}
	state := "chưa có Mate"
	if p.Mate.Designated.IsKnown() {
		state = "Mate ghi nhận " + p.Mate.Designated.Value.Status.String()
	}
	if p.Mate.Designated.State == query.Unknown {
		state = "không đọc được trạng thái Mate"
	}
	activity := time.Time{}
	if p.Box.IsKnown() {
		activity = p.Box.Value.LastAt
	}
	if ws.MateHeadless(p.ProjectID) {
		client := matehost.Dial(ws.MateDir(p.ProjectID))
		client.Timeout = time.Second
		if s, err := client.State(ctx); err == nil {
			state = "Mate đang chờ lượt mới"
			if s.Busy {
				state = "Mate đang xử lý từ " + s.TurnStartedAt.Local().Format("15:04")
			}
			if s.Queued > 0 {
				state += fmt.Sprintf(", %d tin đang đợi", s.Queued)
			}
		} else {
			state = "không liên lạc được Mate; cần kiểm tra"
		}
		items := matehost.History(matehost.HistoryPath(ws.MateDir(p.ProjectID)), 1)
		if len(items) > 0 {
			it := items[0]
			at := it.At.Add(time.Duration(it.MS) * time.Millisecond)
			if at.After(activity) {
				activity = at
			}
			if it.Done && it.Error != "" {
				state += "; lượt gần nhất lỗi: " + it.Error
			}
		}
	}
	line := fmt.Sprintf("%s; %d crew làm, %d chờ quyết định, %d bàn giao, %d bị chặn", state,
		counts[query.CrewWorking]+counts[query.CrewSpawned], counts[query.CrewNeedsDecision], counts[query.CrewWaitMate], counts[query.CrewBlocked])
	if !activity.IsZero() {
		age := now.Sub(activity).Truncate(time.Minute)
		if age < 0 {
			age = 0
		}
		line += "; cập nhật ghi nhận " + age.String() + " trước"
	} else {
		line += "; chưa ghi nhận hoạt động"
	}
	return line
}
