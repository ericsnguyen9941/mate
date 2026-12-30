package crewhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
// of one that does not answer.
type lockHolder struct {
	PID     int `json:"pid"`
	Version int `json:"version"`
}

// lockWait outlasts every question held asks of the lock.
const lockWait = 300 * time.Millisecond

// takeLock takes the Crew's host lock for this process, or ErrHeld.
func takeLock(crewDir string) (unlock func(), err error) {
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
	data, err := json.Marshal(lockHolder{PID: os.Getpid(), Version: ProtocolVersion})
	if err == nil {
		err = f.Truncate(0)
	}
	if err == nil {
		_, err = f.WriteAt(append(data, '\n'), 0)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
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
	if err != nil || free {
		return holder, false, err
	}
	// The pid is written just after the lock is taken: a read in between
	// finds none, which signals nobody.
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
	_, alive, err := held(crewDir)
	return alive, err == nil
}

// Ended is what End found and did.
type Ended struct {
	// Live is whether a host or an agent was there to end.
	Live bool
	// Forced says why the end was not the agent's own clean exit.
	Forced string
}

// End ends the agent of the Crew in crewDir and its host, whatever state
// they are in, and on a nil error has proven both gone: a host that answers
// stops its agent, which has wait to exit on its own; one that does not is
// signalled; and an agent a dead host left is ended too. A Crew with
// neither is not an error. Once begun it runs to its end even when ctx is
// done: a stop cut short would leave the agent running unheld.
func End(ctx context.Context, crewDir string, wait time.Duration) (Ended, error) {
	ctx = context.WithoutCancel(ctx)
	var out Ended
	holder, alive, err := held(crewDir)
	if err != nil {
		return out, err
	}
	if alive {
		out.Live = true
		if out.Forced, err = Dial(crewDir).Stop(ctx, wait); err != nil {
			out.Forced = fmt.Sprintf("the crew's host did not answer its stop (%v)", err)
		}
		if err := endHost(crewDir, holder, &out); err != nil {
			return out, err
		}
	}
	unlock, err := takeLock(crewDir)
	if err != nil {
		return out, err
	}
	defer unlock()
	left, err := endLeftover(crewDir)
	if err != nil {
		return out, err
	}
	if left {
		out.Live = true
		if out.Forced == "" {
			out.Forced = "the crew's host was gone and had left its agent running"
		}
	}
	_ = os.Remove(SocketPath(crewDir))
	return out, nil
}

// endHost waits for the host that was told to stop to let its lock go, and
// signals the process that holds it when it does not.
func endHost(crewDir string, holder lockHolder, out *Ended) error {
	free := func(wait time.Duration) bool {
		for deadline := time.Now().Add(wait); ; time.Sleep(20 * time.Millisecond) {
			if _, still, err := held(crewDir); err == nil && !still {
				return true
			}
			if time.Now().After(deadline) {
				return false
			}
		}
	}
	if free(killWait) {
		return nil
	}
	if now, still, err := held(crewDir); err == nil && still && now.PID > 0 {
		holder = now
	}
	if holder.PID <= 0 {
		return errors.New("crewhost: the crew's host still runs after its stop and its lock names no pid; nothing was signalled")
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if err := platform.Signal(holder.PID, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("crewhost: signal the crew's host (pid %d): %w", holder.PID, err)
		}
		out.Forced = fmt.Sprintf("the crew's host did not exit after its stop; sent %v to pid %d", sig, holder.PID)
		if free(3 * killWait) {
			return nil
		}
	}
	return fmt.Errorf("crewhost: the crew's host (pid %d) still runs after SIGKILL", holder.PID)
}
