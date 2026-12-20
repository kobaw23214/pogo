package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// The optional reviewer: a second pair of eyes on a run's changes before the
// run ends.
//
// The completion audit (verifyfinish.go) asks the model that did the work to
// check it. That is the cheap half. The other half is someone who did not do
// the work: a fresh agent with nothing of this conversation but the user's own
// words, the changes, the commands that were run and how they ended, and the
// one fact the host can state about tests — whether their files were touched.
// It reads the workspace and changes nothing. The loop only knows the hook;
// who answers it is the host's business (package review runs one).
//
// It is off unless a host turns it on, and bounded when it is: at most
// MaxFinishReviews rounds in a run, the second one over only what changed
// since the first. Its findings go back to the model as a notice, and the
// model, which knows what the user asked for and the reviewer may not, decides
// what to do with each. A reviewer that fails, by error or by an answer that
// is no verdict, changes nothing: the run ends as it would have without one.

// MaxFinishReviews is how many rounds of review one run gets. Two: the first
// catches what was missed, the second checks the fix, and past that the
// returns fall off while each round costs up to a reviewer's whole budget.
const MaxFinishReviews = 2

// FinishReviewer is the host's reviewer. client is the model the run itself is
// using. An error means "no opinion".
type FinishReviewer func(ctx context.Context, client llm.Client, req FinishReviewRequest) (FinishReviewVerdict, error)

// FinishReviewRequest is everything a reviewer is given. It is deliberately
// not the transcript: the reviewer is to judge the work, not be talked into it.
type FinishReviewRequest struct {
	// Round is 1 or 2.
	Round int `json:"round"`
	// Asked is the user's request and whatever they said afterwards in this
	// run, verbatim and in order.
	Asked []string `json:"asked"`
	// Plan is the plan the user approved in this run, as it was submitted,
	// when there is one. It is an agreement about this work, and the changes
	// are held to it together with the request: where the two differ, the
	// plan is what the user saw and approved.
	Plan string `json:"plan,omitempty"`
	// Changes are the file changes to look at this round: all of the run's on
	// round one, only those made since on round two.
	Changes []ReviewChange `json:"changes"`
	// Commands are the commands the run has run, oldest first, each with how
	// it ended.
	Commands []ReviewCommand `json:"commands,omitempty"`
	// TestFiles are the changed files that are test files by their names: the
	// one thing the host can say for certain about the tests.
	TestFiles []string `json:"test_files,omitempty"`
	// Earlier is what the round before found, on round two.
	Earlier string `json:"earlier,omitempty"`
}

// ReviewChange is one successful write or edit, as the tool recorded it.
type ReviewChange struct {
	Path string `json:"path"`
	// Patch is the change as a unified diff. Empty when the tool kept none
	// (TooBig), and the reviewer then reads the file.
	Patch  string `json:"patch,omitempty"`
	TooBig bool   `json:"too_big,omitempty"`
}

type ReviewCommand struct {
	Command string `json:"command"`
	// Status is "exit 0", "exit 1", "timed out", "background", "failed" or "ran".
	Status string `json:"status"`
}

type FinishReviewVerdict struct {
	Pass bool
	// Findings is what the reviewer wants looked at, one per line. Empty on a pass.
	Findings string
	// Usage is what the review cost, added to the run's.
	Usage llm.Usage
}

// FinishReview is the progress of one round, for an interface to show: a
// review can take a minute and nothing else happens meanwhile.
type FinishReview struct {
	Round int `json:"round"`
	// State is "started", "passed", "needs_work" or "failed".
	State string `json:"state"`
	// Files is how many changes the round looks at.
	Files      int    `json:"files"`
	Findings   string `json:"findings,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

const (
	FinishReviewStarted   = "started"
	FinishReviewPassed    = "passed"
	FinishReviewNeedsWork = "needs_work"
	FinishReviewFailed    = "failed"
)

// reviewFacts is what one run has done that a reviewer is shown.
type reviewFacts struct {
	changes  []ReviewChange
	commands []ReviewCommand
	// reviewed is how many of changes the last round saw.
	reviewed int
	rounds   int
	earlier  string
	// off is set when a reviewer failed: it is not asked again in this run.
	off bool
}

// observe records one batch in call order.
func (f *reviewFacts) observe(calls, results []llm.Block) {
	byID := make(map[string]llm.Block, len(results))
	failed := map[string]bool{}
	for _, r := range results {
		byID[r.ToolUseID] = r
		if r.IsError {
			failed[r.ToolUseID] = true
		}
	}
	for _, c := range calls {
		result, ok := byID[c.ID]
		if !ok {
			continue
		}
		if c.Name == commandTool {
			var d tools.BashDetails
			if len(result.Details) == 0 || json.Unmarshal(result.Details, &d) != nil || d.Command == "" {
				continue
			}
			status := commandStatus(result)
			if masker, masked := maskedCheck(d.Command); masked && status == "exit 0" {
				// The 0 is a filter's or a printer's (checkstatus.go): say so,
				// or a test run piped into tail reads as one that passed.
				status = "exit 0, which is the status of `" + masker + "` and not of what ran before it"
			}
			f.commands = append(f.commands, ReviewCommand{Command: d.Command, Status: status})
			continue
		}
		path, ok := modifiedPath(c, failed)
		if !ok {
			continue
		}
		// write and edit record the same three fields under the same names.
		var d struct {
			Patch  string `json:"patch"`
			Diff   string `json:"diff"`
			TooBig bool   `json:"too_big"`
		}
		_ = json.Unmarshal(result.Details, &d)
		patch := d.Patch
		if patch == "" {
			patch = d.Diff
		}
		f.changes = append(f.changes, ReviewChange{Path: path, Patch: patch, TooBig: d.TooBig})
	}
}

// due reports whether a round is owed: the reviewer has rounds left and there
// is something it has not seen.
func (f *reviewFacts) due() bool {
	return !f.off && f.rounds < MaxFinishReviews && len(f.changes) > f.reviewed
}

// request builds the next round's request.
func (f *reviewFacts) request(asked []string) FinishReviewRequest {
	req := FinishReviewRequest{
		Round: f.rounds + 1, Asked: asked, Earlier: f.earlier,
		Changes:  append([]ReviewChange(nil), f.changes[f.reviewed:]...),
		Commands: append([]ReviewCommand(nil), f.commands...),
	}
	seen := map[string]bool{}
	for _, c := range f.changes {
		if !seen[c.Path] && looksLikeTestFile(c.Path) {
			req.TestFiles = append(req.TestFiles, c.Path)
		}
		seen[c.Path] = true
	}
	return req
}

// settled records that a round ran over everything changed so far.
func (f *reviewFacts) settled(findings string) {
	f.rounds++
	f.reviewed = len(f.changes)
	f.earlier = findings
}

// askedIn collects what the user said in the run that began with first: that
// message and every later one that is theirs, leaving out tool results and
// everything the harness put there in the user's role — the loop's own notices
// and the host's (a finished background command or subagent arrives as a
// <task-notification>, and wakes a run of its own when nothing is running).
func askedIn(msgs []llm.Message, first string) []string {
	start := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == llm.RoleUser && msgs[i].Text() == first {
			start = i
			break
		}
	}
	if start < 0 {
		if first = strings.TrimSpace(first); first == "" || harnessWords(first) {
			return nil
		}
		return []string{first}
	}
	var asked []string
	for _, m := range msgs[start:] {
		if m.Role != llm.RoleUser {
			continue
		}
		text := strings.TrimSpace(m.Text())
		if text == "" || harnessMessage(m) {
			continue
		}
		asked = append(asked, text)
	}
	return asked
}

// harnessMessage reports a user-role message that no person wrote: one of the
// loop's notices, or what the host delivered as a task notification.
//
// The message's own word comes first (llm.Message.Origin): the loop marks what
// it writes and the host marks what a person sent, so a person's message that
// begins "[pogo] " is carried over as their words, and the tool-protocol
// correction is a notice without anything here knowing how it is worded. Only
// a message that says neither is read by its text — every transcript from
// before the mark, where the correction is told by its opening since it wears
// neither of the markers the others do.
func harnessMessage(m llm.Message) bool {
	switch m.Origin {
	case llm.OriginLoop:
		return true
	case llm.OriginPerson:
		return false
	}
	return harnessWords(m.Text())
}

// harnessWords is harnessMessage for a caller that holds only the text: a
// notice under either of the markers the session package keeps
// (session.IsHarnessNotice), or the tool-protocol correction, which wears
// neither.
func harnessWords(text string) bool {
	return session.IsHarnessNotice(text) || strings.HasPrefix(text, toolProtocolNoticePrefix)
}

// runOf returns the messages of the run that began with first: from the newest
// message of the user's that is it, to the end. None when it is not there, so
// that nothing from before the run is taken for part of it.
func runOf(msgs []llm.Message, first string) []llm.Message {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == llm.RoleUser && msgs[i].Text() == first {
			return msgs[i:]
		}
	}
	return nil
}

func finishReviewNotice(v FinishReviewVerdict, round int) string {
	last := ""
	if round >= MaxFinishReviews {
		last = " This was the last review of this run."
	}
	return fmt.Sprintf(NoticePrefix+"Review, round %d of %d: an independent reviewer looked at this run's changes. It saw the "+
		"user's request, the changes, the commands that were run and how they ended; it did not see your reasoning. "+
		"It found:\n\n%s\n\nGo through the findings. Fix the ones that are right. Where one is wrong, or is not what "+
		"the user asked for, do not change anything for it: say so in your answer and point at the evidence. Then "+
		"give your final answer in full.%s", round, MaxFinishReviews, strings.TrimSpace(v.Findings), last)
}

// reviewFinish runs one round. It returns the notice to give the model when
// the reviewer found something, and false when the run should end as it was
// going to: the reviewer passed the work, failed, or the run was cancelled.
func (a *Agent) reviewFinish(ctx context.Context, out chan<- Event, f *reviewFacts, first string) (string, bool) {
	req := f.request(askedIn(a.messages, first))
	// The plan approved in this run and no other: one approved for earlier
	// work in the conversation says nothing about what this run was to do.
	if plan, ok := ApprovedPlan(runOf(a.messages, first)); ok {
		req.Plan = plan.Plan
	}
	if len(req.Asked) == 0 && req.Plan == "" {
		// A run nobody asked for in words and that agreed no plan: one woken
		// by a notice of the loop's own, a finished background command, say.
		// There is nothing to hold the changes to, and a reviewer left to
		// guess the request reviews its guess. Not a round, and not a failure.
		return "", false
	}
	a.emit(ctx, out, Event{Kind: EventFinishReview, FinishReview: &FinishReview{Round: req.Round, State: FinishReviewStarted, Files: len(req.Changes)}})
	started := time.Now()
	verdict, err := a.finishReview(ctx, a.client, req)
	done := FinishReview{Round: req.Round, Files: len(req.Changes), DurationMS: time.Since(started).Milliseconds()}

	// Whatever came of it, it was paid for.
	a.usage.Input += verdict.Usage.Input
	a.usage.Output += verdict.Usage.Output
	a.usage.CacheRead += verdict.Usage.CacheRead
	a.usage.Reasoning += verdict.Usage.Reasoning
	a.delegated.Input += verdict.Usage.Input
	a.delegated.Output += verdict.Usage.Output
	a.delegated.CacheRead += verdict.Usage.CacheRead
	a.delegated.Reasoning += verdict.Usage.Reasoning

	switch {
	case err != nil || (!verdict.Pass && strings.TrimSpace(verdict.Findings) == ""):
		// No opinion. Not asked again in this run: a reviewer that could not
		// answer once is not worth a second wait.
		f.off = true
		done.State = FinishReviewFailed
		if err != nil {
			done.Error = err.Error()
		} else {
			done.Error = "the reviewer asked for changes and named none"
		}
		a.emit(ctx, out, Event{Kind: EventFinishReview, FinishReview: &done})
		return "", false
	case verdict.Pass:
		f.settled("")
		done.State = FinishReviewPassed
		a.emit(ctx, out, Event{Kind: EventFinishReview, FinishReview: &done})
		return "", false
	}
	f.settled(verdict.Findings)
	done.State, done.Findings = FinishReviewNeedsWork, strings.TrimSpace(verdict.Findings)
	a.emit(ctx, out, Event{Kind: EventFinishReview, FinishReview: &done})
	return finishReviewNotice(verdict, req.Round), true
}

// reviewerFinishCheck is the optional reviewer: someone who did not do the
// work looks at what this run changed. After the audit, which is the model
// checking itself and is cheaper; before the checks on the answer's text, for
// the same reason the audit is. A round that passes, or fails to produce a
// verdict, changes nothing.
//
// It is not held to the ceiling on finish reminders and does not count toward
// it. It has a ceiling of its own (MaxFinishReviews), and someone turned it on
// for this Agent: a reviewer that silently does not look, because the run was
// reminded of three other things first, is worse than one more round.
func reviewerFinishCheck(a *Agent, f *finishAttempt) (string, finishStep) {
	if a.finishReview == nil || !f.run.reviewed.due() || f.stop != llm.StopEndTurn || f.repairing ||
		!a.hasTurnCapacity(f.turn+1) {
		return "", finishPass
	}
	if reason, _ := a.checkBudgets(); reason != "" {
		return "", finishPass
	}
	if notice, ok := a.reviewFinish(f.ctx, f.out, &f.run.reviewed, f.first.Text()); ok {
		return notice, finishAgain
	}
	if f.ctx.Err() != nil {
		return "", finishAbort
	}
	return "", finishPass
}
