package agent

import (
	"context"
	"slices"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// The checks at the finish of a run.
//
// When the model gives an answer and calls no tool, the run would end on it.
// Before it does, the checks below look at the answer, one after another in a
// fixed order, and the first that has something to say sends the loop round
// once more with a notice. One per attempt to finish: the next attempt starts
// from the top of the list again. Most of them are also held to the ceiling
// on reminders a run may be given at its finish (maxFinishReminders, in
// verifyfinish.go); a check that is not says why where it is defined.
//
// The list used to be written out in the loop itself, eight blocks in a row
// that each lined up with a dozen of the run's variables. Each check is now a
// function in the file of the feature it belongs to, and what they keep for
// the run is in one place (finishRun). The loop has three of its own: the
// task list, the completion audit and the reviewer. The rest are a product's,
// and a host registers them (FinishCheck, Config.FinishChecks): the reminder
// for an unsaved Office document (OfficeFinishCheck), registered by the Web
// host whose conversations edit them, and the checks on an answer's evidence
// and citations (EvidenceFinishChecks), registered by every host whose runs
// read saved results or cite their sources.
//
// None that is held to the ceiling is sent without a turn and a budget left
// to act on it (finishAttempt.affordable): the next pass through the loop
// would end the run as a turn-limit or budget failure, and the answer just
// given would be reported as "stopped without a final answer". The two
// text-only rewrites, of quotations and of citations, are not held to the
// budget there: they carry their fallback through that check at the top of
// the loop.

// finishStep is what a check makes of an attempt to finish.
type finishStep int

const (
	// finishPass: nothing to say. The next check looks; after the last one,
	// the run ends on the answer.
	finishPass finishStep = iota
	// finishAgain: the loop goes round once more, with the check's notice.
	finishAgain
	// finishAbort: the run ends here as stopped. The reviewer says this when
	// the run was cancelled while it looked.
	finishAbort
)

// finishCheck is one check in the list.
type finishCheck struct {
	// name says which check it is, in tests.
	name string
	// order places it in the list (FinishCheck.Order).
	order int
	// counted checks are asked only while the run has room for another
	// reminder (finishReminders.room), and a notice from one counts toward
	// the ceiling.
	counted bool
	check   func(a *Agent, f *finishAttempt) (notice string, step finishStep)
}

// Where the checks stand, lowest first. The order: the unsaved document and
// the task list, whose settling can be the missing work itself; the completion
// audit, where the model checks its own change; the reviewer, someone else
// checking it, which costs more; and then the checks on the answer's text,
// which belong on the answer given after any verification: what it claims
// against what was read, its verbatim quotations, its citations, and a report
// built on repeated reads. Of these the loop has the task list, the audit and
// the reviewer; the others are registered by the host at their places. A
// host's check takes its place among them by its Order; one with the same
// Order as a built-in one comes after it.
const (
	// FinishOrderDocument is the place of the reminder for an unsaved Office
	// document (OfficeFinishCheck), which a host registers; FinishOrderCoverage
	// to FinishOrderReport are those of the checks on evidence and citations
	// (EvidenceFinishChecks).
	FinishOrderDocument = 100
	FinishOrderTasks    = 200
	FinishOrderAudit    = 300
	FinishOrderReview   = 400
	FinishOrderCoverage = 500
	FinishOrderQuote    = 600
	FinishOrderCitation = 700
	FinishOrderReport   = 800
)

// builtinFinishChecks are the checks the loop has of its own.
var builtinFinishChecks = []finishCheck{
	{name: "tasks", order: FinishOrderTasks, counted: true, check: todoFinishCheck},
	{name: "audit", order: FinishOrderAudit, counted: true, check: completionAuditCheck},
	{name: "review", order: FinishOrderReview, check: reviewerFinishCheck},
}

// FinishCheck is a check a host adds to the finish of its Agent's runs. It
// keeps to the rules of the built-in reminders: it is asked only when the
// model's answer ended normally (end_turn) and the run has a turn and a budget
// left to act on a notice, one notice goes out per attempt to finish, and each
// counts toward the ceiling a run's finish is held to (maxFinishReminders). A
// FinishCheck belongs to one Agent: what it keeps is that Agent's.
type FinishCheck struct {
	// Name names it, in FinishCheckNames.
	Name string
	// Order places it among the built-in checks (FinishOrderTasks and the rest).
	Order int
	// BeginRun, if set, is called as each run starts, before anything else
	// the run does: what the check kept from the run before is to go.
	BeginRun func()
	// ToolResult, if set, is told of each tool call the run carries out, with
	// the tool's own result. Calls that run side by side may report at once.
	ToolResult func(tool string, res tools.Result)
	// Check is asked about the answer the run would end on. A notice sends the
	// model round once more with it; "" lets the next check look.
	Check func(ctx context.Context, answer llm.Message) string

	// own is the check of one this package provides for hosts to register
	// (EvidenceFinishChecks): it reads the run's own state, and keeps its own
	// conditions in place of the ones above.
	own func(a *Agent, f *finishAttempt) (string, finishStep)
}

// orderFinishChecks is the list for an Agent: the built-in checks and the
// host's, each in its place.
func orderFinishChecks(host []FinishCheck) []finishCheck {
	checks := slices.Clone(builtinFinishChecks)
	for _, c := range host {
		checks = append(checks, hostFinishCheck(c))
	}
	slices.SortStableFunc(checks, func(a, b finishCheck) int { return a.order - b.order })
	return checks
}

// hostFinishCheck is a host's check as the list asks it.
func hostFinishCheck(c FinishCheck) finishCheck {
	if c.own != nil {
		return finishCheck{name: c.Name, order: c.Order, counted: true, check: c.own}
	}
	return finishCheck{name: c.Name, order: c.Order, counted: true, check: func(a *Agent, f *finishAttempt) (string, finishStep) {
		if c.Check == nil || f.stop != llm.StopEndTurn || !f.affordable(a) {
			return "", finishPass
		}
		if notice := c.Check(f.ctx, f.answer); notice != "" {
			return notice, finishAgain
		}
		return "", finishPass
	}}
}

// beginFinishChecks tells the host's checks a run is starting.
func (a *Agent) beginFinishChecks() {
	for _, c := range a.hostFinish {
		if c.BeginRun != nil {
			c.BeginRun()
		}
	}
}

// finishToolResult tells the host's checks of a tool call the run carried out.
func (a *Agent) finishToolResult(tool string, res tools.Result) {
	for _, c := range a.hostFinish {
		if c.ToolResult != nil {
			c.ToolResult(tool, res)
		}
	}
}

// FinishCheckNames names the checks at the finish of this Agent's runs, in
// the order they look.
func (a *Agent) FinishCheckNames() []string {
	names := make([]string, len(a.finishChecks))
	for i, c := range a.finishChecks {
		names[i] = c.name
	}
	return names
}

// finishAttempt is one attempt to finish: the answer, and what a check reads
// to decide on it.
type finishAttempt struct {
	ctx context.Context
	out chan<- Event
	// first is the message that started the run.
	first llm.Message
	// turn is the turn that gave the answer, and stop why the model stopped.
	turn int
	stop llm.StopReason
	// answer is the reply the run would end on.
	answer llm.Message
	// repairing is set when the answer is the text-only rewrite of an earlier
	// one, of its citations or its quotations.
	repairing bool
	run       *finishRun
}

// affordable reports whether the run has a turn and a budget left to act on a
// notice.
func (f *finishAttempt) affordable(a *Agent) bool {
	if !a.hasTurnCapacity(f.turn + 1) {
		return false
	}
	reason, _ := a.checkBudgets()
	return reason == ""
}

// runFinishChecks asks the checks in order. The first with a notice has it
// sent, and is counted if it is held to the ceiling.
func (a *Agent) runFinishChecks(f *finishAttempt) finishStep {
	for _, c := range a.finishChecks {
		if c.counted && !f.run.reminders.room() {
			continue
		}
		notice, step := c.check(a, f)
		switch step {
		case finishAgain:
			if c.counted {
				f.run.reminders.sent++
			}
			a.notify(f.ctx, f.out, notice)
			return finishAgain
		case finishAbort:
			return finishAbort
		}
	}
	return finishPass
}

// finishRun is what one run keeps for the checks at its finish, and for the
// rewrites and checkpoints they lead to. It starts empty with the run. A
// message the user sends while the run is going starts the answer and its
// evidence over (runMessage, where steering lands); the counts, the audit's
// and the reviewer's facts stay.
type finishRun struct {
	// reminders is how many the run has been given at its finish
	// (verifyfinish.go).
	reminders finishReminders
	// standing is the answer the model has given in this run, kept while one
	// of the reminders may still send it round again. An empty reply to such a
	// reminder leaves it standing (emptyreply.go).
	standing *llm.Message
	// todoStood is the answer the task-list reminder found, kept through
	// whatever the reminder leads to (todofinish.go, todoStanding).
	todoStood todoStanding
	// verify is what this run changed and whether anything was run since, for
	// the completion audit (verifyfinish.go).
	verify verifyFinish
	// reviewed is what a reviewer is shown of this run, and how many rounds
	// it has had (finishreview.go).
	reviewed reviewFacts

	// The checks on the answer's evidence and citations.

	// evidence is what the run has read of saved results (evidence_coverage.go).
	evidence *evidenceLedger
	// citationReads are the labels of what the run read, for the citation
	// check (citecheck.go); citationMaterial is what those reads gave the
	// model, and citationAsked what the person said in the run, for telling
	// an answer that restates the material from one that only reports,
	// suggests or asks (citecheck_restated.go).
	citationReads    []string
	citationMaterial citationMaterial
	citationAsked    []string
	// coveragePending is set from the coverage checkpoint's notice until the
	// next request is sent; coverageAnswer is the complete JSON answer the
	// checkpoint was sent for, which a reply that drops part of it does not
	// replace.
	coveragePending bool
	coverageAnswer  *llm.Message
	// quoteRetried is set once the quotation check has sent an answer back;
	// quoteFallback and citationFallback are the answers that stand if the
	// text-only rewrite of their quotations or citations is turned down.
	quoteRetried                    bool
	quoteFallback, citationFallback *llm.Message
	// lastQuoteCheck and lastQuoteRepair are the latest quotation check and
	// rewrite, for the event that ends the run.
	lastQuoteCheck  *EvidenceQuoteCheck
	lastQuoteRepair *EvidenceQuoteRepairStatus
	// repeatedMCPReads are the run's repeated reads of an MCP server, and
	// mcpReportReviewed is set once a report built on them has been sent back
	// for review (mcpguide.go).
	repeatedMCPReads  mcpReadRepeats
	mcpReportReviewed bool
}
