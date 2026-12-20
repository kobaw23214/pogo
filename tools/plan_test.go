package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/mcpobserve"
)

type planBrokerDouble struct {
	decision PlanDecision
	err      error
	seen     []PlanRequest
}

func (b *planBrokerDouble) ProposePlan(_ context.Context, req PlanRequest) (PlanDecision, error) {
	b.seen = append(b.seen, req)
	return b.decision, b.err
}

func planCall(t *testing.T, broker PlanBroker, args map[string]any) (Result, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	ctx := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{ToolCallID: "call-1"})
	return (&SubmitPlan{Broker: broker}).Execute(ctx, raw)
}

func TestSubmitPlanApproved(t *testing.T) {
	broker := &planBrokerDouble{decision: PlanDecision{Approved: true, Mode: "standard"}}
	res, err := planCall(t, broker, map[string]any{"plan": "  1. 改 a.go\n2. 跑测试  ", "title": " 修  金额解析 "})
	if err != nil {
		t.Fatal(err)
	}
	// The plan reaches the person trimmed, under the call that made it.
	if len(broker.seen) != 1 || broker.seen[0].CallID != "call-1" || broker.seen[0].Plan != "1. 改 a.go\n2. 跑测试" || broker.seen[0].Title != "修 金额解析" {
		t.Fatalf("request = %+v", broker.seen)
	}
	for _, want := range []string{"The user approved this plan.", `The approval mode is now "standard".`, "Carry it out as approved"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("result lacks %q: %s", want, res.Text)
		}
	}
	d, ok := res.Details.(PlanDetails)
	if !ok || d.Status != PlanApproved || d.Mode != "standard" || d.Plan != "1. 改 a.go\n2. 跑测试" || d.Title != "修 金额解析" || d.CallID != "call-1" {
		t.Errorf("details = %+v", res.Details)
	}
}

// The person changed the plan's text on the card before approving (parity
// 2.1): their version is the plan from then on — in what the model reads, and
// in the details a reload draws and a compaction carries.
func TestSubmitPlanApprovedAsEdited(t *testing.T) {
	broker := &planBrokerDouble{decision: PlanDecision{Approved: true, Mode: "standard", Plan: "  1. 只改 a.go\n2. 跑测试\n3. 不动配置  "}}
	res, err := planCall(t, broker, map[string]any{"plan": "1. 改 a.go\n2. 跑测试"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"The user approved this plan.", "They edited it before approving", `The approval mode is now "standard".`,
		"The plan as the user approved it:\n\n1. 只改 a.go\n2. 跑测试\n3. 不动配置"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("result lacks %q: %s", want, res.Text)
		}
	}
	d, ok := res.Details.(PlanDetails)
	if !ok || d.Status != PlanApproved || !d.Edited || d.Plan != "1. 只改 a.go\n2. 跑测试\n3. 不动配置" {
		t.Errorf("details = %+v", res.Details)
	}

	// The same text sent back is no edit.
	broker.decision.Plan = "1. 改 a.go\n2. 跑测试"
	res, _ = planCall(t, broker, map[string]any{"plan": "1. 改 a.go\n2. 跑测试"})
	if d := res.Details.(PlanDetails); d.Edited || strings.Contains(res.Text, "edited") {
		t.Errorf("an unchanged plan reads as edited: %+v %s", d, res.Text)
	}
}

// A person asking for changes is an answer, not a failure of the tool: the
// result is not an error, and it carries their words.
func TestSubmitPlanTurnedDown(t *testing.T) {
	broker := &planBrokerDouble{decision: PlanDecision{Feedback: "先别动配置文件", Mode: "plan"}}
	res, err := planCall(t, broker, map[string]any{"plan": "改配置"})
	if err != nil {
		t.Fatalf("a refusal came back as an error: %v", err)
	}
	for _, want := range []string{"has not approved this plan", "先别动配置文件", "Do not start making changes", "submit it again"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("result lacks %q: %s", want, res.Text)
		}
	}
	if d := res.Details.(PlanDetails); d.Status != PlanRejected || d.Feedback != "先别动配置文件" || d.Mode != "plan" {
		t.Errorf("details = %+v", d)
	}

	res, err = planCall(t, &planBrokerDouble{}, map[string]any{"plan": "改配置"})
	if err != nil || !strings.Contains(res.Text, "gave no reason") {
		t.Errorf("a refusal without words: %q, %v", res.Text, err)
	}
}

// No decision at all — the wait timed out, the run was cancelled — is an
// error, and it is never read as an approval.
func TestSubmitPlanUndecided(t *testing.T) {
	broker := &planBrokerDouble{err: errors.New("the plan was not decided: the user did not answer within 30m0s")}
	res, err := planCall(t, broker, map[string]any{"plan": "改配置"})
	if err == nil || !strings.Contains(res.Text, "not decided") {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if res.Details != nil {
		t.Errorf("an undecided plan left details behind: %+v", res.Details)
	}
}

func TestSubmitPlanValidation(t *testing.T) {
	tool := &SubmitPlan{Broker: &planBrokerDouble{}}
	for name, raw := range map[string]string{
		"no plan":                 `{}`,
		"an empty plan":           `{"plan":"  \n "}`,
		"a plan too long":         `{"plan":"` + strings.Repeat("字", MaxPlanLength+1) + `"}`,
		"a title too long":        `{"plan":"x","title":"` + strings.Repeat("t", MaxPlanTitleLength+1) + `"}`,
		"a plan that is not text": `{"plan":["a"]}`,
	} {
		if err := tool.ValidateArgs(json.RawMessage(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := tool.ValidateArgs(json.RawMessage(`{"plan":"` + strings.Repeat("字", MaxPlanLength) + `"}`)); err != nil {
		t.Errorf("a plan at the limit: %v", err)
	}
}

// Without a person there is no tool: the registry does not hold it, and a
// call that reaches it anyway says why.
func TestSubmitPlanNeedsAPerson(t *testing.T) {
	if _, err := planCall(t, nil, map[string]any{"plan": "x"}); err == nil || !strings.Contains(err.Error(), "interactive user") {
		t.Errorf("err = %v", err)
	}
	if _, ok := New(Options{Cwd: t.TempDir()}).Get(SubmitPlanName); ok {
		t.Error("submit_plan is registered without a broker")
	}
	if _, ok := New(Options{Cwd: t.TempDir(), Plan: &planBrokerDouble{}}).Get(SubmitPlanName); !ok {
		t.Error("submit_plan is not registered with a broker")
	}
	// The name is the host's: nothing declared by a skill or a server may take it.
	if !hostUserInputName(SubmitPlanName) {
		t.Error("submit_plan is not a reserved host name")
	}
}

// The declaration is paid for on every request: keep it near what the
// roadmap budgeted for it.
func TestSubmitPlanDeclarationStaysSmall(t *testing.T) {
	tool := &SubmitPlan{}
	schema, _ := json.Marshal(tool.InputSchema())
	if n := len(tool.Name()) + len(tool.Description()) + len(schema); n > 1100 {
		t.Errorf("declaration is %d bytes", n)
	}
}
