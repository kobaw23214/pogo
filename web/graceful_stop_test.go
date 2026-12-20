package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// A release stops the server the ordinary way (SIGTERM): the Manager closes,
// which stops every run. A card that was waiting for its person must come back
// after the restart the way it does after a hard stop — stopped at that step,
// and asked again — not as a step the person refused or a run they stopped.
func TestAGracefulStopWhileACardWaitsStopsAtThatStep(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, scriptedTurns(toolTurn("bash", `{"command":"echo once | tee /dev/null"}`), textTurn("unreachable")),
		func(c *Config) { c.SessionDir = dir })
	sid := h.createSession()
	s := h.start(sid, "run it")
	gate := s.wait(t, EvGateRequest)
	h.mgr.Close()
	s.close()

	h2 := newHarness(t, scriptedTurns(toolTurn("bash", `{"command":"echo again | tee /dev/null"}`), textTurn("done")),
		func(c *Config) { c.SessionDir = dir })
	snap := h2.session(sid).Hub().Snapshot()
	if snap.Run.Active || snap.Run.EndReason != endUnconfirmed {
		t.Fatalf("after the restart, run = %+v; want stopped at the unconfirmed step", snap.Run)
	}
	// Whatever the transcript says about that step, it says it was not run
	// because it was waiting — not that the run was cancelled.
	if r, ok := snap.Results[gate.CallID]; ok && !strings.Contains(r.Text, "waiting for the user's confirmation") {
		t.Errorf("the waiting step's result = %q; want it to say it was waiting for confirmation", r.Text)
	}
	for _, m := range h2.session(sid).store.Messages("") {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult && strings.Contains(b.Text, "Run was cancelled") {
				t.Errorf("the transcript records the waiting step as cancelled: %q", b.Text)
			}
		}
	}
	// And from there: the person says go on, and is asked again.
	s2 := h2.start(sid, "继续")
	defer s2.close()
	again := s2.wait(t, EvGateRequest)
	h2.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":true}`, again.GateID), http.StatusOK)
	if end := s2.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Errorf("run_end = %+v, want completed", end)
	}
}

// holdingClient answers its first request only when the run is stopped, the
// way a model is mid-reply when a release stops the server; later requests
// answer at once.
type holdingClient struct {
	model string
	mu    *sync.Mutex
	calls *int
}

func (c *holdingClient) Model() string { return c.model }

func (c *holdingClient) Stream(ctx context.Context, _ string, _ []llm.Message, _ []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	c.mu.Lock()
	*c.calls++
	n := *c.calls
	c.mu.Unlock()
	if n == 1 {
		if onDelta != nil {
			onDelta(llm.Delta{Kind: llm.DeltaText, Text: "working on it"})
		}
		<-ctx.Done()
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	return textTurn("done"), nil
}

func holdFirstReply(c *Config) {
	var mu sync.Mutex
	calls := 0
	c.NewClient = func(r config.Resolved, _ func(llm.RetryInfo)) llm.Client {
		return &holdingClient{model: r.Model, mu: &mu, calls: &calls}
	}
}

// A run that was working when the server stopped is not one the person
// stopped: after the restart the conversation says the restart interrupted it,
// and the person can go on.
func TestAGracefulStopSaysTheRestartInterruptedTheRun(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, nil, holdFirstReply, func(c *Config) { c.SessionDir = dir })
	sid := h.createSession()
	s := h.start(sid, "do the work")
	s.wait(t, EvToken)
	h.mgr.Close()
	end := s.wait(t, EvRunEnd)
	s.close()
	if end.EndReason != "aborted" || end.AbortReason != abortRestart {
		t.Errorf("run_end as the server stops = reason %q, abort %q; want aborted by the restart", end.EndReason, end.AbortReason)
	}

	h2 := newHarness(t, scriptedTurns(textTurn("done")), func(c *Config) { c.SessionDir = dir })
	run := h2.session(sid).Hub().Snapshot().Run
	if run.Active || run.EndReason != "aborted" || run.AbortReason != abortRestart || run.Error == "" {
		t.Fatalf("after the restart, run = %+v; want interrupted by the restart, said in words", run)
	}
	s2 := h2.start(sid, "继续")
	defer s2.close()
	if end := s2.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Errorf("run_end = %+v, want completed", end)
	}
	waitIdle(t, h2, sid)
	// Once a run has gone on from there, the interruption is behind it.
	if run := h2.session(sid).Hub().Snapshot().Run; run.AbortReason != "" {
		t.Errorf("after the next run, run = %+v; want no interruption", run)
	}
}

// A run the person stopped, or one that ended, is not reported as
// interrupted by a later restart.
func TestARestartDoesNotClaimARunThePersonStopped(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, nil, holdFirstReply, func(c *Config) { c.SessionDir = dir })
	sid := h.createSession()
	s := h.start(sid, "do the work")
	s.wait(t, EvToken)
	h.session(sid).Cancel()
	if end := s.wait(t, EvRunEnd); end.AbortReason != "" {
		t.Errorf("the person's stop = %+v; want no abort reason", end)
	}
	s.close()
	waitIdle(t, h, sid)
	h.mgr.Close()

	h2 := newHarness(t, nil, holdFirstReply, func(c *Config) { c.SessionDir = dir })
	if run := h2.session(sid).Hub().Snapshot().Run; run.EndReason != "" || run.AbortReason != "" {
		t.Errorf("after the restart, run = %+v; want nothing claimed", run)
	}
}
