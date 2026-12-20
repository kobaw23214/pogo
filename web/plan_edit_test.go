package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// Parity 2.1: the plan's text can be changed on the card, and the changed
// version is what was approved — the model is told to carry it out, the
// details keep it, and a compaction would carry it.
func TestPlanApprovedAsEditedOnTheCard(t *testing.T) {
	const plan = "1. 改 notes.md 的标题\n2. 读回来核对"
	const edited = "1. 改 notes.md 的标题\n2. 读回来核对\n3. 不要动别的文件"
	h := newHarness(t, scriptedTurns(planTurn(plan), textTurn("好的，照你改过的计划做。")))
	sid := h.createSession()
	stream := h.start(sid, "改一下笔记的标题")
	defer stream.close()
	asked := stream.wait(t, EvUserInputRequest).UserInput
	if asked == nil || asked.Plan == nil {
		t.Fatalf("no plan request: %+v", asked)
	}
	answer := func(answers map[string][]string, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"action": "user_input_answer", "request_id": asked.RequestID, "revision": asked.Revision, "answers": answers})
		h.post("/api/sessions/"+sid+"/control", string(body), want)
	}
	// What does not fit is refused, and the plan still waits.
	answer(map[string][]string{planDecisionID: {PlanApprove}, planTextID: {"   "}}, http.StatusBadRequest)
	answer(map[string][]string{planDecisionID: {PlanApprove}, planTextID: {strings.Repeat("长", tools.MaxPlanLength+1)}}, http.StatusBadRequest)
	answer(map[string][]string{planDecisionID: {PlanApprove}, planTextID: {"a", "b"}}, http.StatusBadRequest)
	answer(map[string][]string{planDecisionID: {PlanApprove}, planTextID: {edited}}, http.StatusOK)

	end := stream.wait(t, EvToolEnd)
	details := planDetailsOf(t, end)
	if details.Status != tools.PlanApproved || !details.Edited || details.Plan != edited {
		t.Fatalf("details = %+v", details)
	}
	if !strings.Contains(end.Text, "They edited it before approving") || !strings.Contains(end.Text, "3. 不要动别的文件") {
		t.Fatalf("the model was not told the plan it approved: %s", end.Text)
	}
	stream.wait(t, EvRunEnd)
	if got, ok := agent.ApprovedPlan(h.session(sid).agent.Messages()); !ok || got.Plan != edited || !got.Edited {
		t.Fatalf("the approved plan, as a compaction finds it = %+v, %v", got, ok)
	}
}

// The plan's text rides only on a plan's request: anywhere else it is an
// answer to no question, refused as before.
func TestPlanTextIsNotAnAnswerToAQuestion(t *testing.T) {
	h := newHarness(t, scriptedTurns(
		toolTurn(tools.RequestUserInputName, `{"questions":[{"id":"q","header":"格式","question":"用 Markdown 还是纯文本？","options":[{"label":"Markdown","description":"带标题"},{"label":"纯文本","description":"不带格式"}],"multi_select":false}]}`),
		textTurn("好的。"),
	))
	sid := h.createSession()
	stream := h.start(sid, "问我一个问题")
	defer stream.close()
	asked := stream.wait(t, EvUserInputRequest).UserInput
	if asked == nil || asked.Plan != nil {
		t.Fatalf("question = %+v", asked)
	}
	body, _ := json.Marshal(map[string]any{"action": "user_input_answer", "request_id": asked.RequestID, "revision": asked.Revision,
		"answers": map[string][]string{"q": {"Markdown"}, planTextID: {"1. 做点别的"}}})
	h.post("/api/sessions/"+sid+"/control", string(body), http.StatusBadRequest)
}
