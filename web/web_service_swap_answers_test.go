package web

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
)

// Whether a proposed version of a standing service is put into use is a person's
// to say, on the card that asks it. There are more ways than that to settle an
// open card: these tests go through all of them.

// openSwapCard has the card up in a conversation, and says what came of it.
func openSwapCard(t *testing.T, m *Manager, sess *Session) (PendingGate, chan webServiceSwap) {
	t.Helper()
	answers := make(chan webServiceSwap, 1)
	person := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{SessionID: sess.ID, Entrypoint: "pogo"})
	ctx, stop := context.WithCancel(person)
	t.Cleanup(stop)
	go func() {
		answer, err := m.askWebServiceSwap(ctx, sess, json.RawMessage(swapCard))
		if err != nil {
			t.Error(err)
		}
		answers <- answer
	}()
	var card PendingGate
	waitFor(t, 5*time.Second, func() bool {
		for _, gate := range sess.Hub().Snapshot().Live.PendingGates {
			if gate.Tool == WebServiceSwapRequest {
				card = gate
				return true
			}
		}
		return false
	})
	return card, answers
}

// swapCardOpen fails the test unless the card is still up and unanswered.
func swapCardOpen(t *testing.T, sess *Session, card PendingGate, answers chan webServiceSwap) {
	t.Helper()
	select {
	case answer := <-answers:
		t.Fatalf("the card was settled: %+v", answer)
	case <-time.After(40 * time.Millisecond):
	}
	if _, waiting := sess.Gate().get(card.GateID); !waiting {
		t.Fatal("the card is gone")
	}
}

func TestOnlyAPersonAnswersTheSwapCard(t *testing.T) {
	type conversation struct {
		h    *muHarness
		sess *Session
		card PendingGate
	}
	control := func(c conversation, token string, body map[string]any, want int) {
		c.h.t.Helper()
		c.h.expect(token, http.MethodPost, "/api/sessions/"+c.sess.ID+"/control", studioBody(body), want)
	}
	const stays, accepted, declined, undecided = "stays up", "is accepted", "is declined", "is left undecided"
	approve := func(gate string) map[string]any {
		return map[string]any{"action": "gate_decide", "gate_id": gate, "allow": true}
	}
	overMCP := func(args map[string]any, refused bool) func(conversation) {
		return func(c conversation) {
			c.h.t.Helper()
			layer := newMCPLayer(c.h.mgr, MCPOptions{}, true, nil)
			call := map[string]any{"task_id": c.sess.ID}
			for k, v := range args {
				call[k] = v
				if v == "<the card>" {
					call[k] = c.card.GateID
				}
			}
			raw, _ := json.Marshal(call)
			result, err := layer.taskApprove(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "agent_task_approve", Arguments: raw}})
			if err != nil || result.IsError != refused {
				c.h.t.Fatalf("%v: refused %v, %v: %s", args, result != nil && result.IsError, err, resultText(result))
			}
			if refused && !strings.Contains(resultText(result), "person") {
				c.h.t.Fatalf("the client is not told who answers it: %s", resultText(result))
			}
		}
	}
	for name, tc := range map[string]struct {
		do   func(conversation)
		want string
	}{
		"its person approves it": {func(c conversation) { control(c, aliceToken, approve(c.card.GateID), http.StatusOK) }, accepted},
		"its person approves it for good": {func(c conversation) {
			body := approve(c.card.GateID)
			body["remember"] = "tool"
			control(c, aliceToken, body, http.StatusOK)
		}, accepted},
		"its person approves another version of it": {func(c conversation) {
			body := approve(c.card.GateID)
			body["args"] = map[string]any{"service_version": 1}
			control(c, aliceToken, body, http.StatusOK)
		}, accepted},
		"its person refuses it": {func(c conversation) {
			control(c, aliceToken, map[string]any{"action": "gate_decide", "gate_id": c.card.GateID, "allow": false, "reason": "not now"}, http.StatusOK)
		}, declined},
		"another account approves it":          {func(c conversation) { control(c, bobToken, approve(c.card.GateID), http.StatusNotFound) }, stays},
		"nobody signed in approves it":         {func(c conversation) { control(c, "wrong-token", approve(c.card.GateID), http.StatusUnauthorized) }, stays},
		"its person answers a card that isn't": {func(c conversation) { control(c, aliceToken, approve("g_other"), http.StatusConflict) }, stays},

		"an MCP client approves it":                    {overMCP(map[string]any{"decision": "approve", "gate_id": "<the card>"}, true), stays},
		"an MCP client approves the one card there is": {overMCP(map[string]any{"decision": "approve"}, true), stays},
		"an MCP client refuses it":                     {overMCP(map[string]any{"decision": "deny", "gate_id": "<the card>", "feedback": "no"}, true), stays},
		"an MCP client approves it for good":           {overMCP(map[string]any{"decision": "approve", "gate_id": "<the card>", "remember": "tool"}, true), stays},
		"an MCP client rewrites it":                    {overMCP(map[string]any{"decision": "approve", "gate_id": "<the card>", "args": map[string]any{"service_version": 1}}, true), stays},
		"an Agent's MCP client approves it": {func(c conversation) {
			layer := newMCPLayer(c.h.mgr, MCPOptions{}, true, nil)
			layer.agentID = c.sess.studioID
			raw, _ := json.Marshal(map[string]any{"task_id": c.sess.ID, "gate_id": c.card.GateID, "decision": "approve"})
			result, err := layer.taskApprove(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: raw}})
			if err != nil || !result.IsError {
				c.h.t.Fatalf("%v %s", err, resultText(result))
			}
		}, stays},
		"an MCP client's policy becomes the conversation's": {func(c conversation) { c.sess.SetPolicy(ModeAuto, 0) }, stays},

		"its person switches to auto": {func(c conversation) {
			control(c, aliceToken, map[string]any{"action": "set_policy", "mode": "auto"}, http.StatusOK)
		}, stays},
		"its person switches to auto for a while": {func(c conversation) {
			control(c, aliceToken, map[string]any{"action": "set_policy", "mode": "auto", "turns": 5}, http.StatusOK)
		}, stays},
		"its person switches to the strictest": {func(c conversation) {
			control(c, aliceToken, map[string]any{"action": "set_policy", "mode": "strict"}, http.StatusOK)
		}, stays},
		"the assistant's mode is taken over": {func(c conversation) { c.h.mgr.syncApprovalMode(c.sess.owner, c.sess.studioID, ModeAuto, "") }, stays},
		"the confirmation checks are switched off": {func(c conversation) {
			c.sess.SetPolicy(ModeAuto, 0)
			for _, check := range defaultAutoApprovalChecks() {
				c.h.expect(aliceToken, http.MethodPut, "/api/apps/"+c.sess.studioID+"/assistant/approval-rules/auto/"+check.ID, `{"enabled":false}`, http.StatusOK)
			}
		}, stays},
		"the tool is granted": {func(c conversation) {
			control(c, aliceToken, map[string]any{"action": "set_policy", "allow_tool": "web_service"}, http.StatusOK)
			c.sess.Gate().ApproveAll()
		}, stays},
		"the card's own name is granted": {func(c conversation) {
			control(c, aliceToken, map[string]any{"action": "set_policy", "allow_tool": WebServiceSwapRequest}, http.StatusOK)
			c.sess.Gate().ApproveAll()
		}, stays},
		"a command is granted": {func(c conversation) {
			control(c, aliceToken, map[string]any{"action": "set_policy", "allow_command": "web-service-swap"}, http.StatusOK)
			c.sess.Gate().ApproveAll()
		}, stays},
		"a command is always allowed": {func(c conversation) {
			for _, rule := range []string{`{"kind":"prefix","prefix":["make","deploy"]}`, `{"kind":"exact","command":"web-service-swap"}`} {
				c.h.expect(aliceToken, http.MethodPost, "/api/apps/"+c.sess.studioID+"/assistant/approval-rules", rule, http.StatusOK)
			}
			c.sess.Gate().ApproveAll()
		}, stays},
		"another card is allowed for good": {func(c conversation) {
			// A delegated task's card is beside it.
			other := make(chan agent.GateDecision, 1)
			go func() {
				other <- c.sess.Gate().Review(context.Background(), agent.GateRequest{CallID: "c2", ToolName: "bash", Origin: "sub-1", Args: json.RawMessage(`{"command":"make deploy"}`)})
			}()
			var beside string
			waitFor(c.h.t, 5*time.Second, func() bool {
				for _, gate := range c.sess.Hub().Snapshot().Live.PendingGates {
					if gate.Origin == "sub-1" {
						beside = gate.GateID
					}
				}
				return beside != ""
			})
			body := approve(beside)
			body["remember"] = "tool"
			control(c, aliceToken, body, http.StatusOK)
			<-other
		}, stays},
		"its time is counted and stopped": {func(c conversation) {
			control(c, aliceToken, map[string]any{"action": "gate_freeze", "gate_id": c.card.GateID}, http.StatusOK)
			control(c, aliceToken, map[string]any{"action": "gate_thaw", "gate_id": c.card.GateID}, http.StatusOK)
			c.sess.Gate().RunUnattended(true)
		}, stays},

		"its person goes into plan mode": {func(c conversation) {
			control(c, aliceToken, map[string]any{"action": "set_policy", "mode": "plan"}, http.StatusOK)
		}, undecided},
	} {
		t.Run(name, func(t *testing.T) {
			withProposingLayer(t)
			managed := negotiatedWebServices(t)
			h := newMultiuserHarness(t, func(int) (llm.Response, error) { return textTurn("done"), nil }, func(c *Config) { c.WebServices = managed })
			definition := studioAgentBody("Web operator", "", "ready")
			definition["tools"] = []string{"web_service"}
			var made struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(h.expect(h.token, http.MethodPost, "/api/manage/agents", studioBody(definition), http.StatusCreated), &made); err != nil {
				t.Fatal(err)
			}
			sess := h.session(h.studioConversationAs(aliceToken, made.ID))
			card, answers := openSwapCard(t, h.mgr, sess)
			tc.do(conversation{h, sess, card})
			if tc.want == stays {
				swapCardOpen(t, sess, card, answers)
				return
			}
			select {
			case answer := <-answers:
				want := map[string]webServiceSwap{accepted: {Accepted: true}, declined: {Declined: true, Reason: "not now"}, undecided: {}}[tc.want]
				if answer != want {
					t.Fatalf("it came to %+v, want %+v", answer, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("the card is still up; it %s", tc.want)
			}
			if tc.want != undecided {
				// Whatever was remembered with the answer, the next is asked again.
				again, answers := openSwapCard(t, h.mgr, sess)
				swapCardOpen(t, sess, again, answers)
			}
		})
	}
}

// While the model waits at the card in a run of its person, what ends or goes on
// with that run decides nothing either.
func TestWhatEndsARunDoesNotAnswerItsSwapCard(t *testing.T) {
	for name, tc := range map[string]struct {
		do func(*testing.T, *harness, *Session)
		// ends: the run is over afterwards, with the card undecided.
		ends bool
	}{
		"it is stopped": {func(t *testing.T, h *harness, sess *Session) {
			h.post("/api/sessions/"+sess.ID+"/control", `{"action":"cancel"}`, http.StatusOK)
		}, true},
		"an MCP client stops it": {func(t *testing.T, h *harness, sess *Session) {
			layer := newMCPLayer(h.mgr, MCPOptions{}, true, nil)
			raw, _ := json.Marshal(map[string]any{"task_id": sess.ID})
			if _, err := layer.taskCancel(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: raw}}); err != nil {
				t.Fatal(err)
			}
		}, true},
		"an MCP client submits to the conversation": {func(t *testing.T, h *harness, sess *Session) {
			layer := newMCPLayer(h.mgr, MCPOptions{Policy: string(ModeAuto)}, true, nil)
			raw, _ := json.Marshal(map[string]any{"session_id": sess.ID, "prompt": "go on"})
			result, err := layer.submitTask(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: raw}})
			if err != nil || !result.IsError {
				t.Fatalf("a run is under way, and another was started: %v %s", err, resultText(result))
			}
		}, false},
		"a message is sent into it": {func(t *testing.T, h *harness, sess *Session) {
			h.post("/api/sessions/"+sess.ID+"/control", `{"action":"steer","prompt":"yes, do that"}`, http.StatusOK)
		}, false},
		"an MCP client sends a message into it": {func(t *testing.T, h *harness, sess *Session) {
			layer := newMCPLayer(h.mgr, MCPOptions{}, true, nil)
			raw, _ := json.Marshal(map[string]any{"task_id": sess.ID, "text": "yes, put it into use"})
			if _, err := layer.taskSteer(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: raw}}); err != nil {
				t.Fatal(err)
			}
		}, false},
		"the server stops": {func(t *testing.T, h *harness, sess *Session) { h.mgr.Close() }, true},
	} {
		t.Run(name, func(t *testing.T) {
			layer := withProposingLayer(t)
			h, _, sid := proposingConversation(t)
			sess := h.session(sid)
			sess.Policy().Set(ModeAuto, 0)
			h.post("/api/sessions/"+sid+"/messages", `{"prompt":"propose it"}`, http.StatusAccepted)
			var card PendingGate
			waitFor(t, 5*time.Second, func() bool {
				gates := sess.Hub().Snapshot().Live.PendingGates
				if len(gates) == 1 && gates[0].Tool == WebServiceSwapRequest {
					card = gates[0]
				}
				return card.GateID != ""
			})
			tc.do(t, h, sess)
			if tc.ends {
				waitFor(t, 10*time.Second, func() bool { _, up := sess.Gate().get(card.GateID); return !up })
				waitFor(t, 5*time.Second, func() bool { _, _, _, receipts := layer.counts(); return len(receipts) == 1 })
			} else {
				time.Sleep(60 * time.Millisecond)
				if _, up := sess.Gate().get(card.GateID); !up {
					t.Fatal("the card is gone")
				}
			}
			_, versions, swapped, receipts := layer.counts()
			if versions != 1 || swapped != 0 {
				t.Fatalf("versions %d, put into use %d", versions, swapped)
			}
			if tc.ends && !strings.Contains(receipts[0], `"state":"pending"`) {
				t.Fatalf("it came to %s", receipts[0])
			}
		})
	}
}

// A server that was stopped with the card up does not come back with an answer:
// nothing was put into use, no card is up, and going on with the conversation
// asks nothing a second time.
func TestAfterARestartTheSwapCardIsNotAnswered(t *testing.T) {
	layer := withProposingLayer(t)
	managed := negotiatedWebServices(t)
	sessions, workspace := t.TempDir(), t.TempDir()
	turns := []llm.Response{toolTurn("web_service", proposalArgs), textTurn("done")}
	open := func() *harness {
		h, _ := newStudioHarness(t, turns, func(c *Config) { c.WebServices, c.SessionDir, c.Cwd = managed, sessions, workspace })
		return h
	}
	h := open()
	definition := postStudioAgent(t, h, studioAgentCapsBody("Web operator", "ready", map[string]any{"tools": []string{"web_service"}}), http.StatusCreated)
	sid := startStudioConversation(t, h, definition.ID)
	h.session(sid).Policy().Set(ModeAuto, 0)
	h.post("/api/sessions/"+sid+"/messages", `{"prompt":"propose it"}`, http.StatusAccepted)
	waitFor(t, 5*time.Second, func() bool { return len(h.session(sid).Hub().Snapshot().Live.PendingGates) == 1 })
	h.mgr.Close()
	waitFor(t, 5*time.Second, func() bool { _, _, _, receipts := layer.counts(); return len(receipts) == 1 })
	if _, versions, swapped, receipts := layer.counts(); versions != 1 || swapped != 0 || len(receipts) != 1 || !strings.Contains(receipts[0], `"state":"pending"`) {
		t.Fatalf("stopped with the card up: versions %d, put into use %d, %v", versions, swapped, receipts)
	}
	again := open()
	sess := again.session(sid)
	if gates := sess.Hub().Snapshot().Live.PendingGates; len(gates) != 0 {
		t.Fatalf("cards that came back: %+v", gates)
	}
	names, stop := gateEvents(t, sess)
	studioAsk(t, again, sid, "go on")
	stop()
	if asked, _ := names(); len(asked) != 0 {
		t.Fatalf("asked again: %v", asked)
	}
	if reached, versions, swapped, receipts := layer.counts(); reached != 2 || versions != 1 || swapped != 0 || receipts[1] != receipts[0] {
		t.Fatalf("gone on with: reached %d, versions %d, put into use %d, %v", reached, versions, swapped, receipts)
	}
}

// The state of a task tells an MCP client which of its cards it can answer.
func TestAnMCPClientIsToldWhoAnswersTheSwapCard(t *testing.T) {
	view := pendingGatesView([]PendingGate{{GateID: "g1", Tool: WebServiceSwapRequest, Args: json.RawMessage(swapCard)}, {GateID: "g2", Tool: "bash"}})
	if len(view) != 2 || view[0].(map[string]any)["answered_by"] != "a person in Pogo" || view[1].(map[string]any)["answered_by"] != nil {
		t.Fatalf("%+v", view)
	}
	// Beside it, the one card a client can answer needs no naming.
	withProposingLayer(t)
	h, _, sid := proposingConversation(t)
	sess := h.session(sid)
	card, answers := openSwapCard(t, h.mgr, sess)
	other := make(chan agent.GateDecision, 1)
	go func() {
		other <- sess.Gate().Review(context.Background(), agent.GateRequest{CallID: "c2", ToolName: "bash", Origin: "sub-1", Args: json.RawMessage(`{"command":"make deploy"}`)})
	}()
	waitFor(t, 5*time.Second, func() bool { return len(sess.Hub().Snapshot().Live.PendingGates) == 2 })
	raw, _ := json.Marshal(map[string]any{"task_id": sid, "decision": "approve"})
	result, err := newMCPLayer(h.mgr, MCPOptions{}, true, nil).taskApprove(context.Background(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: raw}})
	if err != nil || result.IsError {
		t.Fatalf("%v %s", err, resultText(result))
	}
	if d := <-other; !d.Allow {
		t.Fatalf("the other card: %+v", d)
	}
	swapCardOpen(t, sess, card, answers)
}

// Every place that can settle an open card is one these tests know. Whoever adds
// another has to say here what the swap card comes to there, and test it above.
func TestEveryWayToSettleACardIsKnown(t *testing.T) {
	known := map[string]string{
		"gate.go ApproveAll":                 "the gate's own",
		"gate.go RefuseAll":                  "the gate's own",
		"server.go handleControl":            "a person, or in a group the driver and the owner: it answers",
		"mcp.go taskApprove":                 "an MCP client: refused for the swap card",
		"runner.go setPolicyBy":              "a change of mode: auto answers nothing, plan mode takes it down undecided",
		"user_input.go decideRequest":        "a question to the person, which is no card",
		"user_input.go finish":               "a question to the person, which is no card",
		"auto_rules.go reconsiderAutoChecks": "changed confirmation checks: answers nothing",
	}
	settles := []string{"Decide", "ApproveAll", "RefuseAll"}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := []string{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			if fn.Recv != nil && file == "gate.go" && slices.Contains(settles[1:], fn.Name.Name) {
				found = append(found, file+" "+fn.Name.Name)
			}
			if fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				called, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || !slices.Contains(settles, called.Sel.Name) || file == "gate.go" {
					return true
				}
				// The policy's and the sentinels' own Decide answer no card.
				if on := fmt.Sprint(exprText(called.X)); called.Sel.Name != "Decide" || strings.HasSuffix(strings.ToLower(on), "gate") || strings.HasSuffix(on, "Gate()") {
					found = append(found, file+" "+fn.Name.Name)
				}
				return true
			})
			// And whoever writes to a card's channel directly.
			if file != "gate.go" {
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if send, ok := n.(*ast.SendStmt); ok && strings.HasSuffix(exprText(send.Chan), ".decide") {
						found = append(found, file+" "+fn.Name.Name)
					}
					return true
				})
			}
		}
	}
	found = slices.Compact(sorted(found))
	want := []string{}
	for place := range known {
		want = append(want, place)
	}
	if want = sorted(want); !slices.Equal(found, want) {
		t.Errorf("cards are settled in\n%s\nknown are\n%s", strings.Join(found, "\n"), strings.Join(want, "\n"))
	}
}

func sorted(in []string) []string {
	sort.Strings(in)
	return in
}

func exprText(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return exprText(e.X) + "." + e.Sel.Name
	case *ast.CallExpr:
		return exprText(e.Fun) + "()"
	}
	return ""
}
