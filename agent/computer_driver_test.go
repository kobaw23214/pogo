package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

type decisionDesk struct {
	privateComputerLab
	claimed bool
}

func (d *decisionDesk) ClaimComputerCommand() bool {
	if d.claimed {
		return false
	}
	d.claimed = true
	return true
}
func (d *decisionDesk) ComputerState() tools.ComputerState { return tools.ComputerState{} }
func TestComputerDecisionIsolation(t *testing.T) {
	call := toolCalls("computer")
	call.Message.Content[0].Input = json.RawMessage(`{"action":"finish","text":"执行完毕"}`)
	fake := &fakeClient{responses: []llm.Response{call}}
	a := newWithEvidence(Config{Client: fake, Registry: tools.NewRegistry(&tools.Computer{})})
	d := &decisionDesk{}
	st := tools.ComputerState{Phase: "report", Actions: []string{"finish"}, Goal: "查看窗口", Corrections: []string{"改为只读"}, LastCall: "current"}
	h := []llm.Message{llm.UserText("other-session-secret"), {Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, Name: "computer", ID: "current", Input: json.RawMessage(`{"action":"wait_for","field":"private-label"}`)}}}, {Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "current", Text: "safe-result"}}}}
	ctx := tools.WithComputer(context.Background(), d)
	resp, err := a.streamComputer(ctx, d, st, h)
	if err != nil || resp.Message.Text() != "执行完毕" || len(resp.Message.ToolCalls()) != 0 {
		t.Fatal(err, resp.Message)
	}
	raw, _ := json.Marshal(fake.lastSeen())
	if strings.Contains(string(raw), "private-label") || strings.Contains(string(raw), "other-session-secret") || !strings.Contains(string(raw), "safe-result") || !strings.Contains(string(raw), "改为只读") {
		t.Fatal("driver view was not isolated")
	}
}
func TestComputerDecisionFailClosed(t *testing.T) {
	for _, r := range []llm.Response{toolCalls("bash"), toolCalls("computer", "computer"), toolCalls("computer"), {Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "launch now"}}}, StopReason: llm.StopEndTurn}} {
		for i := range r.Message.Content {
			if r.Message.Content[i].Type == llm.BlockToolUse {
				r.Message.Content[i].Input = json.RawMessage(`{"action":"launch_app","app":"notepad"}`)
			}
		}
		fake := &fakeClient{responses: []llm.Response{r}}
		a := newWithEvidence(Config{Client: fake, Registry: tools.NewRegistry(&tools.Computer{})})
		d := &decisionDesk{}
		st := tools.ComputerState{Phase: "observe", Actions: []string{"observe", "finish"}}
		if _, err := a.streamComputer(t.Context(), d, st, nil); err == nil {
			t.Fatal("invalid operation accepted")
		}
	}
}

type visionOnlyDesk struct{ decisionDesk }

func (d *visionOnlyDesk) ComputerState() tools.ComputerState {
	return tools.ComputerState{Realtime: true, VisionModel: "secondary", Phase: "ended", Actions: []string{"finish"}}
}

func TestComputerVisionNoFallbackWhenSchemaMissing(t *testing.T) {
	fake := &fakeClient{}
	a := newWithEvidence(Config{Client: fake, Registry: tools.NewRegistry(&tools.Computer{})})
	ctx := tools.WithComputer(t.Context(), &visionOnlyDesk{})
	if _, err := a.streamTurn(ctx, "", nil, nil, nil); err != errComputerDecision {
		t.Fatal("vision reached a general text repair call", err)
	}
}

func TestComputerEndedRealtimeDoesNotCallAnyModel(t *testing.T) {
	for _, tc := range []struct{ reason, receipt, goal, want string }{
		{"USER_TAKEOVER", "unknown", "检查窗口", "已交还控制。最后一步结果未确认"},
		{"private", "dispatched", "check", "unconfirmed and will not be repeated"},
		{"private", "not_executed", "检查", "最后一步未执行"},
		{"private", "verified", "check", "Overall completion is unconfirmed"},
		{"private", "", "check", "Task completion is unconfirmed"},
	} {
		st := tools.ComputerState{Phase: "ended", Realtime: true, Visual: true, Actions: []string{"finish"}, Goal: tc.goal + " private", Reason: tc.reason, Receipt: tc.receipt, VisionModel: "demo"}
		resp, err := (&Agent{}).streamComputer(t.Context(), nil, st, nil)
		if err != nil || resp.StopReason != llm.StopEndTurn || resp.Message.Call != nil || len(resp.Message.Content) != 1 {
			t.Fatalf("unexpected stop report %v, %v", resp, err)
		}
		block := resp.Message.Content[0]
		if block.Type != llm.BlockText || !strings.Contains(block.Text, tc.want) || strings.Contains(block.Text, "private") {
			t.Fatalf("unsafe or incorrect report %q", block.Text)
		}
	}
}

func TestComputerSteeringReplacesPendingPlan(t *testing.T) {
	st := tools.ComputerState{FullDesktop: true, Realtime: true, Goal: "Wait before switching tabs. Do not submit.", Corrections: []string{"Read the second tab instead.", "在当前输入框输入测试文字，不要提交"}}
	for _, phase := range []string{"react", "result"} {
		st.Phase = phase
		policy := desktopStatus(st)
		if !strings.Contains(policy, "Drop superseded steps") || !strings.Contains(policy, "Preserve safety limits") || strings.Contains(policy, st.Corrections[1]) {
			t.Fatalf("wrong policy for %s", phase)
		}
		msgs := visionPrompt(computerView(st, nil), true, false, false)
		if len(msgs) != 1 || msgs[0].Role != llm.RoleUser {
			t.Fatal("unexpected role or history")
		}
		previous, now, ok := strings.Cut(msgs[0].Text(), "Current user request after interruption\n")
		if !ok || now != st.Corrections[1] || !strings.Contains(previous, st.Goal) || !strings.Contains(previous, st.Corrections[0]) || strings.Contains(previous, now) {
			t.Fatal("old plan and current target were not separated")
		}
	}
	st.Corrections = nil
	if computerView(st, nil)[0].Text() != st.Goal || strings.Contains(desktopStatus(st), "Drop superseded steps") {
		t.Fatal("unedited requests changed")
	}
}

func TestComputerDiveAmendments(t *testing.T) {
	st := tools.ComputerState{FullDesktop: true, Realtime: true, Goal: "First objective", DiveContext: "earlier-text-marker"}
	for _, tc := range []struct {
		edits     []string
		additions int
		active    string
	}{
		{[]string{"More", "Again"}, 2, "First objective\nAdditional user requirements for the active request, in order:\nMore\nAgain"},
		{[]string{"More", "New goal", "Also"}, 1, "New goal\nAdditional user requirements for the active request, in order:\nAlso"},
		{[]string{"More", "New goal", "Final"}, 0, "Final"},
	} {
		st.Corrections, st.Additions = tc.edits, tc.additions
		goal := computerView(st, []llm.Message{llm.UserText("other-session")})[0].Text()
		if !strings.HasSuffix(goal, tc.active) || !strings.Contains(goal, "earlier-text-marker") || strings.Contains(goal, "other-session") {
			t.Fatalf("wrong active request: %q", goal)
		}
		if strings.Contains(desktopStatus(st), "keeping all requirements") != (tc.additions > 0) {
			t.Fatal("wrong correction policy")
		}
	}
	st.FullDesktop = false
	if strings.Contains(computerView(st, nil)[0].Text(), st.DiveContext) {
		t.Fatal("narrow session received context")
	}
}

func TestComputerClosedTargetNoInference(t *testing.T) {
	st := tools.ComputerState{FullDesktop: true, Realtime: true, Goal: "请帮我关闭它", View: &tools.DecisionView{PreviousTargetClosed: true}, Actions: []string{"finish"}, Phase: "result", Receipt: "verified"}
	r, err := (&Agent{}).streamComputer(t.Context(), nil, st, nil)
	if err != nil || r.Message.Role != llm.RoleAssistant || !strings.Contains(r.Message.Text(), "已关闭") || len(r.Message.ToolCalls()) != 0 {
		t.Fatalf("expected terminal receipt: %v %v", r, err)
	}
}
