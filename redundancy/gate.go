package redundancy

import (
	"context"
	"sync"

	"github.com/gythialy/go60870/link"
)

// gate is the outbound gate. It admits one dispatch at a time, so the group can
// never write to two planes at once, and it freezes the queue during a
// switchover so that no user data can interleave with the initialisation hook.
//
// The open channel is closed while dispatches are admitted and replaced by an
// unclosed one while the queue is frozen, which makes "wait until the queue is
// open" a plain channel receive and keeps the wait compatible with a context.
type gate struct {
	mu    sync.Mutex    // held for the whole of one dispatch
	state sync.Mutex    // guards open
	open  chan struct{} // closed while dispatches are admitted
	shut  chan struct{} // closed when the group closes
}

// newGate returns an open gate that unblocks when shut closes.
func newGate(shut chan struct{}) gate {
	open := make(chan struct{})
	close(open) // starts open
	return gate{open: open, shut: shut}
}

// enter blocks until the queue is open and the caller owns the gate. The
// returned function releases it.
func (g *gate) enter(ctx context.Context) (func(), error) {
	for {
		g.state.Lock()
		open, shut := g.open, g.shut
		g.state.Unlock()
		select {
		case <-open:
		case <-shut:
			return nil, link.ErrClosed
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		g.mu.Lock()
		g.state.Lock()
		frozen := g.open != open
		g.state.Unlock()
		if frozen {
			// A switchover froze the queue while this caller waited for its
			// turn; wait for the resume instead of dispatching.
			g.mu.Unlock()
			continue
		}
		select {
		case <-shut:
			g.mu.Unlock()
			return nil, link.ErrClosed
		default:
		}
		return g.mu.Unlock, nil
	}
}

// freeze closes the queue to new dispatches and waits for the dispatch in
// flight to finish, which is the snapshot of outstanding work. The returned
// function reopens the queue. It takes no context: a switchover, once started,
// runs to completion.
func (g *gate) freeze() func() {
	g.state.Lock()
	g.open = make(chan struct{})
	g.state.Unlock()
	g.mu.Lock() // drains the dispatch in flight
	return func() {
		g.state.Lock()
		open := g.open
		g.state.Unlock()
		g.mu.Unlock()
		close(open)
	}
}
