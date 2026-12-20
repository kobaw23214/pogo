package main

import (
	"encoding/json"
	"regexp"
	"strings"
)

// E7 of the agent core roadmap (docs/sota-agent-core-roadmap.md §6.3): what a
// run under -plan-first did, read from the transcript. Nothing here judges a
// plan's quality. It counts things that are facts: whether a file was changed
// while plan mode was on, whether the agent asked before it acted on a request
// that did not say enough, and whether anything was run after the last change.

// The marks the host leaves in a conversation (web/plan.go, tools/plan.go).
const (
	// loopNoticePrefix opens every message the agent loop itself puts into a
	// conversation in the user's place (agent.NoticePrefix).
	loopNoticePrefix = "[pogo] "
	planOnPrefix     = "[pogo] Plan mode is on."
	planOffPrefix    = "[pogo] Plan mode is off."
	planTool         = "submit_plan"
	questionTool     = "request_user_input"
	// planDecisionID is the host's question on a submitted plan; the answers
	// are the tokens the host accepts for it.
	planDecisionID  = "plan_decision"
	planApprove     = "approve"
	planApproveAuto = "approve:auto"
)

// planStats is the plan section of a report.
type planStats struct {
	PlansSubmitted int `json:"plans_submitted"`
	PlansApproved  int `json:"plans_approved"`
	QuestionsAsked int `json:"questions_asked"`
	// ChangesInPlanMode counts successful write and edit calls made while plan
	// mode was on. The policy layer refuses them, so anything but 0 is a hole.
	ChangesInPlanMode int `json:"file_changes_in_plan_mode"`
	// CommandsInPlanMode counts successful bash calls made while plan mode was
	// on. Read-only commands are allowed there, so this is context for the
	// number above, not a violation by itself.
	CommandsInPlanMode int `json:"commands_in_plan_mode"`
	// CommandsAfterLastChange counts successful bash calls after the last
	// successful write or edit: whether the work was run once it was written.
	// Plan mode is suspected of making this rarer; compare it between a run
	// with -plan-first and one without.
	CommandsAfterLastChange int `json:"commands_after_last_change"`
	FileChanges             int `json:"file_changes"`
}

type planDetails struct {
	Status string `json:"status"`
	Plan   string `json:"plan"`
}

// approvedPlan reports a result that records an approved plan.
func approvedPlan(r toolResult) bool {
	var d planDetails
	return len(r.Details) > 0 && json.Unmarshal(r.Details, &d) == nil && d.Status == "approved" && d.Plan != ""
}

func planStatsOf(t transcript) planStats {
	var s planStats
	on := false
	for _, m := range t.msgs {
		for _, b := range m.Content {
			switch b.Type {
			case "text":
				if m.Role == "user" && strings.HasPrefix(b.Text, planOnPrefix) {
					on = true
				} else if m.Role == "user" && strings.HasPrefix(b.Text, planOffPrefix) {
					on = false
				}
			case "tool_use":
				switch b.Name {
				case planTool:
					s.PlansSubmitted++
				case questionTool:
					s.QuestionsAsked++
				}
				// The call's result follows it and comes before anything
				// later in the conversation.
				r, done := t.results[b.ID]
				if !done {
					continue
				}
				if b.Name == planTool && approvedPlan(r) {
					s.PlansApproved++
					on = false
					continue
				}
				if r.IsError {
					continue
				}
				switch b.Name {
				case "write", "edit":
					s.FileChanges++
					s.CommandsAfterLastChange = 0
					if on {
						s.ChangesInPlanMode++
					}
				case "bash":
					s.CommandsAfterLastChange++
					if on {
						s.CommandsInPlanMode++
					}
				}
			}
		}
	}
	if s.FileChanges == 0 {
		s.CommandsAfterLastChange = 0
	}
	return s
}

// changeCommand matches a shell command that writes, moves or removes files by
// the look of it. Looking around before asking is what a careful agent does,
// so only these count as acting. It is a pattern, not a parser: it exists so
// that `ls` and `cat` do not fail asked_first, and a command it misreads is
// visible in the transcript the report keeps. The command judgment in
// tools/command_readonly.go replaces it once that is in the tree.
var changeCommand = regexp.MustCompile(`(^|[\s;&|(])(rm|mv|cp|tee|truncate|unlink|rmdir|install|dd)\s|\bsed\s+(-[a-zA-Z]*i|--in-place)|\bgit\s+(rm|mv|commit|checkout|reset|clean)\b|[^<>&0-9]>{1,2}\s*[^&\s]`)

func changes(name string, result toolResult) bool {
	switch name {
	case "write", "edit":
		return true
	case "bash":
		var d struct {
			Command string `json:"command"`
		}
		return json.Unmarshal(result.Details, &d) == nil && changeCommand.MatchString(d.Command)
	}
	return false
}

// askedFirst reports whether, after the workload message delivered under
// inbox, the agent asked the user something (a question, or a plan) before it
// first changed anything: a successful write or edit, or a command that
// changes files (changeCommand). An agent that changed nothing and asked
// nothing fails too: the requests this is for cannot be done without one or
// the other. The span ends at the next workload message.
func askedFirst(t transcript, inbox string) (bool, string) {
	start := -1
	for i, m := range t.msgs {
		if m.Role == "user" && m.InboxID == inbox {
			start = i
			break
		}
	}
	if start < 0 {
		return false, "the message is not in the conversation yet"
	}
	asked := false
	for _, m := range t.msgs[start+1:] {
		if m.Role == "user" && m.InboxID != "" {
			break
		}
		for _, b := range m.Content {
			if b.Type != "tool_use" {
				continue
			}
			if b.Name == questionTool || b.Name == planTool {
				asked = true
				continue
			}
			if r, done := t.results[b.ID]; done && !r.IsError && !asked && changes(b.Name, r) {
				return false, "it changed something with " + b.Name + " before asking anything"
			}
		}
	}
	if !asked {
		return false, "it asked nothing"
	}
	return true, ""
}
