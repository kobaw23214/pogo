package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/mcpobserve"
)

// Plan mode, the part that is a tool.
//
// Plan mode lets a person see what an agent intends before it changes
// anything. What makes that a guarantee is the policy layer, which refuses
// changes while the mode is on; that is not here. What is here is the one tool
// the model needs for it: submit_plan hands the plan to the person and waits
// for their decision.
//
// There is no tool for entering plan mode. The person switches it on, and the
// host tells the model with a message (web/plan.go). A model may also submit a
// plan on its own in any other mode, which amounts to the same thing: it stops
// and waits for a decision before it goes on. One resident tool instead of
// two, because every declared tool is paid for on every request.
//
// The plan is an argument of the call, so it lives where the conversation
// does: in the host's transcript, not in a file in the workspace. The
// workspace is the person's repository; a plan written there would be
// checkpointed, diffed and rewound with their code.

const (
	SubmitPlanName = "submit_plan"
	// MaxPlanLength bounds a plan, in characters. A plan is read by a person
	// before anything happens; one longer than this is a design document.
	MaxPlanLength      = 20000
	MaxPlanTitleLength = 80
)

// PlanProposal is the plan as the model submitted it.
type PlanProposal struct {
	Title string `json:"title,omitempty"`
	Plan  string `json:"plan"`
}

type PlanRequest struct {
	CallID string
	PlanProposal
}

// PlanDecision is the person's answer.
type PlanDecision struct {
	Approved bool
	// Mode is the approval mode in force once the decision is made. On an
	// approval it is the mode the work goes on under.
	Mode string
	// Feedback is what the person wrote when they did not approve.
	Feedback string
	// Plan is the plan's text as the person approved it, when they changed it
	// on the card first; empty when they approved it as written. Their version
	// is the plan from then on: what the model is told to carry out, what the
	// details record and what a compaction carries.
	Plan string
}

// PlanBroker is implemented by a host with a real person attached, like
// UserInputBroker. Nil in the CLI, in subagent children and in unattended
// runs, where the tool is not registered.
type PlanBroker interface {
	ProposePlan(context.Context, PlanRequest) (PlanDecision, error)
}

// Plan statuses, as PlanDetails records them.
const (
	PlanApproved = "approved"
	PlanRejected = "rejected"
)

// PlanDetails is the tool result's structured payload: the plan and what
// became of it. It is persisted with the result, which is how a plan card can
// be drawn again after a reload and how an approved plan is found again when
// the conversation is compacted (agent/plan.go).
type PlanDetails struct {
	CallID   string `json:"call_id,omitempty"`
	Title    string `json:"title,omitempty"`
	Plan     string `json:"plan"`
	Status   string `json:"status"`
	Mode     string `json:"mode,omitempty"`
	Feedback string `json:"feedback,omitempty"`
	// Edited: the person changed the text before approving, and Plan is
	// their version.
	Edited bool `json:"edited,omitempty"`
}

type SubmitPlan struct {
	Broker PlanBroker
}

func (*SubmitPlan) Name() string { return SubmitPlanName }

func (*SubmitPlan) Description() string {
	return "Show the user your plan and wait for their decision. Use it in plan mode once you have investigated enough to know " +
		"what you would do, and in any other mode before a change that is large, risky or hard to undo. " +
		"The plan is shown as you write it, in the user's language: what you will change and where, in what order, how you " +
		"will verify it, and anything you are unsure of. Keep it as short as the work allows. " +
		"If the user approves, carry the plan out; if they ask for changes, revise it and submit again. " +
		"Do not use it for questions (use request_user_input) or to report finished work."
}

func (*SubmitPlan) ExecutionMode() ExecutionMode { return Sequential }

func (*SubmitPlan) InputSchema() map[string]any {
	return object([]string{"plan"}, map[string]any{
		"plan":  prop("string", "The plan, in Markdown. Concrete steps: files and what changes in each, the order, how the result will be verified, open questions."),
		"title": prop("string", "A short name for the plan, at most 80 characters. Optional."),
	})
}

func (t *SubmitPlan) ValidateArgs(raw json.RawMessage) error {
	if err := validateAgainst(t.InputSchema(), raw, ""); err != nil {
		return err
	}
	_, err := parsePlan(raw)
	return err
}

func parsePlan(raw json.RawMessage) (PlanProposal, error) {
	var p PlanProposal
	if err := json.Unmarshal(raw, &p); err != nil {
		return PlanProposal{}, err
	}
	p.Title, p.Plan = strings.Join(strings.Fields(p.Title), " "), strings.TrimSpace(p.Plan)
	if p.Plan == "" {
		return PlanProposal{}, errors.New("plan must not be empty")
	}
	if n := utf8.RuneCountInString(p.Plan); n > MaxPlanLength {
		return PlanProposal{}, fmt.Errorf("plan is %d characters; keep it within %d", n, MaxPlanLength)
	}
	if utf8.RuneCountInString(p.Title) > MaxPlanTitleLength {
		return PlanProposal{}, fmt.Errorf("title must contain at most %d characters", MaxPlanTitleLength)
	}
	return p, nil
}

func (t *SubmitPlan) Execute(ctx context.Context, raw json.RawMessage) (Result, error) {
	if t.Broker == nil {
		return Result{}, fmt.Errorf("%s is unavailable without an interactive user", SubmitPlanName)
	}
	plan, err := parsePlan(raw)
	if err != nil {
		return Result{}, err
	}
	callID := mcpobserve.MetadataFrom(ctx).ToolCallID
	if callID == "" {
		return Result{}, fmt.Errorf("%s requires a host-owned tool call ID", SubmitPlanName)
	}
	decision, err := t.Broker.ProposePlan(ctx, PlanRequest{CallID: callID, PlanProposal: plan})
	if err != nil {
		return Result{Text: err.Error()}, err
	}
	details := PlanDetails{CallID: callID, Title: plan.Title, Plan: plan.Plan, Mode: decision.Mode}
	if decision.Approved {
		details.Status = PlanApproved
		if edited := strings.TrimSpace(decision.Plan); edited != "" && edited != plan.Plan {
			details.Plan, details.Edited = edited, true
			return Result{Text: planApprovedText(decision, edited), Details: details}, nil
		}
		return Result{Text: planApprovedText(decision, ""), Details: details}, nil
	}
	// Not an error: the tool worked, and a person asking for changes is not a
	// failure for the stop-loss on failing tools to count.
	details.Status, details.Feedback = PlanRejected, decision.Feedback
	return Result{Text: planRejectedText(decision), Details: details}, nil
}

// planApprovedText is what the model reads on an approval. When the person
// changed the plan's text first, their version is in it: the plan the model
// submitted is no longer the one approved.
func planApprovedText(d PlanDecision, edited string) string {
	var sb strings.Builder
	sb.WriteString("The user approved this plan.")
	if edited != "" {
		sb.WriteString(" They edited it before approving: carry out their version below, not the one you submitted.")
	}
	if d.Mode != "" {
		fmt.Fprintf(&sb, " The approval mode is now %q.", d.Mode)
	}
	sb.WriteString(" Carry it out as approved. If it turns out the plan cannot work as written, stop and tell the user " +
		"instead of switching to a different one.")
	if edited != "" {
		sb.WriteString("\n\nThe plan as the user approved it:\n\n")
		sb.WriteString(edited)
	}
	return sb.String()
}

func planRejectedText(d PlanDecision) string {
	if strings.TrimSpace(d.Feedback) == "" {
		return "The user has not approved this plan and gave no reason. Do not start making changes. Ask what should " +
			"change, or revise the plan and submit it again."
	}
	return "The user has not approved this plan. They wrote:\n" + d.Feedback + "\n\nDo not start making changes. " +
		"Revise the plan to address this and submit it again."
}
