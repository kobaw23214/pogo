package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// gapThreshold sits between the two sizes these tests need to tell apart. A
// session here sends about 8,500 tokens before any conversation (system prompt
// and tool declarations); the first answer takes the prompt to 14,000, over
// the threshold, and a compacted conversation with a short exchange after it
// is back under.
const gapThreshold = 12_000

// gapSession is a session with compaction in the gap after a run switched on,
// whose first answer is large enough to cross the threshold. respond scripts
// every model call after that answer, numbered from 1. The channel carries
// every event of the session from its beginning.
func gapSession(t *testing.T, respond func(n int) (llm.Response, error), tweaks ...func(*Config)) (*harness, *Session, <-chan Event) {
	t.Helper()
	big := textTurn(strings.Repeat("x", 24_000))
	big.Usage = llm.Usage{Input: 8_000, Output: 6_000}
	on := func(c *Config) { c.Compact, c.CompactIdle = fmt.Sprintf("auto:%d", gapThreshold), true }
	h := newHarness(t, func(n int) (llm.Response, error) {
		if n == 1 {
			return big, nil
		}
		return respond(n - 1)
	}, append([]func(*Config){on}, tweaks...)...)
	s := h.session(h.createSession())
	_, live, cancel := s.Hub().Subscribe(0)
	t.Cleanup(cancel)
	return h, s, live
}

// gapDue is the decision compactWhenIdle makes, read without making it.
func gapDue(s *Session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idleCompactDueLocked()
}

// settled waits until the session holds no run and no compaction.
func settled(t *testing.T, s *Session) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for s.Active() {
		if time.Now().After(deadline) {
			t.Fatal("the session did not become idle")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func reached(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// A run that someone watched and that left the conversation over the threshold
// is compacted as soon as it ends: after run_end, marked as automatic and as
// the gap's, with nobody having sent anything. The message that follows starts
// at once — the conversation has had its compaction.
func TestCompactionRunsInTheGapAfterAWatchedRun(t *testing.T) {
	h, s, live := gapSession(t, func(n int) (llm.Response, error) {
		if n == 1 {
			return textTurn("SUMMARY: the work so far"), nil
		}
		return textTurn("answer two"), nil
	})
	stream := h.start(s.ID, "first question")
	defer stream.close()

	order, frames := collectUntil(t, live, EvCompactEnd)
	ended, start, end := indexOf(order, EvRunEnd), indexOf(order, EvCompactStart), indexOf(order, EvCompactEnd)
	if ended < 0 || start < ended || indexOf(order, EvCompacted) < start || end < start {
		t.Fatalf("events = %v, want run_end, then compact_start, compacted and compact_end", order)
	}
	if c := frames[EvCompactStart].Compact; c == nil || !c.Auto || !c.Idle || c.Threshold != gapThreshold || c.PromptTokens < c.Threshold {
		t.Fatalf("compact_start = %+v, want an automatic compaction of the gap, armed at %d", c, gapThreshold)
	}
	if c := frames[EvCompactEnd].Compact; c == nil || !c.OK || !c.Idle {
		t.Fatalf("compact_end = %+v", c)
	}
	if raw, _ := json.Marshal(frames[EvCompactStart]); !strings.Contains(string(raw), `"compact":{"auto":true,"idle":true,`) {
		t.Errorf("the start frame does not say it is the gap's:\n%s", raw)
	}

	h.post("/api/sessions/"+s.ID+"/messages", `{"prompt":"second question"}`, http.StatusAccepted)
	order, _ = collectUntil(t, live, EvRunEnd)
	if indexOf(order, EvCompactStart) >= 0 || indexOf(order, EvRunStart) < 0 {
		t.Fatalf("events for the next message = %v, want a run and no second compaction", order)
	}
	settled(t, s)
	if h.calls() != 3 {
		t.Errorf("%d model calls, want 3: the answer, one summary, the next answer", h.calls())
	}
	if gapDue(s) {
		t.Error("a compaction is due again although the conversation is under the threshold")
	}
}

// A run nobody watched is not compacted when it ends: there is no one whose
// next message it would save a wait. The check before the next run still does
// it, as it always has.
func TestRunNobodyWatchedIsCompactedBeforeTheNextRunInstead(t *testing.T) {
	h, s, live := gapSession(t, func(n int) (llm.Response, error) {
		if n == 1 {
			return textTurn("SUMMARY: the work so far"), nil
		}
		return textTurn("answer two"), nil
	})
	// Started the way a scheduled job starts one: no page, no stream.
	if _, err := s.Start("first question", nil, ""); err != nil {
		t.Fatal(err)
	}
	collectUntil(t, live, EvRunEnd)
	settled(t, s)
	s.mu.Lock()
	over, watched, due := s.agent.ShouldCompact(), s.idle.watched, s.idleCompactDueLocked()
	s.mu.Unlock()
	if !over || watched || due {
		t.Fatalf("over the threshold %v, watched %v, due %v; want over it, unwatched and not due", over, watched, due)
	}
	if h.calls() != 1 {
		t.Fatalf("%d model calls after an unwatched run, want only the answer", h.calls())
	}

	if _, err := s.Start("second question", nil, ""); err != nil {
		t.Fatal(err)
	}
	order, frames := collectUntil(t, live, EvRunStart)
	if start, end := indexOf(order, EvCompactStart), indexOf(order, EvCompactEnd); start < 0 || end < start {
		t.Fatalf("events = %v, want the compaction before the run", order)
	}
	if c := frames[EvCompactStart].Compact; c == nil || !c.Auto || c.Idle {
		t.Fatalf("compact_start = %+v, want the check before a run", c)
	}
}

// Watching is a page's stream having been connected at some moment since the
// run began. One that left before it began does not count; one that connects
// while it runs does, even if it leaves again.
func TestWatchingIsCountedFromTheRunsBeginning(t *testing.T) {
	_, s, _ := gapSession(t, func(int) (llm.Response, error) { return textTurn("unused"), nil })
	began := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.runBeganLocked()
		return s.idle.watched
	}
	leave := s.watchPage()
	leave()
	leave() // a second call changes nothing
	if began() {
		t.Error("a page that left before the run began counts as watching it")
	}
	leave = s.watchPage()
	if !began() {
		t.Error("a page connected when the run began does not count")
	}
	leave()
	if began() {
		t.Error("the count did not return to zero")
	}
	s.watchPage()()
	s.mu.Lock()
	watched, streams := s.idle.watched, s.idle.streams
	s.mu.Unlock()
	if !watched || streams != 0 {
		t.Errorf("watched %v with %d streams after a page came and went during the run", watched, streams)
	}
}

// A message that starts a run directly, sent while the gap's compaction is
// under way, is neither refused nor made to compact again: it waits for what is
// left of this compaction and starts when it ends.
func TestMessageSentDuringTheGapsCompactionStartsWhenItEnds(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	h, s, live := gapSession(t, func(n int) (llm.Response, error) {
		if n == 1 {
			close(entered)
			<-release
			return textTurn("SUMMARY: the work so far"), nil
		}
		return textTurn("answer two"), nil
	})
	stream := h.start(s.ID, "first question")
	defer stream.close()
	reached(t, entered, "the summarising call")
	collectUntil(t, live, EvCompactStart)

	posted := make(chan int, 1)
	go func() {
		resp := h.do(http.MethodPost, "/api/sessions/"+s.ID+"/messages", `{"prompt":"second question"}`)
		resp.Body.Close()
		posted <- resp.StatusCode
	}()
	select {
	case code := <-posted:
		t.Fatalf("the message was answered with %d while the compaction was still running", code)
	case <-time.After(150 * time.Millisecond):
	}
	once.Do(func() { close(release) })
	select {
	case code := <-posted:
		if code != http.StatusAccepted {
			t.Fatalf("the message was answered with %d, want it accepted", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the message did not start after the compaction ended")
	}
	order, _ := collectUntil(t, live, EvRunEnd)
	end, run := indexOf(order, EvCompactEnd), indexOf(order, EvRunStart)
	if end < 0 || run < end || indexOf(order, EvCompactStart) >= 0 {
		t.Fatalf("events = %v, want compact_end, then the run, and no compaction of its own", order)
	}
	settled(t, s)
	if h.calls() != 3 {
		t.Errorf("%d model calls, want 3: the answer, one summary, the next answer", h.calls())
	}
}

// A message queued while the gap's compaction is under way stays queued and is
// started when the compaction ends, as it would be at the end of a run.
func TestMessageQueuedDuringTheGapsCompactionStartsWhenItEnds(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	h, s, live := gapSession(t, func(n int) (llm.Response, error) {
		if n == 1 {
			close(entered)
			<-release
			return textTurn("SUMMARY: the work so far"), nil
		}
		return textTurn("answer two"), nil
	})
	stream := h.start(s.ID, "first question")
	defer stream.close()
	reached(t, entered, "the summarising call")
	collectUntil(t, live, EvCompactStart)

	item, err := s.ReceiveInput("queued-1", "second question", "queued", "")
	if err != nil || item.Status != "queued" || item.Mode != "queued" {
		t.Fatalf("receipt = %+v, %v; want it queued", item, err)
	}
	once.Do(func() { close(release) })
	order, _ := collectUntil(t, live, EvRunEnd)
	if end, run := indexOf(order, EvCompactEnd), indexOf(order, EvRunStart); end < 0 || run < end {
		t.Fatalf("events = %v, want compact_end and then the queued message's run", order)
	}
	settled(t, s)
	if got := s.agent.Messages(); len(got) < 2 || got[len(got)-2].Text() != "second question" {
		t.Fatalf("the queued message did not run: %v", got)
	}
	if h.calls() != 3 {
		t.Errorf("%d model calls, want 3", h.calls())
	}
}

// Stopping the gap's compaction is not a failure of compaction: the breaker
// does not move. What was queued goes back to waiting for a click, as it does
// when a run is stopped, and the next message starts without a second attempt
// at the same conversation.
func TestStoppingTheGapsCompactionIsNotAFailureAndHoldsTheQueue(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	h, s, live := gapSession(t, func(n int) (llm.Response, error) {
		if n == 1 {
			close(entered)
			<-release
			return textTurn("SUMMARY: arrives after the stop"), nil
		}
		return textTurn("answer two"), nil
	})
	stream := h.start(s.ID, "first question")
	defer stream.close()
	reached(t, entered, "the summarising call")
	collectUntil(t, live, EvCompactStart)
	if _, err := s.ReceiveInput("queued-1", "a queued question", "queued", ""); err != nil {
		t.Fatal(err)
	}

	if !s.Cancel() {
		t.Fatal("stop found nothing to stop")
	}
	once.Do(func() { close(release) })
	_, frames := collectUntil(t, live, EvCompactEnd)
	if end := frames[EvCompactEnd].Compact; end == nil || end.OK || end.Reason != CompactFailedCancelled || !end.Idle {
		t.Fatalf("compact_end = %+v, want the gap's compaction cancelled", end)
	}
	settled(t, s)
	// The goroutine that ran the compaction settles its account after the
	// session is released; the held message is the last thing it does.
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		fails, tried, held := s.compactFails, s.idle.tried, len(s.inbox) == 1 && s.inbox[0].Mode == "steer"
		note := ""
		if len(s.inbox) == 1 {
			note = s.inbox[0].Note
		}
		s.mu.Unlock()
		if held {
			if fails != 0 || tried == 0 || !strings.Contains(note, "点击发送") {
				t.Fatalf("fails %d, tried %d, note %q; want no failure counted, the attempt remembered, the message waiting for a click", fails, tried, note)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the queued message was not held: fails %d, tried %d", fails, tried)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if gapDue(s) {
		t.Error("a compaction is due again at the conversation it was just stopped at")
	}

	h.post("/api/sessions/"+s.ID+"/messages", `{"prompt":"second question"}`, http.StatusAccepted)
	order, _ := collectUntil(t, live, EvRunStart)
	if indexOf(order, EvCompactStart) >= 0 {
		t.Fatalf("events = %v: the next message waited for a second attempt", order)
	}
}

// Any other failure counts toward the same breaker as the check before a run,
// and is not tried again before the next run: the message after it starts at
// once. When that run ends the conversation has changed, so the gap tries
// again; three failures in a row and it stops trying.
func TestFailedGapCompactionCountsOnceAndIsNotRetriedBeforeTheNextRun(t *testing.T) {
	h, s, live := gapSession(t, func(n int) (llm.Response, error) {
		if n == 2 {
			return textTurn("answer two"), nil
		}
		return textTurn("   "), nil // a summary with nothing in it
	})
	stream := h.start(s.ID, "first question")
	defer stream.close()
	_, frames := collectUntil(t, live, EvCompactEnd)
	if end := frames[EvCompactEnd].Compact; end == nil || end.OK || end.Reason != CompactFailedEmpty {
		t.Fatalf("compact_end = %+v, want an empty summary", end)
	}
	fails := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.compactFails
	}
	waitFails := func(want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for fails() != want {
			if time.Now().After(deadline) {
				t.Fatalf("compactFails = %d, want %d", fails(), want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitFails(1)

	h.post("/api/sessions/"+s.ID+"/messages", `{"prompt":"second question"}`, http.StatusAccepted)
	order, _ := collectUntil(t, live, EvRunStart)
	if indexOf(order, EvCompactStart) >= 0 {
		t.Fatalf("events = %v: the message waited for a second attempt at what had just failed", order)
	}
	// The run changed the conversation; its end is a new gap.
	_, frames = collectUntil(t, live, EvCompactEnd)
	if end := frames[EvCompactEnd].Compact; end == nil || end.OK || !end.Idle {
		t.Fatalf("second compact_end = %+v, want the gap trying again and failing", end)
	}
	waitFails(2)

	s.mu.Lock()
	s.compactFails = compactCircuit
	tripped := s.idleCompactDueLocked()
	s.mu.Unlock()
	if tripped {
		t.Error("a compaction is due with the breaker open")
	}
}

// With the switch off — a Manager's zero value — a watched run that ends over
// the threshold is left alone until the next message.
func TestGapCompactionIsOffUnlessSwitchedOn(t *testing.T) {
	h, s, live := gapSession(t, func(int) (llm.Response, error) {
		return textTurn("SUMMARY: the work so far"), nil
	}, func(c *Config) { c.CompactIdle = false })
	stream := h.start(s.ID, "first question")
	defer stream.close()
	collectUntil(t, live, EvRunEnd)
	settled(t, s)
	s.mu.Lock()
	wouldBeDue := s.idleCompactDueLocked()
	s.mu.Unlock()
	if !wouldBeDue {
		t.Fatal("the fixture is not one the gap would compact; this test would pass for the wrong reason")
	}
	// compactWhenIdle has run by the time the run's goroutine is gone; give a
	// compaction it wrongly started the time to announce itself.
	select {
	case e := <-live:
		if e.Type == EvCompactStart {
			t.Fatal("compacted in the gap with the switch off")
		}
	case <-time.After(200 * time.Millisecond):
	}
	if h.calls() != 1 {
		t.Errorf("%d model calls, want only the answer", h.calls())
	}
}
