package webdeps

import (
	"context"
	"errors"
	"sync"
)

// A budget bounds what is in memory at a time. Who does not fit in waits, in
// the order of coming.
type budget struct {
	size int64

	mu      sync.Mutex
	free    int64
	waiting []*claim
}

type claim struct {
	size  int64
	given chan struct{}
}

func newBudget(size int64) *budget { return &budget{size: size, free: size} }

var errTooLarge = errors.New("more than there may be in memory")

// take returns what gives it back.
func (b *budget) take(ctx context.Context, size int64) (func(), error) {
	if size > b.size {
		return nil, errTooLarge
	}
	back := func() { b.give(size) }
	b.mu.Lock()
	if len(b.waiting) == 0 && b.free >= size {
		b.free -= size
		b.mu.Unlock()
		return back, nil
	}
	c := &claim{size: size, given: make(chan struct{})}
	b.waiting = append(b.waiting, c)
	b.mu.Unlock()
	select {
	case <-c.given:
		return back, nil
	case <-ctx.Done():
	}
	b.mu.Lock()
	for i, other := range b.waiting {
		if other == c {
			b.waiting = append(b.waiting[:i], b.waiting[i+1:]...)
			b.serve() // the next one may be smaller
			b.mu.Unlock()
			return nil, ctx.Err()
		}
	}
	b.mu.Unlock()
	b.give(size) // it was given just now
	return nil, ctx.Err()
}

func (b *budget) give(size int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.free += size
	b.serve()
}

func (b *budget) serve() {
	for len(b.waiting) > 0 && b.waiting[0].size <= b.free {
		b.free -= b.waiting[0].size
		close(b.waiting[0].given)
		b.waiting = b.waiting[1:]
	}
}

// turns gives each client a number of requests at a time, so that one build
// does not take all there is. What is more than that waits.
type turns struct {
	each int

	mu      sync.Mutex
	clients map[string]*turn
}

type turn struct {
	slots chan struct{}
	users int
}

func newTurns(each int) *turns { return &turns{each: each, clients: map[string]*turn{}} }

func (t *turns) enter(ctx context.Context, client string) (func(), error) {
	t.mu.Lock()
	c := t.clients[client]
	if c == nil {
		c = &turn{slots: make(chan struct{}, t.each)}
		t.clients[client] = c
	}
	c.users++
	t.mu.Unlock()
	leave := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if c.users--; c.users == 0 {
			delete(t.clients, client)
		}
	}
	select {
	case c.slots <- struct{}{}:
		return func() { <-c.slots; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}
