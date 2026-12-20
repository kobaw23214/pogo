package web

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// The deployed failure through the web runtime: a model that keeps calling a tool
// that keeps failing. Before the stop-loss it went on until RunTimeout with no
// reply; now the model is told to stop at ToolFailureLimit failures in a row and
// the run ends at twice that (agent/toolfailure.go).
func TestWebRunStopsRetryingAFailingTool(t *testing.T) {
	h := newHarness(t, scriptedTurns(toolTurn("read", `{"path":"missing.txt"}`)),
		func(c *Config) { c.MaxTurns = 20; c.ToolFailureLimit = 2 })
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	s := h.start(sid, "读一下 missing.txt")
	defer s.close()

	end := s.wait(t, EvRunEnd)
	if end.EndReason != "stagnation" || !strings.Contains(end.Error, "stopped retrying a failing tool") {
		t.Fatalf("run_end = %+v", end)
	}
	if n := h.calls(); n != 4 {
		t.Errorf("model calls = %d, want 4: the notice after two failures, the end after four", n)
	}
}

// Off, nothing stops it: the web runtime sets no turn limit unless an operator
// does (effectiveMaxTurns), so a model retrying a broken tool runs until
// RunTimeout. That is the deployed behaviour this file's other test fixes.
func TestWebToolFailureLimitZeroLeavesTheRunAlone(t *testing.T) {
	h := newHarness(t, scriptedTurns(toolTurn("read", `{"path":"missing.txt"}`)))
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	s := h.start(sid, "读一下 missing.txt")
	defer s.close()

	deadline := time.Now().Add(20 * time.Second)
	for h.calls() < 12 {
		if time.Now().After(deadline) {
			t.Fatalf("only %d model calls in 20s", h.calls())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !h.session(sid).Active() {
		t.Fatal("the run ended by itself; without the stop-loss nothing should end it")
	}
	h.post("/api/sessions/"+sid+"/control", `{"action":"cancel"}`, http.StatusOK)
	if end := s.wait(t, EvRunEnd); end.EndReason == "stagnation" {
		t.Fatalf("run_end = %+v", end)
	}
}
