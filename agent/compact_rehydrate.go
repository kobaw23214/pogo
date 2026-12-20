package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Compaction rehydration: state the host holds exactly is carried across a
// compaction instead of being left to the summary.
//
// A summary is the right container for what happened and why. It is the wrong
// one for five things the transcript already holds verbatim, and which a
// paraphrase degrades in ways that are invisible until they cost something:
//
//   - loaded Skill instructions, which are rules to follow word for word. A
//     summary that drops or rewords one rule changes the work; and for a
//     Skill-bound group (skillview.go) the Skill's evidence is also what keeps
//     its tools declared.
//   - the latest task list, which is the plan's exact state.
//   - which files were written or edited, which a summary lists only as well
//     as the summariser remembered them.
//   - the shell commands that ran, which a summary paraphrases: a test
//     command recalled with one path or flag wrong still runs, and answers a
//     different question.
//   - the plan the user approved (plan mode, agent/plan.go), which is what
//     they agreed to, in those words. A plan that comes back reworded is a
//     different plan, and nobody approved that one.
//
// So the continuation carries them as the host has them: each restored Skill
// as its own explicit-invocation block (InputSkill, the same provenance a
// skill atom has), re-read through the registry's trusted Skill attribution
// or copied from the host-loaded atom; the task list, file paths, one-line
// commands with their exit status and the approved plan in a <restored_state>
// note after the summary. Claude Code's post-compaction re-injection of the
// plan, recent files and invoked skills is the same idea.
//
// Bounded, because the point is a smaller prompt: a Skill over
// rehydrateSkillBytes, or past rehydrateSkillTotalBytes together with newer
// ones, becomes a pointer to load it again rather than a truncated rule set,
// and CompactWithCommit drops restoration, all but the approved plan
// (onlyPlan), before refusing a compaction as not smaller. Anything still
// visible in the verbatim tail is not repeated.

const (
	// rehydrateSkillBytes bounds one restored Skill's text.
	rehydrateSkillBytes = 20 << 10
	// rehydrateSkillTotalBytes bounds all restored Skill text together.
	rehydrateSkillTotalBytes = 60 << 10
	// rehydrateMaxFiles bounds the modified-file list.
	rehydrateMaxFiles = 20
	// rehydrateRequestBytes bounds the person's later messages carried
	// verbatim, newest first. User text measured 0.4%–0.9% of the large
	// sessions in this project, so the bound is for pastes, not for talk.
	rehydrateRequestBytes = 24 << 10
	// rehydrateRequestMessageBytes is what a carried message is cut to when it
	// is cut. Such a message — a pasted log, say — keeps its start and its end;
	// the summary has the rest.
	rehydrateRequestMessageBytes = 4 << 10
	// rehydrateRequestWholeBytes is the longest message carried whole, while
	// the budget has room for it (boundRequests). A third of the budget: three
	// of them fit.
	rehydrateRequestWholeBytes = 8 << 10
	// rehydrateMaxCommands bounds the shell-command list, and
	// rehydrateCommandBytes the commands worth listing: one-line commands a
	// model would re-run verbatim. A script is not one; it stays the
	// summary's to describe.
	rehydrateMaxCommands  = 12
	rehydrateCommandBytes = 300
)

// shellCommand is one bash call the head made, as the model wrote it.
type shellCommand struct {
	// status is what the paired result says: "exit N", "timed out",
	// "background", "failed" or "ran" when the result has no details.
	status, workdir, command string
}

func (c shellCommand) key() string { return c.workdir + "\x00" + c.command }

// rehydration is the state one compaction carries over.
type rehydration struct {
	todos []tools.TodoItem
	// todosCleared says the newest list is an empty one. Only a compaction
	// aimed "from here" needs to say so (compact_at.go): its message sits
	// below older messages, and without the word an older list above it
	// would read as the list in force.
	todosCleared bool
	files        []string
	skills       []restoredSkill
	pointers     []restoredSkill
	// requests are the person's messages after the pinned opening request,
	// verbatim and oldest first; omitted counts the older ones the budget
	// dropped, across compactions.
	requests []string
	omitted  int
	// commands are the shell commands the head ran, newest first.
	commands []shellCommand
	// plan is the plan the user approved, when the tail does not hold it.
	plan *carriedPlan
	// live is what was still running in the background at liveAt, the moment
	// this was collected: commands and delegated agents (tools.LiveWork).
	// Unlike everything above it is not read from the transcript, and it is
	// never carried from one compaction to the next: each asks again.
	live   []tools.LiveWork
	liveAt time.Time
}

// carriedPlan is an approved plan as a compaction carries it: the text the
// user agreed to, exactly, and its title when it had one. Nothing else of the
// submit_plan call is kept — whether plan mode is on is not history's to say,
// the host works it out again at the start of every run.
type carriedPlan struct {
	title, text string
}

// restoredSkill is one Skill to restore (text set) or point to (location set).
type restoredSkill struct {
	name, location, text string
}

// droppable reports whether r holds anything the last fallback gives up:
// carried messages, or state other than an approved plan.
func (r rehydration) droppable() bool {
	return r.hasRequests() || r.todosKnown() || len(r.files) > 0 || len(r.commands) > 0 || len(r.skills) > 0 || len(r.pointers) > 0 ||
		len(r.live) > 0
}

// todosKnown reports whether r says what the task list is: its items, or
// that it is empty.
func (r rehydration) todosKnown() bool { return len(r.todos) > 0 || r.todosCleared }

// onlyPlan is the last fallback: everything given up except an approved plan.
//
// The plan stays because it is the one thing here the user agreed to, and
// because giving it up is never what makes a compaction worth doing. Its text
// is in the head being replaced — as the submit_plan call's argument, or in
// the note of the continuation before this one — so it weighs the same before
// and after. A compaction that only got smaller by losing the plan has saved
// nothing but the plan, and is better refused (ErrNotSmaller).
func (r rehydration) onlyPlan() rehydration { return rehydration{plan: r.plan} }

// noteEmpty reports whether there is anything for the <restored_state> note.
func (r rehydration) noteEmpty() bool {
	return !r.todosKnown() && len(r.files) == 0 && len(r.commands) == 0 && len(r.skills) == 0 && len(r.pointers) == 0 &&
		r.plan == nil && len(r.live) == 0
}

func (r rehydration) hasRequests() bool { return len(r.requests) > 0 || r.omitted > 0 }

// withoutSkillText keeps the note and turns every restored Skill into a
// pointer: the fallback when the full restoration would not shrink the prompt.
func (r rehydration) withoutSkillText() rehydration {
	out := rehydration{todos: r.todos, todosCleared: r.todosCleared, files: r.files, commands: r.commands,
		requests: r.requests, omitted: r.omitted, plan: r.plan, live: r.live, liveAt: r.liveAt}
	for _, s := range append(append([]restoredSkill(nil), r.skills...), r.pointers...) {
		if s.location != "" {
			out.pointers = append(out.pointers, restoredSkill{name: s.name, location: s.location})
		}
	}
	return out
}

// withoutRequests drops the person's later messages, the next fallback: the
// summary still describes them, only no longer word for word.
func (r rehydration) withoutRequests() rehydration {
	r.requests, r.omitted = nil, 0
	return r
}

// skillLoad is one piece of history evidence that a Skill's instructions
// entered the conversation.
type skillLoad struct {
	name, location string
	// text is the verbatim host-loaded instruction block of a skill atom;
	// empty when the Skill is re-read from its registered document instead.
	text string
	doc  tools.SkillDocument
	// readable marks doc as valid for SkillInvocation.
	readable bool
}

// skillLoads lists the Skills msgs loaded, oldest first, one entry per Skill
// name holding its newest evidence. The evidence is the same that loads a
// Skill-bound group (skillview.go), generalized to every registered Skill:
// a skill atom, a /skill expansion of a registered document, or a successful
// read of one. Text that merely looks like an invocation proves nothing and
// is not restored.
func (a *Agent) skillLoads(msgs []llm.Message) []skillLoad {
	var loads []skillLoad
	record := func(l skillLoad) {
		for i, seen := range loads {
			if seen.name == l.name {
				loads = append(loads[:i], loads[i+1:]...)
				break
			}
		}
		loads = append(loads, l)
	}
	reads := map[string]llm.Block{}
	for _, m := range msgs {
		for i, b := range m.Content {
			if _, retired := a.retiredSkillBlocks[&m.Content[i]]; retired {
				continue
			}
			switch b.Type {
			case llm.BlockToolUse:
				if b.Name == "read" && strings.Contains(string(b.Input), "SKILL.md") {
					reads[b.ID] = b
				}
			case llm.BlockToolResult:
				call, ok := reads[b.ToolUseID]
				if !ok || b.IsError || a.registry == nil {
					continue
				}
				for _, doc := range a.registry.SkillDocumentsLoadedByRead(call.Input, b.Details) {
					record(skillLoad{name: doc.Name, location: doc.Path, doc: doc, readable: true})
				}
			case llm.BlockText:
				if m.Role != llm.RoleUser {
					continue
				}
				name, location, isInvocation := parseSkillInvocation(strings.TrimSpace(b.Text))
				if b.InputSkill != "" {
					l := skillLoad{name: b.InputSkill, text: strings.TrimSpace(b.Text)}
					if isInvocation && name == b.InputSkill {
						l.location = location
					}
					if l.text != "" {
						record(l)
					}
					continue
				}
				if isInvocation && a.registry != nil {
					if doc, ok := a.registry.SkillDocumentAt(location); ok && doc.Name == name {
						record(skillLoad{name: name, location: doc.Path, doc: doc, readable: true})
					}
				}
			}
		}
	}
	return loads
}

// collectRehydration reads what the head holds and the tail does not. A head
// that starts with an earlier continuation also contributes that note's state
// where nothing newer replaced it, so repeated compactions keep it too: a task
// list nobody updated since, files modified and commands run before the first
// compaction, and Skills that were only pointed to. Restored Skill blocks need no such help;
// they are skill atoms, which skillLoads already reads.
//
// The approved plan follows the task list's rule, with ApprovedPlan deciding
// which plan that is: the newest one the user approved, which a later plan
// they turned down does not displace. So a tail that holds an approved plan
// needs nothing carried; otherwise the head's is carried, and a head with none
// of its own — including one whose only newer plan was rejected — keeps the one
// the earlier compaction carried.
func (a *Agent) collectRehydration(head, tail []llm.Message) rehydration {
	var r rehydration
	prev := previousRestoredState(head)
	r.live, r.liveAt = a.liveWork()
	if _, inTail := ApprovedPlan(tail); !inTail {
		if d, ok := ApprovedPlan(head); ok {
			r.plan = &carriedPlan{title: d.Title, text: d.Plan}
		} else {
			r.plan = prev.plan
		}
	}
	if _, inTail := newestTodoList(tail); !inTail {
		if todos, ok := newestTodoList(head); ok {
			r.todos = todos
		} else {
			r.todos = prev.todos
		}
	}
	// What an aimed compaction's message carries (compact_at.go) is carried on
	// when that message is in the head, and counts as still shown when it is
	// in the tail. In a conversation without one, both are empty.
	inHead, inTail := carriedBySpans(head), carriedBySpans(tail)
	tailFiles := modifiedFileSet(tail)
	for _, path := range inTail.files {
		tailFiles[path] = true
	}
	r.files = modifiedFiles(head, tailFiles)
	for _, path := range append(inHead.files, prev.files...) {
		if len(r.files) >= rehydrateMaxFiles {
			break
		}
		if !tailFiles[path] && !slices.Contains(r.files, path) {
			r.files = append(r.files, path)
		}
	}
	tailCommands := map[string]bool{}
	for _, c := range append(shellCommands(tail), inTail.commands...) {
		tailCommands[c.key()] = true
	}
	for _, c := range append(append(shellCommands(head), inHead.commands...), prev.commands...) {
		if len(r.commands) >= rehydrateMaxCommands {
			break
		}
		if !tailCommands[c.key()] && !slices.ContainsFunc(r.commands, func(seen shellCommand) bool { return seen.key() == c.key() }) {
			r.commands = append(r.commands, c)
		}
	}
	headLoads, tailLoads := a.skillLoads(head), a.skillLoads(tail)
	r.skills, r.pointers = a.restorableSkills(headLoads, tailLoads)
	known := map[string]bool{}
	for _, l := range append(headLoads, tailLoads...) {
		known[l.name] = true
	}
	for _, p := range inTail.pointers {
		known[p.name] = true
	}
	var carried []restoredSkill
	for _, p := range append(append([]restoredSkill(nil), prev.pointers...), inHead.pointers...) {
		if !known[p.name] {
			known[p.name] = true
			carried = append(carried, p)
		}
	}
	r.pointers = append(carried, r.pointers...)
	r.requests, r.omitted = laterRequests(head, prev)
	return r
}

// carriedBySpans is what the messages aimed compactions left in msgs carry of
// files, commands and Skill pointers, the newest such message first. The task
// list and the plan are not here: which of those is the newest is a question
// of position among the calls as well (newestTodoList, ApprovedPlan). Nor are
// the person's messages, which keep their place in the order (laterRequests).
func carriedBySpans(msgs []llm.Message) rehydration {
	var out rehydration
	for i := len(msgs) - 1; i >= 0; i-- {
		state, ok := spanState(msgs[i])
		if !ok {
			continue
		}
		out.files = append(out.files, state.files...)
		out.commands = append(out.commands, state.commands...)
		out.pointers = append(out.pointers, state.pointers...)
	}
	return out
}

// toolProtocolNoticePrefix opens the correction the loop injects after a
// malformed text tool call (llm.ToolProtocolIssue.Error). Every other
// harness-injected message wears a session.IsHarnessNotice prefix. The loop
// marks the correction as its own now (notify), and this is for the
// transcripts from before it did (harnessMessage).
const toolProtocolNoticePrefix = "tool protocol error ("

// laterRequests is what the person said after the pinned opening request, as
// they said it: the earlier continuation's carried messages, then every user
// message in the head that a person sent — typed text, steering, a skill atom
// as its marker — oldest first, bounded newest first. Harness notices and
// tool results are not the person's words. The tail is not read: it is kept
// verbatim anyway.
//
// This is constraint pinning in its plainest form. Only the opening request
// used to be pinned, so "do not touch vendor/" said halfway through a session
// existed after a compaction only if the summariser kept it — the loss the
// pinning study measured at 0% violations kept versus 30% lost.
func laterRequests(head []llm.Message, prev rehydration) ([]string, int) {
	requests, omitted := append([]string(nil), prev.requests...), prev.omitted
	start, pinned := 0, false
	if len(head) > 0 && isContinuation(head[0]) {
		// The opening request is the continuation's <original_request>, and
		// the continuation's own text is the summary's, not the person's.
		start, pinned = 1, true
	}
	for _, m := range head[start:] {
		if m.Role != llm.RoleUser {
			continue
		}
		if state, ok := spanState(m); ok {
			// An aimed compaction's message: its text is the summary's, and
			// the person's words it carried take their place in the order.
			requests = append(requests, state.requests...)
			omitted += state.omitted
			continue
		}
		words := strings.TrimSpace(userWords(m))
		if words == "" {
			continue
		}
		if !pinned {
			// The same message firstUserText pins.
			pinned = true
			continue
		}
		if harnessMessage(m) {
			continue
		}
		requests = append(requests, words)
	}
	return withinRequestBudget(requests, omitted)
}

// withinRequestBudget bounds the person's messages a compaction carries: each
// to its own length (boundRequests), then the newest that fit the budget. The
// second value is omitted plus how many older ones were left out.
func withinRequestBudget(requests []string, omitted int) ([]string, int) {
	boundRequests(requests)
	keep, total := len(requests), 0
	for i := len(requests) - 1; i >= 0; i-- {
		if total+len(requests[i]) > rehydrateRequestBytes {
			break
		}
		total += len(requests[i])
		keep = i
	}
	return requests[keep:], omitted + keep
}

// isContinuation reports whether m is the output of an earlier compaction,
// recognized like previousSummary does: by the fixed opening sentence.
func isContinuation(m llm.Message) bool {
	return m.Role == llm.RoleUser && strings.Contains(m.Text(), continuationOpening)
}

// boundRequests cuts the carried messages, in place, to what the block may
// hold. A message of up to rehydrateRequestMessageBytes is carried as it is. A
// longer one is cut to its start and end (boundedRequest), unless it is no
// longer than rehydrateRequestWholeBytes and the budget has room for all of
// it: then it is carried whole. Room goes to the shortest first, and among
// equals to the newest, so that as many messages as possible stay whole. Only
// when the cut messages are still too much together do the oldest go
// (laterRequests).
//
// Every long message used to be cut, whatever else was carried. On
// hard-longfeat-v4 (2026-11-15) the person pasted the minutes of a meeting,
// 5.1 KB of rules for work that came five messages later. 1.5 KB was cut from
// their middle, the paragraph on alerts among it, while the block held 8.5 KB
// of a 24 KB budget. From then on those rules existed only in the summary,
// each compaction wrote the summary again, and in five runs of sixteen one of
// them dropped the output file's name or the rule for new products; the work
// was then done to a name or a rule the model made up. With the minutes
// carried whole that happened in none of ten runs.
//
// The same runs are why a message that cannot be whole gets the old cut and no
// more. Sharing the spare budget among the long ones kept the minutes too (six
// of those ten runs), and filled the block to 23 KB where this fills it to
// 14.6: the other 8.6 KB, sent with every later request, was the middle of a
// 15 KB email and a 21 KB log that nothing afterwards needed. What a person
// writes to be followed is rarely that long, and what is that long is mostly
// material; where the line falls between them is a judgement, not a
// measurement.
func boundRequests(requests []string) {
	type long struct{ at, size int }
	var longs []long
	whole := make(map[int]string)
	total := 0
	for i, text := range requests {
		if len(text) > rehydrateRequestMessageBytes {
			longs = append(longs, long{i, len(text)})
			whole[i] = text
			requests[i] = boundedRequest(text)
		}
		total += len(requests[i])
	}
	sort.Slice(longs, func(a, b int) bool {
		if longs[a].size != longs[b].size {
			return longs[a].size < longs[b].size
		}
		return longs[a].at > longs[b].at
	})
	for _, l := range longs {
		grown := total - len(requests[l.at]) + l.size
		if l.size > rehydrateRequestWholeBytes || grown > rehydrateRequestBytes {
			break
		}
		requests[l.at], total = whole[l.at], grown
	}
}

// boundedRequest keeps a long message's start and end, cut on rune
// boundaries, with the size of what was left out in between.
func boundedRequest(text string) string {
	if len(text) <= rehydrateRequestMessageBytes {
		return text
	}
	head := runePrefix(text, rehydrateRequestMessageBytes*3/4)
	tail := runeSuffix(text, rehydrateRequestMessageBytes/8)
	return head + fmt.Sprintf("\n[… %d bytes omitted …]\n", len(text)-len(head)-len(tail)) + tail
}

func runePrefix(s string, n int) string {
	for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func runeSuffix(s string, n int) string {
	i := len(s) - n
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}

// restorableSkills splits the head's Skills that the tail does not show into
// restored text and pointers, newest first against the budgets, and returns
// both oldest first.
func (a *Agent) restorableSkills(loads, tailLoads []skillLoad) (restored, pointers []restoredSkill) {
	inTail := map[string]bool{}
	for _, l := range tailLoads {
		inTail[l.name] = true
	}
	type decision struct {
		skill   restoredSkill
		restore bool
	}
	decisions := make([]decision, len(loads))
	total := 0
	for i := len(loads) - 1; i >= 0; i-- {
		l := loads[i]
		if inTail[l.name] {
			continue
		}
		text := l.text
		if text == "" && l.readable {
			if invocation, err := a.registry.SkillInvocation(l.doc); err == nil {
				text = strings.TrimSpace(invocation)
			}
		}
		d := decision{skill: restoredSkill{name: l.name, location: l.location}}
		if text != "" && len(text) <= rehydrateSkillBytes && total+len(text) <= rehydrateSkillTotalBytes {
			d.skill.text, d.restore = text, true
			total += len(text)
		}
		decisions[i] = d
	}
	for i, d := range decisions {
		switch {
		case inTail[loads[i].name]:
		case d.restore:
			restored = append(restored, d.skill)
		case d.skill.location != "":
			pointers = append(pointers, d.skill)
		}
	}
	return restored, pointers
}

// modifiedFiles lists the paths of successful write and edit calls, newest
// first, without the ones in skip, up to rehydrateMaxFiles.
func modifiedFiles(msgs []llm.Message, skip map[string]bool) []string {
	failed := failedCalls(msgs)
	seen := map[string]bool{}
	var out []string
	for i := len(msgs) - 1; i >= 0 && len(out) < rehydrateMaxFiles; i-- {
		if msgs[i].Role != llm.RoleAssistant {
			continue
		}
		content := msgs[i].Content
		for j := len(content) - 1; j >= 0 && len(out) < rehydrateMaxFiles; j-- {
			path, ok := modifiedPath(content[j], failed)
			if !ok || seen[path] || skip[path] {
				continue
			}
			seen[path] = true
			out = append(out, path)
		}
	}
	return out
}

// modifiedFileSet is every path msgs modified.
func modifiedFileSet(msgs []llm.Message) map[string]bool {
	failed := failedCalls(msgs)
	out := map[string]bool{}
	for _, m := range msgs {
		for _, b := range m.Content {
			if path, ok := modifiedPath(b, failed); ok {
				out[path] = true
			}
		}
	}
	return out
}

// modifiedPath is the file a successful write or edit call named.
func modifiedPath(b llm.Block, failed map[string]bool) (string, bool) {
	if b.Type != llm.BlockToolUse || (b.Name != "write" && b.Name != "edit") || failed[b.ID] {
		return "", false
	}
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(b.Input, &args) != nil {
		return "", false
	}
	path := strings.TrimSpace(args.Path)
	return path, path != ""
}

func failedCalls(msgs []llm.Message) map[string]bool {
	failed := map[string]bool{}
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult && b.IsError {
				failed[b.ToolUseID] = true
			}
		}
	}
	return failed
}

// shellCommands lists the bash calls msgs made, newest first, each command
// and workdir once with its newest status, as the model wrote them. A call
// whose result is missing, a multi-line command and one over
// rehydrateCommandBytes are left out: the first has no outcome to report, the
// others are scripts, which nobody re-runs from a list.
func shellCommands(msgs []llm.Message) []shellCommand {
	results := map[string]llm.Block{}
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult {
				results[b.ToolUseID] = b
			}
		}
	}
	seen := map[string]bool{}
	var out []shellCommand
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != llm.RoleAssistant {
			continue
		}
		content := msgs[i].Content
		for j := len(content) - 1; j >= 0; j-- {
			b := content[j]
			if b.Type != llm.BlockToolUse || b.Name != "bash" {
				continue
			}
			result, ok := results[b.ID]
			var args struct {
				Command string `json:"command"`
				Workdir string `json:"workdir"`
			}
			if !ok || json.Unmarshal(b.Input, &args) != nil {
				continue
			}
			c := shellCommand{command: strings.TrimSpace(args.Command), workdir: strings.TrimSpace(args.Workdir)}
			if !listableCommand(c) || seen[c.key()] {
				continue
			}
			seen[c.key()] = true
			c.status = commandStatus(result)
			out = append(out, c)
		}
	}
	return out
}

// listableCommand reports whether c fits one note line that reads back as c:
// one line each, within the byte bound, and a workdir without the "] " that
// ends the bracket.
func listableCommand(c shellCommand) bool {
	return c.command != "" && len(c.command) <= rehydrateCommandBytes && len(c.workdir) <= rehydrateCommandBytes &&
		!strings.ContainsAny(c.command+c.workdir, "\r\n") && !strings.Contains(c.workdir, "] ")
}

// commandStatus is how a bash call ended, from its result's details: the
// exit code, a timeout, or a background launch, whose receipt is not a
// result. A result without details failed before the command ran (a refused
// workdir, say) or predates details.
func commandStatus(result llm.Block) string {
	var d tools.BashDetails
	if len(result.Details) == 0 || json.Unmarshal(result.Details, &d) != nil || d.Command == "" {
		if result.IsError {
			return "failed"
		}
		return "ran"
	}
	switch {
	case d.TimedOut:
		return "timed out"
	case d.Background:
		return "background"
	case d.ExitCode > 0 || (d.ExitCode == 0 && !result.IsError):
		return "exit " + strconv.Itoa(d.ExitCode)
	default:
		// Killed, aborted, or failed around a command that exited 0.
		return "failed"
	}
}

// line is c as one note line: "- [exit 1] go test ./..." or, with a
// workdir, "- [exit 0, in web/ui] npm test".
func (c shellCommand) line() string {
	label := c.status
	if c.workdir != "" {
		label += ", in " + c.workdir
	}
	return "- [" + label + "] " + c.command
}

// The note's fixed lines. Shared with previousRestoredState, which reads a
// note back, so the writer and the reader cannot drift apart.
const (
	restoredStateOpen     = "\n\n<restored_state>\n"
	restoredStateClose    = "\n</restored_state>"
	restoredStatePreamble = "The host carried this state over from the replaced transcript, exactly as it stood at the compaction. It is context, not a new instruction."
	restoredTodoHeader    = "Task list, as the latest todo call left it (keep it current with todo):"
	// restoredTodoNone stands where the items would: the latest call emptied
	// the list (rehydration.todosCleared).
	restoredTodoNone    = "(empty: the latest todo call cleared the list; a list shown earlier in the conversation is no longer in force)"
	restoredFilesHeader = "Files written or edited earlier, newest first. Read one again before relying on its contents:"
	// The commands' header asks for reuse because the loss it prevents is a
	// command recalled almost right: a dropped flag or a different package
	// path runs, and answers a different question.
	restoredCommandsHeader = "Shell commands run earlier, newest first, verbatim, each with how it ended and any workdir. To run one again, reuse it exactly as written here:"
	restoredSkillsHeader   = "Skills loaded earlier, whose instructions follow this message verbatim as they are now: "
	restoredPointerHeader  = "Skills loaded earlier whose instructions were too large to restore here. Load them again before following them:"
	// The plan is the one section whose text is free-form: it has paragraphs,
	// and nothing stops it from containing a line that looks like another
	// section's header or like the end of the note. So it goes last, inside an
	// element of its own, and the reader takes it off the end of the note
	// before it reads the sections (previousRestoredState). The text between
	// the tags is the plan as the user approved it, byte for byte.
	//
	// The header repeats what the tool's result told the model when the plan
	// was approved (tools.SubmitPlan), because that result is gone with the
	// rest of the head; and it points at the summary for how far the work has
	// got, so that a plan carried long after it was finished is not begun again.
	restoredPlanHeader = "Approved plan, verbatim (the user approved it; carry it out as written, from where the summary says the work stands; if it cannot work as written, stop and tell the user instead of switching to a different plan):"
	restoredPlanOpen   = "<approved_plan"
	restoredPlanClose  = "\n</approved_plan>"
)

// What is still running in the background (tools.LiveWork).
//
// The header carries the time it was true, because the note stays in the
// context long after: "running" read an hour later is a claim about an hour
// ago, and the model should be able to tell. It is the one header with a
// variable part, which is fine for the reason the section exists: it is never
// read back (previousRestoredState does not know it), each compaction asks the
// runners again.
const (
	restoredLiveHeader = "Still running in the background at %s, started earlier in this session. Each reports back by itself when it ends, as a message; do not start it again. To look at one before then, make the call in brackets with its id:"
	restoredLiveTime   = "2006-01-02 15:04"
	// rehydrateMaxLive bounds the list. The runners bound themselves well
	// below it (eight subagents; a handful of commands); this is the ceiling
	// for a host that does not.
	rehydrateMaxLive = 20
)

// liveWork asks every tool that keeps background work what is still going,
// oldest first, and says when it asked.
func (a *Agent) liveWork() ([]tools.LiveWork, time.Time) {
	now := time.Now
	if a.clock != nil {
		now = a.clock
	}
	var out []tools.LiveWork
	if a.registry != nil {
		for _, t := range a.registry.All() {
			// Only a tool the model is given: one that is registered but
			// never declared would name itself as the way to look.
			if l, ok := t.(tools.LiveWorkLister); ok && tools.Declared(t) {
				out = append(out, l.LiveWork()...)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	if len(out) > rehydrateMaxLive {
		// The newest: what was started last is what the work is about now.
		out = out[len(out)-rehydrateMaxLive:]
	}
	return out, now()
}

// liveWorkLine is one item of the list: `- command sh_1 [shell_task, action
// "output"], running since 14:38 in web/ui: npm run dev`. The start is a time of day when
// it was the same day as the note and a date and time otherwise.
func liveWorkLine(w tools.LiveWork, at time.Time) string {
	var b strings.Builder
	b.WriteString("- " + oneLine(w.Kind) + " " + oneLine(w.ID))
	if w.Look != "" {
		b.WriteString(" [" + oneLine(w.Look) + "]")
	}
	state := oneLine(w.State)
	if state == "" {
		state = "running"
	}
	b.WriteString(", " + state)
	if !w.StartedAt.IsZero() {
		layout := "15:04"
		if y, m, d := w.StartedAt.Date(); at.IsZero() || y != at.Year() || m != at.Month() || d != at.Day() {
			layout = restoredLiveTime
		}
		b.WriteString(" since " + w.StartedAt.Format(layout))
	}
	if w.Workdir != "" {
		b.WriteString(" in " + oneLine(w.Workdir))
	}
	what := oneLine(w.What)
	if len(what) > rehydrateCommandBytes {
		what = runePrefix(what, rehydrateCommandBytes) + "…"
	}
	return b.String() + ": " + what
}

// restoredPlanSection is how the plan's section begins inside a note. The
// sections before it hold one-line items only (a task, a path, a command that
// fits one line), so this sequence — a blank line, the header, the tag —
// cannot occur earlier than the plan itself.
const restoredPlanSection = "\n\n" + restoredPlanHeader + "\n" + restoredPlanOpen

// restoredPlanOpenRe reads the plan element's opening line.
var restoredPlanOpenRe = regexp.MustCompile(`^<approved_plan(?: title="([^"]*)")?>$`)

// attrUnquoter undoes quoteAttr, for a title read back out of a note. It is one
// pass over the text, so "&amp;lt;" comes back as the text "&lt;", not as "<".
var attrUnquoter = strings.NewReplacer("&quot;", `"`, "&lt;", "<", "&gt;", ">", "&amp;", "&")

// section is the plan's part of the note, from the blank line before its
// header to its closing tag.
func (p *carriedPlan) section() string {
	open := restoredPlanOpen + ">"
	if title := strings.TrimSpace(p.title); title != "" {
		open = restoredPlanOpen + ` title="` + quoteAttr(title) + `">`
	}
	return "\n\n" + restoredPlanHeader + "\n" + open + "\n" + p.text + restoredPlanClose
}

// readCarriedPlan reads a plan back from the part of a note that starts at
// its header. The text runs to the last closing tag, not the first: a plan may
// quote the tag, and nothing follows the plan in a note but the note's own end.
func readCarriedPlan(section string) *carriedPlan {
	_, rest, ok := strings.Cut(section, "\n")
	if !ok {
		return nil
	}
	open, text, ok := strings.Cut(rest, "\n")
	if !ok {
		return nil
	}
	m := restoredPlanOpenRe.FindStringSubmatch(open)
	end := strings.LastIndex(text, restoredPlanClose)
	if m == nil || end < 0 || text[:end] == "" {
		return nil
	}
	return &carriedPlan{title: attrUnquoter.Replace(m[1]), text: text[:end]}
}

// The carried messages' framing, shared with previousRestoredState for the
// same reason as the note's lines.
const (
	requestsOpen     = "<user_messages>\n"
	requestsEnd      = "\n</user_messages>"
	requestsPreamble = "The person's later messages from the replaced transcript, verbatim and oldest first, so the exact wording of their instructions survives. A request here may already be done (the summary says what is finished); a constraint or preference still holds unless a later message changed it."
	requestOpen      = "<message>\n"
	requestClose     = "\n</message>"
	requestsOmitted  = "[%d earlier message(s) omitted for length; the summary covers them.]"
)

var (
	requestsOmittedRe = regexp.MustCompile(`(?m)^\[(\d+) earlier message\(s\) omitted for length; the summary covers them\.\]$`)
	// A message quoting the framing's closing tags must not end its entry
	// early; previousRestoredState reverses the escape.
	requestEscaper   = strings.NewReplacer("</message>", `<\/message>`, "</user_messages>", `<\/user_messages>`)
	requestUnescaper = strings.NewReplacer(`<\/message>`, "</message>", `<\/user_messages>`, "</user_messages>")
)

// requestsBlock frames the person's later messages for continuationWith, or
// is "" when there are none.
func (r rehydration) requestsBlock() string {
	if !r.hasRequests() {
		return ""
	}
	var b strings.Builder
	b.WriteString(requestsOpen + requestsPreamble)
	if r.omitted > 0 {
		b.WriteString("\n\n" + fmt.Sprintf(requestsOmitted, r.omitted))
	}
	for _, text := range r.requests {
		b.WriteString("\n\n" + requestOpen + requestEscaper.Replace(text) + requestClose)
	}
	b.WriteString(requestsEnd + "\n\n")
	return b.String()
}

// previousRequests reads the carried messages back out of a continuation's
// text, from between the pinned request and the opening sentence.
func previousRequests(text string, opening int) (requests []string, omitted int) {
	region := text[:opening]
	if k := strings.Index(region, "\n</original_request>"); k >= 0 {
		region = region[k+len("\n</original_request>"):]
	}
	i := strings.Index(region, requestsOpen)
	if i < 0 {
		return nil, 0
	}
	body := region[i+len(requestsOpen):]
	if j := strings.Index(body, requestsEnd); j >= 0 {
		body = body[:j]
	}
	preamble := body
	if k := strings.Index(body, requestOpen); k >= 0 {
		preamble = body[:k]
	}
	if m := requestsOmittedRe.FindStringSubmatch(preamble); m != nil {
		omitted, _ = strconv.Atoi(m[1])
	}
	for rest := body; ; {
		k := strings.Index(rest, requestOpen)
		if k < 0 {
			break
		}
		rest = rest[k+len(requestOpen):]
		end := strings.Index(rest, requestClose)
		if end < 0 {
			break
		}
		requests = append(requests, requestUnescaper.Replace(rest[:end]))
		rest = rest[end+len(requestClose):]
	}
	return requests, omitted
}

// note is the <restored_state> block that follows the summary, or "".
func (r rehydration) note() string {
	if r.noteEmpty() {
		return ""
	}
	var b strings.Builder
	b.WriteString(restoredStateOpen + restoredStatePreamble)
	if len(r.todos) > 0 {
		b.WriteString("\n\n" + restoredTodoHeader + "\n")
		b.WriteString(tools.RenderTodos(r.todos))
	} else if r.todosCleared {
		b.WriteString("\n\n" + restoredTodoHeader + "\n" + restoredTodoNone)
	}
	if len(r.files) > 0 {
		b.WriteString("\n\n" + restoredFilesHeader)
		for _, path := range r.files {
			b.WriteString("\n- " + oneLine(path))
		}
	}
	if len(r.commands) > 0 {
		b.WriteString("\n\n" + restoredCommandsHeader)
		for _, c := range r.commands {
			b.WriteString("\n" + c.line())
		}
	}
	if len(r.skills) > 0 {
		names := make([]string, 0, len(r.skills))
		for _, s := range r.skills {
			names = append(names, s.name)
		}
		b.WriteString("\n\n" + restoredSkillsHeader + strings.Join(names, ", ") + ".")
	}
	if len(r.pointers) > 0 {
		b.WriteString("\n\n" + restoredPointerHeader)
		for _, s := range r.pointers {
			b.WriteString("\n- " + oneLine(s.name) + ": " + oneLine(s.location))
		}
	}
	if len(r.live) > 0 {
		b.WriteString("\n\n" + fmt.Sprintf(restoredLiveHeader, r.liveAt.Format(restoredLiveTime)))
		for _, w := range r.live {
			b.WriteString("\n" + liveWorkLine(w, r.liveAt))
		}
	}
	// Last, and not shortened: see restoredPlanHeader.
	if r.plan != nil {
		b.WriteString(r.plan.section())
	}
	b.WriteString(restoredStateClose)
	return b.String()
}

// todoLineRe reads one tools.RenderTodos line.
var todoLineRe = regexp.MustCompile(`^\d+\. \[([a-z_]+)\] (.+)$`)

// commandLineRe reads one shellCommand.line: the status (which never holds
// "," or "]"), the workdir when there was one, and the command.
var commandLineRe = regexp.MustCompile(`^- \[([^\],]+)(?:, in (.+?))?\] (.+)$`)

// previousRestoredState reads the note an earlier compaction left in a
// continuation, recognized the way previousSummary recognizes one: the fixed
// opening sentence first, then the note after the summary's end, so a
// <restored_state> tag inside the pinned request is never read as state.
func previousRestoredState(msgs []llm.Message) rehydration {
	if len(msgs) == 0 {
		return rehydration{}
	}
	r, _ := carriedBy(msgs[0], continuationOpening)
	return r
}

// carriedBy reads what m carries when a compaction wrote it with the given
// opening sentence — a continuation's, or the one an aimed compaction's
// message begins with (compact_at.go) — and reports whether it is such a
// message at all.
func carriedBy(m llm.Message, openingSentence string) (rehydration, bool) {
	var r rehydration
	if m.Role != llm.RoleUser || len(m.Content) == 0 || m.Content[0].Type != llm.BlockText {
		return r, false
	}
	text := m.Content[0].Text
	opening := strings.Index(text, openingSentence)
	if opening < 0 {
		return r, false
	}
	r.requests, r.omitted = previousRequests(text, opening)
	end := strings.Index(text[opening:], "\n</summary>")
	if end < 0 {
		return r, true
	}
	rest := text[opening+end:]
	i := strings.Index(rest, restoredStateOpen)
	if i < 0 {
		return r, true
	}
	body := rest[i+len(restoredStateOpen):]
	if p := strings.Index(body, restoredPlanSection); p >= 0 {
		// The plan is taken off the end first, by its own closing tag, so that
		// nothing in its text is read as a section or as the end of the note.
		r.plan = readCarriedPlan(body[p+len("\n\n"):])
		body = body[:p]
	} else if j := strings.Index(body, restoredStateClose); j >= 0 {
		body = body[:j]
	}
	for _, section := range strings.Split(body, "\n\n") {
		header, lines, _ := strings.Cut(section, "\n")
		switch header {
		case restoredTodoHeader:
			for _, line := range strings.Split(lines, "\n") {
				if m := todoLineRe.FindStringSubmatch(line); m != nil && validTodoStatus(m[1]) {
					r.todos = append(r.todos, tools.TodoItem{Task: m[2], Status: m[1]})
				}
			}
			r.todosCleared = len(r.todos) == 0 && strings.TrimSpace(lines) == restoredTodoNone
		case restoredFilesHeader:
			for _, line := range strings.Split(lines, "\n") {
				if path, ok := strings.CutPrefix(line, "- "); ok && strings.TrimSpace(path) != "" {
					r.files = append(r.files, path)
				}
			}
		case restoredCommandsHeader:
			for _, line := range strings.Split(lines, "\n") {
				if m := commandLineRe.FindStringSubmatch(line); m != nil {
					r.commands = append(r.commands, shellCommand{status: m[1], workdir: m[2], command: m[3]})
				}
			}
		case restoredPointerHeader:
			for _, line := range strings.Split(lines, "\n") {
				entry, ok := strings.CutPrefix(line, "- ")
				name, location, found := strings.Cut(entry, ": ")
				if name == retiredBackgroundSkill && retiredBackgroundSkillPath(location) {
					continue
				}
				if ok && found && name != "" && location != "" {
					r.pointers = append(r.pointers, restoredSkill{name: name, location: location})
				}
			}
		}
	}
	return r, true
}

func validTodoStatus(status string) bool {
	switch status {
	case tools.TodoPending, tools.TodoInProgress, tools.TodoCompleted, tools.TodoCancelled, tools.TodoBlocked:
		return true
	}
	return false
}

// skillBlocks are the restored Skills, each its own explicit-invocation block
// so interfaces show it as a Skill and skillview counts it as loaded. The
// separator leads because the wire joins a message's text blocks directly.
func (r rehydration) skillBlocks() []llm.Block {
	blocks := make([]llm.Block, 0, len(r.skills))
	for _, s := range r.skills {
		blocks = append(blocks, llm.Block{Type: llm.BlockText, Text: "\n\n" + s.text, InputSkill: s.name})
	}
	return blocks
}
