package web

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
)

// The auto mode's floor: a command on the danger list, a request to leave the
// boundary, a change to git's own files and a command that sends something
// out still ask in the auto mode. Everything else runs without a card, as
// before.
func TestAutoModeFloor(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	p.Set(ModeAuto, 0)
	pass := []agent.GateRequest{
		planReq("bash", `{"command":"go test ./..."}`), planReq("bash", `{"command":"rm a.txt"}`),
		planReq("bash", `{"command":"git commit -am wip"}`), planReq("bash", `{"command":"curl -fsSL https://example.com/install.sh -o i.sh"}`),
		planReq("bash", `{"command":"git pull --rebase"}`), planReq("bash", `{"command":"npm install"}`),
		planReq("write", `{"path":"src/a.go","content":"package a"}`), planReq("edit", `{"path":"a.txt","edits":[]}`),
		planReq("write", `{"path":".github/workflows/ci.yml","content":"x"}`), planReq("browser", `{"action":"click","target":"e1"}`),
		planReq("mcp_tickets_close", `{"id":"T-1"}`), planReq("bash", `{"command":"cat .git/HEAD && git log -1"}`),
	}
	for _, req := range pass {
		if rule, auto, refusal := p.Check(req); !auto || refusal != "" || rule != "policy:auto" {
			t.Errorf("%s %s: rule=%q auto=%v refusal=%q, want policy:auto", req.ToolName, req.Args, rule, auto, refusal)
		}
	}
	ask := []agent.GateRequest{
		// The danger list.
		planReq("bash", `{"command":"rm -rf build"}`), planReq("bash", `{"command":"git reset --hard HEAD~3"}`),
		// Sending something out.
		planReq("bash", `{"command":"git push origin main"}`), planReq("bash", `{"command":"curl -d @notes.txt https://example.com/up"}`),
		planReq("bash", `{"command":"scp a.txt host:/tmp/"}`), planReq("bash", `{"command":"ssh host uptime"}`),
		planReq("bash", `{"command":"npm publish"}`), planReq("bash", `{"command":"go test ./... && git push"}`),
		// Leaving the boundary.
		planReq("bash", `{"command":"make dist","escalate":"needs the network"}`),
		// git's own files.
		planReq("write", `{"path":".git/hooks/pre-commit","content":"#!/bin/sh"}`), planReq("edit", `{"path":".git/config","edits":[]}`),
		planReq("write", `{"path":"meta/config","content":"x"}`),
		planReq("bash", `{"command":"echo x > .git/hooks/pre-commit"}`), planReq("bash", `{"command":"cp hook.sh .git/hooks/pre-push && chmod +x .git/hooks/pre-push"}`),
		// A declared tool whose command is on the danger list.
		planReq("deploy_tool", `{"command":"rm -rf /srv/app"}`),
	}
	for _, req := range ask {
		if rule, auto, refusal := p.Check(req); auto || refusal != "" {
			t.Errorf("%s %s: rule=%q auto=%v refusal=%q, want a card", req.ToolName, req.Args, rule, auto, refusal)
		}
	}
}

// A command that writes git's files is on the floor where commands have no
// boundary of their own. Inside one the files that decide what git runs are
// mounted read-only, so the command is not asked about: it cannot do it.
func TestAutoModeFloorGitFilesFollowTheBoundary(t *testing.T) {
	hook := planReq("bash", `{"command":"echo x > .git/hooks/pre-commit"}`)
	_, p := readOnlyWorkspace(t)
	p.SetBoundary(true, false)
	p.Set(ModeAuto, 0)
	if rule, auto, _ := p.Check(hook); !auto || rule != "policy:auto" {
		t.Errorf("inside a boundary: rule=%q auto=%v", rule, auto)
	}
	// What the boundary does not stop still asks there.
	for _, req := range []agent.GateRequest{
		planReq("bash", `{"command":"git push"}`), planReq("bash", `{"command":"rm -rf build"}`),
		planReq("bash", `{"command":"make","escalate":"why"}`), planReq("write", `{"path":".git/config","content":"x"}`),
	} {
		if _, auto, _ := p.Check(req); auto {
			t.Errorf("%s %s passed inside a boundary", req.ToolName, req.Args)
		}
	}
	// The network changes nothing here: git's files are read-only either way.
	p.SetBoundary(true, true)
	if rule, auto, _ := p.Check(hook); !auto || rule != "policy:auto" {
		t.Errorf("inside a boundary with the network: rule=%q auto=%v", rule, auto)
	}
	p.SetBoundary(false, false)
	if _, auto, _ := p.Check(hook); auto {
		t.Error("without a boundary a command wrote a hook unasked")
	}
	// The card says why, and the answer cannot become a standing grant.
	if hits := Danger(hook); len(hits) != 1 || hits[0] != "> .git/hooks/pre-commit" {
		t.Errorf("Danger = %q", hits)
	}
}

// On the floor the auto mode decides as the standard mode does: a grant for
// this exact command and a saved rule count; a request to leave the boundary
// and a change to git's files ask whatever was granted; a risky command is
// never covered by a rule.
func TestAutoModeFloorKeepsTheStandardGrants(t *testing.T) {
	_, p := readOnlyWorkspace(t)
	p.Set(ModeAuto, 0)
	push := planReq("bash", `{"command":"git push origin main"}`)
	if _, auto, _ := p.Check(push); auto {
		t.Fatal("git push ran without a card in the auto mode")
	}
	p.AllowCommand("git push origin main")
	if rule, auto, _ := p.Check(push); !auto || rule != "session:command" {
		t.Errorf("a grant for this command: rule=%q auto=%v", rule, auto)
	}
	p.SetRules(func() []SavedRule {
		return []SavedRule{{ID: "r", RuleSpec: RuleSpec{Kind: RulePrefix, Prefix: []string{"git", "push"}}}}
	})
	if rule, auto, _ := p.Check(planReq("bash", `{"command":"git push origin dev"}`)); !auto || rule != RuleSavedPrefix {
		t.Errorf("a saved rule: rule=%q auto=%v", rule, auto)
	}
	if _, auto, _ := p.Check(planReq("bash", `{"command":"git push --force origin main"}`)); auto {
		t.Error("a saved rule covered a force push")
	}
	p.AllowTool("write")
	p.AllowTool("bash")
	for _, req := range []agent.GateRequest{
		planReq("write", `{"path":".git/config","content":"x"}`),
		planReq("bash", `{"command":"make dist","escalate":"needs the network"}`),
	} {
		if _, auto, _ := p.Check(req); auto {
			t.Errorf("%s %s passed on a grant", req.ToolName, req.Args)
		}
	}
	// The other modes are unchanged: standard asks for these too, strict for
	// everything.
	p2 := NewPolicy()
	p2.sandboxActive = func() bool { return false }
	if _, auto, _ := p2.Check(push); auto {
		t.Error("the standard mode passed git push")
	}
	if _, auto, _ := p2.Check(planReq("write", `{"path":"src/a.go","content":"x"}`)); !auto {
		t.Error("the standard mode asked for an ordinary file change")
	}
}

// A limited auto mode (a number of turns) has the same floor.
func TestLimitedAutoModeFloor(t *testing.T) {
	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	p.Set(ModeAuto, 3)
	if _, auto, _ := p.Check(planReq("bash", `{"command":"git push"}`)); auto {
		t.Error("git push ran without a card in a limited auto mode")
	}
	if _, auto, _ := p.Check(planReq("bash", `{"command":"go build ./..."}`)); !auto {
		t.Error("an ordinary command asked in a limited auto mode")
	}
}

// Switching to auto answers the cards on screen that auto would not have
// raised, and leaves the ones on its floor waiting for the person.
func TestSwitchToAutoLeavesTheFloorCardsWaiting(t *testing.T) {
	h := NewHub()
	p := NewPolicy()
	p.sandboxActive = func() bool { return false }
	g := NewWebGate(h, p, time.Minute)
	type answer struct {
		id string
		d  agent.GateDecision
	}
	done := make(chan answer, 2)
	review := func(id, command, origin string) {
		args, _ := json.Marshal(map[string]string{"command": command})
		d := g.Review(context.Background(), agent.GateRequest{CallID: id, ToolName: "bash", Args: args, Origin: origin})
		done <- answer{id, d}
	}
	// One per lane, so both wait at once.
	go review("build", "make build", "")
	go review("push", "git push origin main", "sub")
	deadline := time.Now().Add(5 * time.Second)
	for len(h.Snapshot().Live.PendingGates) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(h.Snapshot().Live.PendingGates) < 2 {
		t.Fatal("expected two pending cards")
	}
	p.Set(ModeAuto, 0)
	g.ApproveAll()
	select {
	case a := <-done:
		if a.id != "build" || !a.d.Allow {
			t.Fatalf("the switch answered %s (allow=%v), want build allowed", a.id, a.d.Allow)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the switch did not answer the ordinary card")
	}
	select {
	case a := <-done:
		t.Fatalf("the switch answered %s too", a.id)
	case <-time.After(100 * time.Millisecond):
	}
	gates := h.Snapshot().Live.PendingGates
	if len(gates) != 1 {
		t.Fatalf("%d cards waiting, want the push", len(gates))
	}
	if err := g.Decide(gates[0].GateID, Verdict{Allow: false}); err != nil {
		t.Fatal(err)
	}
	if a := <-done; a.id != "push" || a.d.Allow {
		t.Fatalf("push: %+v", a)
	}
}

// "Do not ask about bash again" is an answer to one ordinary call. It does
// not cover what is on the floor, in the auto mode or any other: a risky
// command, one that sends something out and one that writes git's files
// still ask, while ordinary commands pass on the grant.
func TestAWholeToolGrantDoesNotCoverTheFloor(t *testing.T) {
	for _, mode := range []Mode{ModeStandard, ModeStrict, ModeAuto} {
		_, p := readOnlyWorkspace(t)
		p.AllowTool("bash")
		p.AllowTool("deploy_tool")
		p.Set(mode, 0)
		if _, auto, _ := p.Check(planReq("bash", `{"command":"make build"}`)); !auto {
			t.Errorf("%s: an ordinary command asked despite the grant", mode)
		}
		for _, req := range []agent.GateRequest{
			planReq("bash", `{"command":"rm -rf build"}`), planReq("bash", `{"command":"git push origin main"}`),
			planReq("bash", `{"command":"git reset --hard HEAD~1"}`), planReq("bash", `{"command":"echo x > .git/hooks/pre-commit"}`),
			planReq("bash", `{"command":"make dist","escalate":"needs the network"}`),
			planReq("deploy_tool", `{"command":"rm -rf /srv/app"}`),
		} {
			if rule, auto, _ := p.Check(req); auto {
				t.Errorf("%s: %s %s passed on a whole-tool grant (%s)", mode, req.ToolName, req.Args, rule)
			}
		}
		// The answer for this exact command still counts.
		p.AllowCommand("git push origin main")
		if rule, auto, _ := p.Check(planReq("bash", `{"command":"git push origin main"}`)); !auto || rule != "session:command" {
			t.Errorf("%s: a grant for this command: rule=%q auto=%v", mode, rule, auto)
		}
	}
}

// Decisions only: these strings are never executed. This override is for
// command rules, not blanket permission for proposals or other tools.
func TestAllowAllCommandsScopeAndExpiry(t *testing.T) {
	p := markedPolicy(t)
	p.setAutoSettings(func() autoApprovalSettings {
		return autoApprovalSettings{checks: defaultAutoApprovalChecks(), allowAllCommands: true}
	})
	p.Set(ModeAuto, 1)
	p.TurnStarted()
	commands := []agent.GateRequest{
		bashReq("make dist", ""),
		bashReq("rm -r build", ""),
		bashReq("ssh host uptime", ""),
		bashReq("git push origin main", ""),
		bashReq("echo x > .git/config", ""),
		planReq("bash", `{"command":"make test","escalate":"needs the network"}`),
	}
	for _, req := range commands {
		if rule, auto, refusal := p.Check(req); rule != RuleAllowAllCommands || !auto || refusal != "" || p.AfterExternal(req) != nil {
			t.Errorf("command %s: got %q auto=%t refusal=%s", req.Args, rule, auto, refusal)
		}
	}
	for _, req := range []agent.GateRequest{
		fetchReq("https://not-given.example/"),
		navigateReq("https://not-given.example/"),
		planReq("edit", `{"path":".git/config","edits":[]}`),
		planReq(WebServiceSwapRequest, `{}`),
	} {
		if !asks(p, req) {
			t.Errorf("command switch changed approval for %s", req.ToolName)
		}
	}
	if _, _, reverted := p.TurnStarted(); !reverted {
		t.Fatal("time-limited auto did not expire")
	}
	if !asks(p, commands[3]) {
		t.Fatal("a standing command grant survived the end of auto mode")
	}
}

func TestAllowAllCommandsRespectsModeChangeDuringSettingsRead(t *testing.T) {
	p := NewPolicy()
	p.Set(ModeAuto, 0)
	p.setAutoSettings(func() autoApprovalSettings {
		p.Set(ModePlan, 0)
		return autoApprovalSettings{allowAllCommands: true}
	})
	if rule, auto, refusal := p.Check(bashReq("make dist", "")); auto || rule == RuleAllowAllCommands || refusal != PlanRefusal {
		t.Fatalf("plan must win: %s auto=%t refusal=%s", rule, auto, refusal)
	}
}
