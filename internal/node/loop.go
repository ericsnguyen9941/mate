package node

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nguyenngocanh94/mate/internal/gitx"
	"github.com/nguyenngocanh94/mate/internal/store"
)

const (
	// lookEvery is how often the loop looks for Crews spawned on, or closed
	// on, a node.
	lookEvery = 3 * time.Second
	// retryFirst and retryMax bound the wait before a broken stream is
	// opened again; it doubles in between.
	retryFirst = 2 * time.Second
	retryMax   = time.Minute
)

// Loop keeps the hub's copy of every open remote Crew current for as long as
// the core runs: one stream per node that has one. It is a part of
// internal/core's engine.
type Loop struct {
	WS  *store.Workspace
	Git gitx.Git
	// Changed is told of each Crew whose copy changed, and with an empty
	// project when a node was lost or came back.
	Changed func(project, crew string)

	cancel context.CancelFunc
	done   chan struct{}
}

// Start begins the loop and returns at once.
func (l *Loop) Start(ctx context.Context) error {
	ctx, l.cancel = context.WithCancel(ctx)
	l.done = make(chan struct{})
	go func() {
		defer close(l.done)
		l.run(ctx)
	}()
	return nil
}

// Stop hangs up every stream. The Crews go on; the next core picks up from
// the cursors.
func (l *Loop) Stop() {
	if l.cancel == nil {
		return
	}
	l.cancel()
	<-l.done
}

// followed is one node's running stream and the Crews it was opened for.
type followed struct {
	key    string
	cancel context.CancelFunc
	done   chan struct{}
}

func (l *Loop) run(ctx context.Context) {
	streams := map[string]followed{}
	var wg sync.WaitGroup
	defer wg.Wait()
	ticker := time.NewTicker(lookEvery)
	defer ticker.Stop()
	for {
		want := map[string][][2]string{}
		// No node, no remote Crew to look for: a workspace outside any
		// cluster reads nothing here.
		if len(l.WS.Nodes()) > 0 {
			crews, err := openCrews(l.WS, "", "")
			if err == nil {
				for _, id := range crews {
					if meta, err := l.WS.ReadCrewMeta(id[0], id[1]); err == nil {
						want[meta[store.MetaNode]] = append(want[meta[store.MetaNode]], id)
					}
				}
			}
		}
		for name, f := range streams {
			if f.key != fmt.Sprint(want[name]) {
				f.cancel()
				<-f.done
				delete(streams, name)
			}
		}
		for name, crews := range want {
			if _, ok := streams[name]; ok {
				continue
			}
			sctx, cancel := context.WithCancel(ctx)
			f := followed{key: fmt.Sprint(crews), cancel: cancel, done: make(chan struct{})}
			streams[name] = f
			wg.Go(func() {
				defer close(f.done)
				defer cancel()
				l.follow(sctx, name, crews)
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// follow keeps one stream open until ctx ends.
func (l *Loop) follow(ctx context.Context, name string, crews [][2]string) {
	wait := retryFirst
	for ctx.Err() == nil {
		heard, err := l.stream(ctx, name, crews)
		if ctx.Err() != nil {
			return
		}
		if heard && errors.Is(err, ErrUnreachable) {
			wait = retryFirst
		}
		if err != nil {
			_ = l.WS.SetNodeError(name, err.Error(), time.Now())
			l.changed("", "")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, retryMax)
	}
}

func (l *Loop) stream(ctx context.Context, name string, crews [][2]string) (heard bool, err error) {
	c, err := Dial(l.WS, name)
	if err != nil {
		return false, err
	}
	req, err := cursors(l.WS, crews)
	if err != nil {
		return false, err
	}
	again := &retries{pull: func(ctx context.Context, id [2]string) error {
		_, err := Pull(ctx, l.WS, l.Git, c, id[0], id[1])
		l.changed(id[0], id[1])
		return err
	}, first: retryFirst, max: retryMax}
	defer again.stop()
	err = c.Stream(ctx, req, StreamSilence, func(f Frame) error {
		if f.Record != nil {
			// A copy that cannot be written (its branch is checked out
			// here, say) must not hold up the node's other Crews: the
			// stream goes on and this one is asked for again by itself.
			if err := Apply(ctx, l.WS, l.Git, c, *f.Record); err != nil {
				again.add(ctx, [2]string{f.Record.Project, f.Record.Crew})
			}
			l.changed(f.Record.Project, f.Record.Crew)
		}
		if err := l.WS.SetNodeSeen(name, time.Now()); err != nil {
			return err
		}
		if !heard {
			heard = true
			l.changed("", "")
		}
		return nil
	})
	return heard, err
}

// retries pulls the Crews whose record could not be applied, each on its own
// and ever more rarely, until it could or stop is called. The stream does not
// send a record twice, so without this one would stay old until its Crew
// says something more.
type retries struct {
	pull       func(ctx context.Context, id [2]string) error
	first, max time.Duration

	mu sync.Mutex
	// running are the Crews being retried; true is one that failed anew
	// since its latest pull began, which that pull may not have covered.
	running map[[2]string]bool
	cancels []context.CancelFunc
	wg      sync.WaitGroup
}

func (r *retries) add(ctx context.Context, id [2]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.running[id]; ok {
		r.running[id] = true
		return
	}
	if r.running == nil {
		r.running = map[[2]string]bool{}
	}
	r.running[id] = false
	ctx, cancel := context.WithCancel(ctx)
	r.cancels = append(r.cancels, cancel)
	r.wg.Go(func() {
		defer cancel()
		r.run(ctx, id)
	})
}

func (r *retries) run(ctx context.Context, id [2]string) {
	for wait := r.first; ; wait = min(wait*2, r.max) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		r.mu.Lock()
		r.running[id] = false
		r.mu.Unlock()
		if err := r.pull(ctx, id); err != nil {
			continue
		}
		r.mu.Lock()
		if !r.running[id] {
			delete(r.running, id)
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
	}
}

// stop ends every retry. The next stream starts from the cursors, so it
// brings again what these had not.
func (r *retries) stop() {
	r.mu.Lock()
	for _, cancel := range r.cancels {
		cancel()
	}
	r.mu.Unlock()
	r.wg.Wait()
}

func (l *Loop) changed(project, crew string) {
	if l.Changed != nil {
		l.Changed(project, crew)
	}
}
