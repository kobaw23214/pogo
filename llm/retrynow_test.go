package llm

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestRateLimitObserverTracksOnlyTimeActuallySpentWaiting(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"elapsed", http.StatusTooManyRequests},
		{"cancelled", http.StatusTooManyRequests},
		{"skipped", http.StatusTooManyRequests},
		{"other status", http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := NewRetryNow()
				ctx, cancel := context.WithCancel(WithRetryNow(context.Background(), r))
				defer cancel()
				var starts, ends atomic.Int32
				ctx = WithRateLimitWaitObserver(ctx, func(delay time.Duration) func() {
					if delay != time.Minute {
						t.Errorf("announced delay %v, want 1m", delay)
					}
					starts.Add(1)
					return func() { ends.Add(1) }
				})
				done := make(chan struct{})
				go func() {
					defer close(done)
					_, _ = waitBeforeRetry(ctx, RetryInfo{Kind: RetryStatus, Status: tc.status, Delay: time.Minute})
				}()
				synctest.Wait()
				var want int32
				if tc.status == http.StatusTooManyRequests {
					want = 1
				}
				if begins, finishes := starts.Load(), ends.Load(); begins != want || finishes != 0 {
					t.Fatalf("during wait: starts=%d ends=%d, want %d and 0", begins, finishes, want)
				}
				switch tc.name {
				case "cancelled":
					cancel()
				case "skipped":
					r.Skip("user")
				}
				<-done
				if finishes := ends.Load(); finishes != want {
					t.Fatalf("after wait: ends=%d, want %d", finishes, want)
				}
			})
		})
	}
}

// skipWhenWaiting asks for the next attempt now as soon as a wait is in
// progress under r, the way a person pressing the button would.
func skipWhenWaiting(r *RetryNow) {
	go func() {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if r.Waiting() {
				r.Skip("user")
				return
			}
		}
	}()
}

func TestWaitIsCutShortByRetryNow(t *testing.T) {
	r := NewRetryNow()
	skipWhenWaiting(r)
	start := time.Now()
	by, err := Wait(WithRetryNow(context.Background(), r), time.Minute)
	if err != nil || by != "user" {
		t.Fatalf("Wait = %q, %v; want cut short by the user", by, err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the wait took %s", took)
	}
	if r.Waiting() {
		t.Error("a wait that ended is still registered")
	}
}

// A request when nothing is waiting does nothing and is not kept: the next
// wait runs its course.
func TestRetryNowIsNotKeptForALaterWait(t *testing.T) {
	r := NewRetryNow()
	if r.Skip("user") {
		t.Error("Skip reported a wait when there was none")
	}
	start := time.Now()
	by, err := Wait(WithRetryNow(context.Background(), r), 40*time.Millisecond)
	if by != "" || err != nil || time.Since(start) < 40*time.Millisecond {
		t.Errorf("Wait = %q, %v after %s; want the full wait", by, err, time.Since(start))
	}
}

// Without a RetryNow it is the plain wait it replaced: the full delay, or the
// context's end.
func TestWaitWithoutRetryNow(t *testing.T) {
	if by, err := Wait(context.Background(), 10*time.Millisecond); by != "" || err != nil {
		t.Errorf("Wait = %q, %v", by, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Wait(ctx, time.Minute); err == nil {
		t.Error("a cancelled wait did not say so")
	}
	var nilRetry *RetryNow
	if nilRetry.Skip("user") || nilRetry.Waiting() {
		t.Error("a nil RetryNow is not inert")
	}
}

// The provider asked for a minute (Retry-After) and the person asks to try
// now. The next attempt is made at once and it is the attempt the wait was
// for: nothing is spent on the skip. The hook hears of the skip, with who
// asked and the wait it cut short, so a page can say the provider's wait was
// not kept at the person's request.
func TestRetryAfterIsCutShortAtAPersonsRequest(t *testing.T) {
	var attempts atomic.Int32
	c, seen := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"message":"rate limited","type":"rate_limit_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, okStream)
	})
	r := NewRetryNow()
	skipWhenWaiting(r)
	start := time.Now()
	resp, err := c.Stream(WithRetryNow(context.Background(), r), "sys", []Message{UserText("hi")}, nil, nil)
	if err != nil || resp.Message.Text() != "hello" {
		t.Fatalf("Stream = %q, %v", resp.Message.Text(), err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the call took %s: the wait was not cut short", took)
	}
	if n := attempts.Load(); n != 2 {
		t.Errorf("requests = %d, want 2", n)
	}
	if len(*seen) != 2 {
		t.Fatalf("OnRetry calls = %d (%+v), want the wait and the skip", len(*seen), *seen)
	}
	wait, skip := (*seen)[0], (*seen)[1]
	if !wait.ServerDelay || wait.Delay < 10*time.Second || wait.SkippedBy != "" {
		t.Errorf("the wait = %+v", wait)
	}
	if skip.SkippedBy != "user" || skip.Delay != 0 || !skip.ServerDelay || skip.Attempt != wait.Attempt ||
		skip.Max != wait.Max || skip.Kind != wait.Kind || skip.Status != http.StatusTooManyRequests {
		t.Errorf("the skip = %+v, after the wait %+v", skip, wait)
	}
}
