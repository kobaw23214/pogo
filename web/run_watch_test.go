package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// heldClient is a model that does what a test tells it to with each call, and —
// unlike the scripted one — honours its context: a call that hangs ends when
// the run is cancelled, which is the thing under test.
type heldClient struct {
	model string
	calls atomic.Int32
	// asked keeps the history of every call, for tests about what a model was
	// shown rather than what it said.
	askedMu sync.Mutex
	asked   [][]llm.Message
	// each handles call n (1-based). It may block on ctx.
	each func(ctx context.Context, n int, emit func(llm.Delta)) (llm.Response, error)
}

func (c *heldClient) Model() string { return c.model }

func (c *heldClient) Stream(ctx context.Context, _ string, history []llm.Message, _ []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	n := int(c.calls.Add(1))
	c.askedMu.Lock()
	c.asked = append(c.asked, append([]llm.Message(nil), history...))
	c.askedMu.Unlock()
	emit := func(d llm.Delta) {
		if onDelta != nil {
			onDelta(d)
		}
	}
	resp, err := c.each(ctx, n, emit)
	if ctx.Err() != nil {
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	return resp, err
}

// hang is a call that never answers: no token, no error, until the run stops.
func hang(ctx context.Context, _ int, _ func(llm.Delta)) (llm.Response, error) {
	<-ctx.Done()
	return llm.Response{}, nil
}

// watchHarness is newHarness around a heldClient with the run's two limits set.
func watchHarness(t *testing.T, idle, ceiling time.Duration, each func(context.Context, int, func(llm.Delta)) (llm.Response, error)) (*harness, *heldClient) {
	t.Helper()
	client := &heldClient{each: each}
	h := newHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		c.RunIdleTimeout, c.RunTimeout = idle, ceiling
		// Approvals spend the ceiling, and startup refuses limits that cannot all
		// hold (CheckApprovalBudget). A test with a ceiling of milliseconds needs
		// a gate timeout to match.
		if ceiling < time.Minute {
			c.GateTimeout = ceiling / 8
		}
		c.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			client.model = rc.Model
			return client
		}
	})
	return h, client
}

// A run in which nothing happens is stopped after the idle timeout, not after
// the ceiling, and its closing event says so: until now a run that timed out
// simply read "aborted", with nothing to tell it from a person pressing stop.
func TestARunThatGoesQuietIsStoppedAndSaysWhy(t *testing.T) {
	const idle = 300 * time.Millisecond
	h, _ := watchHarness(t, idle, time.Minute, hang)
	sid := h.createSession()
	started := time.Now()
	s := h.start(sid, "do something")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	elapsed := time.Since(started)
	if end.EndReason != "aborted" || end.AbortReason != abortIdle {
		t.Fatalf("run end = %+v, want aborted for idleness", end)
	}
	if !strings.Contains(end.Error, "没有任何进展") || !strings.Contains(end.Error, "已停止") {
		t.Fatalf("the closing event does not say what happened: %q", end.Error)
	}
	if elapsed < idle || elapsed > 20*idle {
		t.Fatalf("stopped after %s with an idle timeout of %s", elapsed, idle)
	}
	// A page that reloads now must find the same explanation in the snapshot.
	if run := h.session(sid).Hub().Snapshot().Run; run.AbortReason != abortIdle || run.Error != end.Error || run.Active {
		t.Fatalf("snapshot run = %+v", run)
	}
}

// A conversation with a website that runs is told of it after every health
// round, and of a build at every step. Neither is the run.
func TestAWebsiteThatRunsDoesNotKeepAQuietRunAlive(t *testing.T) {
	const idle = 300 * time.Millisecond
	h, _ := watchHarness(t, idle, time.Minute, hang)
	sid := h.createSession()
	started := time.Now()
	s := h.start(sid, "do something")
	defer s.close()
	over := make(chan struct{})
	defer close(over)
	go func() {
		hub := h.session(sid).Hub()
		for n := 0; ; n++ {
			select {
			case <-over:
				return
			case <-time.After(20 * time.Millisecond):
			}
			hub.Publish(Event{Type: EvWebServiceChanged, WebService: json.RawMessage(fmt.Sprintf(`{"service_id":"ws_1","revision":%d}`, n))})
			hub.Publish(Event{Type: EvWebServiceBuildChanged, WebService: json.RawMessage(`{"service_id":"ws_1","build":{"state":"building"}}`)})
		}
	}()
	end := s.wait(t, EvRunEnd)
	if end.AbortReason != abortIdle {
		t.Fatalf("run end = %+v, want aborted for idleness", end)
	}
	if elapsed := time.Since(started); elapsed > 20*idle {
		t.Fatalf("stopped after %s with an idle timeout of %s", elapsed, idle)
	}
}

// Activity is any event of the run. A model that thinks for several idle
// timeouts, fragment by fragment, is working, and is left to finish.
func TestARunThatKeepsProducingIsNotIdle(t *testing.T) {
	const idle = 300 * time.Millisecond
	h, _ := watchHarness(t, idle, time.Minute, func(ctx context.Context, _ int, emit func(llm.Delta)) (llm.Response, error) {
		for i := 0; i < 20; i++ { // a second of thinking, in beats well inside the timeout
			emit(llm.Delta{Kind: llm.DeltaThinking, Text: "…"})
			select {
			case <-ctx.Done():
				return llm.Response{}, nil
			case <-time.After(50 * time.Millisecond):
			}
		}
		return textTurn("done"), nil
	})
	sid := h.createSession()
	started := time.Now()
	s := h.start(sid, "think hard")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "completed" || end.AbortReason != "" || end.Error != "" {
		t.Fatalf("run end = %+v, want a completed run", end)
	}
	if elapsed := time.Since(started); elapsed < 3*idle {
		t.Fatalf("the run took %s: it did not outlast the idle timeout, so nothing was shown", elapsed)
	}
}

// Waiting on a person is not silence. An approval card left unanswered for
// several idle timeouts does not stop the run; the clock starts afresh when the
// answer comes, and the run goes on.
func TestWaitingForAnApprovalIsNotIdle(t *testing.T) {
	const idle = 300 * time.Millisecond
	h, client := watchHarness(t, idle, time.Minute, func(_ context.Context, n int, _ func(llm.Delta)) (llm.Response, error) {
		if n == 1 {
			return toolTurn("bash", `{"command":"echo approved | tee /dev/null"}`), nil
		}
		return textTurn("done"), nil
	})
	sid := h.createSession()
	s := h.start(sid, "run it")
	defer s.close()
	gate := s.wait(t, EvGateRequest)

	// Three idle timeouts with the card on screen and nothing else happening.
	time.Sleep(3 * idle)
	if !h.session(sid).Hub().Snapshot().Run.Active {
		t.Fatal("the run was stopped while it was waiting for an approval")
	}
	h.post("/api/sessions/"+sid+"/control",
		fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":true}`, gate.GateID), http.StatusOK)

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "completed" || end.AbortReason != "" || client.calls.Load() != 2 {
		t.Fatalf("run end = %+v after %d model calls, want the approved run to complete", end, client.calls.Load())
	}
}

// The ceiling is wall clock and nothing pauses it: a run that never goes quiet
// is still ended, and told apart from one that did.
func TestARunThatReachesItsCeilingIsStoppedAndSaysWhy(t *testing.T) {
	const ceiling = 400 * time.Millisecond
	h, _ := watchHarness(t, time.Minute, ceiling, func(ctx context.Context, _ int, emit func(llm.Delta)) (llm.Response, error) {
		for {
			emit(llm.Delta{Kind: llm.DeltaThinking, Text: "…"})
			select {
			case <-ctx.Done():
				return llm.Response{}, nil
			case <-time.After(20 * time.Millisecond):
			}
		}
	})
	sid := h.createSession()
	started := time.Now()
	s := h.start(sid, "never stop")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "aborted" || end.AbortReason != abortTimeLimit || !strings.Contains(end.Error, "时长上限") {
		t.Fatalf("run end = %+v, want aborted at the ceiling", end)
	}
	if elapsed := time.Since(started); elapsed < ceiling || elapsed > 20*ceiling {
		t.Fatalf("stopped after %s with a ceiling of %s", elapsed, ceiling)
	}
}

// A person stopping a run is not this server stopping it: no reason is
// attached, and no sentence is put in their mouth.
func TestAPersonStoppingARunCarriesNoAbortReason(t *testing.T) {
	h, client := watchHarness(t, time.Minute, time.Minute, hang)
	sid := h.createSession()
	s := h.start(sid, "wait for me")
	defer s.close()
	for deadline := time.Now().Add(5 * time.Second); client.calls.Load() == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the model was never called")
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.post("/api/sessions/"+sid+"/control", `{"action":"cancel"}`, http.StatusOK)

	if end := s.wait(t, EvRunEnd); end.EndReason != "aborted" || end.AbortReason != "" || end.Error != "" {
		t.Fatalf("run end = %+v, want a plain abort", end)
	}
}

// The idle rule can be turned off, leaving the ceiling as the only limit — the
// behaviour before it existed.
func TestNegativeRunIdleTimeoutLeavesOnlyTheCeiling(t *testing.T) {
	h, _ := watchHarness(t, -1, 500*time.Millisecond, hang)
	sid := h.createSession()
	started := time.Now()
	s := h.start(sid, "do something")
	defer s.close()
	end := s.wait(t, EvRunEnd)
	if end.AbortReason != abortTimeLimit || time.Since(started) < 500*time.Millisecond {
		t.Fatalf("run end = %+v after %s", end, time.Since(started))
	}
}

// What the hub counts as a sign of life, and what it counts as waiting on a
// person. Read straight off the hub, which is where the watchdog reads it.
func TestHubTellsActivityFromChatterAndWaitingFromSilence(t *testing.T) {
	h := NewHub()
	stamp := func() time.Time {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.lastActivity
	}
	if !stamp().IsZero() {
		t.Fatal("a new hub already has activity")
	}

	// Things that happen around a run without being part of it.
	for _, chatter := range []Event{
		{Type: EvPresence},
		{Type: EvShellTaskOutput, ShellTask: &tools.ShellJobRecord{TaskID: "sh1", Status: "running"}},
		{Type: EvFollowups, MessageID: "m1"},
		{Type: EvSubagentFrame, TaskID: "bg1"},
		{Type: EvInboxUpdated},
		{Type: EvWebServiceChanged, WebService: json.RawMessage(`{"service_id":"ws_1","state":"ready"}`)},
		{Type: EvWebServiceBuildChanged, WebService: json.RawMessage(`{"service_id":"ws_1","build":{"state":"building"}}`)},
	} {
		h.Publish(chatter)
		if !stamp().IsZero() {
			t.Fatalf("%s was counted as the run moving", chatter.Type)
		}
	}

	// Things a run does. Each moves the stamp.
	for _, sign := range []Event{
		{Type: EvRunStart, RunID: "r1"},
		{Type: EvTurnStart, Turn: 1},
		{Type: EvThinking, Text: "…"},
		{Type: EvToken, Text: "a"},
		{Type: EvToolStart, CallID: "c1", Name: "bash"},
		{Type: EvToolPartial, CallID: "c1", Name: "bash", Text: "out"},
		{Type: EvToolEnd, CallID: "c1", Name: "bash", Text: "out"},
		{Type: EvRetry, Attempt: 1, Max: 7},
		{Type: EventType("an_event_added_next_year")},
	} {
		before := stamp()
		time.Sleep(2 * time.Millisecond)
		h.Publish(sign)
		if !stamp().After(before) {
			t.Fatalf("%s was not counted as the run moving", sign.Type)
		}
	}

	waiting := func() bool {
		_, w := h.runQuiet(time.Now())
		return w
	}
	if waiting() {
		t.Fatal("nothing is pending, yet the hub says it is waiting on a person")
	}
	// An approval card: waiting until it is resolved.
	h.Publish(Event{Type: EvGateRequest, GateID: "g1", CallID: "c2", Name: "bash"})
	if !waiting() {
		t.Fatal("a pending approval is not waiting on a person")
	}
	h.Publish(Event{Type: EvGateResolved, GateID: "g1", Allow: true})
	if waiting() {
		t.Fatal("a resolved approval is still waiting")
	}
	// A question that holds the run: waiting. One the model did not wait for: not.
	h.Publish(Event{Type: EvUserInputRequest, UserInput: &PendingUserInput{RequestID: "q1", CallID: "c3"}})
	if !waiting() {
		t.Fatal("a pending question is not waiting on a person")
	}
	h.Publish(Event{Type: EvUserInputResolved, Resolution: &UserInputResolution{RequestID: "q1", CallID: "c3", Status: "answered"}})
	h.Publish(Event{Type: EvUserInputRequest, UserInput: &PendingUserInput{RequestID: "q2", CallID: "c4", Async: true}})
	if waiting() {
		t.Fatal("a question the run did not wait for was counted as waiting")
	}
	// A result held for the member whose credentials made it.
	h.Publish(Event{Type: EvLentWaiting, Lent: &LentWait{ID: "l1", Lender: "ann"}})
	if !waiting() {
		t.Fatal("a result held for its lender is not waiting on a person")
	}
	h.Publish(Event{Type: EvLentSettled, Lent: &LentWait{ID: "l1", Lender: "ann"}})
	if waiting() {
		t.Fatal("a settled loan is still waiting")
	}
}

// The idle timeout has to outlast every stretch in which a healthy run is
// legitimately silent, or it stops runs that are working. Those stretches are
// constants in three packages; this is where they are held to each other, so
// that raising one of them without this one fails here and not in production.
func TestRunIdleTimeoutOutlastsEveryQuietStretch(t *testing.T) {
	for what, quiet := range map[string]time.Duration{
		"a command at the longest timeout a model may ask for": tools.MaxBashTimeout,
		"a delegated task":                 tools.DefaultSubagentTimeout,
		"a tool call to an MCP server":     tools.DefaultMCPToolTimeout,
		"a stream that has gone quiet":     llm.DefaultStreamIdleTimeout,
		"a response that has not begun":    llm.DefaultResponseHeaderTimeout,
		"a wait the provider asked for":    llm.MaxRetryAfter,
		"opening a document in the editor": officeOpenWaitBudget,
	} {
		if DefaultRunIdleTimeout <= quiet {
			t.Errorf("the run idle timeout (%s) does not outlast %s (%s)", DefaultRunIdleTimeout, what, quiet)
		}
	}
	if DefaultRunIdleTimeout != 15*time.Minute || DefaultRunTimeout != 2*time.Hour {
		t.Fatalf("defaults = %s idle, %s ceiling", DefaultRunIdleTimeout, DefaultRunTimeout)
	}
	if DefaultRunTimeout <= DefaultRunIdleTimeout {
		t.Fatal("the ceiling is not above the idle timeout")
	}
}

// The approval budget of one batch stays where it was when the run timeout was
// thirty minutes; a longer run does not make an absent reviewer more present.
// And the shipped limits still fit together.
func TestReviewBudgetDoesNotGrowWithTheCeiling(t *testing.T) {
	for run, want := range map[time.Duration]time.Duration{
		time.Minute:       30 * time.Second,
		30 * time.Minute:  15 * time.Minute,
		DefaultRunTimeout: 15 * time.Minute,
		24 * time.Hour:    15 * time.Minute,
	} {
		if got := reviewBudget(run); got != want {
			t.Errorf("reviewBudget(%s) = %s, want %s", run, got, want)
		}
	}
	if err := CheckApprovalBudget(DefaultRunTimeout, DefaultGateTimeout, tools.DefaultSubagentConcurrency); err != nil {
		t.Errorf("the shipped defaults are rejected: %v", err)
	}
	// Approvals still spend the ceiling, so a gate timeout raised far enough is
	// still refused at startup, with the numbers in the message.
	err := CheckApprovalBudget(DefaultRunTimeout, time.Hour, tools.DefaultSubagentConcurrency)
	if err == nil || !strings.Contains(err.Error(), "2h0m0s") || !strings.Contains(err.Error(), "Lower -gate-timeout") {
		t.Errorf("a one-hour gate timeout under a two-hour run: err = %v", err)
	}
}

func TestSpokenDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		15 * time.Minute:       "15 分钟",
		2 * time.Hour:          "2 小时",
		90 * time.Minute:       "90 分钟",
		45 * time.Second:       "45 秒",
		300 * time.Millisecond: "不到 1 秒",
	} {
		if got := spokenDuration(d); got != want {
			t.Errorf("spokenDuration(%s) = %q, want %q", d, got, want)
		}
	}
}

// The run watchdog must not contradict the model client underneath it. The
// client keeps a stream that carries only keep-alive lines, because a model can
// think behind them for a long time; such a stream gives the page no event at
// all. Bytes arriving are a sign of life in their own right, so the run is
// left alone — with the real client, against a provider that says nothing
// for several idle timeouts and then answers.
func TestAModelThinkingBehindKeepAlivesIsNotAnIdleRun(t *testing.T) {
	const idle = 2500 * time.Millisecond
	release := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flush := w.(http.Flusher)
		for started := time.Now(); time.Since(started) < 5*idle/2; {
			fmt.Fprint(w, ": keep-alive\n\n")
			flush.Flush()
			select {
			case <-time.After(100 * time.Millisecond):
			case <-r.Context().Done():
				return
			case <-release:
				return
			}
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"thought it through\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(func() {
		close(release)
		provider.Close()
	})

	h := newHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		c.RunIdleTimeout = idle
		c.NewClient = nil // the real client: the one that reports bytes arriving
	})
	// The harness's catalogue points at a host that does not exist; point the
	// provider at this one. installTestCatalog restores it when the test ends.
	config.SetProvidersForTest(map[string]config.Provider{
		"kimi": {Name: "kimi", BaseURL: provider.URL, KeyEnv: "KIMI_API_KEY"},
	})
	sid := h.createSession()
	started := time.Now()
	s := h.start(sid, "think about it")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "completed" || end.AbortReason != "" || end.Error != "" {
		t.Fatalf("run end = %+v: a model that was thinking was stopped as idle", end)
	}
	if elapsed := time.Since(started); elapsed < 2*idle {
		t.Fatalf("the run took %s, less than two idle timeouts: the test showed nothing", elapsed)
	}
}
