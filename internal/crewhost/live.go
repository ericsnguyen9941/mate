package crewhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/platform"
)

// ErrHeld is a Crew that already has a host: two agents must not share a
// session.
var ErrHeld = errors.New("crewhost: another host holds this crew")

// lockHolder is what LockName says about the host that holds it, for a stop
// of one that does not answer. A stop takes the lock too, and names no pid:
// nobody is to signal the process, the core for one, that is only ending
// what a host left.
type lockHolder struct {
	proc
	Version int `json:"version"`
}

// lockWait outlasts every question held asks of the lock.
const lockWait = 2 * time.Second

// takeLock takes the Crew's host lock for holder, or ErrHeld.
func takeLock(crewDir string, holder lockHolder) (unlock func(), err error) {
	f, err := os.OpenFile(filepath.Join(crewDir, LockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// held takes the lock shared for an instant to ask about it; a host does
	// not start or fail by that.
	ok, err := platform.TryLock(f)
	for deadline := time.Now().Add(lockWait); err == nil && !ok && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		ok, err = platform.TryLock(f)
	}
	if err != nil || !ok {
		f.Close()
		if err == nil {
			err = ErrHeld
		}
		return nil, err
	}
	data, err := json.Marshal(holder)
	if err == nil {
		err = f.Truncate(0)
	}
	if err == nil {
		_, err = f.WriteAt(append(data, '\n'), 0)
	}
	unlock = func() {
		// Closing alone would leave the lock with a child this process is
		// starting at that moment, until the child runs its program.
		_ = platform.Unlock(f)
		_ = f.Close()
	}
	if err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// held is the host that holds the Crew's lock, and whether one does.
func held(crewDir string) (lockHolder, bool, error) {
	var holder lockHolder
	f, err := os.OpenFile(filepath.Join(crewDir, LockName), os.O_RDWR, 0)
	if os.IsNotExist(err) {
		return holder, false, nil
	}
	if err != nil {
		return holder, false, err
	}
	defer f.Close()
	free, err := platform.TryRLock(f)
	if free {
		_ = platform.Unlock(f)
	}
	if err != nil || free {
		return holder, false, err
	}
	// The pid is written just after the lock is taken. A read in between
	// finds none, or the last holder's, which runs no more: nobody is
	// signalled for it.
	_ = json.NewDecoder(f).Decode(&holder)
	return holder, true, nil
}

// aliveTimeout bounds the one question Alive asks a host.
const aliveTimeout = time.Second

// Alive reports whether a host holds the Crew in crewDir: it answers on its
// socket, or, starting or wedged, still holds its lock. asked is false when
// the question was cut short, which says nothing about the host.
func Alive(ctx context.Context, crewDir string) (alive, asked bool) {
	c := Dial(crewDir)
	c.Timeout = aliveTimeout
	if _, err := c.State(ctx); err == nil || Refused(err) {
		return true, true
	}
	if ctx.Err() != nil {
		return false, false
	}
	holder, taken, err := held(crewDir)
	return taken && holder.PID > 0, err == nil
}

// Ended is what End found and did.
type Ended struct {
	// Live is whether a host or an agent was there to end.
	Live bool
	// Forced says why the end was not the agent's own clean exit.
	Forced string
}

const (
	// startWait is how long a host that holds the lock may take to bind its
	// socket, which is the first thing it does.
	startWait = 5 * time.Second
	// answersWithin is how long a host may take to say how its agent is
	// before it counts as hung. One that is still starting has bound its
	// socket and answers once the agent runs.
	answersWithin = 5 * time.Second
	// endWait bounds another stop's work under the lock.
	endWait = 4 * killWait
)

// End ends the agent of the Crew in crewDir and its host, whatever state
// they are in, and on a nil error has proven both gone: a host that answers
// stops its agent, which has wait to exit on its own; one that does not is
// signalled; and an agent a dead host left is ended too. It withdraws the
// launch, so a host that was started and does not hold the Crew yet never
// will. A Crew with neither is not an error. Once begun it runs to its end
// even when ctx is done: a stop cut short would leave the agent running
// unheld.
func End(ctx context.Context, crewDir string, wait time.Duration) (Ended, error) {
	ctx = context.WithoutCancel(ctx)
	var out Ended
	if !exists(crewDir, LockName) && !exists(crewDir, LaunchName) {
		return out, nil
	}
	var unlock func()
	// The lock may go to another stop, or a host that starts, in between.
	for try := 0; unlock == nil; try++ {
		holder, alive, err := held(crewDir)
		if err != nil {
			return out, err
		}
		if alive {
			if err := endHolder(ctx, crewDir, holder, wait, &out); err != nil {
				return out, err
			}
		}
		if unlock, err = takeLock(crewDir, lockHolder{Version: ProtocolVersion}); err != nil && (try == 3 || !errors.Is(err, ErrHeld)) {
			return out, err
		}
	}
	defer unlock()
	if err := carryPrompt(crewDir); err != nil {
		return out, fmt.Errorf("crewhost: keep the first message of the crew's launch: %w", err)
	}
	if err := os.Remove(filepath.Join(crewDir, LaunchName)); err != nil && !os.IsNotExist(err) {
		return out, fmt.Errorf("crewhost: withdraw the crew's launch: %w", err)
	}
	left, err := endLeftover(crewDir)
	if left.any {
		out.Live = true
		if out.Forced == "" {
			out.Forced = "the crew's host was gone and had left commands of its agent running"
			if left.agent {
				out.Forced = "the crew's host was gone and had left its agent running"
			}
		}
	}
	if err != nil {
		return out, err
	}
	_ = os.Remove(SocketPath(crewDir))
	return out, nil
}

// Forget drops what only a next host of the Crew in crewDir would read: the
// launch, the messages the agent never took, the record of its process and
// the socket. It is for a Crew that is closed for good, after End; one that
// is only stopped is still owed its messages. What the agent did (LogName)
// and what the host said (OutputName) stay for people to read, and so does
// the lock's file, which another process may have open. A Crew that has a
// host is ErrHeld, and one whose agent, or a command of it, still runs is an
// error too: nothing is dropped then.
func Forget(crewDir string) error {
	if !exists(crewDir, LockName) && !exists(crewDir, LaunchName) {
		return nil
	}
	unlock, err := takeLock(crewDir, lockHolder{Version: ProtocolVersion})
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := readAgentRecord(crewDir)
	if err != nil {
		return err
	}
	if rec != nil {
		t, err := listProcs()
		if err != nil {
			return fmt.Errorf("crewhost: look for the agent an earlier host left (pid %d): %w", rec.PID, err)
		}
		if left := t.family(append([]proc{rec.proc}, rec.Running...)); len(left) > 0 {
			return fmt.Errorf("crewhost: the crew is not over: of what its agent ran, %s still run", pids(left))
		}
	}
	// The launch first: without it no host starts, whatever else is left.
	for _, name := range []string{LaunchName, MessagesName, agentName} {
		for _, path := range []string{filepath.Join(crewDir, name), filepath.Join(crewDir, name+".tmp")} {
			if rerr := os.Remove(path); rerr != nil && !os.IsNotExist(rerr) {
				err = errors.Join(err, rerr)
			}
		}
	}
	if rerr := os.Remove(SocketPath(crewDir)); rerr != nil && !os.IsNotExist(rerr) {
		err = errors.Join(err, rerr)
	}
	if err != nil {
		return fmt.Errorf("crewhost: forget the crew: %w", err)
	}
	return nil
}

func exists(dir, name string) bool {
	_, err := os.Lstat(filepath.Join(dir, name))
	return !os.IsNotExist(err)
}

// endHolder ends whoever holds the Crew's lock: a host is asked to stop, and
// signalled when it does not answer or stays; another stop is waited for.
func endHolder(ctx context.Context, crewDir string, holder lockHolder, wait time.Duration, out *Ended) error {
	forced, answered, err := askStop(ctx, crewDir, wait)
	out.Live = out.Live || answered || holder.PID > 0
	if err == nil {
		out.Forced = forced
		if lockFree(crewDir, killWait) {
			return nil
		}
	}
	why := "did not exit after its stop"
	if err != nil {
		why = fmt.Sprintf("did not answer its stop (%v)", err)
	}
	for _, s := range []struct {
		sig  syscall.Signal
		name string
	}{{syscall.SIGTERM, "SIGTERM"}, {syscall.SIGKILL, "SIGKILL"}} {
		holder, still, err := held(crewDir)
		if err != nil {
			return err
		}
		if !still {
			return nil
		}
		if holder.PID <= 0 {
			if lockFree(crewDir, endWait) {
				return nil
			}
			return errors.New("crewhost: another stop of this crew has not ended")
		}
		if holder.PID == os.Getpid() {
			return errors.New("crewhost: the crew's host runs in this very process and did not end")
		}
		out.Live = true
		t, err := listProcs()
		if err != nil {
			return fmt.Errorf("crewhost: signal the crew's host (pid %d): %w", holder.PID, err)
		}
		// When it does not run, or its pid is another program's by now, the
		// lock is on its way to be free, or somebody else's.
		if t.runs(holder.proc) {
			if err := platform.Signal(holder.PID, s.sig); err != nil && !errors.Is(err, syscall.ESRCH) {
				return fmt.Errorf("crewhost: signal the crew's host (pid %d): %w", holder.PID, err)
			}
			out.Forced = fmt.Sprintf("the crew's host %s; sent %s to pid %d", why, s.name, holder.PID)
		}
		// On SIGTERM a host stops its agent, which takes a while.
		if lockFree(crewDir, 3*killWait) {
			return nil
		}
	}
	return errors.New("crewhost: the crew's host still runs after SIGKILL")
}

// askStop asks the host to stop its agent. The question goes first whether
// it answers at all, so a hung host costs answersWithin and not wait. Only
// one that takes the question and says nothing counts as hung: a host that
// cannot be reached may be about to bind its socket, and one that hangs up
// is ending by itself, so both are asked again until the lock is free.
func askStop(ctx context.Context, crewDir string, wait time.Duration) (forced string, answered bool, err error) {
	c := Dial(crewDir)
	c.Timeout = answersWithin
	for deadline := time.Now().Add(startWait); ; time.Sleep(50 * time.Millisecond) {
		if _, err = c.State(ctx); err == nil || Refused(err) {
			if !answered {
				answered, deadline = true, time.Now().Add(wait+startWait)
			}
			if forced, err = c.Stop(ctx, wait); err == nil || Refused(err) {
				return forced, true, err
			}
		}
		if _, still, herr := held(crewDir); herr == nil && !still {
			return "", answered, nil
		}
		var slow net.Error
		if errors.As(err, &slow) && slow.Timeout() || !time.Now().Before(deadline) {
			return "", answered, err
		}
	}
}

// lockFree waits up to wait for nobody to hold the Crew's lock.
func lockFree(crewDir string, wait time.Duration) bool {
	for deadline := time.Now().Add(wait); ; time.Sleep(20 * time.Millisecond) {
		if _, still, err := held(crewDir); err == nil && !still {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
	}
}
