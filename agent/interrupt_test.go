package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// brokenStep scripts one response of a fake provider: the frames are written and
// flushed, and then the stream either completes or is cut with no completion —
// the connection dropped mid-reply.
type brokenStep struct {
	frames []string
	cut    bool
	// park holds the response open and silent after the frames: the connection
	// is up, the stream on it is dead.
	park bool
}

// sseChunk is one chat-completions stream frame.
func sseChunk(delta map[string]any, finish string) string {
	choice := map[string]any{"delta": delta}
	if finish != "" {
		choice["finish_reason"] = finish
	}
	b, _ := json.Marshal(map[string]any{"choices": []any{choice}})
	return string(b)
}

// brokenEndpoint serves steps in order, then plain "done" replies. It returns the
// server and a reader for every request body it saw.
func brokenEndpoint(t *testing.T, steps []brokenStep) (*httptest.Server, func() []map[string]any) {
	t.Helper()
	var (
		mu       sync.Mutex
		requests []map[string]any
		count    atomic.Int32
		release  = make(chan struct{})
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(count.Add(1))
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		mu.Lock()
		requests = append(requests, body)
		mu.Unlock()
		step := brokenStep{frames: []string{sseChunk(map[string]any{"content": "done"}, "stop")}}
		if n <= len(steps) {
			step = steps[n-1]
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range step.frames {
			fmt.Fprintf(w, "data: %s\n\n", frame)
		}
		w.(http.Flusher).Flush()
		if step.park {
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		if step.cut {
			// No finish_reason, no [DONE], no end of the chunked body: the
			// connection simply goes away.
			if h, ok := w.(http.Hijacker); ok {
				if conn, _, err := h.Hijack(); err == nil {
					conn.Close()
				}
			}
			return
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	return srv, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), requests...)
	}
}

// recordCutoffBackoff replaces the wait before asking again with a record of it.
func recordCutoffBackoff(t *testing.T) *[]int {
	t.Helper()
	var waits []int
	prev := cutoffBackoff
	cutoffBackoff = func(n int) time.Duration { waits = append(waits, n); return 0 }
	t.Cleanup(func() { cutoffBackoff = prev })
	return &waits
}

func overviewCall(id string) map[string]any {
	return map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function",
		"function": map[string]string{"name": "mcp_yw_yw_platform_overview", "arguments": `{"compact":true}`}}}}
}

// A stream that breaks after the reply has started used to end the whole run as
// a transport error. It is now a cut-off: the half reply is discarded, the model
// is told, and it is asked again. What must not happen on the way is a tool
// running twice — the call from the earlier reply has run and stays run, and the
// call the broken reply had started never runs at all.
func TestInterruptedReplyIsDiscardedAndAskedAgainWithoutRerunningTools(t *testing.T) {
	waits := recordCutoffBackoff(t)
	srv, requests := brokenEndpoint(t, []brokenStep{
		{frames: []string{sseChunk(overviewCall("call-1"), "tool_calls")}},
		{frames: []string{
			sseChunk(map[string]any{"reasoning_content": "weighing the overview"}, ""),
			sseChunk(map[string]any{"content": "half an answer"}, ""),
			sseChunk(overviewCall("call-2"), ""),
		}, cut: true},
		{frames: []string{sseChunk(map[string]any{"content": "done"}, "stop")}},
	})
	var executed atomic.Int32
	a := newWithEvidence(Config{Client: llm.New(llm.Options{BaseURL: srv.URL, MaxRetries: -1}),
		Registry: tools.NewRegistry(protocolMCP(t, &executed)),
		Gate:     &fakeGate{decide: func(GateRequest) GateDecision { return Allow }}, MaxTurns: 10})

	var disk []llm.Message
	p := NewTurnPersister(func(ms []llm.Message) error { disk = append(disk, ms...); return nil },
		func(err error) { t.Errorf("append failed: %v", err) })
	p.Add(llm.UserText("overview"))
	events := drain(tap(a.Run(context.Background(), "overview"), p.OnEvent))

	if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
		t.Fatalf("end = %+v", end)
	}
	if got := executed.Load(); got != 1 {
		t.Fatalf("the tool ran %d times, want exactly once: asking again must not repeat a finished call", got)
	}
	reqs := requests()
	if len(reqs) != 3 {
		t.Fatalf("requests = %d, want 3 (tool turn, broken reply, asked again)", len(reqs))
	}

	// What the model is asked again with: the finished call and its result, the
	// notice last, and nothing of the reply that broke.
	messages, _ := reqs[2]["messages"].([]any)
	var toolTurns, results int
	for _, m := range messages {
		msg, _ := m.(map[string]any)
		content, _ := msg["content"].(string)
		if strings.Contains(content, "half an answer") {
			t.Fatalf("the discarded reply reached the provider: %+v", msg)
		}
		if msg["tool_calls"] != nil {
			toolTurns++
		}
		if msg["role"] == "tool" && strings.Contains(content, "overview-evidence") {
			results++
		}
	}
	if toolTurns != 1 || results != 1 {
		t.Fatalf("tool turns=%d results=%d in the retry, want the one finished call and its result", toolTurns, results)
	}
	if last, _ := messages[len(messages)-1].(map[string]any); last["role"] != "user" || last["content"] != interruptedNotice {
		t.Fatalf("last message of the retry = %+v", last)
	}

	// What the interfaces are told: the notice enters the conversation once, and
	// one retry event says which attempt this is before the wait.
	if steers := eventsOf(events, EventSteer); len(steers) != 1 || steers[0].Text != interruptedNotice {
		t.Fatalf("steers = %+v", steers)
	}
	retries := eventsOf(events, EventRetry)
	if len(retries) != 1 || retries[0].Retry == nil || retries[0].Retry.Kind != llm.RetryInterrupted ||
		retries[0].Retry.Attempt != 1 || retries[0].Retry.Max != maxCutoffRetries || retries[0].Retry.Reason == "" {
		t.Fatalf("retry events = %+v", retries)
	}
	if len(*waits) != 1 || (*waits)[0] != 1 {
		t.Fatalf("backoff before asking again: %v", *waits)
	}

	// What the transcript keeps of the broken reply: its reasoning, for the
	// record, and nothing that can act. Disk and memory agree.
	msgs := a.Messages()
	if len(msgs) != 6 {
		t.Fatalf("history has %d messages: %+v", len(msgs), msgs)
	}
	broken := msgs[3]
	if broken.Role != llm.RoleAssistant || len(broken.Content) != 1 || broken.Content[0].Type != llm.BlockThinking ||
		broken.Content[0].Text != "weighing the overview" || len(broken.ToolCalls()) != 0 {
		t.Fatalf("recorded broken reply = %+v", broken)
	}
	if !reflect.DeepEqual(disk, msgs) {
		t.Fatalf("persisted transcript differs from the history:\n disk=%+v\n mem=%+v", disk, msgs)
	}
}

// One broken connection is bad luck; three replies in a row is a provider that
// is down. The run then ends the way it used to end on the first one, and says
// what kept breaking.
func TestInterruptionsInARowEndTheRunAsATransportError(t *testing.T) {
	waits := recordCutoffBackoff(t)
	half := brokenStep{frames: []string{sseChunk(map[string]any{"content": "half"}, "")}, cut: true}
	srv, requests := brokenEndpoint(t, []brokenStep{half, half, half})
	var executed atomic.Int32
	a := newWithEvidence(Config{Client: llm.New(llm.Options{BaseURL: srv.URL, MaxRetries: -1}),
		Registry: tools.NewRegistry(protocolMCP(t, &executed)), MaxTurns: 10})
	events := drain(a.Run(context.Background(), "overview"))

	end := endOf(t, events)
	var interrupted *llm.StreamInterruptedError
	if end.EndReason != EndTransportError || end.StopReason != llm.StopInterrupted ||
		end.EndReason.Disposition() != DispositionHalt || end.Err == nil ||
		!strings.Contains(end.Err.Error(), "3 replies in a row") || !errors.As(end.Err, &interrupted) {
		t.Fatalf("end = %+v", end)
	}
	if got := endReasonForStop(llm.StopInterrupted); got != EndTransportError {
		t.Fatalf("endReasonForStop(interrupted) = %s", got)
	}
	if n := len(requests()); n != maxCutoffRetries+1 || len(*waits) != maxCutoffRetries ||
		len(eventsOf(events, EventRetry)) != maxCutoffRetries || len(eventsOf(events, EventSteer)) != maxCutoffRetries {
		t.Fatalf("requests=%d waits=%v retries=%d steers=%d", n, *waits,
			len(eventsOf(events, EventRetry)), len(eventsOf(events, EventSteer)))
	}
	for _, m := range a.Messages() {
		if strings.Contains(m.Text(), "half") || len(m.ToolCalls()) != 0 {
			t.Fatalf("a broken reply was committed: %+v", m)
		}
	}
}

// The watchdog and the loop together: a reply that has started and then goes
// quiet — the connection stays up, nothing arrives — is abandoned by the client
// after its idle timeout and asked for again by the loop. Before either existed
// this run sat until the 30-minute request timeout and then failed.
func TestAReplyThatGoesQuietIsAbandonedAndAskedAgain(t *testing.T) {
	waits := recordCutoffBackoff(t)
	srv, requests := brokenEndpoint(t, []brokenStep{
		{frames: []string{sseChunk(map[string]any{"content": "half an answer"}, "")}, park: true},
		{frames: []string{sseChunk(map[string]any{"content": "done"}, "stop")}},
	})
	var executed atomic.Int32
	a := newWithEvidence(Config{Client: llm.New(llm.Options{BaseURL: srv.URL, MaxRetries: -1, StreamIdleTimeout: 80 * time.Millisecond}),
		Registry: tools.NewRegistry(protocolMCP(t, &executed)), MaxTurns: 10})
	started := time.Now()
	events := drain(a.Run(context.Background(), "overview"))

	if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
		t.Fatalf("end = %+v", end)
	}
	if n := len(requests()); n != 2 || len(*waits) != 1 {
		t.Fatalf("requests=%d waits=%v, want the stalled reply and one retry", n, *waits)
	}
	retries := eventsOf(events, EventRetry)
	if len(retries) != 1 || retries[0].Retry.Kind != llm.RetryInterrupted ||
		!strings.Contains(retries[0].Retry.Reason, llm.ErrStreamStalled.Error()) {
		t.Fatalf("retry events = %+v", retries)
	}
	if text := a.Messages()[len(a.Messages())-1].Text(); text != "done" {
		t.Fatalf("final answer = %q", text)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Fatalf("took %s: the stalled reply was waited out rather than abandoned", elapsed)
	}
}

// Every cut-off the loop asks again after says so, with the kind an interface
// words it by and the wait that follows. The provider's own verdicts carry no
// transport error, so a run that ends on one must not inherit the error of an
// interruption earlier in the same streak.
func TestEveryCutoffAnnouncesItsRetryAndKeepsItsOwnCause(t *testing.T) {
	for stop, kind := range cutoffs {
		if kind.retry == "" || kind.notice == "" || kind.why == "" || kind.end == "" {
			t.Fatalf("cut-off %q is missing a field: %+v", stop, kind)
		}
		// Without the prefix a page draws the notice as something the user
		// said: two of the three used to arrive that way, in English, in a
		// bubble of their own.
		if !strings.HasPrefix(kind.notice, NoticePrefix) || NoticePrefix != "[pogo] " || !session.IsHarnessNotice(kind.notice) {
			t.Fatalf("the notice for %q is not marked as the loop's own: %q", stop, kind.notice)
		}
	}
	waits := recordCutoffBackoff(t)
	srv, _ := brokenEndpoint(t, []brokenStep{
		{frames: []string{sseChunk(map[string]any{"content": "half"}, "")}, cut: true},
		{frames: []string{sseChunk(map[string]any{"content": "again again"}, "repeat")}},
		{frames: []string{sseChunk(map[string]any{"content": "partial"}, "network_error")}},
	})
	var executed atomic.Int32
	a := newWithEvidence(Config{Client: llm.New(llm.Options{BaseURL: srv.URL, MaxRetries: -1}),
		Registry: tools.NewRegistry(protocolMCP(t, &executed)), MaxTurns: 10})
	events := drain(a.Run(context.Background(), "overview"))

	var kinds []llm.RetryKind
	for _, e := range eventsOf(events, EventRetry) {
		if e.Retry.Max != maxCutoffRetries || e.Retry.Attempt != len(kinds)+1 {
			t.Fatalf("retry = %+v", e.Retry)
		}
		kinds = append(kinds, e.Retry.Kind)
	}
	if fmt.Sprint(kinds) != fmt.Sprint([]llm.RetryKind{llm.RetryInterrupted, llm.RetryRepetition}) {
		t.Fatalf("retry kinds = %v", kinds)
	}
	// Only the interruption backs off; a repetition is asked again at once.
	if len(*waits) != 1 || (*waits)[0] != 1 {
		t.Fatalf("waits = %v", *waits)
	}
	end := endOf(t, events)
	var interrupted *llm.StreamInterruptedError
	if end.EndReason != EndTransportError || end.StopReason != llm.StopProviderError || end.Err == nil ||
		!strings.Contains(end.Err.Error(), "3 replies in a row") || errors.As(end.Err, &interrupted) {
		t.Fatalf("end = %+v (a provider verdict must not carry an earlier interruption's error)", end)
	}
}

// The loop's own wait after a cut-off reply is cut short the same way, and
// the frame that follows says who asked.
func TestCutoffWaitIsCutShortByRetryNow(t *testing.T) {
	prev := cutoffBackoff
	cutoffBackoff = func(int) time.Duration { return time.Minute }
	t.Cleanup(func() { cutoffBackoff = prev })
	srv, _ := brokenEndpoint(t, []brokenStep{
		{frames: []string{sseChunk(map[string]any{"content": "half"}, "")}, cut: true},
		{frames: []string{sseChunk(map[string]any{"content": "done"}, "stop")}},
	})
	a := newWithEvidence(Config{Client: llm.New(llm.Options{BaseURL: srv.URL, MaxRetries: -1}), Registry: tools.NewRegistry(), MaxTurns: 10})
	r := llm.NewRetryNow()
	go func() {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if r.Waiting() {
				r.Skip("user")
				return
			}
		}
	}()
	start := time.Now()
	events := drain(a.Run(llm.WithRetryNow(context.Background(), r), "overview"))
	if end := endOf(t, events); end.EndReason != EndCompleted || end.Err != nil {
		t.Fatalf("end = %+v", end)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the run took %s: the wait was not cut short", took)
	}
	retries := eventsOf(events, EventRetry)
	if len(retries) != 2 {
		t.Fatalf("retry events = %d, want the wait and the skip", len(retries))
	}
	wait, skip := retries[0].Retry, retries[1].Retry
	if wait.SkippedBy != "" || wait.Delay != time.Minute {
		t.Errorf("the wait = %+v", wait)
	}
	if skip.SkippedBy != "user" || skip.Delay != 0 || skip.Attempt != wait.Attempt || skip.Kind != wait.Kind {
		t.Errorf("the skip = %+v, after the wait %+v", skip, wait)
	}
}
