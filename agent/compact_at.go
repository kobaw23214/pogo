package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// A compaction aimed at a message.
//
// The automatic compaction and /compact both decide for themselves what
// becomes the summary: all of the conversation, or all but its most recent
// part. Sometimes the person knows better. The opening stretch is where they
// set the work up — the requirements, the files that matter, what must not be
// touched — and what followed was a long detour whose detail nobody needs;
// or the other way round, the early exploration is spent and the last hour is
// what counts. So a compaction can be aimed at one of the person's own
// messages, in one of two directions (Claude Code's rewind menu has the same
// two, "Summarize from here" and "Summarize up to here"):
//
//   - CompactUpTo: everything before the message becomes the summary; the
//     message and what follows it stay as they are. This is the automatic
//     compaction's own shape with the cut where the person put it: the
//     continuation that carries the summary comes first, and the verbatim
//     part follows it.
//   - CompactFrom: everything before the message stays as it is; the message
//     and what follows it become the summary, which is one message at the end
//     (spanContinuation).
//
// Both go through the one compaction there is (compactShaped), so everything
// that holds for a compaction holds for these: the summary is written by the
// agent's own model, nothing is replaced unless the result is smaller and the
// replacement has been saved, and what the host holds exactly rides with the
// summary instead of being left to it (compact_rehydrate.go) — what the
// person said, word for word, the task list, the approved plan, the files
// written, the commands run, the Skills loaded.
//
// # The message in the middle
//
// CompactFrom leaves something no compaction left before: a compaction's
// message that is not the conversation's first. Everything that reads carried
// state has to know it, or the next compaction would lose what this one
// carried — the summary of a summary keeps the gist and drops the task list.
// So such a message is marked (llm.Message.CompactionSpan), and:
//
//   - the newest task list and the newest approved plan are found by position
//     among the calls that wrote them and the marked messages that carry them
//     (newestTodoList, ApprovedPlan);
//   - a later compaction that replaces a marked message takes over the
//     person's words, the files, the commands and the Skill pointers it
//     carried (collectRehydration);
//   - nothing takes its text for something the person typed
//     (llm.IsCompactionContinuation).
//
// The mark is a field only the host sets, not a sentence: in the middle of a
// conversation a message of the person's, or a tool's output, could repeat any
// sentence.

// CompactScope is which side of the message an aimed compaction summarises.
type CompactScope string

const (
	// CompactUpTo summarises what is before the message.
	CompactUpTo CompactScope = "upto"
	// CompactFrom summarises the message and what follows it.
	CompactFrom CompactScope = "from"
)

// ErrCompactAnchor is returned when a compaction is aimed at something that
// is not the start of a turn: a compaction may only be cut where a person
// spoke, which is also where every tool call before it has its result.
var ErrCompactAnchor = errors.New("a compaction can only be aimed at a message the person sent")

// ErrCompactScope is returned for a scope that is neither of the two.
var ErrCompactScope = errors.New("unknown compaction scope")

// spanOpening is the first sentence of the message CompactFrom leaves.
const spanOpening = llm.CompactionSpanOpening

// laterPartNote tells the summariser that what it was shown is not the whole
// session (summaryRequestFor).
const laterPartNote = "The transcript above is the later part of a longer session. The part before it is not shown to you: " +
	"it stays in the conversation exactly as it was, and your note will be read after it. So do not restate what " +
	"came before, and where the transcript relies on something established earlier, refer to it by name instead " +
	"of guessing at it. Cover everything from the first message shown here to the end."

// CompactAt replaces one side of the message at index at with a summary: the
// part before it (CompactUpTo) or the message and everything after it
// (CompactFrom). The caller contract, commit and instructions are
// CompactWithCommitInstructions'.
//
// at has to be a message the person sent that starts a turn. CompactFrom at
// the conversation's first message is the whole conversation, and takes the
// manual compaction's shape; CompactUpTo there has nothing to summarise.
func (a *Agent) CompactAt(ctx context.Context, at int, scope CompactScope, commit func([]llm.Message) error, instructions string) (CompactResult, error) {
	if scope != CompactUpTo && scope != CompactFrom {
		return CompactResult{}, fmt.Errorf("%w: %q", ErrCompactScope, scope)
	}
	return a.compactShaped(ctx, func(msgs []llm.Message, _ int64) (compactShape, error) {
		return aimedShape(msgs, at, scope)
	}, commit, instructions)
}

// CanCompactAt reports, without calling the model, whether CompactAt(at,
// scope) would get as far as writing a summary of msgs: nil, or the error it
// would refuse with first (ErrCompactScope, ErrCompactAnchor,
// ErrNothingToCompact). A caller that announces a compaction before running
// it asks this first, so that a request that could never be done is refused
// before anything is announced. CompactAt checks the same again on the
// messages it has when it runs.
func CanCompactAt(msgs []llm.Message, at int, scope CompactScope) error {
	if scope != CompactUpTo && scope != CompactFrom {
		return fmt.Errorf("%w: %q", ErrCompactScope, scope)
	}
	_, err := aimedShape(msgs, at, scope)
	return err
}

// aimedShape is where CompactAt cuts msgs, or why it cannot.
func aimedShape(msgs []llm.Message, at int, scope CompactScope) (compactShape, error) {
	if !aimable(msgs, at) {
		return compactShape{}, ErrCompactAnchor
	}
	if scope == CompactFrom {
		if !saidAnything(msgs[at+1:]) {
			// The message has had no answer: there is nothing after it
			// that a summary would be shorter than.
			return compactShape{}, ErrNothingToCompact
		}
		if at == 0 {
			return compactShape{cut: len(msgs)}, nil
		}
		return compactShape{cut: at, from: true}, nil
	}
	// Before it there has to be something that is not itself a summary.
	if at == 0 || (at == 1 && isContinuation(msgs[0])) {
		return compactShape{}, ErrNothingToCompact
	}
	return compactShape{cut: at}, nil
}

// aimable reports whether msgs[at] is a message a compaction can be cut at:
// one the person sent that begins a turn — not a carrier of tool results, not
// one of the loop's notices, not a compaction's own message — with every tool
// call before it answered, so that neither side of the cut holds half a pair.
func aimable(msgs []llm.Message, at int) bool {
	if at < 0 || at >= len(msgs) {
		return false
	}
	m := msgs[at]
	if m.Role != llm.RoleUser || m.CompactionSpan || isContinuation(m) || session.IsLoopNotice(m) {
		return false
	}
	said := false
	for _, b := range m.Content {
		switch b.Type {
		case llm.BlockToolResult:
			return false
		case llm.BlockText:
			said = said || strings.TrimSpace(b.Text) != ""
		case llm.BlockImage, llm.BlockFile:
			said = true
		}
	}
	if !said {
		return false
	}
	open := map[string]bool{}
	for _, earlier := range msgs[:at] {
		for _, b := range earlier.Content {
			switch b.Type {
			case llm.BlockToolUse:
				open[b.ID] = true
			case llm.BlockToolResult:
				delete(open, b.ToolUseID)
			}
		}
	}
	return len(open) == 0
}

// saidAnything reports whether the agent said or did anything in msgs.
func saidAnything(msgs []llm.Message) bool {
	for _, m := range msgs {
		if m.Role != llm.RoleAssistant {
			continue
		}
		for _, b := range m.Content {
			if b.Type == llm.BlockToolUse || (b.Type == llm.BlockText && strings.TrimSpace(b.Text) != "") {
				return true
			}
		}
	}
	return false
}

// spanContinuation is the message CompactFrom leaves after the messages it
// kept: the person's messages from the replaced part (rehydration's
// requestsBlock, already framed), then the summary.
//
// It follows the continuation's reasoning (continuationWith) where that
// applies and departs from it in one place. One user message, for the same
// reasons; the person's own words before the summary, for the same reason.
// There is no pinned request, because nothing has to be pinned: the opening
// request is still where it was, above this message, in a part of the
// conversation this compaction did not touch.
func spanContinuation(requests, summary string) string {
	var b strings.Builder
	b.WriteString(requests)
	b.WriteString(spanOpening + " " +
		"The messages above this one are as they were. What followed them is gone from your context, and the summary " +
		"below is now the only record of it available to you: treat anything not written here as something you need " +
		"to look up again rather than recall.\n\n<summary>\n")
	b.WriteString(summary)
	b.WriteString("\n</summary>")
	return b.String()
}

// omittedSpanTurnsNote is omittedTurnsNote for a summary of a later part: it
// is that part's first turns the summariser was not shown.
func omittedSpanTurnsNote(omitted int) string {
	if omitted <= 0 {
		return ""
	}
	return fmt.Sprintf("\n\n"+NoticePrefix+"The summary above was written without the first %d turn(s) of the part it replaces: "+
		"that part was too large to summarise in one request. It does not cover what was done in them.", omitted)
}

// isSpanSummary reports whether m is the message a CompactFrom left.
func isSpanSummary(m llm.Message) bool {
	return m.Role == llm.RoleUser && m.CompactionSpan
}

// spanState reads what a CompactFrom's message carries, and whether m is one.
func spanState(m llm.Message) (rehydration, bool) {
	if !isSpanSummary(m) {
		return rehydration{}, false
	}
	return carriedBy(m, spanOpening)
}

// collectSpanRehydration is collectRehydration for CompactFrom, where the
// part being replaced is the later one. That turns the question around.
// Replacing a head, state is carried unless the part that stays still shows
// it. Replacing a later part, whatever it holds is the newest there is — the
// latest task list, the plan approved last — and is carried whether or not
// the part that stays shows an older one; and what it does not hold needs no
// carrying, because the older state above is still the current one.
func (a *Agent) collectSpanRehydration(kept, span []llm.Message) rehydration {
	var r rehydration
	r.live, r.liveAt = a.liveWork()
	if d, ok := ApprovedPlan(span); ok {
		r.plan = &carriedPlan{title: d.Title, text: d.Plan}
	}
	if todos, ok := newestTodoList(span); ok {
		// A list the part cleared is carried as cleared: an older one above
		// would otherwise read as the list in force.
		r.todos, r.todosCleared = todos, len(todos) == 0
	}
	carried := carriedBySpans(span)
	r.files = modifiedFiles(span, nil)
	for _, path := range carried.files {
		if len(r.files) >= rehydrateMaxFiles {
			break
		}
		if !slices.Contains(r.files, path) {
			r.files = append(r.files, path)
		}
	}
	for _, c := range append(shellCommands(span), carried.commands...) {
		if len(r.commands) >= rehydrateMaxCommands {
			break
		}
		if !slices.ContainsFunc(r.commands, func(seen shellCommand) bool { return seen.key() == c.key() }) {
			r.commands = append(r.commands, c)
		}
	}
	spanLoads, keptLoads := a.skillLoads(span), a.skillLoads(kept)
	r.skills, r.pointers = a.restorableSkills(spanLoads, keptLoads)
	known := map[string]bool{}
	for _, l := range append(spanLoads, keptLoads...) {
		known[l.name] = true
	}
	var pointers []restoredSkill
	for _, p := range carried.pointers {
		if !known[p.name] {
			known[p.name] = true
			pointers = append(pointers, p)
		}
	}
	r.pointers = append(pointers, r.pointers...)
	r.requests, r.omitted = spanRequests(span)
	return r
}

// spanRequests are the person's messages in a part being replaced, for its
// summary's message to carry word for word: all of them — unlike a head's,
// none is pinned elsewhere — within the budget laterRequests keeps to.
func spanRequests(span []llm.Message) ([]string, int) {
	var requests []string
	omitted := 0
	for _, m := range span {
		if m.Role != llm.RoleUser {
			continue
		}
		if state, ok := spanState(m); ok {
			// An earlier aimed compaction's message inside this part: what it
			// carried of the person's words is carried on.
			requests = append(requests, state.requests...)
			omitted += state.omitted
			continue
		}
		words := strings.TrimSpace(userWords(m))
		if words == "" || harnessMessage(m) {
			continue
		}
		requests = append(requests, words)
	}
	return withinRequestBudget(requests, omitted)
}
