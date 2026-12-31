package outbox_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/deliver"
	"github.com/nguyenngocanh94/mate/internal/outbox"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// TestADeliveryThatOutrunsItsBoundIsARefusal: delivery holds the outbox's
// writers' lock, so a host that never answers would hold every other sender
// and enqueuer of the project with it. The delivery ends at DeliverTimeout,
// and what it leaves is what any refusal leaves: the item queued, tried
// once, the cause recorded, nothing delivered - and the lock free for the next
// attempt, which delivers.
func TestADeliveryThatOutrunsItsBoundIsARefusal(t *testing.T) {
	f := newFixture(t)
	f.host.Hang(true)
	deps := f.deps()
	deps.DeliverTimeout = 50 * time.Millisecond
	ws, err := store.Open(f.ws.Root())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	s := outbox.New(ws, deps)
	f.assign(s, "crews/k3.status@0", resolveLine)

	type result struct {
		attempt attemptResult
		err     error
	}
	done := make(chan result, 1)
	begin := time.Now()
	go func() {
		a, err := s.Attempt(context.Background(), project)
		done <- result{attemptResult{a.Refusal, a.Delivered}, err}
	}()
	var got result
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Attempt did not return: a hung host held the delivery and the outbox lock")
	}
	if took := time.Since(begin); took > 2*time.Second {
		t.Fatalf("Attempt took %s with a 50ms delivery bound", took)
	}
	if got.err != nil {
		t.Fatalf("Attempt: %v (a refusal is not an error)", got.err)
	}
	if got.attempt.delivered || !errors.Is(got.attempt.refusal, os.ErrDeadlineExceeded) && !errors.Is(got.attempt.refusal, context.DeadlineExceeded) {
		t.Fatalf("attempt = %+v, want a refusal for the deadline", got.attempt)
	}
	items := f.items()
	if len(items) != 1 || !items[0].Queued() || items[0].Attempts != 1 || items[0].LastRefusal == "" {
		t.Fatalf("outbox = %+v, want the line queued, tried once, with its refusal", items)
	}
	if lines := f.delivered(); len(lines) != 0 {
		t.Fatalf("delivered %#v in a delivery the host never answered", lines)
	}

	f.host.Hang(false)
	f.drain(s)
	if lines := f.delivered(); len(lines) != 1 || lines[0] != deliver.Marker+resolveLine {
		t.Fatalf("delivered %#v once the host answered, want the line once", lines)
	}
}

type attemptResult struct {
	refusal   error
	delivered bool
}
