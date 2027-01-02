package main

import (
	"context"
	"fmt"
	"sync"
	"syscall"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// playedHosts counts the hosts playHosts started.
type playedHosts struct {
	mu     sync.Mutex
	starts int
}

func (p *playedHosts) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.starts
}

// playHosts plays `mate mate-agent host` for deps (CON-225) with the real host:
// a host start runs mk's host in-process on the Mate's socket, holding the
// host lock as the real process does, and it leaves, lock and socket, once it
// has answered its stop or is signalled. A test that needs no turn takes the
// host consoleFixture plays instead.
func playHosts(t *testing.T, w *store.Workspace, deps *spawn.Deps, project string, mk func(l matehost.Launch, pid int) *matehost.Host) *playedHosts {
	t.Helper()
	played := &playedHosts{}
	ctx, cancel := context.WithCancel(context.Background())
	var serving sync.WaitGroup
	var mu sync.Mutex
	ends := map[int]context.CancelFunc{}
	// Before the workspace is removed: the hosts stop serving and take
	// their sockets with them.
	t.Cleanup(func() { cancel(); serving.Wait() })
	deps.Hosts = spawn.HostFuncs{
		Start: func(spec spawn.HostSpec) (int, <-chan struct{}, error) {
			l, err := matehost.ReadLaunch(spec.Dir)
			if err != nil {
				return 0, nil, err
			}
			release, ok, err := w.TryMateLock(project, matehost.HostLock)
			if err != nil || !ok {
				return 0, nil, fmt.Errorf("the host lock is held (%v)", err)
			}
			played.mu.Lock()
			played.starts++
			pid := 5000 + played.starts
			played.mu.Unlock()
			mateHost := mk(l, pid)
			hostCtx, end := context.WithCancel(ctx)
			mu.Lock()
			ends[pid] = end
			mu.Unlock()
			exited := make(chan struct{})
			serving.Add(1)
			go func() {
				defer serving.Done()
				defer close(exited)
				defer release()
				_ = mateHost.Serve(hostCtx, matehost.SocketPath(spec.Dir), end)
			}()
			return pid, exited, nil
		},
		Signal: func(pid int, _ syscall.Signal) error {
			mu.Lock()
			end, ok := ends[pid]
			mu.Unlock()
			if !ok {
				return syscall.ESRCH
			}
			end()
			return nil
		},
	}
	return played
}
