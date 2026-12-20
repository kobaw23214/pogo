package agent

import "github.com/yosukeno/pogo/tools"

// Two sentences on trial (experiments.go). Each tells the model one true thing
// about how its context is managed that it is otherwise left to find out, and
// each is added only where it is true.

// recallHintText is what Experiments.RecallHint adds to the message a
// compaction leaves. A summary keeps the ids of the results the host saved,
// and the tool that reads them back is declared — but nothing after a
// compaction says that the two go together, and the measured habit of a model
// that has lost its transcript is to run the original call again.
const recallHintText = NoticePrefix + "The results of earlier tool calls that the host saved are still there. " +
	"tool_result(result_id=...) reads one back by the id the summary quotes; use it instead of repeating the call that produced it."

// recallHint is the hint as it follows the summary, or "" when the trial is
// off or the model has no tool to read a saved result with.
func (a *Agent) recallHint() string {
	if !a.experiments.RecallHint || !a.hasSchema(tools.ToolResultReadName) {
		return ""
	}
	return "\n\n" + recallHintText
}

// tidyHintText is what Experiments.TidyHint adds to the system prompt. Models
// that can see how full their context is have been observed to hurry a task to
// a close as it fills; this says there is no need.
const tidyHintText = "Your context is tidied automatically as this conversation grows: old tool output is cleared, and when " +
	"that is not enough the earlier conversation is replaced by a summary that keeps what the user asked and what was done. " +
	"A long conversation is therefore not a reason to stop early, to cut the work short, or to hand it back unfinished."

// tidyHint is the hint, or "" when the trial is off or nothing tidies this
// agent's context — in which case the sentence would not be true.
func (a *Agent) tidyHint() string {
	if !a.experiments.TidyHint || (a.contextEdit.Trigger <= 0 && a.compactCfg.Threshold <= 0) {
		return ""
	}
	return tidyHintText
}
