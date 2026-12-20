package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

func planReq(tool, args string) agent.GateRequest {
	return agent.GateRequest{CallID: "c", ToolName: tool, Args: json.RawMessage(args)}
}

// Plan mode looks and does not change: read-only tools and read-only commands
// pass, everything else is refused without a card, whatever was granted in
// another mode.
func TestPlanModeMatrix(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	p.Set(ModePlan, 0)
	pass := []agent.GateRequest{
		planReq("read", `{"path":"a.txt"}`), planReq("ls", `{"path":"."}`), planReq("grep", `{"pattern":"x"}`),
		planReq("find", `{"pattern":"*.go"}`), planReq("todo", `{"todos":[]}`), planReq(tools.RequestUserInputName, `{"questions":[]}`),
		planReq("subagent", `{"task":"read the README"}`), planReq(tools.WebServiceName, `{"action":"status","service_id":"s1"}`),
		planReq("bash", `{"command":"ls -la"}`), planReq("bash", `{"command":"git status"}`),
		planReq("bash", `{"command":"cat a.txt | head -5"}`),
	}
	for _, req := range pass {
		if rule, auto, refusal := p.Check(req); !auto || refusal != "" {
			t.Errorf("%s %s: rule=%q auto=%v refusal=%q, want a pass", req.ToolName, req.Args, rule, auto, refusal)
		}
	}
	refuse := []agent.GateRequest{
		planReq("write", `{"path":"a.txt","content":"x"}`), planReq("edit", `{"path":"a.txt","edits":[]}`),
		planReq("bash", `{"command":"touch c.txt"}`), planReq("bash", `{"command":"go test ./..."}`),
		planReq("bash", `{"command":"rm -rf x"}`), planReq("bash", `{"command":"cat a.txt > b.txt"}`),
		planReq(tools.WebServiceName, `{"action":"start"}`), planReq(tools.ShortcutDeleteName, `{"ids":["a"]}`),
		planReq("browser", `{"action":"click","target":"e1"}`), planReq("mcp_tickets_close", `{"id":"T-1"}`),
		planReq(tools.SkillSaveName, `{}`), planReq(tools.WorkItemName, `{}`),
	}
	for _, req := range refuse {
		if rule, auto, refusal := p.Check(req); auto || refusal != PlanRefusal {
			t.Errorf("%s %s: rule=%q auto=%v refusal=%q, want a refusal", req.ToolName, req.Args, rule, auto, refusal)
		}
	}
	// Grants and saved rules from other modes do not count.
	p.AllowTool("write")
	p.AllowCommand("touch c.txt")
	p.SetRules(func() []SavedRule {
		return []SavedRule{{ID: "r", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"go", "test"}}}}
	})
	for _, req := range []agent.GateRequest{planReq("write", `{"path":"a.txt","content":"x"}`), planReq("bash", `{"command":"touch c.txt"}`), planReq("bash", `{"command":"go test ./..."}`)} {
		if _, _, refusal := p.Check(req); refusal == "" {
			t.Errorf("%s %s passed plan mode on an earlier grant", req.ToolName, req.Args)
		}
	}
	// Decide reports a refusal as "not unreviewed", never as a pass.
	if _, auto := p.Decide(planReq("write", `{"path":"a.txt","content":"x"}`)); auto {
		t.Error("Decide passed a call plan mode refuses")
	}
}

// A declared read-only tool passes plan mode only under the sandbox, as it
// skips review elsewhere.
func TestPlanModeDeclaredReadOnlyTools(t *testing.T) {
	for _, active := range []bool{true, false} {
		p := NewPolicy()
		p.sandboxActive = func() bool { return active }
		p.MarkReadOnly("mal_lookup")
		p.Set(ModePlan, 0)
		_, auto, refusal := p.Check(planReq("mal_lookup", `{}`))
		if auto != active || (refusal == "") != active {
			t.Errorf("sandbox active=%v: auto=%v refusal=%q", active, auto, refusal)
		}
	}
}

// The plan submission carries its own confirmation: it passes the gate in
// every mode, plan mode included.
func TestSelfConfirmingToolsPassEveryMode(t *testing.T) {
	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	p.MarkSelfConfirming("submit_plan")
	for _, mode := range []Mode{ModeStandard, ModeStrict, ModeAuto, ModePlan} {
		p.Set(mode, 0)
		if rule, auto, refusal := p.Check(planReq("submit_plan", `{"plan":"x"}`)); !auto || refusal != "" || (mode != ModeAuto && rule != "self:submit_plan") {
			t.Errorf("%s: rule=%q auto=%v refusal=%q", mode, rule, auto, refusal)
		}
	}
	if _, auto := p.Decide(planReq("other_tool", `{}`)); auto {
		t.Error("marking one tool passed another")
	}
}

// Entering plan remembers where from; leaving goes back there, or to the mode
// chosen.
func TestPlanModeEnterAndLeave(t *testing.T) {
	p := NewPolicy()
	if state := p.Set(ModePlan, 0); state.Mode != "plan" || state.PlanReturn != "standard" {
		t.Fatalf("enter from standard: %+v", state)
	}
	if state := p.LeavePlan(""); state.Mode != "standard" || state.PlanReturn != "" {
		t.Fatalf("leave: %+v", state)
	}
	p.Set(ModeAuto, 0)
	if state := p.Set(ModePlan, 0); state.PlanReturn != "auto" || state.RemainingTurns != 0 {
		t.Fatalf("enter from auto: %+v", state)
	}
	if state := p.LeavePlan(""); state.Mode != "auto" {
		t.Fatalf("leave to the previous mode: %+v", state)
	}
	p.Set(ModePlan, 0)
	if state := p.LeavePlan(ModeStrict); state.Mode != "strict" {
		t.Fatalf("leave to a chosen mode: %+v", state)
	}
	if state := p.LeavePlan(ModeAuto); state.Mode != "strict" {
		t.Fatalf("leaving outside plan mode changed the mode: %+v", state)
	}
	if mode, ok := ParseMode("plan"); !ok || mode != ModePlan {
		t.Fatal("plan is not a mode on the wire")
	}
}

// Through the gate: a refused call leaves gate_refused on the timeline and no
// card; a subagent's call is refused the same way.
func TestGateRefusesInPlanModeWithoutACard(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	p.Set(ModePlan, 0)
	h := NewHub()
	g := NewWebGate(h, p, time.Minute)
	_, events, cancel := h.Subscribe(0)
	defer cancel()
	for _, origin := range []string{"", "sub-1"} {
		req := planReq("write", `{"path":"a.txt","content":"x"}`)
		req.Origin = origin
		d := g.Review(context.Background(), req)
		if d.Allow || d.Reason != PlanRefusal {
			t.Fatalf("origin %q: %+v", origin, d)
		}
		select {
		case e := <-events:
			if e.Type != EvGateRefused || e.Rule != RulePlanRefused || e.Reason != PlanRefusal || e.Origin != origin {
				t.Fatalf("event = %+v", e)
			}
		case <-time.After(time.Second):
			t.Fatal("no gate_refused event")
		}
	}
	if pending := h.Snapshot().Live.PendingGates; len(pending) != 0 {
		t.Fatalf("plan mode raised cards: %+v", pending)
	}
	if d := g.Review(context.Background(), planReq("bash", `{"command":"git log --oneline -3"}`)); !d.Allow {
		t.Fatalf("a read-only command was refused: %+v", d)
	}
}

// Switching a conversation to plan mode refuses the cards already waiting;
// leaving goes back; the choice is not the Agent's default for new
// conversations, and the draft endpoint does not accept it.
func TestConversationPlanMode(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	a := createStudioAgent(t, h, "Planner", "", "ready")
	sid := startStudioConversation(t, h, a.ID)
	s := h.session(sid)

	done := make(chan agent.GateDecision, 1)
	go func() { done <- s.Gate().Review(context.Background(), planReq("bash", `{"command":"touch c.txt"}`)) }()
	waitForGate(t, s.Hub())
	choosePolicy(t, h, sid, "plan")
	select {
	case d := <-done:
		if d.Allow || d.Reason != PlanRefusal {
			t.Fatalf("waiting card: %+v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting card was not answered when plan mode began")
	}
	if got := h.mgr.agentApprovalOf(s.owner, a.ID).Default; got == "plan" {
		t.Fatal("plan mode became the Agent's default")
	}
	if state := s.LeavePlan(""); state.Mode != "standard" {
		t.Fatalf("leave: %+v", state)
	}
	resp := h.do(http.MethodPut, "/api/apps/"+a.ID+"/assistant/approval-mode", `{"mode":"plan"}`)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("draft default accepted plan: %d %s", resp.StatusCode, raw)
	}
}

// Every built-in the catalog calls read-only passes plan mode: the list in
// planReads names its tools one by one, and this is the test that notices a
// new one.
func TestPlanModeCoversEveryReadOnlyBuiltin(t *testing.T) {
	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	p.Set(ModePlan, 0)
	for _, info := range tools.BuiltinRuntimeCatalog() {
		if !info.ReadOnly {
			continue
		}
		if _, _, refusal := p.Check(agent.GateRequest{ToolName: info.Name, Args: json.RawMessage(`{}`)}); refusal != "" {
			t.Errorf("read-only built-in %q is refused in plan mode; add it to planReads", info.Name)
		}
	}
}

// Fetching a public page reads, and so does a search: each passes the default
// and plan modes and asks only when every step is reviewed.
func TestWebFetchPolicy(t *testing.T) {
	for _, req := range []agent.GateRequest{
		planReq(tools.WebFetchName, `{"url":"https://example.com/"}`),
		planReq(tools.WebSearchName, `{"query":"acme release notes"}`),
	} {
		for mode, wantAuto := range map[Mode]bool{ModeStandard: true, ModePlan: true, ModeAuto: true, ModeStrict: false} {
			p := NewPolicy()
			p.sandboxActive = func() bool { return false }
			p.Set(mode, 0)
			if _, auto, refusal := p.Check(req); auto != wantAuto || refusal != "" {
				t.Errorf("%s %s: auto=%v refusal=%q", req.ToolName, mode, auto, refusal)
			}
		}
	}
}

// A group's Agents read the group they are in with the room tool, which only
// reads. It is let through outside plan mode by a grant made when the
// conversation is built, and plan mode sets grants aside — so it has to be in
// plan mode's own list, or an Agent asked to plan in a group cannot look at
// what the group said.
func TestPlanModeLetsAGroupsAgentReadTheGroup(t *testing.T) {
	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	p.AllowTool(tools.RoomToolName)
	p.Set(ModeStrict, 0)
	p.Set(ModePlan, 0)
	for _, args := range []string{`{"action":"info"}`, `{"action":"history","limit":30}`} {
		if rule, auto, refusal := p.Check(planReq(tools.RoomToolName, args)); !auto || refusal != "" {
			t.Errorf("room %s: rule=%q auto=%v refusal=%q, want a pass", args, rule, auto, refusal)
		}
	}
	// The other grant a group's conversation is built with hands work on, and
	// stays refused.
	p.AllowTool(tools.WorkItemName)
	if _, _, refusal := p.Check(planReq(tools.WorkItemName, `{}`)); refusal == "" {
		t.Error("work_item passed plan mode on its grant")
	}
}

// "Run three more rounds without asking" is not a standing choice: it lapses
// to the default mode by itself, and its count is not kept through plan mode.
// Leaving plan mode must not hand it back as an auto mode with no limit.
func TestLeavingPlanModeDoesNotTurnALimitedAutoIntoAnUnlimitedOne(t *testing.T) {
	p := NewPolicy()
	p.Set(ModeAuto, 3)
	if state := p.Set(ModePlan, 0); state.PlanReturn != string(ModeStandard) {
		t.Fatalf("plan entered from a turn-limited auto returns to %q, want standard", state.PlanReturn)
	}
	if got := p.PlanReturnMode(""); got != ModeStandard {
		t.Fatalf("PlanReturnMode = %q, want standard", got)
	}
	if state := p.LeavePlan(""); state.Mode != string(ModeStandard) || state.RemainingTurns != 0 {
		t.Fatalf("leave: %+v", state)
	}
	// An auto mode with no limit is a standing choice and is returned to.
	p.Set(ModeAuto, 0)
	p.Set(ModePlan, 0)
	if state := p.LeavePlan(""); state.Mode != string(ModeAuto) {
		t.Fatalf("leave from a standing auto: %+v", state)
	}
}
