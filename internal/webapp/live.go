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
	mates map[string]*liveMate // by Mate directory
	news  chan struct{}        // closed at the next event, and replaced
}

type liveMate struct {
	turn *matehost.Item // the turn in flight, nil between turns
	busy bool
}

func newLive() *live { return &live{mates: map[string]*liveMate{}, news: make(chan struct{})} }

// changed is closed when a Mate does something.
func (l *live) changed() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.news
}

// mate is the turn a Mate is on, and whether it is on one. The first ask
// starts listening to its host, until ctx ends.
func (l *live) mate(ctx context.Context, dir string) (*matehost.Item, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.mates[dir]
	if m == nil {
		m = &liveMate{}
		l.mates[dir] = m
		go l.listen(ctx, dir, m)
	}
	return m.turn, m.busy
}

func (l *live) listen(ctx context.Context, dir string, m *liveMate) {
	set := func(turn *matehost.Item, busy bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		m.turn, m.busy = turn, busy
		close(l.news)
		l.news = make(chan struct{})
	}
	for ctx.Err() == nil {
		events, err := matehost.Dial(dir).Subscribe(ctx)
		if err == nil {
			for ev := range events {
				turn := ev.Item
				if turn != nil && (turn.Done || turn.News != 0) {
					turn = nil // the history file has it, or it is a news's
				}
				set(turn, ev.State.Busy)
			}
			set(nil, false)
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second): // the host is down, or let go of us
		}
	}
}
