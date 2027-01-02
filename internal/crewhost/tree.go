package crewhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/platform"
)

// proc is one process. A pid alone may be another program's by the next
// look; a pid and the second it started in are one process's, and nothing
// here signals a process on less.
type proc struct {
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	// Start is platform.ProcessStart, where that says more than Started.
	Start string `json:"start,omitempty"`
	// PPID is its parent and PGID its process group as of the look.
	PPID int `json:"ppid,omitempty"`
	PGID int `json:"pgid,omitempty"`
}

// procs is one look at the machine's processes, by pid. A zombie is not in
// it: it has ended.
type procs map[int]proc

// lookTimeout bounds one ps.
const lookTimeout = 20 * time.Second

// listProcs is a look with ps. A look that failed says nothing about any
// process, least of all that it is gone, so a list without this very process
// is an error too.
func listProcs() (procs, error) {
	ctx, cancel := context.WithTimeout(context.Background(), lookTimeout)
	defer cancel()
	ps, err := exec.LookPath("ps")
	if err != nil {
		ps = "/bin/ps"
	}
	cmd := exec.CommandContext(ctx, ps, "-A", "-o", "pid=", "-o", "ppid=", "-o", "pgid=", "-o", "stat=", "-o", "lstart=")
	// ps prints a start in the reader's own language and time zone, and the
	// captain travels.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list the processes: ps: %w", err)
	}
	all := procs{}
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if len(f) >= 4 && strings.HasPrefix(f[3], "Z") {
			continue
		}
		p, err := parseProc(f)
		if err != nil {
			return nil, fmt.Errorf("list the processes: ps printed %q: %w", strings.TrimSpace(line), err)
		}
		p.Start = platform.ProcessStart(p.PID)
		all[p.PID] = p
	}
	if _, ok := all[os.Getpid()]; !ok {
		return nil, errors.New("list the processes: ps left this process out")
	}
	return all, nil
}

// thisProc is this process.
func thisProc() (proc, error) {
	t, err := listProcs()
	return t[os.Getpid()], err
}

func parseProc(f []string) (p proc, err error) {
	if len(f) < 5 {
		return p, errors.New("too few columns")
	}
	for i, n := range []*int{&p.PID, &p.PPID, &p.PGID} {
		if *n, err = strconv.Atoi(f[i]); err != nil {
			return p, err
		}
	}
	p.Started, err = time.Parse("Mon Jan 2 15:04:05 2006", strings.Join(f[4:], " "))
	return p, err
}

// runs reports whether p itself still runs. Where Started is all there is to
// go by, two looks may round it to seconds that are one apart.
func (t procs) runs(p proc) bool {
	q, ok := t[p.PID]
	if ok && p.Start != "" && q.Start != "" {
		return p.Start == q.Start
	}
	return ok && q.Started.Sub(p.Started).Abs() <= time.Second
}

// family is what of known still runs, whatever runs below that, and whoever
// shares a process group with one of them: a shell that ended leaves its
// commands to init, but in its group. A group counts only while a process
// known to be the family's is in it, since an empty one's number goes to a
// stranger. This process is never of the family.
func (t procs) family(known []proc) []proc {
	self := os.Getpid()
	in, groups := map[int]bool{}, map[int]bool{}
	var out []proc
	add := func(p proc) {
		if in[p.PID] || p.PID == self || p.PID <= 1 {
			return
		}
		in[p.PID] = true
		out = append(out, p)
		if p.PGID > 1 && p.PGID != t[self].PGID {
			groups[p.PGID] = true
		}
	}
	for _, p := range known {
		if t.runs(p) {
			add(t[p.PID])
		}
	}
	for n := -1; n != len(out); {
		n = len(out)
		for _, p := range t {
			if in[p.PPID] || groups[p.PGID] {
				add(p)
			}
		}
	}
	slices.SortFunc(out, func(a, b proc) int { return a.PID - b.PID })
	return out
}

// kept is noted, what ran below agent at the last look, without what agent
// had let go by the time it ended itself: a daemon, whose own starter ended
// before it, in a process group of its own, and all that runs below that. It
// may be a build server, or a mate core. A command of agent's own is none:
// its parent is the agent, or, where agent is a wrapper, a child that shares
// agent's group, since a harness gives each command a group of its own.
func (t procs) kept(agent proc, noted []proc) []proc {
	agents := map[int]bool{agent.PID: true}
	for n := 0; n != len(agents); {
		n = len(agents)
		for _, p := range noted {
			if agents[p.PPID] && p.PGID == agent.PID {
				agents[p.PID] = true
			}
		}
	}
	free := map[int]bool{} // a daemon, and with that its group
	for _, p := range noted {
		if q := t[p.PID]; t.runs(p) && !agents[p.PPID] && q.PPID != p.PPID && q.PGID == q.PID {
			free[p.PID] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(noted), func(p proc) bool {
		if q, ok := t[p.PID]; ok && free[q.PGID] {
			return true
		}
		seen := map[int]bool{}
		for pid := p.PID; pid > 1 && !seen[pid]; pid = t[pid].PPID {
			if free[pid] {
				return true
			}
			seen[pid] = true
		}
		return false
	})
}

// orphans are who is left of the group a leader that has only just ended
// led. A pid that still names a group is given to no new process, so a
// leader that is there again leads a group of its own.
func (t procs) orphans(leader int) []proc {
	if _, again := t[leader]; again || leader <= 1 {
		return nil
	}
	var out []proc
	for _, p := range t {
		if p.PGID == leader {
			out = append(out, p)
		}
	}
	return out
}

// signal sends sig to family, by process group: that takes in what was
// forked since the look. Whether it worked is for the next look to say, as
// the errors do not: macOS answers EPERM for a group of zombies.
func (t procs) signal(family []proc, sig syscall.Signal) {
	own, sent := t[os.Getpid()].PGID, map[int]bool{}
	for _, p := range family {
		switch {
		case p.PGID == own || p.PGID <= 1:
			_ = platform.Signal(p.PID, sig)
		case !sent[p.PGID]:
			sent[p.PGID] = true
			_ = platform.SignalGroup(p.PGID, sig)
		}
	}
}

// endFamily ends known and all its family: first, and SIGKILL for what still
// runs wait later. leader, when not 0, is a process group whose leader has
// just ended and whose members go too. found is whether anything ran; an
// error is that something still does, or that nobody can tell.
func endFamily(known []proc, leader int, first syscall.Signal, wait time.Duration) (found bool, err error) {
	var family []proc
	for _, sig := range []syscall.Signal{first, syscall.SIGKILL} {
		sent := map[int]bool{}
		deadline := time.Now().Add(wait)
		for pause := 20 * time.Millisecond; ; pause = min(2*pause, 400*time.Millisecond) {
			var t procs
			if t, err = listProcs(); err == nil {
				if leader != 0 {
					known, leader = append(slices.Clone(known), t.orphans(leader)...), 0
				}
				if family = t.family(known); len(family) == 0 {
					return found, nil
				}
				// The next look knows this one's by their pids and starts.
				found, known = true, family
				if len(sent) == 0 || sig == syscall.SIGKILL {
					t.signal(family, sig)
				}
				for _, p := range family {
					// One that came since: the others were asked, and asking
					// twice reads as "now" to some programs.
					if len(sent) > 0 && !sent[p.PID] && sig != syscall.SIGKILL {
						_ = platform.Signal(p.PID, sig)
					}
				}
				for _, p := range family {
					sent[p.PID] = true
				}
			}
			if !time.Now().Before(deadline) {
				break
			}
			time.Sleep(pause)
		}
	}
	if err != nil {
		return found, err
	}
	// The last look signalled what it found: look once more.
	t, err := listProcs()
	if err != nil {
		return found, err
	}
	if family = t.family(known); len(family) > 0 {
		return found, fmt.Errorf("%s still run after SIGKILL", pids(family))
	}
	return found, nil
}

func pids(list []proc) string {
	words := make([]string, len(list))
	for i, p := range list {
		words[i] = strconv.Itoa(p.PID)
	}
	return "pid " + strings.Join(words, ", ")
}
