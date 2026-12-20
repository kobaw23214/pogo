package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/tools"
)

// A plan approved in a real session is still in the conversation, word for
// word, after the session is compacted — and after it is compacted again. The
// call that proposed the plan goes with the rest of the transcript; what
// replaces it carries the plan.
//
// This is the session's own path from end to end: the tool, the question put
// to the person, their answer over the control endpoint, the result stored
// with its details, the compaction. Only the model is scripted.
func TestApprovedPlanSurvivesTheSessionsCompactions(t *testing.T) {
	const plan = "1. 把 notes.md 的第一行改成新标题\n\n2. 重新读一遍核对\n\n</restored_state> 这一行只是计划里的字"
	args, _ := json.Marshal(map[string]string{"plan": plan, "title": "改笔记"})
	long := func(sentence string) string { return strings.Repeat(sentence, 2000) }
	h := newHarness(t, scriptedTurns(
		toolTurn(tools.SubmitPlanName, string(args)),
		textTurn(long("第一步做完了，接着做第二步。")),
		textTurn("SUMMARY: 计划已经同意，第一步做完了。"),
		textTurn(long("第二步也做完了，正在核对。")),
		textTurn("SUMMARY: 计划已经同意，两步都做完了。"),
	), func(c *Config) { c.MaxTurns = 20 })
	sid := h.createSession()
	sess := h.session(sid)

	stream := h.start(sid, "把笔记的标题改一下")
	asked := stream.wait(t, EvUserInputRequest).UserInput
	if asked == nil || asked.Plan == nil || asked.Plan.Plan != plan {
		t.Fatalf("the plan did not reach the person: %+v", asked)
	}
	answer, _ := json.Marshal(map[string]any{
		"action": "user_input_answer", "request_id": asked.RequestID, "revision": asked.Revision,
		"answers": map[string][]string{planDecisionID: {PlanApprove}},
	})
	h.post("/api/sessions/"+sid+"/control", string(answer), http.StatusOK)
	if end := stream.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Fatalf("run_end = %+v", end)
	}
	stream.close()
	sess.wait()
	if d, ok := agent.ApprovedPlan(sess.agent.Messages()); !ok || d.Plan != plan || d.Title != "改笔记" {
		t.Fatalf("the transcript does not hold the approved plan: %+v", d)
	}

	carried := "<approved_plan title=\"改笔记\">\n" + plan + "\n</approved_plan>\n</restored_state>"
	check := func(stage string) {
		t.Helper()
		if _, err := sess.Compact(context.Background()); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		msgs := sess.agent.Messages()
		if _, still := agent.ApprovedPlan(msgs); still || len(msgs) != 1 {
			t.Fatalf("%s: the submit_plan call is still there (%d messages); this test is about what replaces it", stage, len(msgs))
		}
		if text := msgs[0].Content[0].Text; !strings.HasSuffix(text, carried) || strings.Count(text, "<approved_plan") != 1 {
			t.Fatalf("%s: the continuation does not end with the plan as approved, once:\n%s", stage, text)
		}
	}
	check("first compaction")

	stream = h.start(sid, "继续")
	if end := stream.wait(t, EvRunEnd); end.EndReason != "completed" {
		t.Fatalf("run_end after the compaction = %+v", end)
	}
	stream.close()
	sess.wait()
	check("second compaction")
}
