package matehosttest

import (
	"fmt"
	"os"
	"slices"
	"sync"
	"syscall"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// Processes plays the host processes of one project's Mate: each start is a
// Host on the Mate's socket that holds the Mate's host lock, as `mate
// mate-agent host` does, and lets both go once it has answered its stop or is
// signalled.
type Processes struct {
	t       testing.TB
	ws      *store.Workspace
	project string

	mu       sync.Mutex
	launches []matehost.Launch
	hosts    []*Host
}

// Play makes deps start project's hosts in the test's own process.
func Play(t testing.TB, ws *store.Workspace, deps *spawn.Deps, project string) *Processes {
	p := &Processes{t: t, ws: ws, project: project}
	deps.Hosts = p
	return p
}

// StartHost implements spawn.HostProcesses.
func (p *Processes) StartHost(spec spawn.HostSpec) (int, <-chan struct{}, error) {
	launch, err := matehost.ReadLaunch(spec.Dir)
	if err != nil {
		return 0, nil, err
	}
	release, ok, err := p.ws.TryMateLock(p.project, matehost.HostLock)
	if err != nil || !ok {
		return 0, nil, fmt.Errorf("the host lock is held (%v)", err)
	}
	h := Start(p.t, spec.Dir)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.launches = append(p.launches, launch)
	p.hosts = append(p.hosts, h)
	pid := 5000 + len(p.hosts)
	h.mu.Lock()
	h.pid = pid
	h.mu.Unlock()
	exited := make(chan struct{})
	go func() {
		<-h.done
		release()
		close(exited)
	}()
	return pid, exited, nil
}

// SignalHost implements spawn.HostProcesses: any signal ends the host, unless
// it stays (Host.Stay).
func (p *Processes) SignalHost(pid int, _ syscall.Signal) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if i := pid - 5001; i >= 0 && i < len(p.hosts) {
		h := p.hosts[i]
		h.mu.Lock()
		stays := h.stays
		h.mu.Unlock()
		if !stays {
			h.Close()
		}
		return nil
	}
	return syscall.ESRCH
}

// Launches are the launches the hosts were started with, oldest first.
func (p *Processes) Launches() []matehost.Launch {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.launches)
}

// Host is the host started last.
func (p *Processes) Host() *Host {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.hosts) == 0 {
		p.t.Fatal("matehosttest: no host was started")
	}
	return p.hosts[len(p.hosts)-1]
}

// Machine is the process runner of a machine that runs this test and running,
// each in its working directory: what decides whether the agent of a Mate an
// older mate ran in a pane is gone.
func Machine(running ...process.InDir) *process.FakeRunner {
	out := fmt.Sprintf("p%d\ncmate.test\nfcwd\nn/\n", os.Getpid())
	for _, p := range running {
		out += fmt.Sprintf("p%d\nc%s\nfcwd\nn%s\n", p.PID, p.Name, p.Dir)
	}
	return &process.FakeRunner{Default: process.Result{Stdout: []byte(out)}}
}
