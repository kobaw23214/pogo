package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

func commandRulesURL(aid string) string {
	return "/api/apps/" + aid + "/assistant/approval-rules"
}

func putAllowAllCommands(t *testing.T, h *muHarness, token, aid string, enabled bool) {
	t.Helper()
	url := commandRulesURL(aid) + "/allow-all-commands"
	raw := h.expect(token, http.MethodPut, url, studioBody(map[string]bool{"enabled": enabled}), http.StatusOK)
	var response map[string]any
	if err := json.Unmarshal(raw, &response); err != nil || len(response) != 1 || response["enabled"] != enabled {
		t.Fatalf("PUT allow-all-commands returned %s, want enabled=%t", raw, enabled)
	}
}

func checkListedCommandSwitch(t *testing.T, h *muHarness, token, aid string, want bool) {
	t.Helper()
	raw := h.expect(token, http.MethodGet, commandRulesURL(aid), "", http.StatusOK)
	var listed struct {
		Enabled *bool `json:"allow_all_commands"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil || listed.Enabled == nil || *listed.Enabled != want {
		t.Fatalf("GET approval-rules must include allow_all_commands=%t", want)
	}
}

func TestAllowAllCommandsAPI(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")))
	aid, other := h.shellAgent("Builder"), h.shellAgent("Assistant")
	checkListedCommandSwitch(t, h, aliceToken, aid, false)
	// A saved preset override must survive changes to the master switch,
	// and applying a further preset override must not reset the switch.
	base := commandRulesURL(aid)
	h.expect(aliceToken, http.MethodPut, base+"/auto/ssh", `{"enabled":false}`, http.StatusOK)
	putAllowAllCommands(t, h, aliceToken, aid, true)
	h.expect(aliceToken, http.MethodPut, base+"/auto/outbound", `{"enabled":false}`, http.StatusOK)
	url := base + "/allow-all-commands"
	for _, body := range []string{`{}`, `{"enabled":null}`, `{"enabled":"true"}`, `{"enabled":1}`} {
		h.expect(aliceToken, http.MethodPut, url, body, http.StatusBadRequest)
	}
	h.expect(aliceToken, http.MethodPut, commandRulesURL("missing")+"/allow-all-commands", `{"enabled":true}`, http.StatusNotFound)
	checkListedCommandSwitch(t, h, aliceToken, aid, true)
	checkListedCommandSwitch(t, h, aliceToken, other, false)
	checkListedCommandSwitch(t, h, bobToken, aid, false)

	// Reopen both the Agent registry and the rule store from the same disk.
	dir := h.mgr.cfg.SessionDir
	h.srv.Close()
	h.mgr.Close()
	h = newMultiuserHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) { c.SessionDir = dir })
	checkListedCommandSwitch(t, h, aliceToken, aid, true)
	checkListedCommandSwitch(t, h, bobToken, aid, false)
	putAllowAllCommands(t, h, aliceToken, aid, false)
	checkListedCommandSwitch(t, h, aliceToken, aid, false)
	var listed struct {
		Checks []AutoApprovalCheck `json:"auto_checks"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, base, "", http.StatusOK), &listed); err != nil {
		t.Fatal(err)
	}
	for id, enabled := range map[string]bool{"ssh": false, "outbound": false, "git_write": true} {
		i := slices.IndexFunc(listed.Checks, func(c AutoApprovalCheck) bool { return c.ID == id })
		if i < 0 || listed.Checks[i].Enabled != enabled {
			t.Fatalf("changing the command switch lost the %s preset", id)
		}
	}
}

// Review synthetic requests only. No shell or Git tool is executed here.
func TestAllowAllCommandsLiveSessions(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")))
	aid, other := h.shellAgent("Builder"), h.shellAgent("Assistant")
	conversation := func(token, id string) *Session {
		t.Helper()
		s := h.session(h.studioConversationAs(token, id))
		s.policy.Set(ModeAuto, 0)
		return s
	}
	s := conversation(aliceToken, aid)
	sibling := conversation(aliceToken, aid)
	otherAgent, otherAccount := conversation(aliceToken, other), conversation(bobToken, aid)
	base := commandRulesURL(aid)
	post := func(path, body string) []byte {
		t.Helper()
		return h.expect(aliceToken, http.MethodPost, base+path, body, http.StatusOK)
	}
	var group RuleGroup
	if err := json.Unmarshal(post("/groups", `{"name":"Build policy","effect":"deny"}`), &group); err != nil {
		t.Fatal(err)
	}
	post("/groups/"+group.ID+"/rules", `{"pattern":"^make deploy( |$)"}`)
	post("", `{"kind":"prefix","prefix":["make","dist"],"effect":"ask"}`)
	denied, ask := bashReq("make deploy", ""), bashReq("make dist", "")
	preset := bashReq("git push", "")
	commit := agent.GateRequest{CallID: "commit", ToolName: tools.ProjectGitName, Args: json.RawMessage(`{"action":"commit","revision":"previous","paths":["x"],"message":"test"}`)}
	nonCommand := agent.GateRequest{ToolName: WebServiceRequestCard}
	const audit = "policy:auto:all-commands"
	mustAsk := func(session *Session, req agent.GateRequest) {
		t.Helper()
		if rule, auto, reason := session.policy.Check(req); auto || reason != "" {
			t.Fatalf("%s %s must still ask, got %q auto=%v refusal=%q", req.ToolName, req.Args, rule, auto, reason)
		}
	}
	mustDeny := func(session *Session) {
		t.Helper()
		if rule, auto, reason := session.policy.Check(denied); auto || rule != RuleSavedDeny || reason == "" {
			t.Fatalf("custom deny lost: %q auto=%v refusal=%q", rule, auto, reason)
		}
	}
	mustAllow := func(session *Session, req agent.GateRequest) {
		t.Helper()
		if rule, auto, reason := session.policy.Check(req); !auto || rule != audit || reason != "" {
			t.Fatalf("%s %s: %q auto=%v refusal=%q", req.ToolName, req.Args, rule, auto, reason)
		}
	}
	mustDeny(s)
	for _, req := range []agent.GateRequest{preset, ask, commit, nonCommand} {
		mustAsk(s, req)
	}

	// A pending card on a live session must be reconsidered immediately.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan agent.GateDecision, 1)
	go func() { done <- s.Gate().Review(ctx, preset) }()
	waitForGate(t, s.Hub())
	putAllowAllCommands(t, h, aliceToken, aid, true)
	select {
	case d := <-done:
		if !d.Allow || len(s.Hub().Snapshot().Live.PendingGates) != 0 {
			t.Fatalf("pending command not released: %+v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("changing the switch did not recheck the pending command")
	}

	for _, req := range []agent.GateRequest{denied, ask, preset, commit} {
		mustAllow(s, req)
	}
	mustAllow(sibling, preset)
	mustAllow(conversation(aliceToken, aid), commit)
	mustAsk(s, nonCommand)
	mustAsk(otherAgent, preset)
	mustAsk(otherAccount, preset)
	_, events, unsubscribe := s.Hub().Subscribe(0)
	defer unsubscribe()
	if d := s.Gate().Review(ctx, commit); !d.Allow {
		t.Fatalf("commit review: %+v", d)
	}
	if e := waitEvent(t, events, EvGateAuto); e.Rule != audit || e.CallID != commit.CallID {
		t.Fatalf("unexpected automatic review event %q for %q", e.Rule, e.CallID)
	}

	for _, mode := range []Mode{ModeStandard, ModeStrict, ModePlan} {
		s.policy.Set(mode, 0)
		mustDeny(s)
		for _, req := range []agent.GateRequest{preset, commit} {
			if rule, auto, _ := s.policy.Check(req); auto || rule == audit {
				t.Fatalf("switch leaked into %s for %s: %q", mode, req.ToolName, rule)
			}
		}
	}
	s.policy.Set(ModeAuto, 0)
	mustAllow(s, denied)
	putAllowAllCommands(t, h, aliceToken, aid, false)
	mustDeny(s)
	mustDeny(sibling)
	for _, req := range []agent.GateRequest{preset, ask, commit} {
		mustAsk(s, req)
	}
}
