package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The budget is a deliberate set of numbers: seven retries doubling from half a
// second to a 30-second cap, about one minute in all. Pinned without sleeping,
// from the same functions the retry loop reads.
func TestBackoffScheduleAddsUpToAboutAMinute(t *testing.T) {
	if DefaultMaxRetries != 7 {
		t.Fatalf("DefaultMaxRetries = %d, want 7", DefaultMaxRetries)
	}
	want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second,
		8 * time.Second, 16 * time.Second, 30 * time.Second}
	var most, least time.Duration
	for attempt, ceiling := range want {
		if got := backoffCeiling(attempt); got != ceiling {
			t.Fatalf("backoffCeiling(%d) = %s, want %s", attempt, got, ceiling)
		}
		// Jitter only ever shortens a delay, and by no more than a quarter.
		for range 200 {
			d, fromServer := retryDelay(nil, attempt)
			if fromServer || d > ceiling || d <= ceiling-ceiling/4 {
				t.Fatalf("retryDelay(nil, %d) = %s (server=%v), want within (%s, %s]",
					attempt, d, fromServer, ceiling-ceiling/4, ceiling)
			}
		}
		most += ceiling
		least += ceiling - ceiling/4
	}
	if most != 61500*time.Millisecond {
		t.Fatalf("the default budget waits at most %s, want 61.5s", most)
	}
	if least < 45*time.Second {
		t.Fatalf("the default budget can wait as little as %s: not about a minute", least)
	}
	// Past the schedule the cap holds, including for an attempt number large
	// enough to overflow the doubling.
	for _, attempt := range []int{7, 20, 80, 5000} {
		if got := backoffCeiling(attempt); got != maxRetryDelay {
			t.Fatalf("backoffCeiling(%d) = %s, want the cap %s", attempt, got, maxRetryDelay)
		}
	}
}

// The provider's own instruction is not capped by this client's guess: asked to
// come back in 45 seconds, coming back in 30 only earns the same answer again.
func TestRetryAfterIsTakenAsGivenEvenBeyondTheLocalCap(t *testing.T) {
	header := func(k, v string) *http.Response {
		return &http.Response{Header: http.Header{k: []string{v}}}
	}
	for _, tc := range []struct {
		name string
		resp *http.Response
		want time.Duration
	}{
		{"seconds past the cap", header("Retry-After", "45"), 45 * time.Second},
		{"fractional seconds", header("Retry-After", "1.5"), 1500 * time.Millisecond},
		{"milliseconds", header("Retry-After-Ms", "250"), 250 * time.Millisecond},
		{"zero means now", header("Retry-After", "0"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// attempt 6 would otherwise back off for up to the 30-second cap.
			if got, fromServer := retryDelay(tc.resp, 6); !fromServer || got != tc.want {
				t.Fatalf("retryDelay = %s (server=%v), want %s from the server", got, fromServer, tc.want)
			}
		})
	}
	// A date in the past is still the server speaking: retry at once.
	past := header("Retry-After", time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat))
	if got, fromServer := retryDelay(past, 3); !fromServer || got != 0 {
		t.Fatalf("a past HTTP-date gave %s (server=%v), want an immediate retry", got, fromServer)
	}
	// A header that cannot be read is no instruction at all.
	if got, fromServer := retryDelay(header("Retry-After", "soon"), 0); fromServer || got > baseRetryDelay {
		t.Fatalf("an unreadable Retry-After gave %s (server=%v), want the local backoff", got, fromServer)
	}
}

// A provider that is overloaded for a while — rate limits, then 529s — used to
// cost the run after three tries and about 3.5 seconds. The default budget now
// rides it out, and every wait is reported with what it is waiting for.
func TestRepeated429And529AreRetriedWithinTheBudget(t *testing.T) {
	statuses := []int{429, 429, 429, 529, 529, 529}
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(attempts.Add(1))
		if n <= len(statuses) {
			// The server names the wait, so the test does not sit out a backoff.
			w.Header().Set("Retry-After-Ms", "1")
			w.WriteHeader(statuses[n-1])
			fmt.Fprint(w, `{"error":{"message":"engine overloaded","type":"overloaded_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, okStream)
	}))
	t.Cleanup(srv.Close)
	var seen []RetryInfo
	// No MaxRetries: this is the default budget.
	c := New(Options{BaseURL: srv.URL, Model: "m", OnRetry: func(r RetryInfo) { seen = append(seen, r) }})

	out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	if err != nil || out.Message.Text() != "hello" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if got := int(attempts.Load()); got != len(statuses)+1 {
		t.Fatalf("attempts = %d, want %d", got, len(statuses)+1)
	}
	if len(seen) != len(statuses) {
		t.Fatalf("retry notices = %d, want %d: %+v", len(seen), len(statuses), seen)
	}
	for i, r := range seen {
		if r.Attempt != i+1 || r.Max != DefaultMaxRetries || r.Kind != RetryStatus || r.Status != statuses[i] ||
			!r.ServerDelay || r.Delay != time.Millisecond || !strings.Contains(r.Reason, "engine overloaded") {
			t.Fatalf("retry %d = %+v", i+1, r)
		}
	}
}

// The budget is still a budget: a provider that never recovers ends the call
// after the eighth attempt, with the provider's own error underneath.
func TestTheDefaultBudgetIsExhaustedAfterEightAttempts(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After-Ms", "1")
		w.WriteHeader(529)
		fmt.Fprint(w, `{"error":{"message":"overloaded","type":"overloaded_error"}}`)
	}))
	t.Cleanup(srv.Close)
	c := New(Options{BaseURL: srv.URL, Model: "m"})
	_, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
	var apiErr *APIError
	if err == nil || !strings.Contains(err.Error(), "after 8 attempts") || !errors.As(err, &apiErr) || apiErr.Status != 529 {
		t.Fatalf("err = %v", err)
	}
	if got := attempts.Load(); got != 8 {
		t.Fatalf("attempts = %d, want 8 (1 + 7 retries)", got)
	}
}

// A connection lost before the first content — before the headers, or after
// them — has shown the caller nothing, so the client replays the request itself
// and the caller never learns of it. (After content it cannot; see
// StreamInterruptedError.)
func TestConnectionLostBeforeAnyOutputIsReplayed(t *testing.T) {
	hangUp := func(w http.ResponseWriter) {
		if h, ok := w.(http.Hijacker); ok {
			if conn, _, err := h.Hijack(); err == nil {
				conn.Close()
			}
		}
	}
	for _, tc := range []struct {
		name  string
		first func(w http.ResponseWriter)
		kind  RetryKind
	}{
		{"before the headers", hangUp, RetryConnect},
		{"after the headers", func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			hangUp(w)
		}, RetryStream},
		{"after a keep-alive and a role-only frame", func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": keep-alive\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\"}}]}\n\n")
			w.(http.Flusher).Flush()
			hangUp(w)
		}, RetryStream},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if attempts.Add(1) == 1 {
					tc.first(w)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, okStream)
			}))
			t.Cleanup(srv.Close)
			var seen []RetryInfo
			c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 2,
				OnRetry: func(r RetryInfo) { seen = append(seen, r) }})

			var shown strings.Builder
			out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil,
				func(d Delta) { shown.WriteString(d.Text) })
			if err != nil || out.Message.Text() != "hello" || shown.String() != "hello" {
				t.Fatalf("out=%+v shown=%q err=%v", out, shown.String(), err)
			}
			if attempts.Load() != 2 || len(seen) != 1 {
				t.Fatalf("attempts=%d retries=%+v, want one replay", attempts.Load(), seen)
			}
			if r := seen[0]; r.Kind != tc.kind || r.Attempt != 1 || r.Max != 2 || r.ServerDelay || r.Status != 0 ||
				r.Delay <= 0 || r.Delay > baseRetryDelay {
				t.Fatalf("retry = %+v, want kind %q with the first local backoff", r, tc.kind)
			}
		})
	}
}

// Half a reply and then the connection drops: the client does not replay it, and
// says so in a way a caller can act on. A reply the provider ended with its own
// verdict is a plain error, however much of it had been shown.
func TestBrokenStreamAfterOutputIsReportedAsAnInterruption(t *testing.T) {
	thinking := "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"let me think\"}}]}\n\n"
	text := "data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\n"
	finish := func(reason string) string {
		return fmt.Sprintf("data: {\"choices\":[{\"delta\":{},\"finish_reason\":%q}]}\n\ndata: [DONE]\n\n", reason)
	}
	for _, tc := range []struct {
		name        string
		body        string
		hangUp      bool
		interrupted bool
		incomplete  bool // unwraps to ErrIncompleteStream
	}{
		{"end of stream with no completion", thinking + text, false, true, true},
		{"connection dropped", thinking + text, true, true, false},
		{"frame cut in half", thinking + text + "data: {\"choices\":[{\"delta\":{\"cont", false, true, false},
		{"the provider's error frame", thinking + text + "data: {\"error\":{\"message\":\"upstream reset\",\"type\":\"server_error\"}}\n\n", false, true, false},
		{"filtered", thinking + text + finish("content_filter"), false, false, true},
		{"unknown finish reason", thinking + text + finish("mystery"), false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempts.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, tc.body)
				w.(http.Flusher).Flush()
				if tc.hangUp {
					if h, ok := w.(http.Hijacker); ok {
						if conn, _, err := h.Hijack(); err == nil {
							conn.Close()
						}
					}
				}
			}))
			t.Cleanup(srv.Close)
			c := New(Options{BaseURL: srv.URL, Model: "m", MaxRetries: 3})

			var shown strings.Builder
			out, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, func(d Delta) {
				if d.Kind == DeltaText {
					shown.WriteString(d.Text)
				}
			})
			if err == nil || attempts.Load() != 1 || shown.String() != "half" || len(out.Message.Content) != 0 {
				t.Fatalf("attempts=%d shown=%q out=%+v err=%v: want one attempt, no committed message, an error",
					attempts.Load(), shown.String(), out, err)
			}
			var interrupted *StreamInterruptedError
			if got := errors.As(err, &interrupted); got != tc.interrupted {
				t.Fatalf("interruption = %v, want %v (err %v)", got, tc.interrupted, err)
			}
			if tc.interrupted && interrupted.Thinking != "let me think" {
				t.Fatalf("kept reasoning = %q", interrupted.Thinking)
			}
			if got := errors.Is(err, ErrIncompleteStream); got != tc.incomplete {
				t.Fatalf("errors.Is(ErrIncompleteStream) = %v, want %v (err %v)", got, tc.incomplete, err)
			}
		})
	}
}

// A provider that asks for more than five minutes is not describing a rate-limit
// window. The call fails at once, saying what the provider said and how long it
// asked for, instead of holding a run in a wait nobody can act on.
func TestRetryAfterLongerThanFiveMinutesFailsAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name, header, value string
		wait                time.Duration
	}{
		{"seconds", "Retry-After", "301", 301 * time.Second},
		{"an hour", "Retry-After", "3600", time.Hour},
		{"milliseconds", "Retry-After-Ms", "300001", 300001 * time.Millisecond},
		{"a date ten minutes away", "Retry-After", time.Now().Add(10 * time.Minute).UTC().Format(http.TimeFormat), 10 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempts.Add(1)
				w.Header().Set(tc.header, tc.value)
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"error":{"message":"quota exhausted for this billing period","type":"rate_limit_error"}}`)
			}))
			t.Cleanup(srv.Close)
			var seen []RetryInfo
			c := New(Options{BaseURL: srv.URL, Model: "m", OnRetry: func(r RetryInfo) { seen = append(seen, r) }})

			started := time.Now()
			_, err := c.Stream(context.Background(), "", []Message{UserText("hi")}, nil, nil)
			if elapsed := time.Since(started); elapsed > 5*time.Second {
				t.Fatalf("took %s: the call waited", elapsed)
			}
			if attempts.Load() != 1 || len(seen) != 0 {
				t.Fatalf("attempts=%d retries=%+v, want one attempt and no retry announced", attempts.Load(), seen)
			}
			var refused *RetryAfterError
			var apiErr *APIError
			if !errors.As(err, &refused) || !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests {
				t.Fatalf("err = %v, want a RetryAfterError around the provider's 429", err)
			}
			// An HTTP-date loses up to a second on the way; the rest are exact.
			if diff := refused.Wait - tc.wait; diff > 0 || diff < -2*time.Second {
				t.Fatalf("recorded wait = %s, want %s", refused.Wait, tc.wait)
			}
			for _, want := range []string{"quota exhausted for this billing period", "the provider asked to wait", "5m0s"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error does not say %q: %v", want, err)
				}
			}
		})
	}
}

// The bound is on what a provider asks for, and it is exclusive: five minutes
// exactly is still a window worth waiting out, and the client's own backoff —
// which is capped far below it — is never refused whatever the number.
func TestOnlyAProvidersOverlongWaitIsRefused(t *testing.T) {
	for _, tc := range []struct {
		delay      time.Duration
		fromServer bool
		want       bool
	}{
		{30 * time.Second, true, false},
		{MaxRetryAfter, true, false},
		{MaxRetryAfter + time.Millisecond, true, true},
		{24 * time.Hour, true, true},
		{MaxRetryAfter + time.Hour, false, false},
		{0, true, false},
	} {
		if got := refusedWait(tc.delay, tc.fromServer); got != tc.want {
			t.Errorf("refusedWait(%s, server=%v) = %v, want %v", tc.delay, tc.fromServer, got, tc.want)
		}
	}
	if MaxRetryAfter != 5*time.Minute {
		t.Fatalf("MaxRetryAfter = %s", MaxRetryAfter)
	}
}
