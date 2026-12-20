package web

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// A proposal asks whether a new version of a standing service is put into use.
// The gate shows no card for it, because the host asks on one of its own. These
// tests hold both halves: no call but a proposal goes through for that reason,
// nothing that refuses a call is passed over for it, the host's own card is
// shown once whatever the mode, and where nobody would answer it nothing comes
// of the proposal at all.

const (
	proposalArgs = `{"action":"propose","operation_id":"op1","project_root":"api","message":"two decimals"}`
	swapCard     = `{"service_id":"wu_layer","name":"api","service_version":9,"message":"two decimals"}`
)

// approvalSettings are the ways a conversation can be set up to be asked less,
// from the strictest to the widest. plan is the mode that changes nothing.
var approvalSettings = []struct {
	name  string
	mode  Mode
	set   func(*Policy)
	asks  bool // a call that changes something gets an ordinary card
	plan  bool
	grant bool // "do not ask about web_service again" was given
}{
	{name: "strict", mode: ModeStrict, asks: true},
	{name: "standard", mode: ModeStandard, asks: true},
	{name: "auto", mode: ModeAuto},
	{name: "auto for three turns", mode: ModeAuto, set: func(p *Policy) { p.Set(ModeAuto, 3) }},
	{name: "auto without its checks", mode: ModeAuto, set: func(p *Policy) { p.SetAutoChecks(noAutoChecks) }},
	{name: "strict, the tool granted", mode: ModeStrict, set: grantWebService, grant: true},
	{name: "standard, the tool granted", mode: ModeStandard, set: grantWebService, grant: true},
	{name: "auto, everything granted", mode: ModeAuto, set: func(p *Policy) { grantWebService(p); grantSwaps(p); p.SetAutoChecks(noAutoChecks) }, grant: true},
	{name: "standard, the card granted", mode: ModeStandard, set: grantSwaps, asks: true},
	{name: "strict, the card granted", mode: ModeStrict, set: grantSwaps, asks: true},
	{name: "plan", mode: ModePlan, plan: true},
	{name: "plan, everything granted", mode: ModePlan, set: func(p *Policy) { grantWebService(p); grantSwaps(p) }, plan: true},
}

func noAutoChecks() []AutoApprovalCheck {
	checks := defaultAutoApprovalChecks()
	for i := range checks {
		checks[i].Enabled = false
	}
	return checks
}

func grantWebService(p *Policy) {
	p.AllowTool(tools.WebServiceName)
	p.AllowCommand("propose")
}

// grantSwaps is every grant an answer on the card itself could leave behind.
func grantSwaps(p *Policy) {
	p.AllowTool(WebServiceSwapRequest)
	p.AllowToolCommand(WebServiceSwapRequest, "propose")
	p.MarkReadOnly(WebServiceSwapRequest)
	p.MarkSelfConfirming(tools.SubmitPlanName)
	p.sandboxActive = func() bool { return true }
}

// What the gate does with every call the tool takes, in every setting. Only a
// proposal changed: it goes through where it used to be asked about, and where
// calls are refused it still is.
func TestOnlyAProposalPassesTheGateForItsOwnCard(t *testing.T) {
	const reads, changes, proposes, opens = "reads", "changes", "proposes", "opens"
	calls := []struct{ kind, tool, origin, args string }{
		{reads, tools.WebServiceName, "", `{"action":"list"}`},
		{reads, tools.WebServiceName, "", `{"action":"status","service_id":"ws_a"}`},
		{reads, tools.WebServiceName, "", `{"action":"logs","service_id":"ws_a"}`},
		{reads, tools.WebServiceName, "", `{"action":"builds","service_id":"wu_a"}`},
		{changes, tools.WebServiceName, "", `{"action":"start","operation_id":"op1","name":"a","project_root":"a","profile":"python-web","start_argv":["python3","a.py"]}`},
		{changes, tools.WebServiceName, "", `{"action":"open","operation_id":"op1","service_id":"ws_a"}`},
		// The address of a standing service: whoever has it can open the service
		// until its next generation, which may be long.
		{opens, tools.WebServiceName, "", `{"action":"open","operation_id":"op1","service_id":"wu_a"}`},
		{opens, tools.WebServiceName, "", `{"action":"open","operation_id":"op2","service_id":"wu_b"}`},
		{changes, tools.WebServiceName, "", `{"action":"stop","operation_id":"op1","service_id":"ws_a"}`},
		{changes, tools.WebServiceName, "", `{"action":"restart","operation_id":"op1","service_id":"ws_a"}`},
		{changes, tools.WebServiceName, "", `{"action":"renew","operation_id":"op1","service_id":"ws_a","lease_seconds":60}`},
		{changes, tools.WebServiceName, "", `{"action":"rename","operation_id":"op1","service_id":"ws_a","display_name":"b"}`},
		{changes, tools.WebServiceName, "", `{"action":"checkout","operation_id":"op1","service_id":"wu_a"}`},
		{changes, tools.WebServiceName, "", `{"action":"build","operation_id":"op1","project_root":"propose"}`},
		{changes, tools.WebServiceName, "", `{"action":"test","operation_id":"op1","project_root":"api"}`},
		{changes, tools.WebServiceName, "", `{"action":"cancel_build","build_id":"bld_00000000000000000000000000000001"}`},
		{proposes, tools.WebServiceName, "", proposalArgs},
		// What the tool would not take for a proposal is none.
		{changes, tools.WebServiceName, "", `{"action":"propose"}`},
		{changes, tools.WebServiceName, "", `{"action":"propose","operation_id":"op1","project_root":"../x","message":"m"}`},
		{changes, tools.WebServiceName, "", `{"action":"propose","operation_id":"op1","project_root":"api","message":"m","owner":"other"}`},
		{changes, tools.WebServiceName, "", `{"action":"propose","action":"stop","operation_id":"op1","service_id":"ws_a"}`},
		{changes, tools.WebServiceName, "", `nonsense`},
		// A delegated task proposes nothing on its own.
		{changes, tools.WebServiceName, "sub-1", proposalArgs},
		// The word is no password for another tool.
		{changes, "bash", "", `{"action":"propose","operation_id":"op1","project_root":"api","message":"m","command":"make deploy"}`},
		{changes, "mcp__deploy__run", "", proposalArgs},
		{changes, "web_service_proposals", "", proposalArgs},
	}
	for _, setting := range approvalSettings {
		p := NewPolicy()
		p.sandboxActive = func() bool { return false }
		p.Set(setting.mode, 0)
		if setting.set != nil {
			setting.set(p)
		}
		for _, call := range calls {
			want := "passes"
			switch {
			case call.kind == reads:
			case setting.plan:
				want = "is refused"
			case call.kind == proposes:
			case call.kind == opens && setting.mode != ModeAuto:
				// A grant for the whole tool does not hand out an address.
				want = "is asked about"
			case setting.asks, setting.mode != ModeAuto && !(setting.grant && call.tool == tools.WebServiceName):
				want = "is asked about"
			}
			_, auto, refusal := p.Check(agent.GateRequest{ToolName: call.tool, Origin: call.origin, Args: json.RawMessage(call.args)})
			got := "is asked about"
			if refusal != "" {
				got = "is refused"
			} else if auto {
				got = "passes"
			}
			if got != want {
				t.Errorf("%s: %s %s %s, want: %s", setting.name, call.tool, call.args, got, want)
			}
			if refusal != "" && refusal != PlanRefusal {
				t.Errorf("%s: %s: %s", setting.name, call.args, refusal)
			}
		}
	}
}

// What is answered on the card for a standing service's address is that one
// call: it leaves no grant behind, for the tool or for itself.
func TestTheCardForAnAddressLeavesNoGrant(t *testing.T) {
	hub, policy := NewHub(), NewPolicy()
	policy.Set(ModeStandard, 0)
	gate := NewWebGate(hub, policy, time.Minute)
	gate.Attend(true)
	open := agent.GateRequest{ToolName: tools.WebServiceName, Args: json.RawMessage(`{"action":"open","operation_id":"op1","service_id":"wu_a"}`)}
	done := make(chan agent.GateDecision, 1)
	go func() { done <- gate.Review(context.Background(), open) }()
	first := waitForGate(t, hub)
	if err := gate.Decide(first, Verdict{Allow: true, Remember: "tool"}); err != nil {
		t.Fatal(err)
	}
	if d := <-done; !d.Allow {
		t.Fatalf("the answer was lost: %+v", d)
	}
	for _, args := range []string{`{"action":"open","operation_id":"op2","service_id":"wu_a"}`, `{"action":"stop","operation_id":"op3","service_id":"ws_a"}`} {
		if _, auto, _ := policy.Check(agent.GateRequest{ToolName: tools.WebServiceName, Args: json.RawMessage(args)}); auto {
			t.Errorf("%s passes after the card for an address", args)
		}
	}
}

// The host's own card is asked in every mode and whatever was granted: nothing
// answers it for the person. Plan mode, which changes nothing, refuses it.
func TestTheSwapCardIsAskedInEveryMode(t *testing.T) {
	for _, setting := range approvalSettings {
		p := NewPolicy()
		p.Set(setting.mode, 0)
		if setting.set != nil {
			setting.set(p)
		}
		for _, args := range []string{swapCard, `{}`, `nonsense`, `{"command":"propose"}`} {
			_, auto, refusal := p.Check(agent.GateRequest{ToolName: WebServiceSwapRequest, Args: json.RawMessage(args)})
			if auto || (refusal != "") != setting.plan {
				t.Errorf("%s: %s: passes %v, refused %q", setting.name, args, auto, refusal)
			}
		}
	}
}

// A card that is up stays up until its person answers it: a switch to a wider
// mode is no answer, and neither is a grant left by an earlier one. Plan mode
// takes it down, and nothing is put into use.
func TestNothingButAnAnswerSettlesTheSwapCard(t *testing.T) {
	for _, setting := range approvalSettings {
		if setting.plan {
			continue
		}
		t.Run(setting.name, func(t *testing.T) {
			hub, policy := NewHub(), NewPolicy()
			policy.Set(setting.mode, 0)
			if setting.set != nil {
				setting.set(policy)
			}
			gate := NewWebGate(hub, policy, time.Minute)
			gate.Attend(true)
			review := func() chan agent.GateDecision {
				done := make(chan agent.GateDecision, 1)
				go func() {
					done <- gate.Review(context.Background(), agent.GateRequest{ToolName: WebServiceSwapRequest, Args: json.RawMessage(swapCard)})
				}()
				return done
			}
			waiting := func(done chan agent.GateDecision, why string) {
				t.Helper()
				select {
				case d := <-done:
					t.Fatalf("%s answered the card: %+v", why, d)
				case <-time.After(30 * time.Millisecond):
				}
			}
			// Every way of being asked less, while the card is up.
			done := review()
			first := waitForGate(t, hub)
			policy.Set(ModeAuto, 0)
			gate.ApproveAll()
			waiting(done, "the switch to auto")
			policy.SetAutoChecks(noAutoChecks)
			grantSwaps(policy)
			grantWebService(policy)
			gate.ApproveAll()
			waiting(done, "a grant")
			if gates := hub.Snapshot().Live.PendingGates; len(gates) != 1 || gates[0].GateID != first || gates[0].Deadline != 0 {
				t.Fatalf("the cards that are up: %+v", gates)
			}
			// Its answer may ask not to be asked again. It is.
			if err := gate.Decide(first, Verdict{Allow: true, Remember: "tool"}); err != nil {
				t.Fatal(err)
			}
			if d := <-done; !d.Allow {
				t.Fatalf("the answer was lost: %+v", d)
			}
			done = review()
			second := waitForNextGate(t, hub, first)
			if err := gate.Decide(second, Verdict{Reason: "not yet"}); err != nil {
				t.Fatal(err)
			}
			if d := <-done; d.Allow || d.Reason != "not yet" {
				t.Fatalf("a refusal: %+v", d)
			}
			done = review()
			waitForNextGate(t, hub, second)
			policy.Set(ModePlan, 0)
			gate.RefuseAll(PlanRefusal)
			if d := <-done; d.Allow {
				t.Fatalf("plan mode let it through: %+v", d)
			}
		})
	}
}
