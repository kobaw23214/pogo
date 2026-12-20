package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"sync/atomic"

	"github.com/yosukeno/pogo/llm"
)

// Panics, and what a run does about one.
//
// A panic that nothing recovers ends the process. For a terminal session that
// is one person's run; for a server it is every account's: every conversation
// in flight, every background command, every workflow. And the things a run
// calls are many and not all small: several dozen tools, parsers fed with
// whatever a page or a file held, a gate that judges command lines a model
// wrote. One nil map in any of them used to be enough.
//
// There are three places a panic can surface in a run, and each is answered
// where it surfaces:
//
//   - Inside a tool (execute). That is the call's failure and nothing more: the
//     model gets an error result, the same as when the tool returns an error,
//     and decides what to do next. The loop's promise that a tool failure is
//     never fatal (tools.Tool) now covers the failures a tool did not see
//     coming.
//   - Around a tool, in the loop's own handling of its result (runToolCall).
//     Parallel calls run on goroutines of their own, where the run's guard
//     cannot reach; the call still has to come back with a result, because
//     every tool_use must be answered.
//   - Anywhere else on the run's goroutine (runMessage): the loop, the gate,
//     the model client. The run cannot go on from an unknown point, so it
//     ends, under a reason of its own (EndInternalError), and leaves the
//     conversation in a state the next run can start from.
//
// # What the run-level guard owes the conversation
//
// One thing above all: no tool call without a result. A provider refuses a
// history whose last tool_use is unanswered, which makes the conversation
// unusable from then on, and nothing else in this program repairs that — the
// loop keeps the pairing by construction (see the batch in runMessage). A
// panic between the model's reply entering the conversation and its results
// entering it is the one way to break it, so the guard answers every open
// call itself before it ends the run (settleOpenCalls). The answers say what
// is true: the call was not completed, and whether it ran is not known.
//
// # What is said, and to whom
//
// The panic's own words and its stack go to the host (PanicReport). The model
// and the interface get a fixed sentence. A panic value can quote whatever
// the code was holding when it failed, and neither a model's context nor a
// page is where that belongs.
//
// # What this does not cover
//
// A goroutine a tool starts for itself, and the host's own background work,
// are outside these guards: a panic there still ends the process. Fatal
// runtime errors (a concurrent map write, running out of memory, a stack
// overflow) cannot be recovered by anyone.
//
// # What recovering costs
//
// A lock taken without a deferred unlock, and held at the moment of the
// panic, stays held after the recovery, and whoever needs it next waits for
// good. The loop's own locks are released by defer or held only across plain
// assignments. Code a run calls into — a gate, a tool — is on its own for
// this, exactly as an HTTP handler is under net/http's recovery, which this
// program has always run with. It is the reason the host's background
// goroutines are not wrapped wholesale: more than half of the web package's
// critical sections unlock by hand, and a guard around them would trade a
// process that restarts for one that hangs.

// PanicReport is one recovered panic, as the host is told of it.
type PanicReport struct {
	// Where names what was running: "tool <name>", "the agent loop".
	Where string
	// Value is what was passed to panic.
	Value any
	// Stack is the panicking goroutine's stack, taken in the guard.
	Stack []byte
}

// panicReporter is where reports go; nil writes them to standard error.
var panicReporter atomic.Pointer[func(PanicReport)]

// SetPanicReporter sends recovered panics to f instead of standard error, for
// a host that has a log of its own. It returns a function that puts back what
// was there before. A nil f restores the default.
func SetPanicReporter(f func(PanicReport)) (restore func()) {
	var next *func(PanicReport)
	if f != nil {
		next = &f
	}
	prev := panicReporter.Swap(next)
	return func() { panicReporter.Store(prev) }
}

// reportPanic tells the host of a panic a guard has just recovered. It is
// called from inside the deferred function that recovered, which is what
// makes the stack the panicking one's.
func reportPanic(where string, value any) {
	report := PanicReport{Where: where, Value: value, Stack: debug.Stack()}
	if f := panicReporter.Load(); f != nil {
		// A reporter that panics must not undo the recovery it is reporting.
		defer func() { _ = recover() }()
		(*f)(report)
		return
	}
	fmt.Fprintf(os.Stderr, "pogo: recovered from a panic in %s: %v\n%s\n", where, value, report.Stack)
}

// errRunPanicked is the error of a run that ended on a panic of its own.
var errRunPanicked = errors.New("the host hit an internal error and stopped this run. " +
	"The conversation is intact: what had been done up to that point is kept, and a new message continues from there")

// toolPanicText is what the model is told of a call whose tool panicked.
//
// It says three things the model cannot know otherwise and has to act on: the
// failure was not in its arguments, so rewording them is not the fix; the tool
// may have got partway, so the state has to be looked at before trying again;
// and trying the same call again as it stands is the one move known not to
// work.
func toolPanicText(name string) string {
	return fmt.Sprintf("Tool %q stopped on an internal error in the host and did not finish. "+
		"This is not a problem with its arguments. What it changed before stopping is not known: "+
		"check the current state before running it again, and do not repeat the same call unchanged.", name)
}

// openCallText is what the model is told of a call the run-level guard had to
// answer for: the run stopped somewhere around it.
func openCallText(name string) string {
	return fmt.Sprintf("Tool call %q was not completed: the host stopped this run on an internal error. "+
		"Whether the call ran, and what it changed, is not known: check the current state before repeating it.", name)
}

// settleOpenCalls answers the tool calls of the conversation's last message
// when they have no results, and reports how many it answered.
//
// announced is how many of the conversation's messages the run has put on the
// event stream. A reply that entered the conversation and had not yet been
// announced is announced first, so that whoever saves the transcript as it
// goes (TurnPersister) sees the call before its results, as it would have.
func (a *Agent) settleOpenCalls(ctx context.Context, out chan<- Event, announced int) int {
	if len(a.messages) == 0 {
		return 0
	}
	at := len(a.messages) - 1
	last := a.messages[at]
	calls := last.ToolCalls()
	if last.Role != llm.RoleAssistant || len(calls) == 0 {
		return 0
	}
	if announced <= at {
		a.emit(ctx, out, Event{Kind: EventMessage, Message: last})
	}
	results := make([]llm.Block, len(calls))
	for i, call := range calls {
		results[i] = llm.Block{
			Type:      llm.BlockToolResult,
			ToolUseID: call.ID,
			Text:      openCallText(call.Name),
			IsError:   true,
		}
	}
	a.messages = append(a.messages, llm.Message{Role: llm.RoleUser, Content: results})
	a.emit(ctx, out, Event{Kind: EventToolResults, Message: a.messages[len(a.messages)-1]})
	return len(results)
}

// endAfterPanic ends a run whose goroutine panicked and was recovered, when
// the end is not yet on the stream.
//
// finish is the run's ordinary way out: it is taken when the run had not
// begun to end (ending is false) and it exists (a panic in the first lines of
// a run comes before it does). Otherwise, and when the ordinary way out
// panics in its turn, the run ends with the least that ends one.
func (a *Agent) endAfterPanic(ctx context.Context, out chan<- Event, ending bool, announced int, finish func(Event)) {
	if !ending && finish != nil && a.endOrdinarily(ctx, out, announced, finish) {
		return
	}
	// The least: closed to steering, what was steered and not delivered handed
	// back, and an end on the stream. Nothing here reads the state a panic
	// may have left half-written.
	var undelivered []string
	for _, m := range a.stopRunning() {
		if m.InboxID == "" {
			undelivered = append(undelivered, m.Text())
		}
	}
	a.emitFinal(out, Event{
		Kind: EventAgentEnd, EndReason: EndInternalError, StopReason: llm.StopError,
		Usage: a.usage, Err: errRunPanicked, Undelivered: undelivered,
	})
}

// endOrdinarily answers the open calls and takes the run's ordinary way out.
// It reports false when that panicked too, having put no end on the stream:
// finish sends its event last.
func (a *Agent) endOrdinarily(ctx context.Context, out chan<- Event, announced int, finish func(Event)) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			reportPanic("the agent loop, while ending a run that had panicked", r)
		}
	}()
	a.settleOpenCalls(ctx, out, announced)
	finish(Event{Kind: EventAgentEnd, EndReason: EndInternalError, StopReason: llm.StopError, Usage: a.usage, Err: errRunPanicked})
	return true
}
