package agent

import (
	"strings"

	"github.com/yosukeno/pogo/llm"
)

// The material for a review someone asks for by hand (web/code_review.go):
// what a whole conversation has changed and run, and what its user asked —
// collected the way the reviewer at a run's finish collects one run's
// (finishreview.go), so that the two reviewers are shown the same kinds of
// facts. Nothing here is used on that path; it only reads.

// ConversationFacts is what a review of a conversation is shown.
type ConversationFacts struct {
	// Changes are every successful write and edit, oldest first, as the tools
	// recorded them.
	Changes []ReviewChange
	// Commands are the commands run, oldest first, with how each ended.
	Commands []ReviewCommand
	// Asked is everything the user said, oldest first, leaving out what the
	// harness put there in their role.
	Asked []string
	// Plan is the newest plan the user approved, if any.
	Plan string
	// TestFiles are the changed files that are test files by their names.
	TestFiles []string
}

// CollectConversationFacts reads a conversation's messages, oldest first.
// A call is paired with the results that answer it before the next message of
// the model's; a call with none (the conversation stopped under it) is left
// out, as the run's own collector leaves it out.
func CollectConversationFacts(msgs []llm.Message) ConversationFacts {
	var f reviewFacts
	for i, m := range msgs {
		if m.Role != llm.RoleAssistant {
			continue
		}
		calls := m.ToolCalls()
		if len(calls) == 0 {
			continue
		}
		var results []llm.Block
		for _, next := range msgs[i+1:] {
			if next.Role == llm.RoleAssistant {
				break
			}
			for _, b := range next.Content {
				if b.Type == llm.BlockToolResult {
					results = append(results, b)
				}
			}
		}
		f.observe(calls, results)
	}
	out := ConversationFacts{Changes: f.changes, Commands: f.commands}
	for _, m := range msgs {
		if m.Role != llm.RoleUser {
			continue
		}
		if text := strings.TrimSpace(m.Text()); text != "" && !harnessMessage(m) {
			out.Asked = append(out.Asked, text)
		}
	}
	if plan, ok := ApprovedPlan(msgs); ok {
		out.Plan = plan.Plan
	}
	seen := map[string]bool{}
	for _, c := range f.changes {
		if !seen[c.Path] && looksLikeTestFile(c.Path) {
			out.TestFiles = append(out.TestFiles, c.Path)
		}
		seen[c.Path] = true
	}
	return out
}
