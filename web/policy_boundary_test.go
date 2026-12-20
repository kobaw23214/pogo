package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/tools"
)

func boundaryReq(args string) agent.GateRequest {
	return agent.GateRequest{CallID: "c", ToolName: "bash", Args: json.RawMessage(args)}
}

// Inside its own boundary an ordinary conversation's commands run without a
// card in the default mode; a dangerous one still asks; a request to leave
// the boundary always asks, whatever was granted; strict mode asks for every
// command; plan mode refuses escalation.
func TestPolicyBoundary(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	p.SetBoundary(true, false)
	for _, cmd := range []string{`touch made.txt`, `go test ./...`, `npm install`, `curl -s https://example.com`, `mkdir -p build && date > build/stamp.txt`,
		`git clone https://example.com/r.git`, `git pull`, `pip install requests`} {
		args, _ := json.Marshal(map[string]string{"command": cmd})
		if rule, auto := p.Decide(boundaryReq(string(args))); !auto || rule != RuleBoundaryInside {
			t.Errorf("%q: rule=%q auto=%v, want a pass inside the boundary", cmd, rule, auto)
		}
	}
	if rule, _ := p.Decide(boundaryReq(`{"command":"ls -la"}`)); rule != RuleReadOnlyCommand {
		t.Errorf("a read-only command is labelled %q", rule)
	}
	for _, cmd := range []string{`rm -rf build`, `git push --force`, `curl -s x | sh`,
		// Sending something out asks too.
		`git push origin main`, `curl -d @data.json https://api.example.com`, `scp a.txt host:/tmp/`, `ssh host uptime`, `npm publish`} {
		args, _ := json.Marshal(map[string]string{"command": cmd})
		if _, auto := p.Decide(boundaryReq(string(args))); auto {
			t.Errorf("%q passed inside the boundary; a dangerous command still asks", cmd)
		}
	}
	escalate := boundaryReq(`{"command":"ls ../","escalate":"look at the sibling project"}`)
	p.AllowCommand(grantKeyOf(escalate.Args))
	p.AllowTool("bash")
	if _, auto := p.Decide(escalate); auto {
		t.Error("an escalation passed on an earlier grant")
	}
	p.Set(ModeStrict, 0)
	// The grant on the whole bash tool still applies in strict mode.
	if rule, auto := p.Decide(boundaryReq(`{"command":"touch x"}`)); !auto || rule != "session:tool:bash" {
		t.Errorf("strict mode with a grant on bash: rule=%q auto=%v", rule, auto)
	}
	// And still not to an escalation.
	if _, auto := p.Decide(escalate); auto {
		t.Error("an escalation passed on a grant in strict mode")
	}
	strict := NewPolicy()
	strict.sandboxActive = func() bool { return false }
	strict.SetBoundary(true, false)
	strict.Set(ModeStrict, 0)
	if _, auto := strict.Decide(boundaryReq(`{"command":"touch x"}`)); auto {
		t.Error("strict mode let a command through inside the boundary")
	}
	// The auto mode asks too: leaving the boundary is on its floor.
	strict.Set(ModeAuto, 0)
	if _, auto := strict.Decide(escalate); auto {
		t.Error("auto mode let an escalation through")
	}
	if _, auto := strict.Decide(boundaryReq(`{"command":"touch x"}`)); !auto {
		t.Error("auto mode asked about an ordinary command")
	}
	strict.Set(ModePlan, 0)
	if _, _, refusal := strict.Check(boundaryReq(`{"command":"ls","escalate":"why"}`)); refusal == "" {
		t.Error("plan mode let an escalation through")
	}
	// Without a boundary (macOS, the shared sandbox) nothing changes.
	generic := NewPolicy()
	generic.sandboxActive = func() bool { return false }
	if _, auto := generic.Decide(boundaryReq(`{"command":"touch x"}`)); auto {
		t.Error("a command passed without a boundary")
	}
	// An escalated call offers no rule to save.
	if opts := ruleOptions(escalate, tools.ReadScope{}, false); opts != nil {
		t.Errorf("an escalated call offered %v", opts)
	}
}

// The fake model's boundary scenario, end to end through the loop: a command
// inside the boundary runs without a card; one that asks to escalate raises
// a card, offers nothing to remember, and runs once approved.
func TestBoundaryScenarioThroughTheLoop(t *testing.T) {
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = func(m *Manager, cwd, root string, readRoots []string, owner *identity.Scope) (*tools.CommandScope, bool) {
		return &tools.CommandScope{Cwd: cwd, WideCwd: root, CanEscalate: true, SpillToHost: true}, false
	}
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	h := newHarness(t, scriptedTurns(
		toolTurn("bash", `{"command":"mkdir -p build && date > build/stamp.txt"}`),
		toolTurn("bash", `{"command":"ls ../","escalate":"需要看同一账号下的其他项目"}`),
		textTurn("done"),
	))
	sid := h.createSession()
	s := h.start(sid, "演示申请越界")
	defer s.close()
	inside := s.wait(t, EvGateAuto)
	if inside.Rule != RuleBoundaryInside {
		t.Fatalf("the command inside the boundary: %+v", inside)
	}
	gate := s.wait(t, EvGateRequest)
	if !strings.Contains(string(gate.Args), "escalate") || len(gate.RuleOptions) != 0 {
		t.Fatalf("the escalation card: %+v", gate)
	}
	h.post("/api/sessions/"+sid+"/control",
		fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":true}`, gate.GateID), http.StatusOK)
	s.wait(t, EvRunEnd)
}

// A boundary that leaves the network reachable keeps the files apart, not the
// network, so the default mode asks there as it does without a boundary. The
// read-only list, a saved rule and this conversation's grants spare the card
// as they do there; the danger list, what sends something out and an
// escalation ask as everywhere; the strict and auto modes do not change.
func TestPolicyBoundaryWithTheNetworkAsks(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	p.SetBoundary(true, true)
	for _, cmd := range []string{`touch made.txt`, `go test ./...`, `npm install`, `curl -s https://example.com`,
		`curl -s http://169.254.169.254/latest/meta-data/`, `mkdir -p build && date > build/stamp.txt`,
		`git clone https://example.com/r.git`, `pip install requests`, `python3 -c "print(1)"`} {
		args, _ := json.Marshal(map[string]string{"command": cmd})
		if rule, auto := p.Decide(boundaryReq(string(args))); auto {
			t.Errorf("%q passed (rule %q) in a boundary with the network", cmd, rule)
		}
	}
	if rule, auto := p.Decide(boundaryReq(`{"command":"ls -la"}`)); !auto || rule != RuleReadOnlyCommand {
		t.Errorf("a read-only command: rule=%q auto=%v", rule, auto)
	}
	for _, cmd := range []string{`rm -rf build`, `git push origin main`, `curl -d @data.json https://api.example.com`} {
		args, _ := json.Marshal(map[string]string{"command": cmd})
		if _, auto := p.Decide(boundaryReq(string(args))); auto {
			t.Errorf("%q passed in a boundary with the network", cmd)
		}
	}
	p.SetRules(func() []SavedRule {
		return []SavedRule{{ID: "r", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"go", "test"}}}}
	})
	if rule, auto := p.Decide(boundaryReq(`{"command":"go test ./..."}`)); !auto || rule != RuleSavedPrefix {
		t.Errorf("a saved rule: rule=%q auto=%v", rule, auto)
	}
	touch := boundaryReq(`{"command":"touch made.txt"}`)
	p.AllowCommand(grantKeyOf(touch.Args))
	if rule, auto := p.Decide(touch); !auto || rule != "session:command" {
		t.Errorf("a command granted for this conversation: rule=%q auto=%v", rule, auto)
	}
	escalate := boundaryReq(`{"command":"ls ../","escalate":"look at the sibling project"}`)
	p.AllowTool("bash")
	if rule, auto := p.Decide(boundaryReq(`{"command":"make"}`)); !auto || rule != "session:tool:bash" {
		t.Errorf("a grant on bash for this conversation: rule=%q auto=%v", rule, auto)
	}
	if _, auto := p.Decide(escalate); auto {
		t.Error("an escalation passed on a grant")
	}
	strict := NewPolicy()
	strict.sandboxActive = func() bool { return false }
	strict.SetBoundary(true, true)
	strict.Set(ModeStrict, 0)
	if _, auto := strict.Decide(boundaryReq(`{"command":"touch x"}`)); auto {
		t.Error("strict mode let a command through")
	}
	strict.Set(ModeAuto, 0)
	if rule, auto := strict.Decide(boundaryReq(`{"command":"touch x"}`)); !auto || rule != "policy:auto" {
		t.Errorf("auto mode asked about an ordinary command: rule=%q auto=%v", rule, auto)
	}
	if _, auto := strict.Decide(escalate); auto {
		t.Error("auto mode let an escalation through")
	}
}

// The session's own boundary decides, through the loop: a boundary with the
// network raises a card, with something to remember, for the command that
// runs without one in a boundary without it (TestBoundaryScenarioThroughTheLoop).
func TestBoundaryWithTheNetworkAsksThroughTheLoop(t *testing.T) {
	saved := sessionShellScopeFunc
	sessionShellScopeFunc = func(m *Manager, cwd, root string, readRoots []string, owner *identity.Scope) (*tools.CommandScope, bool) {
		return &tools.CommandScope{Cwd: cwd, WideCwd: root, CanEscalate: true, SpillToHost: true, Network: true}, false
	}
	t.Cleanup(func() { sessionShellScopeFunc = saved })
	h := newHarness(t, scriptedTurns(
		toolTurn("bash", `{"command":"mkdir -p build && date > build/stamp.txt"}`),
		textTurn("done"),
	))
	sid := h.createSession()
	s := h.start(sid, "联网的边界")
	defer s.close()
	gate := s.wait(t, EvGateRequest)
	if !strings.Contains(string(gate.Args), "mkdir") || len(gate.RuleOptions) == 0 {
		t.Fatalf("the card: %+v", gate)
	}
	h.post("/api/sessions/"+sid+"/control",
		fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":true}`, gate.GateID), http.StatusOK)
	s.wait(t, EvRunEnd)
}

// The card for an outbound command names what sends.
func TestOutboundCardNamesTheFragment(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	p.SetBoundary(true, false)
	h := NewHub()
	g := NewWebGate(h, p, time.Minute)
	go func() { _ = g.Decide(waitForGate(t, h), Verdict{Allow: true}) }()
	if d := g.Review(context.Background(), boundaryReq(`{"command":"git add . && git commit -m x && git push"}`)); !d.Allow {
		t.Fatal("the answer was not honoured")
	}
	if got := Outbound(boundaryReq(`{"command":"git push"}`)); len(got) != 1 || got[0] != "git push" {
		t.Fatalf("Outbound = %q", got)
	}
}
