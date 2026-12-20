package agent

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
)

// Guards on the model's replies (llm/guard.go), and the reply after a
// background command (2026-11-19).
//
// Every request a run makes is watched as it streams: a line in another
// speaker's voice ends the reply before it, and a reply that falls into
// repeating itself is discarded and asked again, as the provider's own verdict
// is (cutoff.go).
//
// Bash's run_in_background starts a command and returns at once; the result
// arrives in the conversation as a <task-notification> message when the
// command exits (web/shell_job_notifications.go). The reply that started it
// has nothing left to do but say so. On 11-19 a glm-5.3 reply went on instead
// — "稍候。等待。等待。…", then a line "User: …" in the user's voice, then the
// grep, find and curl that line asked for — and spent 259k tokens of input on
// a request nobody made. The receipt now tells the model to end its reply
// (tools/shell_jobs.go). And from the receipt until a notification comes back
// into the run, each request's guard holds the visible text to bgTextBudget
// runes in all, ends a loop where it began instead of asking again, and sends
// the role stop words; a reply cut by it ends the run as an answer.

// bgTextBudget is how much visible text a run may write, in all, between
// starting a command in the background and hearing back from it.
const bgTextBudget = 400

// hostRepetitionNotice is the cut-off notice for a reply this host cut for
// repeating itself (cutoff.go has the provider's).
const hostRepetitionNotice = NoticePrefix + "Your previous reply was cut off because it had started repeating the same " +
	"output, and it has been discarded: none of its text or tool calls took effect. Continue the task from " +
	"where it stood before that reply. Do not regenerate the same output; approach that step differently, " +
	"for example by splitting it into smaller steps, or by writing long or heavily quoted content to a file " +
	"with a tool instead of spelling it out inline."

// backgroundWait is one run's watch on the commands it started in the
// background.
type backgroundWait struct {
	// waiting: a command this run started in the background has not reported
	// back into it yet.
	waiting bool
	// used is the visible text the run has written since, in runes.
	used int
}

// guard is the request's guard. A text-only rewrite of an answer the loop
// asked for (repairingFinal) has no budget: it is the answer again.
func (b *backgroundWait) guard(repairing bool) *llm.StreamGuard {
	g := &llm.StreamGuard{RoleLines: true, Repetition: true}
	if b.waiting && !repairing {
		g.TextBudget = max(1, bgTextBudget-b.used)
		g.EndOnRepetition = true
		g.StopWords = llm.RoleStopWords
	}
	return g
}

// replied counts a reply's visible text against the budget.
func (b *backgroundWait) replied(m llm.Message) {
	if b.waiting {
		b.used += utf8.RuneCountInString(m.Text())
	}
}

// started notes a batch whose results include a command started in the
// background: a receipt with a task id that is queued or running.
func (b *backgroundWait) started(results []llm.Block) {
	for _, r := range results {
		if r.Type != llm.BlockToolResult || r.IsError || len(r.Details) == 0 {
			continue
		}
		var d struct {
			TaskID     string `json:"task_id"`
			Background bool   `json:"background"`
			Status     string `json:"status"`
		}
		if json.Unmarshal(r.Details, &d) == nil && d.Background && d.TaskID != "" && (d.Status == "queued" || d.Status == "running") {
			b.waiting = true
		}
	}
}

// taskNotificationMarker opens the message a finished background command
// sends into the conversation (web/background.go).
const taskNotificationMarker = "<task-notification>"

// heard takes a message that came into the run: a background command's
// result lifts the watch, and the run may report it at whatever length.
func (b *backgroundWait) heard(m llm.Message) {
	if m.Role == llm.RoleUser && strings.HasPrefix(strings.TrimSpace(m.Text()), taskNotificationMarker) {
		b.waiting, b.used = false, 0
	}
}

// cutUsage stands in for the usage of a reply cut off before the provider
// reported any: the request as estimated, and the output that streamed.
func cutUsage(resp llm.Response, promptEstimate int64) llm.Usage {
	if resp.Usage != (llm.Usage{}) {
		return resp.Usage
	}
	return llm.Usage{
		Input:  promptEstimate,
		Output: (resp.Timing.TextBytes + resp.Timing.ThinkingBytes) / llm.BytesPerToken,
	}
}
