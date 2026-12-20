package web

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
)

// answerGate reviews req on a goroutine, answers its card with v, and returns
// the decision.
func answerGate(t *testing.T, g *WebGate, h *Hub, req agent.GateRequest, v Verdict) agent.GateDecision {
	t.Helper()
	done := make(chan agent.GateDecision, 1)
	go func() { done <- g.Review(context.Background(), req) }()
	if err := g.Decide(waitForGate(t, h), v); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-done:
		return d
	case <-time.After(5 * time.Second):
		t.Fatal("the card was not resolved")
		return agent.GateDecision{}
	}
}

// "Do not ask about this command again" on an answer that also rewrote the
// command remembers the command that was approved and run, not the one the
// model asked for: the reviewer changed it because they did not want that one.
// The page never sends both; agent_task_approve over MCP can.
func TestRememberOnAnEditedApprovalKeepsWhatWasApproved(t *testing.T) {
	asked, approved := bashReq("npm install left-pad", ""), bashReq("npm install", "")

	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	h := NewHub()
	g := NewWebGate(h, p, time.Minute)

	d := answerGate(t, g, h, asked, Verdict{Allow: true, Args: approved.Args, Remember: "command"})
	if !d.Allow || string(d.Args) != string(approved.Args) {
		t.Fatalf("decision = %+v", d)
	}
	if _, auto := p.Decide(asked); auto {
		t.Error("the command the model asked for now runs unasked; the reviewer replaced it")
	}
	if rule, auto := p.Decide(approved); !auto || rule != "session:command" {
		t.Errorf("the command that was approved is still asked about: rule=%q auto=%v", rule, auto)
	}
}

// What cannot be remembered is judged on the call as approved too: an edit
// that makes the command a dangerous one, or one that asks to leave the
// boundary, leaves nothing behind.
func TestRememberOnAnEditedApprovalIsRefusedForWhatCannotBeRemembered(t *testing.T) {
	for name, edited := range map[string]agent.GateRequest{
		"edited into a dangerous command": bashReq("rm -rf build", ""),
		"edited into an escalation": {CallID: "c", ToolName: "bash",
			Args: json.RawMessage(`{"command":"make dist","escalate":"needs the sibling project"}`)},
	} {
		t.Run(name, func(t *testing.T) {
			p := NewPolicy()
			p.sandboxActive = func() bool { return false }
			h := NewHub()
			g := NewWebGate(h, p, time.Minute)
			asked := bashReq("make dist", "")

			if d := answerGate(t, g, h, asked, Verdict{Allow: true, Args: edited.Args, Remember: "command"}); !d.Allow {
				t.Fatalf("decision = %+v", d)
			}
			for _, req := range []agent.GateRequest{asked, edited} {
				if rule, auto := p.Decide(req); auto {
					t.Errorf("%s runs unasked afterwards (rule %q)", req.Args, rule)
				}
			}
		})
	}
}
