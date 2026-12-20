package agent

import (
	"encoding/json"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// ApprovedPlan returns the newest plan in msgs that the user approved, as its
// submit_plan call recorded it (tools.PlanDetails on the result). A newer plan
// the user turned down does not displace it: the approved one is still the one
// the work is under.
//
// It is here for compaction. An approved plan is an agreement with the user,
// and a summary of it is not the plan; whoever replaces the part of the
// transcript that holds one carries it over as written.
func ApprovedPlan(msgs []llm.Message) (tools.PlanDetails, bool) {
	calls := PlanCalls(msgs)
	for i := len(msgs) - 1; i >= 0; i-- {
		// A compaction aimed "from here" (compact_at.go) carries the plan in
		// a message below older ones: the plan it holds was approved after
		// everything above it, and before anything below.
		if state, ok := spanState(msgs[i]); ok && state.plan != nil {
			return tools.PlanDetails{Status: tools.PlanApproved, Title: state.plan.title, Plan: state.plan.text}, true
		}
		content := msgs[i].Content
		for j := len(content) - 1; j >= 0; j-- {
			if d, ok := ApprovedPlanResult(content[j], calls); ok {
				return d, true
			}
		}
	}
	return tools.PlanDetails{}, false
}

// PlanCalls returns the ids of the submit_plan calls in msgs. A tool result
// names its call by id only, so the calls are what say which results are a
// plan's. Going by the shape of a result's details instead would take any
// tool's result that has a status and a plan in it for one, and an MCP server
// answers with whatever structure it likes.
func PlanCalls(msgs []llm.Message) map[string]bool {
	calls := map[string]bool{}
	for _, m := range msgs {
		if m.Role != llm.RoleAssistant {
			continue
		}
		for _, b := range m.Content {
			if b.Type == llm.BlockToolUse && b.Name == tools.SubmitPlanName {
				calls[b.ID] = true
			}
		}
	}
	return calls
}

// ApprovedPlanResult reads b as the record of a plan the user approved: the
// result of one of calls (PlanCalls), not an error, whose details say that it
// was approved. Everything that asks "was a plan approved here" asks through
// this, so that two readers of one transcript cannot disagree.
func ApprovedPlanResult(b llm.Block, calls map[string]bool) (tools.PlanDetails, bool) {
	if b.Type != llm.BlockToolResult || !calls[b.ToolUseID] || b.IsError || len(b.Details) == 0 {
		return tools.PlanDetails{}, false
	}
	var d tools.PlanDetails
	if json.Unmarshal(b.Details, &d) != nil || d.Status != tools.PlanApproved || d.Plan == "" {
		return tools.PlanDetails{}, false
	}
	return d, true
}
