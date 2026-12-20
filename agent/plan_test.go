package agent

import (
	"encoding/json"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func planExchange(id, plan, status string) []llm.Message {
	args, _ := json.Marshal(map[string]string{"plan": plan})
	details, _ := json.Marshal(tools.PlanDetails{CallID: id, Plan: plan, Status: status, Mode: "standard"})
	return []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: tools.SubmitPlanName, Input: args}}},
		{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: id, Text: "decided", Details: details}}},
	}
}

func TestApprovedPlan(t *testing.T) {
	join := func(parts ...[]llm.Message) []llm.Message {
		var out []llm.Message
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	// A result of another tool that happens to carry the same fields.
	details, _ := json.Marshal(tools.PlanDetails{Plan: "not a plan", Status: tools.PlanApproved})
	lookalike := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "x1", Name: "mcp_planner_get"}}},
		{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "x1", Details: details}}},
	}
	// A plan whose call failed before anyone decided.
	failed := planExchange("p9", "never shown", tools.PlanApproved)
	failed[1].Content[0].IsError = true

	tests := []struct {
		name string
		msgs []llm.Message
		want string
	}{
		{name: "none"},
		{name: "approved", msgs: planExchange("p1", "first", tools.PlanApproved), want: "first"},
		{name: "only turned down", msgs: planExchange("p1", "first", tools.PlanRejected)},
		{name: "the newer approval wins", want: "second",
			msgs: join(planExchange("p1", "first", tools.PlanApproved), planExchange("p2", "second", tools.PlanApproved))},
		{name: "a later refusal does not displace it", want: "first",
			msgs: join(planExchange("p1", "first", tools.PlanApproved), planExchange("p2", "second", tools.PlanRejected))},
		{name: "another tool's result is not a plan", msgs: lookalike},
		{name: "another tool's result does not displace a plan", want: "first",
			msgs: join(planExchange("p1", "first", tools.PlanApproved), lookalike)},
		{name: "a failed call is not an approval", msgs: failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ApprovedPlan(tt.msgs)
			if ok != (tt.want != "") || got.Plan != tt.want {
				t.Errorf("ApprovedPlan = %q, %v; want %q", got.Plan, ok, tt.want)
			}
		})
	}
}
