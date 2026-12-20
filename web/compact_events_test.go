package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
)

// collectUntil reads frames until one of type last arrives and returns the
// types seen, in order, with the frames by type.
func collectUntil(t *testing.T, ch <-chan Event, last EventType) ([]EventType, map[EventType]Event) {
	t.Helper()
	var order []EventType
	byType := map[EventType]Event{}
	for {
		select {
		case e, open := <-ch:
			if !open {
				t.Fatalf("hub closed before %s; saw %v", last, order)
			}
			order = append(order, e.Type)
			byType[e.Type] = e
			if e.Type == last {
				return order, byType
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s; saw %v", last, order)
		}
	}
}

func indexOf(order []EventType, want EventType) int {
	for i, got := range order {
		if got == want {
			return i
		}
	}
	return -1
}

// compactableSession is a session with one finished exchange large enough to
// compact. respond scripts the model calls that come after it, numbered from 1.
func compactableSession(t *testing.T, respond func(n int) (llm.Response, error), tweaks ...func(*Config)) (*harness, *Session) {
	t.Helper()
	big := textTurn(strings.Repeat("x", 24_000))
	big.Usage = llm.Usage{Input: 8_000, Output: 6_000}
	calls := 0
	h := newHarness(t, func(int) (llm.Response, error) {
		calls++
		if calls == 1 {
			return big, nil
		}
		return respond(calls - 1)
	}, tweaks...)
	sid := h.createSession()
	stream := h.start(sid, "first question")
	stream.wait(t, EvRunEnd)
	stream.close()
	s := h.session(sid)
	s.wait()
	return h, s
}

// A compaction is announced when it begins and when it ends, with the
// checkpoint in between, and while it runs the snapshot says so — which is what
// lets a page that loads in the middle show the same thing as one that was
// watching. The field names are the contract with the page, so they are spelled
// out here rather than left to the struct tags.
func TestCompactionIsAnnouncedFromStartToEnd(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	_, s := compactableSession(t, func(int) (llm.Response, error) {
		close(entered)
		<-release
		return textTurn("SUMMARY: what was done so far"), nil
	})
	if got := s.Hub().Snapshot().Compacting; got != nil {
		t.Fatalf("an idle session's snapshot says it is compacting: %+v", got)
	}
	_, live, cancel := s.Hub().Subscribe(s.Hub().Snapshot().Seq)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := s.Compact(context.Background())
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the summarising call did not begin")
	}

	// In flight: the start has been published and the snapshot carries it.
	start := waitEvent(t, live, EvCompactStart)
	if start.Compact == nil || start.Compact.Auto || start.Compact.StartedAt == 0 || start.Compact.BeforeTokens <= 0 ||
		start.Compact.Threshold != 0 || start.Compact.OK || start.Compact.FinishedAt != 0 {
		t.Fatalf("compact_start = %+v", start.Compact)
	}
	during := s.Hub().Snapshot().Compacting
	if during == nil || *during != *start.Compact {
		t.Fatalf("snapshot during the compaction = %+v, want what compact_start said: %+v", during, start.Compact)
	}
	raw, err := json.Marshal(start)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"type":"compact_start"`, `"compact":{"auto":false,"started_at":`, `"before_tokens":`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the start frame does not carry %s:\n%s", want, raw)
		}
	}
	snapRaw, err := json.Marshal(s.Hub().Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(snapRaw), `"compacting":{"auto":false,"started_at":`) {
		t.Errorf("the snapshot does not carry the compaction under \"compacting\"")
	}

	once.Do(func() { close(release) })
	order, frames := collectUntil(t, live, EvCompactEnd)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if indexOf(order, EvCompacted) < 0 || indexOf(order, EvCompacted) > indexOf(order, EvCompactEnd) {
		t.Fatalf("events after the start = %v, want compacted and then compact_end", order)
	}
	end := frames[EvCompactEnd].Compact
	if end == nil || !end.OK || end.Reason != "" || end.Error != "" || end.Auto ||
		end.StartedAt != start.Compact.StartedAt || end.FinishedAt < end.StartedAt ||
		end.BeforeTokens != start.Compact.BeforeTokens || end.AfterTokens <= 0 || end.AfterTokens >= end.BeforeTokens {
		t.Fatalf("compact_end = %+v (start was %+v)", end, start.Compact)
	}
	raw, _ = json.Marshal(frames[EvCompactEnd])
	for _, want := range []string{`"type":"compact_end"`, `"finished_at":`, `"ok":true`, `"after_tokens":`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the end frame does not carry %s:\n%s", want, raw)
		}
	}
	if got := s.Hub().Snapshot().Compacting; got != nil {
		t.Errorf("the snapshot still says compacting after compact_end: %+v", got)
	}
}

// A compaction that replaces nothing still ends, and says why in a word an
// interface can translate. No checkpoint is published, the conversation is
// what it was, and nothing is left looking busy.
func TestFailedCompactionEndsWithAReason(t *testing.T) {
	for _, tc := range []struct {
		name    string
		respond func(int) (llm.Response, error)
		reason  string
	}{
		{"the model answers with nothing", func(int) (llm.Response, error) { return textTurn("   "), nil }, CompactFailedEmpty},
		{"the answer is cut off", func(int) (llm.Response, error) {
			r := textTurn("SUMMARY: the work so")
			r.StopReason = llm.StopMaxTokens
			return r, nil
		}, CompactFailedIncomplete},
		{"the provider is down", func(int) (llm.Response, error) { return llm.Response{}, errors.New("503 Service Unavailable") }, CompactFailedOther},
		{"the transcript is too large even to summarise", func(int) (llm.Response, error) {
			return llm.Response{}, &llm.APIError{Status: 400, Type: "invalid_request_error",
				Message: "Invalid request: Your request exceeded model token limit: 262144 (requested: 400011)"}
		}, CompactFailedTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, s := compactableSession(t, tc.respond)
			before := s.agent.Messages()
			_, live, cancel := s.Hub().Subscribe(s.Hub().Snapshot().Seq)
			defer cancel()

			if _, err := s.Compact(context.Background()); err == nil {
				t.Fatal("the compaction was reported as done")
			}
			order, frames := collectUntil(t, live, EvCompactEnd)
			if order[0] != EvCompactStart {
				t.Fatalf("events = %v, want compact_start first", order)
			}
			if indexOf(order, EvCompacted) >= 0 {
				t.Errorf("a failed compaction published a checkpoint: %v", order)
			}
			end := frames[EvCompactEnd].Compact
			if end == nil || end.OK || end.Reason != tc.reason || end.Error == "" || end.AfterTokens != 0 || end.FinishedAt == 0 {
				t.Fatalf("compact_end = %+v, want a failure with reason %q", end, tc.reason)
			}
			if got := s.agent.Messages(); len(got) != len(before) {
				t.Errorf("the conversation changed: %d messages, was %d", len(got), len(before))
			}
			if snap := s.Hub().Snapshot(); snap.Compacting != nil || len(snap.Compactions) != 0 {
				t.Errorf("after a failed compaction the snapshot has compacting=%+v and %d checkpoint(s)", snap.Compacting, len(snap.Compactions))
			}
		})
	}
}

// Stopping a compaction ends it as cancelled, not as a failure of the model.
func TestCancelledCompactionSaysSo(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	_, s := compactableSession(t, func(int) (llm.Response, error) {
		close(entered)
		<-release
		return textTurn("SUMMARY: arrives after the stop"), nil
	})
	_, live, cancelSub := s.Hub().Subscribe(s.Hub().Snapshot().Seq)
	defer cancelSub()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := s.Compact(ctx)
		done <- err
	}()
	<-entered
	cancel()
	once.Do(func() { close(release) })
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation", err)
	}
	_, frames := collectUntil(t, live, EvCompactEnd)
	if end := frames[EvCompactEnd].Compact; end == nil || end.OK || end.Reason != CompactFailedCancelled {
		t.Fatalf("compact_end = %+v, want reason %q", end, CompactFailedCancelled)
	}
}

// The check before a run is the automatic path. It is announced like any
// other compaction, marked as automatic and with the size that armed it, and
// it is over before the run it was waiting for begins — the order a page
// relies on to show "tidying up" and then the answer, not the two at once.
func TestAutoCompactionBeforeARunIsAnnouncedAndFinishesFirst(t *testing.T) {
	h, s := compactableSession(t, func(n int) (llm.Response, error) {
		if n == 1 {
			return textTurn("SUMMARY: the work so far"), nil
		}
		return textTurn("answer two"), nil
	}, func(c *Config) { c.Compact = "auto:2000" })
	_, live, cancel := s.Hub().Subscribe(s.Hub().Snapshot().Seq)
	defer cancel()

	stream := h.start(s.ID, "second question")
	stream.wait(t, EvRunEnd)
	stream.close()

	order, frames := collectUntil(t, live, EvRunStart)
	start, end, run := indexOf(order, EvCompactStart), indexOf(order, EvCompactEnd), indexOf(order, EvRunStart)
	if start < 0 || end < start || run < end || indexOf(order, EvCompacted) < start || indexOf(order, EvCompacted) > end {
		t.Fatalf("events = %v, want compact_start, compacted, compact_end and only then run_start", order)
	}
	// The prompt size is the figure that crossed the threshold, so it is at or
	// above it; the conversation alone is smaller than the prompt it is part of.
	if c := frames[EvCompactStart].Compact; c == nil || !c.Auto || c.Threshold != 2000 || c.PromptTokens < c.Threshold ||
		c.BeforeTokens <= 0 || c.BeforeTokens > c.PromptTokens {
		t.Fatalf("compact_start = %+v, want an automatic compaction armed at 2000 by a prompt at least that large", c)
	}
	if c := frames[EvCompactEnd].Compact; c == nil || !c.Auto || !c.OK || c.Threshold != 2000 {
		t.Fatalf("compact_end = %+v", c)
	}
	raw, _ := json.Marshal(frames[EvCompactStart])
	for _, want := range []string{`"compact":{"auto":true,`, `"prompt_tokens":`, `"threshold":2000`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the automatic start frame does not carry %s:\n%s", want, raw)
		}
	}
}

// A page that was away for the whole compaction and comes back with its old
// cursor replays both ends of it. Were the end not logged, a page that had
// seen the start would show the session as tidying up for ever.
func TestCompactionStartAndEndAreReplayed(t *testing.T) {
	_, s := compactableSession(t, func(int) (llm.Response, error) { return textTurn("SUMMARY: done"), nil })
	cursor := s.Hub().Snapshot().Seq
	if _, err := s.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	backlog, _, cancel := s.Hub().Subscribe(cursor)
	defer cancel()
	var seen []EventType
	for _, e := range backlog {
		seen = append(seen, e.Type)
	}
	if start, end := indexOf(seen, EvCompactStart), indexOf(seen, EvCompactEnd); start < 0 || end < start {
		t.Fatalf("replay = %v, want compact_start and then compact_end", seen)
	}
}

// Every way a compaction can decline maps to one identifier, and the two that
// arrive wrapped in something else — a cancellation inside a provider error, an
// overflow inside "after N attempts" — are still recognised.
func TestCompactFailureReason(t *testing.T) {
	overflow := &llm.APIError{Status: 400, Type: "invalid_request_error", Message: "Your request exceeded model token limit"}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{agent.ErrNothingToCompact, CompactFailedNothing},
		{agent.ErrNotSmaller, CompactFailedNotSmaller},
		{agent.ErrEmptySummary, CompactFailedEmpty},
		{fmt.Errorf("%w (stop reason: max_tokens)", agent.ErrIncompleteSummary), CompactFailedIncomplete},
		{agent.ErrRaced, CompactFailedChanged},
		{context.Canceled, CompactFailedCancelled},
		{fmt.Errorf("post https://example/v1: %w", context.Canceled), CompactFailedCancelled},
		{context.DeadlineExceeded, CompactFailedTimeout},
		{ErrNotFound, CompactFailedCancelled},
		{overflow, CompactFailedTooLarge},
		{fmt.Errorf("the conversation is too large to summarise in a single call, even without its 3 oldest turn(s): %w", overflow), CompactFailedTooLarge},
		{errors.Join(agent.ErrEmptySummary, errors.New("could not record cost")), CompactFailedEmpty},
		{errors.New("disk full"), CompactFailedOther},
	} {
		if got := compactFailureReason(tc.err); got != tc.want {
			t.Errorf("compactFailureReason(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
