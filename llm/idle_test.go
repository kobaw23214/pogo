package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// stallServer serves handler and guarantees every handler returns when the test
// ends, so a handler parked on a silent stream cannot hold httptest's Close.
func stallServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, release <-chan struct{})) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(w, r, release)
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	return srv
}

// park holds a response open without sending anything, the way a stalled
// provider does: the connection is fine, the stream on it is dead.
func park(r *http.Request, release <-chan struct{}) {
	select {
	case <-r.Context().Done():
	case <-release:
	}
}

// Headers arrive, then nothing. Before the watchdog this attempt lasted until
// the 30-minute request timeout; now it is abandoned and, having shown nothing,
// replayed under the ordinary retry budget.
func TestStreamThatGoesQuietBeforeAnyOutputIsAbandonedAndReplayed(t *testing.T) {
	var attempts atomic.Int32
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		w.Header().Set("Content-Type", "text/event-stream")
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			park(r, release)
			return
		}
		fmt.Fprint(w, okStream)
	})
	var seen []RetryInfo
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 2, StreamIdleTimeout: 80 * time.Millisecond,
		OnRetry: func(r RetryInfo) { seen = append(seen, r) }})

	started := time.Now()
	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	if err != nil || out.Message.Text() != "hello" || out.StopReason != StopEndTurn {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if attempts.Load() != 2 || len(seen) != 1 {
		t.Fatalf("attempts=%d retries=%+v, want one replay", attempts.Load(), seen)
	}
	if seen[0].Kind != RetryStalled || !strings.Contains(seen[0].Reason, ErrStreamStalled.Error()) {
		t.Fatalf("the retry should say the stream stalled, got %+v", seen[0])
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("took %s: the watchdog did not fire", elapsed)
	}
}

// The clock counts bytes, not content. A provider that sends only keep-alive
// lines for several idle periods — a model thinking at its highest effort — is
// alive, and abandoning it would kill exactly the turns that work hardest.
func TestKeepAliveLinesKeepAQuietStreamAlive(t *testing.T) {
	const idle = 400 * time.Millisecond
	var attempts atomic.Int32
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flush := w.(http.Flusher)
		flush.Flush()
		// Three idle periods of nothing but comments and blank lines, in every
		// shape providers use: an SSE comment, a named comment, a bare newline.
		beats := []string{": keep-alive\n\n", ":\n\n", "\n"}
		for i := 0; time.Duration(i)*40*time.Millisecond < 3*idle; i++ {
			fmt.Fprint(w, beats[i%len(beats)])
			flush.Flush()
			select {
			case <-time.After(40 * time.Millisecond):
			case <-r.Context().Done():
				return
			case <-release:
				return
			}
		}
		fmt.Fprint(w, okStream)
	})
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: -1, StreamIdleTimeout: idle})

	started := time.Now()
	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	if err != nil || out.Message.Text() != "hello" {
		t.Fatalf("a stream kept alive by keep-alive lines was abandoned: out=%+v err=%v", out, err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts=%d, want 1", attempts.Load())
	}
	if elapsed := time.Since(started); elapsed < 3*idle {
		t.Fatalf("the stream ended after %s, before the keep-alive phase could outlast the timeout", elapsed)
	}
}

// Output had been shown when the stream went quiet. It cannot be replayed here
// (the caller has printed those deltas), so the attempt ends as a stall and
// nothing of the half reply is committed.
func TestStreamThatGoesQuietAfterOutputIsNotReplayedHere(t *testing.T) {
	var attempts atomic.Int32
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":1}}\n\n")
		w.(http.Flusher).Flush()
		park(r, release)
	})
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 3, StreamIdleTimeout: 80 * time.Millisecond})

	var shown strings.Builder
	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, func(d Delta) { shown.WriteString(d.Text) })
	// A stall after output is an interruption like any other broken stream: the
	// agent loop discards the half reply and asks again.
	var interrupted *StreamInterruptedError
	if !errors.Is(err, ErrStreamStalled) || !errors.As(err, &interrupted) {
		t.Fatalf("err = %v, want a stall reported as an interruption", err)
	}
	if attempts.Load() != 1 || shown.String() != "half" {
		t.Fatalf("attempts=%d shown=%q: a reply that had been shown was replayed", attempts.Load(), shown.String())
	}
	if len(out.Message.Content) != 0 || out.StopReason == StopAborted {
		t.Fatalf("the half reply was committed, or the stall was reported as a cancel: %+v", out)
	}
	// What was observed before the stall is still real.
	if out.Usage.Input != 11 || out.Timing.TTFT <= 0 || !out.Timing.HeadersReceived {
		t.Fatalf("observations lost: usage=%+v timing=%+v", out.Usage, out.Timing)
	}
}

// The caller cancelling a quiet stream is a cancel, not a stall: the watchdog
// must never rename a stop the user asked for.
func TestCancellingAQuietStreamIsAnAbortNotAStall(t *testing.T) {
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		park(r, release)
	})
	var seen []RetryInfo
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 3, StreamIdleTimeout: time.Minute,
		OnRetry: func(r RetryInfo) { seen = append(seen, r) }})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(60 * time.Millisecond); cancel() }()

	out, err := c.Stream(ctx, "", []Message{UserText("hi")}, nil, nil)
	if err != nil || out.StopReason != StopAborted || len(seen) != 0 {
		t.Fatalf("out=%+v err=%v retries=%+v", out, err, seen)
	}
}

// A provider that needs longer than any sane default can have the watchdog
// turned off, which restores the old behaviour exactly: only the request
// timeout bounds a quiet stream.
func TestNegativeIdleTimeoutDisablesTheWatchdog(t *testing.T) {
	if c := New(Options{StreamIdleTimeout: -1}); c.streamIdle != 0 {
		t.Fatalf("streamIdle = %s, want off", c.streamIdle)
	}
	if c := New(Options{}); c.streamIdle != DefaultStreamIdleTimeout {
		t.Fatalf("streamIdle = %s, want the default %s", c.streamIdle, DefaultStreamIdleTimeout)
	}
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-time.After(250 * time.Millisecond):
			fmt.Fprint(w, okStream)
		case <-r.Context().Done():
		case <-release:
		}
	})
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: -1, StreamIdleTimeout: -1})
	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	if err != nil || out.Message.Text() != "hello" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

// The default is a deliberate number with two anchors; pin it so a change is a
// decision and not a typo.
func TestDefaultStreamIdleTimeoutIsFiveMinutes(t *testing.T) {
	if DefaultStreamIdleTimeout != 5*time.Minute {
		t.Fatalf("DefaultStreamIdleTimeout = %s", DefaultStreamIdleTimeout)
	}
}

// The request goes out and nothing comes back, not even headers: a backend that
// never picked it up. Before the header clock this attempt lasted until the
// 30-minute request timeout. Now it is abandoned and the request made again.
func TestRequestThatGetsNoResponseIsAbandonedAndRetried(t *testing.T) {
	var attempts atomic.Int32
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		if attempts.Add(1) == 1 {
			park(r, release) // no headers, no body, the connection just stays open
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, okStream)
	})
	var seen []RetryInfo
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 2, ResponseHeaderTimeout: 80 * time.Millisecond,
		OnRetry: func(r RetryInfo) { seen = append(seen, r) }})

	started := time.Now()
	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	if err != nil || out.Message.Text() != "hello" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if attempts.Load() != 2 || len(seen) != 1 {
		t.Fatalf("attempts=%d retries=%+v, want one replay", attempts.Load(), seen)
	}
	if seen[0].Kind != RetryNoResponse || !strings.Contains(seen[0].Reason, ErrNoResponse.Error()) || seen[0].Attempt != 1 {
		t.Fatalf("retry = %+v, want a no-response retry", seen[0])
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("took %s: the header clock did not fire", elapsed)
	}
}

// A provider that never answers exhausts the budget like any other failure, and
// the error says what happened rather than "context canceled".
func TestNoResponseEveryTimeEndsTheCallSayingSo(t *testing.T) {
	var attempts atomic.Int32
	srv := stallServer(t, func(_ http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		attempts.Add(1)
		park(r, release)
	})
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: -1, ResponseHeaderTimeout: 60 * time.Millisecond})
	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	if !errors.Is(err, ErrNoResponse) || strings.Contains(err.Error(), "context canceled") || attempts.Load() != 1 {
		t.Fatalf("attempts=%d err=%v", attempts.Load(), err)
	}
	if out.StopReason == StopAborted || out.Timing.HeadersReceived || out.Timing.Total <= 0 {
		t.Fatalf("a header timeout was reported as a cancel, or as a response: %+v", out)
	}
}

// Attempts that get no response headers have a count of their own: two in a row
// end the call, whatever is left of the retry budget. Under the shared budget a
// provider that had stopped answering was waited on eight times over.
func TestTwoUnansweredAttemptsInARowEndTheCall(t *testing.T) {
	var attempts atomic.Int32
	srv := stallServer(t, func(_ http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		attempts.Add(1)
		park(r, release)
	})
	var seen []RetryInfo
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 7, ResponseHeaderTimeout: 60 * time.Millisecond,
		OnRetry: func(r RetryInfo) { seen = append(seen, r) }})

	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	if !errors.Is(err, ErrNoResponse) || !strings.Contains(err.Error(), "2 attempts in a row went unanswered") {
		t.Fatalf("err = %v, want the call to end on two unanswered attempts", err)
	}
	if n := attempts.Load(); n != MaxUnanswered {
		t.Fatalf("attempts = %d, want %d: the retry budget of 7 is not what limits this", n, MaxUnanswered)
	}
	if out.StopReason == StopAborted || out.Timing.HeadersReceived {
		t.Fatalf("reported as a cancel, or as a response: %+v", out)
	}
	// One retry was announced, counted against its own limit of one.
	if len(seen) != 1 || seen[0].Kind != RetryNoResponse || seen[0].Attempt != 1 || seen[0].Max != 1 {
		t.Fatalf("retries = %+v, want one no-response retry, 1 of 1", seen)
	}
}

// The two counts do not draw on each other. With two retries allowed, a call
// that goes unanswered once and is then refused twice still has its two
// retries to spend on the refusals; under the shared budget it failed on the
// second one.
func TestAnUnansweredAttemptDoesNotSpendTheRetryBudget(t *testing.T) {
	var attempts atomic.Int32
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		switch attempts.Add(1) {
		case 1:
			park(r, release)
		case 2, 3:
			w.Header().Set("Retry-After-Ms", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, okStream)
		}
	})
	var seen []RetryInfo
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 2, ResponseHeaderTimeout: 60 * time.Millisecond,
		OnRetry: func(r RetryInfo) { seen = append(seen, r) }})

	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	if err != nil || out.Message.Text() != "hello" {
		t.Fatalf("out=%+v err=%v: the unanswered attempt spent a retry", out, err)
	}
	if attempts.Load() != 4 || len(seen) != 3 {
		t.Fatalf("attempts=%d retries=%+v", attempts.Load(), seen)
	}
	want := []RetryInfo{
		{Kind: RetryNoResponse, Attempt: 1, Max: 1},
		{Kind: RetryStatus, Attempt: 1, Max: 2},
		{Kind: RetryStatus, Attempt: 2, Max: 2},
	}
	for i, w := range want {
		if got := seen[i]; got.Kind != w.Kind || got.Attempt != w.Attempt || got.Max != w.Max {
			t.Errorf("retry %d = {%s %d/%d}, want {%s %d/%d}", i+1, got.Kind, got.Attempt, got.Max, w.Kind, w.Attempt, w.Max)
		}
	}
}

// In a row means in a row: any other outcome in between, here a refusal, is an
// answer of a kind and starts the count again.
func TestAnAnswerInBetweenStartsTheUnansweredCountAgain(t *testing.T) {
	var attempts atomic.Int32
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		switch attempts.Add(1) {
		case 1, 3:
			park(r, release)
		case 2:
			w.Header().Set("Retry-After-Ms", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, okStream)
		}
	})
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 7, ResponseHeaderTimeout: 60 * time.Millisecond})

	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	if err != nil || out.Message.Text() != "hello" || attempts.Load() != 4 {
		t.Fatalf("attempts=%d out=%+v err=%v", attempts.Load(), out, err)
	}
}

// And the other way round: failures that are answered never count as
// unanswered, so they still get the whole retry budget.
func TestAnsweredFailuresAreNotCountedAsUnanswered(t *testing.T) {
	var attempts atomic.Int32
	srv := stallServer(t, func(w http.ResponseWriter, _ *http.Request, _ <-chan struct{}) {
		if attempts.Add(1) <= 5 {
			w.Header().Set("Retry-After-Ms", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, okStream)
	})
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 7, ResponseHeaderTimeout: 60 * time.Millisecond})

	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	if err != nil || out.Message.Text() != "hello" || attempts.Load() != 6 {
		t.Fatalf("attempts=%d out=%+v err=%v", attempts.Load(), out, err)
	}
}

func TestMaxUnansweredIsTwo(t *testing.T) {
	if MaxUnanswered != 2 {
		t.Fatalf("MaxUnanswered = %d", MaxUnanswered)
	}
}

// The clock starts when the request has been written, not when it was begun: a
// large prompt on a slow uplink must not be charged for its own upload. Here
// the upload alone outlasts the timeout, because the server takes its time
// reading it, and the response then begins at once.
func TestHeaderClockDoesNotCountTheUpload(t *testing.T) {
	const wait = 500 * time.Millisecond
	var attempts atomic.Int32
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		attempts.Add(1)
		// Leave the body unread for longer than the timeout. It is far larger
		// than any socket buffer, so the client is still writing all this time.
		select {
		case <-time.After(2 * wait):
		case <-r.Context().Done():
			return
		case <-release:
			return
		}
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, okStream)
	})
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: -1, ResponseHeaderTimeout: wait})
	prompt := strings.Repeat("a long prompt. ", 16<<20/15)

	started := time.Now()
	out, err := c.Stream(context.Background(), "", []Message{UserText(prompt)}, nil, nil)
	if err != nil || out.Message.Text() != "hello" || attempts.Load() != 1 {
		t.Fatalf("attempts=%d err=%v: the upload was counted against the wait for headers", attempts.Load(), err)
	}
	if elapsed := time.Since(started); elapsed < 2*wait {
		t.Fatalf("the call took %s, less than the upload was held for: the test proved nothing", elapsed)
	}
}

// The caller cancelling while the provider has not answered is a cancel.
func TestCancellingWhileWaitingForHeadersIsAnAbort(t *testing.T) {
	srv := stallServer(t, func(_ http.ResponseWriter, r *http.Request, release <-chan struct{}) { park(r, release) })
	var seen []RetryInfo
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 3, ResponseHeaderTimeout: time.Minute,
		OnRetry: func(r RetryInfo) { seen = append(seen, r) }})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(60 * time.Millisecond); cancel() }()
	out, err := c.Stream(ctx, "", []Message{UserText("hi")}, nil, nil)
	if err != nil || out.StopReason != StopAborted || len(seen) != 0 {
		t.Fatalf("out=%+v err=%v retries=%+v", out, err, seen)
	}
}

func TestResponseHeaderTimeoutDefaultsAndSwitch(t *testing.T) {
	if DefaultResponseHeaderTimeout != 2*time.Minute {
		t.Fatalf("DefaultResponseHeaderTimeout = %s", DefaultResponseHeaderTimeout)
	}
	if c := New(Options{}); c.headerWait != DefaultResponseHeaderTimeout {
		t.Fatalf("headerWait = %s, want the default", c.headerWait)
	}
	if c := New(Options{ResponseHeaderTimeout: -1}); c.headerWait != 0 {
		t.Fatalf("headerWait = %s, want off", c.headerWait)
	}
	// Off means off: the request is bounded by the request timeout alone.
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		select {
		case <-time.After(250 * time.Millisecond):
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, okStream)
		case <-r.Context().Done():
		case <-release:
		}
	})
	c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: -1, ResponseHeaderTimeout: -1})
	if out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil); err != nil || out.Message.Text() != "hello" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

// The clock is armed from the transport's goroutine and stopped from the
// caller's, in either order.
func TestHeaderClockOrdering(t *testing.T) {
	fired := make(chan struct{}, 4)
	expire := func() { fired <- struct{}{} }
	wait := 30 * time.Millisecond
	quiet := func(what string) {
		t.Helper()
		select {
		case <-fired:
			t.Fatalf("%s: the clock fired", what)
		case <-time.After(4 * wait):
		}
	}

	stoppedFirst := &headerClock{wait: wait, expire: expire}
	stoppedFirst.stop()
	stoppedFirst.requestWritten() // the round trip had already returned
	quiet("armed after it was stopped")

	stoppedInTime := &headerClock{wait: wait, expire: expire}
	stoppedInTime.requestWritten()
	stoppedInTime.stop()
	quiet("stopped before it expired")

	off := &headerClock{wait: 0, expire: expire}
	off.requestWritten()
	quiet("with no timeout configured")

	left := &headerClock{wait: wait, expire: expire}
	left.requestWritten()
	select {
	case <-fired:
	case <-time.After(5 * time.Second):
		t.Fatal("a clock left running never fired")
	}
}

// OnAlive is how a caller watching a whole run learns that a response is alive
// when it has nothing to show for it: here, a provider sending only keep-alive
// lines. It is told while they arrive, not once content does, and it is told
// about once a second, not once per chunk.
func TestOnAliveHearsAStreamThatHasNothingToShowYet(t *testing.T) {
	srv := stallServer(t, func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flush := w.(http.Flusher)
		for i := 0; i < 30; i++ { // 1.2 seconds of keep-alives, 30 chunks
			fmt.Fprint(w, ": keep-alive\n\n")
			flush.Flush()
			select {
			case <-time.After(40 * time.Millisecond):
			case <-r.Context().Done():
				return
			case <-release:
				return
			}
		}
		fmt.Fprint(w, okStream)
	})
	for _, tc := range []struct {
		name string
		idle time.Duration
	}{
		{"with the stream watchdog on", time.Minute},
		{"with the stream watchdog off", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var beats, beforeContent atomic.Int32
			var shown atomic.Bool
			c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: -1, StreamIdleTimeout: tc.idle,
				OnAlive: func() {
					beats.Add(1)
					if !shown.Load() {
						beforeContent.Add(1)
					}
				}})
			out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, func(Delta) { shown.Store(true) })
			if err != nil || out.Message.Text() != "hello" {
				t.Fatalf("out=%+v err=%v", out, err)
			}
			if beforeContent.Load() == 0 {
				t.Fatal("OnAlive was not called while the stream carried only keep-alive lines")
			}
			if n := beats.Load(); n > 5 {
				t.Fatalf("OnAlive was called %d times for a 1.2-second stream; it is meant to be about once a second", n)
			}
		})
	}
}
