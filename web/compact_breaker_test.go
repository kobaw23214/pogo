package web

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// Stopping the compaction that runs before a message's run is not a failure of
// compaction, any more than stopping the one in the gap after a run is: the
// breaker does not move. It counted as one, so a person who pressed stop three
// times while the earlier conversation was being tidied switched automatic
// compaction off for that conversation without being told, and the
// conversation then grew until the provider refused it.
func TestStoppingTheCompactionBeforeARunIsNotAFailure(t *testing.T) {
	var mu sync.Mutex
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	summaries := 0
	h, s, live := gapSession(t, func(n int) (llm.Response, error) {
		// Every call after the first answer is either a summary, which is held
		// until the test lets it go, or the answer to a later message. The
		// summaries are the calls made while the session is compacting.
		mu.Lock()
		wait := release
		mu.Unlock()
		if wait != nil {
			entered <- struct{}{}
			<-wait
			mu.Lock()
			summaries++
			mu.Unlock()
			return textTurn("SUMMARY: arrives after the stop"), nil
		}
		return textTurn("an answer"), nil
	}, func(c *Config) { c.CompactIdle = false })
	stream := h.start(s.ID, "first question")
	defer stream.close()
	collectUntil(t, live, EvRunEnd)
	settled(t, s)

	fails := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.compactFails
	}
	// Three messages, each stopped while the conversation is being tidied in
	// front of it: as many as would open the breaker.
	for i := 1; i <= compactCircuit; i++ {
		posted := make(chan int, 1)
		go func() {
			resp := h.do(http.MethodPost, "/api/sessions/"+s.ID+"/messages", `{"prompt":"another question"}`)
			resp.Body.Close()
			posted <- resp.StatusCode
		}()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("message %d: no compaction started before its run", i)
		}
		_, frames := collectUntil(t, live, EvCompactStart)
		if c := frames[EvCompactStart].Compact; c == nil || !c.Auto || c.Idle {
			t.Fatalf("message %d: compact_start = %+v, want the check before a run", i, c)
		}
		if !s.Cancel() {
			t.Fatalf("message %d: stop found nothing to stop", i)
		}
		// Let the held summary go, and let whatever the message's run asks
		// next be an answer rather than another held call.
		mu.Lock()
		held := release
		release = nil
		mu.Unlock()
		close(held)
		_, frames = collectUntil(t, live, EvCompactEnd)
		if end := frames[EvCompactEnd].Compact; end == nil || end.OK || end.Reason != CompactFailedCancelled {
			t.Fatalf("message %d: compact_end = %+v, want the compaction cancelled", i, end)
		}
		select {
		case <-posted:
		case <-time.After(5 * time.Second):
			t.Fatalf("message %d was never answered", i)
		}
		settled(t, s)
		if got := fails(); got != 0 {
			t.Fatalf("after %d stop(s) the breaker counts %d failure(s); a stop is not a failure of compaction", i, got)
		}
		// Hold the next summary again.
		mu.Lock()
		release = make(chan struct{})
		mu.Unlock()
	}

	// The breaker is still closed: the next message is tidied in front of, as
	// it would have been had nobody pressed stop.
	posted := make(chan int, 1)
	go func() {
		resp := h.do(http.MethodPost, "/api/sessions/"+s.ID+"/messages", `{"prompt":"one more"}`)
		resp.Body.Close()
		posted <- resp.StatusCode
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("automatic compaction is off after three stops: no compaction started before the next run")
	}
	mu.Lock()
	held := release
	release = nil
	mu.Unlock()
	close(held)
	select {
	case <-posted:
	case <-time.After(5 * time.Second):
		t.Fatal("the last message was never answered")
	}
	settled(t, s)
}

// Three failed automatic compactions switch automatic compaction off for the
// conversation. A compaction the person then asks for, and gets, switches it
// back on: it is the news that the summariser works again. It used to change
// nothing, so the conversation stayed without automatic compaction until the
// server forgot the session. A manual attempt that fails moves the count
// neither way.
func TestAManualCompactionThatWorksClosesTheBreaker(t *testing.T) {
	var mu sync.Mutex
	summary := "" // what the next summarising call answers; empty is a failed summary
	_, s := compactableSession(t, func(int) (llm.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		return textTurn(summary), nil
	}, func(c *Config) { c.Compact, c.CompactIdle = fmt.Sprintf("auto:%d", gapThreshold), false })

	fails := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.compactFails
	}
	open := func() {
		s.mu.Lock()
		s.compactFails = compactCircuit
		s.mu.Unlock()
	}

	open()
	if _, err := s.Compact(context.Background()); err == nil {
		t.Fatal("a compaction with an empty summary was applied")
	}
	if got := fails(); got != compactCircuit {
		t.Fatalf("a manual compaction that failed left the breaker at %d, want it untouched at %d", got, compactCircuit)
	}

	mu.Lock()
	summary = "SUMMARY: the work so far"
	mu.Unlock()
	if _, err := s.Compact(context.Background()); err != nil {
		t.Fatalf("manual compaction: %v", err)
	}
	if got := fails(); got != 0 {
		t.Fatalf("after a manual compaction that worked the breaker counts %d, want it closed", got)
	}
}
