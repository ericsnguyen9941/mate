package teardown

import (
	"context"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/platform"
	"github.com/nguyenngocanh94/mate/internal/process"
)

// Processes stops what still runs with its working directory inside the
// worktree once the crew's agent is gone: a dev server, a file watcher, an
// xcodebuild the crew started in the background. It asks with SIGTERM and
// ends it with SIGKILL after Grace. A program a person may have open there
// (process.InDir.Interactive) is left alone: the worktree going away is all
// it needs to notice.
type Processes struct {
	Runner process.Runner
	// Grace is how long a process gets after SIGTERM; zero is 5 s.
	Grace time.Duration
	// Signal sends a signal; nil is platform.Signal. Signal 0 probes.
	Signal func(pid int, sig syscall.Signal) error
}

// Sweep implements Sweep.
func (p Processes) Sweep(ctx context.Context, targets []Target, dry bool) ([]string, error) {
	run := p.Runner
	if run == nil {
		run = process.ExecRunner{}
	}
	all, err := process.WorkingDirs(ctx, run)
	if err != nil {
		if missing(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("processes: %v", err)
	}
	self, parent := os.Getpid(), os.Getppid()
	var owned []process.InDir
	for _, pr := range all {
		if pr.PID > 1 && pr.PID != self && pr.PID != parent && !pr.Interactive() && owns(targets, pr.Dir) {
			owned = append(owned, pr)
		}
	}
	signal := p.Signal
	if signal == nil {
		signal = platform.Signal
	}
	grace := p.Grace
	if grace <= 0 {
		grace = 5 * time.Second
	}
	var removed, failed []string
	for _, pr := range owned {
		if dry {
			removed = append(removed, fmt.Sprintf("process %s %d", pr.Name, pr.PID))
			continue
		}
		if err := signal(pr.PID, syscall.SIGTERM); err != nil {
			continue // already gone
		}
		deadline := time.Now().Add(grace)
		for signal(pr.PID, 0) == nil && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return removed, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
		if signal(pr.PID, 0) == nil {
			if err := signal(pr.PID, syscall.SIGKILL); err != nil {
				failed = append(failed, fmt.Sprintf("process %s %d: %v", pr.Name, pr.PID, err))
				continue
			}
		}
		removed = append(removed, fmt.Sprintf("process %s %d", pr.Name, pr.PID))
	}
	if len(failed) > 0 {
		return removed, fmt.Errorf("%s", strings.Join(failed, "; "))
	}
	return removed, nil
}
