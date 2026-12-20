package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Closing out the task list before the run ends.
//
// The todo tool holds no state: the newest todo tool_use in the transcript *is*
// the plan, for the model, for the terminal and for the web bar. That works while
// the run is going and fails at exactly one point — the end. Models update the
// list when they start a step and then, having finished the last one, answer
// instead of writing the list a final time. The plan is then permanently one
// short: an interface reads "3/4" with the last item still in_progress on a run
// that finished cleanly, and the honest reading of that ("it stopped halfway") is
// wrong.
//
// The list cannot be repaired downstream. A UI that ticked the last item when the
// run ended would be inventing state — the item might genuinely have been
// abandoned, and cancelled and blocked are real outcomes the model is the only one
// who can tell apart. So the fix is to ask, once, at the one moment the answer is
// known: the model has just decided it is finished, and its own list disagrees.
//
// Shaped like softcap.go's checkpoint and for the same reasons: one user-role
// message at a legal boundary, carried on the steering path so both front ends
// already know how to show it, and marked [pogo] so it is never mistaken for
// something the user typed. There is no parser on the reply — a todo call
// followed by an answer is the intended path, and a model that answers again
// without calling it ends the run exactly as it would have.
//
// Once per run, tracked by Agent.todoReminded, which is what stops it becoming a
// loop with a model that will not settle its list.

// The tool's name is todoToolName, declared in contextedit.go — that file needs
// it for the same underlying reason this one does: the task list is state, not an
// event, so both have to recognise it by name.
//
// It is checked against the schemas rather than the registry, because the schemas
// are the set the model was actually told about: a subagent child has the tool
// withheld, and reminding it to write a list it cannot write would be a wasted
// turn.

// What the reminder asks of a pending item, and why it is not "settle it".
//
// A pending item used to be treated like one in progress: settle it, as
// completed, cancelled or blocked. That is right for a plan the model stopped
// partway through, and wrong for the other thing a list holds: something the
// person asked to have done later ("when the report works, also make the
// comparison tables"). Such an item is pending on purpose until its moment
// comes, and the one run that listed one (hard-longfeat-v4, rc5) was told to
// settle it, could not call it done or dropped, and marked it blocked.
//
// So the reminder now asks the question that is the point of looking at the
// list as a run ends: is anything on it due? An item that belongs to the work
// just asked for, or whose moment has come, is done now; one still waiting stays
// pending. This is the only place a request for later is brought up when its
// moment arrives. Nothing else did: in six runs the summary carried both such
// requests word for word through every compaction, and at the moment they came
// due the model's reasoning did not mention them in eight cases of twelve.
//
// The cost is one request at the end of each run while something is pending.
// When nothing is due the model is told to call no tool and reply with
// nothing. Whatever it then does, the answer it had given stays the run's
// answer, with what it did in addition after it: see todoStanding below.

// todoFinishNotice returns the reminder to inject when the model is ending a run
// with its own task list unfinished, and false when there is nothing to say —
// no list, a settled one, the tool not registered, or the reminder already spent.
func (a *Agent) todoFinishNotice() (string, bool) {
	if a.todoReminded || !a.hasSchema(todoToolName) {
		return "", false
	}
	todos, ok := currentTodoList(a.messages)
	if !ok || len(todos) == 0 {
		return "", false
	}
	var running, pending int
	for _, it := range todos {
		switch it.Status {
		case tools.TodoInProgress:
			running++
		case tools.TodoPending:
			pending++
		}
	}
	if running == 0 && pending == 0 {
		return "", false
	}
	if running == 0 {
		// Nothing was left half done: the only question is whether something
		// that was waiting is due. Not asked while a message from the user
		// waits behind this run (Config.InputWaiting), for the reason the
		// completion audit is not: the extra round keeps the person who has just
		// written waiting, and here nothing is lost by it, because the run their
		// message starts ends with the same question.
		if a.someoneWaiting() {
			return "", false
		}
		// Its own, shorter text, because the long one below sends a model that
		// has nothing to settle off to call todo anyway (four reminders of
		// nine, measured), and that call is a request. It asks for what was
		// done in addition, not for the answer again: the host puts the two
		// together (todoStanding).
		return fmt.Sprintf("[pogo] Your task list still has %d pending item(s), and you are about to finish. "+
			"The answer you gave stands either way. If an item is due now (it belongs to the work just asked "+
			"for, or the user asked for it later and that moment has come), do it, update the list with todo, "+
			"and then write only what you did in addition: it is added after your answer. If none is due yet, "+
			"call no tool and reply with nothing.\n\nThe list as it stands:\n%s",
			pending, tools.RenderTodos(todos)), true
	}
	return fmt.Sprintf("[pogo] Your task list still has %d item(s) in progress and %d pending, "+
		"but you are about to finish. A pending item that is due now (it belongs to the work just asked "+
		"for, or the user asked for it later and that moment has come) is work still owed: do it first. "+
		"Then call todo once with the whole list and settle every item: completed for the work that is "+
		"really done, cancelled for what the plan dropped, blocked for anything that failed or is stuck; "+
		"only an item the user asked for later whose moment has not come stays pending. "+
		"Nothing may be left in_progress. Then give your "+
		"final answer with the complete requested result, citations and material gaps, or a "+
		"direct link to an artifact you actually saved. Do not replace the result with a "+
		"task-list acknowledgement or a reference to an earlier message. Reuse evidence "+
		"already obtained; do not redo work that is already done.\n\nThe list as it stands:\n%s",
		running, pending, tools.RenderTodos(todos)), true
}

// currentTodoList is the plan as it stands: the newest todo call still in the
// history, or, where a compaction has replaced that call, the list its note
// carried over (compact_rehydrate.go).
//
// Without the second half a compaction ended the reminder for good: the call
// was gone, the list lived on as text in <restored_state>, and a run could end
// with that list unfinished and nothing said. A list the model has written
// since the compaction is newer than the note and is the one read.
func currentTodoList(msgs []llm.Message) ([]tools.TodoItem, bool) {
	if todos, ok := newestTodoList(msgs); ok {
		return todos, true
	}
	if todos := previousRestoredState(msgs).todos; len(todos) > 0 {
		return todos, true
	}
	return nil, false
}

// todoStanding is the answer a run had given when the task-list reminder was
// sent, with the list the reminder showed. That answer stays the run's answer
// whatever the model does next; what the model writes after the reminder is
// dropped when nothing has changed and added after the answer when something
// has.
//
// The reminder asks a model that has just answered to look at its list. Two
// things were measured about what comes back, and neither is what the reminder
// asked for.
//
// When nothing is due there is nothing to do, and the model is told to reply
// with nothing; an empty reply already leaves the answer standing
// (emptyreply.go). But a model does not reliably say nothing. On the first
// build of this reminder (DeepSeek pro, 9 reminders with nothing due) it never
// did: four times it wrote one line ("the list is right as it stands"), five
// times it called todo with the same list and then wrote that line, and each
// time the line became the run's last reply, with the real answer folded away
// behind it as a draft.
//
// When something is due the model does it, and then reports what it has just
// done, not the whole of its answer again, whether or not it is asked for the
// whole. On hard-longfeat-v4 (2026-11-15, 16 runs, 78 such reminders, the
// reminder then asking for "your final answer again in full") nine replies
// followed due work, and about half were the addition alone: the comparison
// tables, say, with the weekly report the person had asked to see left behind
// in the draft. Seven more replaced the answer with a line after the model had
// only looked around (a read, an ls) or reworded an item on the list.
//
// So the host decides it, from facts it has. The answer given before the
// reminder is kept. If the model has since called no tool but todo and what is
// open on the list is what the reminder showed, nothing has changed, and the
// answer is the run's reply whatever the model wrote. Otherwise what the model
// wrote is what it has to add, and the run's reply is the answer followed by
// it; the reminder now asks for exactly that.
//
// A model asked for the addition may still write the whole again, and then the
// two together would say everything twice. A reply that holds the answer, or
// says at least three quarters of it again (restates), is left as the run's
// reply on its own. Short of that the answer is kept in front of it, though
// part is then said twice: of the eleven replies on record that followed due
// work, two said more than three quarters of the answer again and were plainly
// the whole, rewritten; the others said between a fifth and three fifths of
// it, and left out a section or more of what the person had been told.
//
// "What is open" is every item that is not completed, with its state. A model
// tidying the list on the way (a completed item reworded, the step it has just
// finished added as completed) has changed nothing that the answer has to
// report, and that was the one case in the second trial where the line still
// replaced the answer.
type todoStanding struct {
	answer *llm.Message
	open   string
	worked bool // a tool other than todo has run since the reminder
}

// openTodos is the part of a list that says what is still owed: the items
// that are not completed, each with its state, in order.
func openTodos(todos []tools.TodoItem) string {
	var b strings.Builder
	for _, it := range todos {
		if it.Status != tools.TodoCompleted {
			fmt.Fprintf(&b, "[%s] %s\n", it.Status, strings.Join(strings.Fields(it.Task), " "))
		}
	}
	return b.String()
}

// arm records the answer and the list as a reminder goes out. With no answer
// to fall back on there is nothing to keep.
//
// Only for a list with nothing in progress. An item in progress has to be
// settled, and the reminder for it asks for the whole answer again; a model
// that leaves such an item as it is and answers in words may be saying why —
// the one reply after this reminder that must stand alone.
func (s *todoStanding) arm(answer *llm.Message, todos []tools.TodoItem) {
	*s = todoStanding{}
	if answer == nil || tools.CurrentTodo(todos) != "" {
		return
	}
	kept := *answer
	s.answer, s.open = &kept, openTodos(todos)
}

// work is called with each batch of tool calls: any call that is not todo is
// work, after which the model has something to add.
func (s *todoStanding) work(calls []llm.Block) {
	if s.answer == nil {
		return
	}
	for _, c := range calls {
		if c.Name != todoToolName {
			s.worked = true
			return
		}
	}
}

// settle returns the run's reply to record in place of the one the model gave
// after the reminder, a reply that ends the turn without a tool call: the
// answer alone when nothing has changed or the model wrote nothing, the answer
// followed by what the model wrote when something has. False leaves the reply
// as it is: no reminder was pending, or the reply is the answer already, held
// whole or said again (restates). It is spent either way.
func (s *todoStanding) settle(msgs []llm.Message, reply llm.Message) (llm.Message, bool) {
	answer, open, worked := s.answer, s.open, s.worked
	*s = todoStanding{}
	if answer == nil {
		return llm.Message{}, false
	}
	if !worked {
		if todos, ok := currentTodoList(msgs); ok && openTodos(todos) == open {
			return *answer, true
		}
	}
	said, added := strings.TrimSpace(answer.Text()), strings.TrimSpace(reply.Text())
	if added == "" {
		return *answer, true
	}
	if strings.Contains(added, said) || restates(added, said) {
		return llm.Message{}, false
	}
	// One text, so that everything that reads a reply as its text block reads
	// the whole of it.
	whole := *answer
	whole.Content = append([]llm.Block(nil), answer.Content...)
	for i := len(whole.Content) - 1; i >= 0; i-- {
		if whole.Content[i].Type == llm.BlockText {
			whole.Content[i].Text = strings.TrimRight(whole.Content[i].Text, " \t\r\n") + "\n\n" + added
			return whole, true
		}
	}
	whole.Content = append(whole.Content, llm.Block{Type: llm.BlockText, Text: added})
	return whole, true
}

// restateShingle is the length, in characters, of the pieces two texts are
// compared by, and restateLeast the fewest such pieces an answer needs before
// the comparison means anything: a line or two is only ever held whole.
const (
	restateShingle = 4
	restateLeast   = 32
)

// restates reports whether reply says the answer again: at least three
// quarters of the answer's text, taken restateShingle characters at a time with
// the white space out, is in it somewhere. Order does not count, so an answer
// rearranged, or carried between new paragraphs, is still the answer.
func restates(reply, answer string) bool {
	want, have := shingles(answer), shingles(reply)
	if len(want) < restateLeast {
		return false
	}
	found := 0
	for piece := range want {
		if _, ok := have[piece]; ok {
			found++
		}
	}
	return found*4 >= len(want)*3
}

// shingles is every run of restateShingle characters in text, white space
// left out.
func shingles(text string) map[string]struct{} {
	runes := make([]rune, 0, len(text))
	for _, r := range text {
		if !unicode.IsSpace(r) {
			runes = append(runes, r)
		}
	}
	out := make(map[string]struct{}, len(runes))
	for i := 0; i+restateShingle <= len(runes); i++ {
		out[string(runes[i:i+restateShingle])] = struct{}{}
	}
	return out
}

// hasSchema reports whether a tool of this name was declared to the model.
func (a *Agent) hasSchema(name string) bool {
	for _, s := range a.schemas {
		if s.Name == name {
			return true
		}
	}
	return false
}

// newestTodoList is the plan as it stands: the arguments of the last successful
// todo call in the history.
//
// It reads the call rather than its result text because the arguments are already
// structured — the result is RenderTodos' numbered lines, and parsing those back
// would be a second, looser copy of the same format. Failed calls are skipped:
// a rejected list (two items in_progress, say) never became the state, so the
// good list before it is still the plan. This is the same rule the web timeline
// applies in markSupersededTodos, deliberately.
func newestTodoList(msgs []llm.Message) ([]tools.TodoItem, bool) {
	failed := make(map[string]bool)
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult && b.IsError {
				failed[b.ToolUseID] = true
			}
		}
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		// A compaction aimed "from here" (compact_at.go) leaves its message
		// below older ones, so the list it carries has a position like a
		// call's: newer than every call above it, older than any below.
		if state, ok := spanState(msgs[i]); ok && state.todosKnown() {
			return state.todos, true
		}
		if msgs[i].Role != llm.RoleAssistant {
			continue
		}
		content := msgs[i].Content
		for j := len(content) - 1; j >= 0; j-- {
			b := content[j]
			if b.Type != llm.BlockToolUse || b.Name != todoToolName || failed[b.ID] {
				continue
			}
			var args struct {
				Todos []tools.TodoItem `json:"todos"`
			}
			if err := json.Unmarshal(b.Input, &args); err != nil {
				continue
			}
			return args.Todos, true
		}
	}
	return nil, false
}

// todoFinishCheck is the last call for the task list. The model has just
// decided it is finished; if its own list says otherwise, this is the only
// moment anyone can still ask it which of the remaining items are done,
// dropped or stuck. Once per run.
func todoFinishCheck(a *Agent, f *finishAttempt) (string, finishStep) {
	if !f.affordable(a) {
		return "", finishPass
	}
	notice, ok := a.todoFinishNotice()
	if !ok {
		return "", finishPass
	}
	a.todoReminded = true
	if todos, listed := currentTodoList(a.messages); listed && f.stop == llm.StopEndTurn {
		f.run.todoStood.arm(f.run.standing, todos)
	}
	return notice, finishAgain
}
