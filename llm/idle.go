package llm

import (
	"errors"
	"io"
	"sync"
	"time"
)

// DefaultStreamIdleTimeout is how long a response may go without delivering a
// single byte, once its headers have arrived, before the attempt is abandoned.
//
// Five minutes is Codex's default for the same guard (stream_idle_timeout_ms =
// 300000), and it is the right order of magnitude for a second reason: the
// longest quiet first step measured on pogo's own providers is 150 seconds (GLM
// at its highest reasoning effort, docs/agent-latency-and-tool-surface-2026-11-12.md
// §2.3), so this leaves a factor of two over the worst healthy case even on a
// provider that sends nothing at all while it thinks. Without the guard the only
// bound was the 30-minute request timeout, which is also the web run's own
// ceiling: one stalled stream cost the whole run.
const DefaultStreamIdleTimeout = 5 * time.Minute

// ErrStreamStalled means a response went quiet: its headers arrived, and then no
// byte of any kind did for the stream idle timeout. The attempt was abandoned by
// this client, not by the caller's context.
var ErrStreamStalled = errors.New("model stream stalled")

// idleBody is a response body with a watchdog on it.
//
// It counts bytes, not content. A provider's keep-alive lines (SSE comments,
// role-only frames, blank lines) reset the clock exactly like a token does,
// because they are the provider saying the request is still alive: a reasoning
// model can spend minutes before its first content delta, and a guard that
// waited for content would abandon precisely the turns that are working hardest.
// What it cannot see is anything below the body — TCP keep-alives and HTTP/2
// pings do not count, which is intended: a connection that is up while the
// stream on it is dead is the failure this exists for.
type idleBody struct {
	body  io.ReadCloser
	idle  time.Duration
	timer *time.Timer // nil when the watchdog is off
	// alive, when set, hears that bytes are arriving (Options.OnAlive), at most
	// once per aliveEvery; beat is when it last did.
	alive func()
	beat  time.Time
}

// aliveEvery spaces the calls to Options.OnAlive. A stream delivers a chunk
// every few milliseconds, and the listener only wants to know that it is.
const aliveEvery = time.Second

// watchIdle starts the clock when idle is positive. stall runs at most once per
// expiry, on the timer's goroutine, and has to make the pending Read return —
// in practice by cancelling the request's context, which is the only way to
// interrupt a body read. alive may be nil.
func watchIdle(body io.ReadCloser, idle time.Duration, stall, alive func()) *idleBody {
	b := &idleBody{body: body, idle: idle, alive: alive}
	if idle > 0 {
		b.timer = time.AfterFunc(idle, stall)
	}
	return b
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		if b.timer != nil {
			b.timer.Reset(b.idle)
		}
		if b.alive != nil {
			if now := time.Now(); now.Sub(b.beat) >= aliveEvery {
				b.beat = now
				b.alive()
			}
		}
	}
	return n, err
}

// Close stops the clock before closing the body, so a response that has been
// read to its end can never be reported as stalled afterwards.
func (b *idleBody) Close() error {
	if b.timer != nil {
		b.timer.Stop()
	}
	return b.body.Close()
}

// DefaultResponseHeaderTimeout is how long an attempt waits for the response to
// begin — its headers — once the request has gone out.
//
// Until the headers come the provider has said nothing at all, and the only
// bound on that silence was the 30-minute request timeout: a request that a
// load balancer accepted and no backend ever picked up cost a run its whole
// life. Two minutes is about five times the longest healthy wait measured on
// pogo's providers, where the headers arrive together with the first fragment:
// typically one to six seconds, sixteen for a first message on a cold cache,
// and 22 seconds at worst when the provider was queueing
// (docs/agent-latency-and-tool-surface-2026-11-12.md §2.2).
//
// It is deliberately shorter than DefaultStreamIdleTimeout. Giving up on a
// stream that has gone quiet throws away a reply in progress; giving up before
// the headers throws away nothing, since nothing has been said, and the request
// is simply made again, once: two attempts in a row with no response end the
// call (MaxUnanswered in retry.go). The clock starts when the request has been
// written, not when it was begun, so a large prompt on a slow uplink is not
// charged for its own upload.
const DefaultResponseHeaderTimeout = 2 * time.Minute

// ErrNoResponse means a request went out and no response headers came back
// within the response header timeout. The attempt was abandoned by this client.
var ErrNoResponse = errors.New("no response from the model provider")

// headerClock abandons an attempt whose response does not begin. It is armed
// from the transport's goroutine, when the request has been written, and
// stopped from the caller's, when the round trip returns; the mutex is what
// lets those two not care which comes first.
type headerClock struct {
	mu      sync.Mutex
	wait    time.Duration
	expire  func()
	timer   *time.Timer
	stopped bool
}

// requestWritten starts the clock, or restarts it when the transport wrote the
// request again on a fresh connection.
func (h *headerClock) requestWritten() {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.stopped || h.wait <= 0:
	case h.timer == nil:
		h.timer = time.AfterFunc(h.wait, h.expire)
	default:
		h.timer.Reset(h.wait)
	}
}

func (h *headerClock) stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopped = true
	if h.timer != nil {
		h.timer.Stop()
	}
}
