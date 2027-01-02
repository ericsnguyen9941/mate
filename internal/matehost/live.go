package matehost

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"
)

// LiveOptions are what Live runs the host with.
type LiveOptions struct {
	// Socket is where the host answers (SocketPath).
	Socket string
	// NewsPoll is how often the news log and the work board are looked at
	// (WatchNews).
	NewsPoll time.Duration
	// Signals end the host: SIGTERM and SIGHUP for `mate mate-agent host`.
	Signals <-chan os.Signal
}

// Live runs the host until it is asked to stop: the socket's stop op, a
// signal on Signals, or ctx ending. Then it stops the host (a turn in flight
// is killed) and the socket. A REPL is a client of the socket, in a process
// of its own (CON-223): one that ends, or crashes, changes nothing here.
func (h *Host) Live(ctx context.Context, opts LiveOptions) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(stopped) }) }

	go h.WatchNews(ctx, opts.NewsPoll)
	// The socket outlives ctx until the host has stopped, so its subscribers
	// hear it stopping.
	serveCtx, endServe := context.WithCancel(context.Background())
	defer endServe()
	served := make(chan error, 1)
	go func() { served <- h.Serve(serveCtx, opts.Socket, stop) }()

	var err error
	select {
	case <-stopped:
	case <-opts.Signals:
	case <-ctx.Done():
	case err = <-served:
		// The socket could not be served (its path, a bind): no client
		// could reach this host, so it does not run.
		served = nil
		if err == nil {
			err = fmt.Errorf("matehost: the socket %s stopped", opts.Socket)
		}
	}
	h.Stop(0, true)
	cancel()
	endServe()
	if served != nil {
		select {
		case serr := <-served:
			if err == nil {
				err = serr
			}
		case <-time.After(2 * time.Second):
		}
	}
	return err
}
