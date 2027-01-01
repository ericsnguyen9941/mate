package webapp

import (
	"context"
	"sync"
	"time"

	"github.com/nguyenngocanh94/mate/internal/matehost"
)

// live is what the Mates are doing right now: each host's events
// (matehost.Client.Subscribe), which a listener does not change.
type live struct {
	mu    sync.Mutex
	mates map[string]*mateNow // by Mate directory
	news  chan struct{}       // closed at the next event, and replaced
}

// mateNow is one Mate as its host last told it.
type mateNow struct {
	turn  *matehost.Item  // the last turn it started, going or done
	held  []matehost.Held // what waits out its undo
	queue []string        // the messages waiting for the turn to end
	busy  bool
	seq   int64 // the host's count of the state above
	n     int   // how many events were heard
}

func newLive() *live { return &live{mates: map[string]*mateNow{}, news: make(chan struct{})} }

// changed is closed when a Mate does something.
func (l *live) changed() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.news
}

// poke has what follows the Mates look again.
func (l *live) poke() {
	l.mu.Lock()
	defer l.mu.Unlock()
	close(l.news)
	l.news = make(chan struct{})
}

// mate is a Mate as it is now. The first ask starts listening to its host,
// until ctx ends.
func (l *live) mate(ctx context.Context, dir string) mateNow {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.mates[dir]
	if m == nil {
		m = &mateNow{}
		l.mates[dir] = m
		go l.listen(ctx, dir, m)
	}
	return *m
}

func (l *live) listen(ctx context.Context, dir string, m *mateNow) {
	hear := func(what func()) {
		l.mu.Lock()
		defer l.mu.Unlock()
		what()
		m.n++
		close(l.news)
		l.news = make(chan struct{})
	}
	for ctx.Err() == nil {
		events, err := matehost.Dial(dir).Subscribe(ctx)
		if err == nil {
			hear(func() { m.seq = 0 }) // a new host counts from 1 again
			for ev := range events {
				hear(func() { m.take(ev) })
			}
			hear(func() { *m = mateNow{n: m.n} })
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second): // the host is down, or let go of us
		}
	}
}

func (m *mateNow) take(ev matehost.Event) {
	if ev.Item != nil {
		m.turn = ev.Item
	}
	if ev.Seq < m.seq {
		return // told out of order: what came before says more
	}
	m.seq, m.held, m.queue, m.busy = ev.Seq, ev.State.Held, ev.Queue, ev.State.Busy
	if !m.busy && m.turn != nil && !m.turn.Done {
		m.turn = nil // its host went away with it
	}
}
