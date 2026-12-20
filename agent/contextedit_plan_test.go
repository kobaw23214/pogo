package agent

import (
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// A plan's decision is the person's answer, not a tool's output. It is never
// cleared, however old it is and whichever way it went, while the results
// around it are cleared as usual.
func TestContextEditNeverClearsAPlanDecision(t *testing.T) {
	msgs := []llm.Message{llm.UserText("go")}
	msgs = append(msgs, submittedPlan("p1", "", "plan A: rewrite the reader", tools.PlanRejected)...)
	msgs[2].Content[0].Text = "The user has not approved this plan. They wrote:\nkeep the old reader working\n\n" +
		"Do not start making changes. Revise the plan to address this and submit it again."
	msgs = append(msgs, submittedPlan("p2", "", "plan B: tighten the reader", tools.PlanApproved)...)
	msgs = append(msgs, history(6, 1000)[1:]...)

	got, edit := editContext(msgs, cfg(), nil, 20_000)
	if edit.ClearedResults != 4 {
		t.Fatalf("cleared %d results, want the four oldest reads", edit.ClearedResults)
	}
	for _, i := range []int{2, 4} {
		if got[i].Content[0].Text != msgs[i].Content[0].Text {
			t.Errorf("the decision on a plan was cleared: %q", got[i].Content[0].Text)
		}
	}
	// The plan itself is an argument of the call, which only write and edit
	// ever have blanked.
	for _, i := range []int{1, 3} {
		if string(got[i].Content[0].Input) != string(msgs[i].Content[0].Input) {
			t.Errorf("the plan in the call was changed: %s", got[i].Content[0].Input)
		}
	}
}
