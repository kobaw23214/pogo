package llm

import (
	"context"
	"sync"
	"time"
)

// Cutting a wait before a retry short.
//
// A failed model call waits before it is tried again: this client's backoff,
// or the time the provider asked for (Retry-After). A person watching the
// wait may know better (the network is back, the quota was raised) and ask
// for the next attempt now. RetryNow carries that request to whatever wait is
// in progress under a context: the client's own retries and the agent loop's
// wait after a cut-off reply both wait through Wait.
//
// Skipping spends nothing: the attempt that follows is the one the wait was
// for, counted as it would have been, so a person pressing the button cannot
// buy more attempts than the budget allows. A request when nothing is waiting
// does nothing and is not kept for a later wait.
//
// Whoever waits reports a skip itself, after the wait, so that the report
// comes before anything the next attempt reports: the client calls its
// OnRetry hook again, and the loop emits another retry event, each a copy of
// the wait's RetryInfo with Delay 0 and SkippedBy set.

// RetryNow is a session's handle on its waits. The zero value is not usable;
// a nil one is inert.
type RetryNow struct {
	mu      sync.Mutex
	waiters map[chan string]struct{}
}

func NewRetryNow() *RetryNow { return &RetryNow{waiters: map[chan string]struct{}{}} }

// Skip ends every wait in progress under r at once, on behalf of by ("user").
// It reports whether there was one.
func (r *RetryNow) Skip(by string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(r.waiters)
	for ch := range r.waiters {
		ch <- by // buffered: each waiter has room for one
		delete(r.waiters, ch)
	}
	return n > 0
}

// Waiting reports whether a wait is in progress under r.
func (r *RetryNow) Waiting() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.waiters) > 0
}

func (r *RetryNow) enter() chan string {
	ch := make(chan string, 1)
	r.mu.Lock()
	r.waiters[ch] = struct{}{}
	r.mu.Unlock()
	return ch
}

func (r *RetryNow) leave(ch chan string) {
	r.mu.Lock()
	delete(r.waiters, ch)
	r.mu.Unlock()
}

type retryNowKey struct{}

// WithRetryNow returns a context whose waits r can cut short.
func WithRetryNow(ctx context.Context, r *RetryNow) context.Context {
	return context.WithValue(ctx, retryNowKey{}, r)
}

// Wait waits d before a retry, staying cancellable: a cancel during a
// 30-second Retry-After returns at once with the context's error. Under a
// context with a RetryNow (WithRetryNow) the wait can also be cut short; by
// then says on whose behalf, and is "" for a wait that ran its course.
func Wait(ctx context.Context, d time.Duration) (by string, err error) {
	if d <= 0 {
		return "", ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	var skip chan string
	if r, _ := ctx.Value(retryNowKey{}).(*RetryNow); r != nil {
		skip = r.enter()
		defer r.leave(skip)
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-t.C:
		return "", nil
	case by = <-skip:
		return by, nil
	}
}
