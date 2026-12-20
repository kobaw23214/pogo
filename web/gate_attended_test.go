package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
)

// A card in a conversation someone is in waits for them: no deadline, and no
// refusal however long they are away. It is answered when they come back.
func TestAnAttendedCardWaitsForItsPerson(t *testing.T) {
	h := NewHub()
	g := NewWebGate(h, NewPolicy(), 30*time.Millisecond)
	g.Attend(true)
	_, ch, cancel := h.Subscribe(0)
	defer cancel()

	decided := make(chan agent.GateDecision, 1)
	go func() {
		decided <- g.Review(context.Background(), agent.GateRequest{CallID: "c1", ToolName: "bash", Args: json.RawMessage(`{"command":"echo hi | tee /dev/null"}`)})
	}()
	req := waitEvent(t, ch, EvGateRequest)
	if req.Deadline != 0 {
		t.Errorf("an attended card carries a deadline: %d", req.Deadline)
	}
	select {
	case d := <-decided:
		t.Fatalf("the card was decided without its person: %+v", d)
	case <-time.After(10 * 30 * time.Millisecond):
	}
	if err := g.Decide(req.GateID, Verdict{Allow: true}); err != nil {
		t.Fatal(err)
	}
	if d := <-decided; !d.Allow {
		t.Errorf("decision = %+v, want the person's approval", d)
	}
}

// Through the web runtime: a conversation someone started waits at a card for
// longer than the gate timeout, the batch budget and the run's own time limit
// put together, and goes on when the card is answered.
func TestAnAttendedRunWaitsAtACardPastEveryLimit(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn("bash", `{"command":"echo approved | tee /dev/null"}`),
		textTurn("done"),
	), func(c *Config) {
		c.GateTimeout, c.RunTimeout, c.RunIdleTimeout = 50*time.Millisecond, 300*time.Millisecond, 10*time.Second
	})
	sid := h.createSession()
	s := h.start(sid, "run it")
	defer s.close()
	gate := s.wait(t, EvGateRequest)
	if gate.Deadline != 0 {
		t.Fatalf("the card carries a deadline: %d", gate.Deadline)
	}
	time.Sleep(600 * time.Millisecond)
	snap := h.session(sid).Hub().Snapshot()
	if !snap.Run.Active || len(snap.Live.PendingGates) != 1 {
		t.Fatalf("after twice the run's limit: active %v, pending %d; want the run still waiting at its card", snap.Run.Active, len(snap.Live.PendingGates))
	}
	h.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":true}`, gate.GateID), http.StatusOK)
	if resolved := s.wait(t, EvGateResolved); !resolved.Allow || resolved.By != "user" {
		t.Errorf("resolved = %+v, want the person's approval", resolved)
	}
	if end := s.wait(t, EvRunEnd); end.EndReason != "completed" || end.Error != "" {
		t.Errorf("run_end = %q %q, want completed", end.EndReason, end.Error)
	}
}

// The run's own time still counts: an attended run that works past its limit
// is stopped, as before.
func TestAnAttendedRunStillStopsAtItsTimeLimit(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn("bash", `{"command":"sleep 5"}`),
		textTurn("unreachable"),
	), func(c *Config) {
		c.GateTimeout, c.RunTimeout, c.RunIdleTimeout = 50*time.Millisecond, 300*time.Millisecond, 10*time.Second
	})
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	s := h.start(sid, "run it")
	defer s.close()
	if end := s.wait(t, EvRunEnd); end.AbortReason != abortTimeLimit {
		t.Errorf("run_end = %+v, want stopped at its time limit", end)
	}
}

// A restart while a card waits: the conversation is not quietly given a
// refusal. Its run info says it stopped at a step that was not confirmed, the
// step's result says it was not run, and the person can go on from there and
// is asked again.
func TestARestartWhileACardWaitsStopsAtThatStep(t *testing.T) {
	h := newHarness(t, scriptedTurns(toolTurn("bash", `{"command":"echo once | tee /dev/null"}`), textTurn("unreachable")))
	sid := h.createSession()
	s := h.start(sid, "run it")
	gate := s.wait(t, EvGateRequest)
	transcript := h.session(sid).store.Path()
	raw, err := os.ReadFile(transcript + ".waiting.json")
	if err != nil || !strings.Contains(string(raw), gate.CallID) {
		t.Fatalf("waiting file = %s, %v; want the waiting call %s", raw, err, gate.CallID)
	}
	// What a restart leaves on disk: the transcript and the waiting file as
	// they are while the card is open.
	restarted := t.TempDir()
	for _, name := range []string{transcript, transcript + ".waiting.json"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(restarted, filepath.Base(name)), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.close()

	h2 := newHarness(t, scriptedTurns(toolTurn("bash", `{"command":"echo again | tee /dev/null"}`), textTurn("done")),
		func(c *Config) { c.SessionDir = restarted })
	snap := h2.session(sid).Hub().Snapshot()
	if snap.Run.Active || snap.Run.EndReason != endUnconfirmed {
		t.Fatalf("after the restart, run = %+v; want stopped at the unconfirmed step", snap.Run)
	}
	// The turn that asked was never written (it waits for its results), so
	// nothing in the transcript claims the step ran or was refused.
	if _, recorded := snap.Results[gate.CallID]; recorded {
		t.Errorf("the step that was waiting has a result: %+v", snap.Results[gate.CallID])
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

// In a run nobody is in, a card still expires, and the run's end says how many
// steps were refused because nobody was there: its result is not "done".
func TestAnUnattendedRunSaysWhatNobodyConfirmed(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn("bash", `{"command":"echo nope | tee /dev/null"}`),
		textTurn("I could not run that"),
	), func(c *Config) { c.GateTimeout, c.Unattended = 50*time.Millisecond, true })
	sid := h.createSession()
	s := h.start(sid, "run it")
	defer s.close()
	if gate := s.wait(t, EvGateRequest); gate.Deadline == 0 {
		t.Error("a card in a run nobody is in has no deadline")
	}
	end := s.wait(t, EvRunEnd)
	if end.EndReason != "completed" || end.Unconfirmed != 1 {
		t.Fatalf("run_end = reason %q, unconfirmed %d; want completed with 1 step nobody confirmed", end.EndReason, end.Unconfirmed)
	}
	waitIdle(t, h, sid)
	if run := h.session(sid).Hub().Snapshot().Run; run.Unconfirmed != 1 {
		t.Errorf("snapshot run = %+v; want the count kept", run)
	}
	// The next run starts the count again.
	h2 := h.start(sid, "again")
	defer h2.close()
	if end := h2.wait(t, EvRunEnd); end.Unconfirmed != 0 {
		t.Errorf("the next run reports %d", end.Unconfirmed)
	}
}
