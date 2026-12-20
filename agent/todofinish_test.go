package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// todoTurn is an assistant response that writes a task list.
func todoTurn(items string) llm.Response {
	return llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{
			Type:  llm.BlockToolUse,
			ID:    "todo1",
			Name:  "todo",
			Input: json.RawMessage(`{"todos":` + items + `}`),
		}}},
		StopReason: llm.StopToolUse,
	}
}

func answerTurn(text string) llm.Response {
	return llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: text}}},
		StopReason: llm.StopEndTurn,
	}
}

func steerTexts(events []Event) []string {
	var out []string
	for _, e := range events {
		if e.Kind == EventSteer {
			out = append(out, e.Text)
		}
	}
	return out
}

// The case this exists for: the model works through its list, finishes the last
// step, and answers without writing the list again. The run would otherwise end
// with an item still in_progress, which every interface reads — correctly, given
// what it is told — as a run that stopped halfway.
func TestUnfinishedTodoListGetsOneReminderBeforeTheRunEnds(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{
		todoTurn(`[{"task":"a","status":"completed"},{"task":"b","status":"in_progress"}]`),
		answerTurn("all done"),
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Todo{})})

	events := drain(a.Run(context.Background(), "go"))

	steers := steerTexts(events)
	if len(steers) != 1 {
		t.Fatalf("got %d steering messages, want exactly 1: %q", len(steers), steers)
	}
	// The count is what makes the message actionable rather than a nag, and the
	// prefix is what marks it as the harness talking rather than the user.
	for _, want := range []string{"[pogo]", "1 item(s) in progress", "in_progress"} {
		if !strings.Contains(steers[0], want) {
			t.Errorf("reminder does not mention %q: %s", want, steers[0])
		}
	}
	// Three calls: the list, the premature answer, and the turn the reminder
	// bought. Any more would mean the reminder fired twice.
	if got := c.callCount(); got != 3 {
		t.Errorf("model calls = %d, want 3", got)
	}
}

// A settled list is the common case and must cost nothing: no extra turn, no
// message in the transcript.
func TestSettledTodoListEndsTheRunImmediately(t *testing.T) {
	for _, tc := range []struct {
		name  string
		items string
	}{
		{"all completed", `[{"task":"a","status":"completed"},{"task":"b","status":"completed"}]`},
		// Cancelled and blocked are outcomes, not unfinished work: the plan dropped
		// one item and one failed, and asking the model to settle either again would
		// be asking it to change an answer it already gave.
		{"cancelled counts as settled", `[{"task":"a","status":"completed"},{"task":"b","status":"cancelled"}]`},
		{"blocked counts as settled", `[{"task":"a","status":"blocked"}]`},
		{"cleared list", `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeClient{responses: []llm.Response{todoTurn(tc.items), answerTurn("done")}}
			a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Todo{})})

			events := drain(a.Run(context.Background(), "go"))

			if steers := steerTexts(events); len(steers) != 0 {
				t.Errorf("got a reminder for a settled list: %q", steers)
			}
			if got := c.callCount(); got != 2 {
				t.Errorf("model calls = %d, want 2", got)
			}
		})
	}
}

// A run that never wrote a list has nothing to settle, and a subagent child has
// the tool withheld — reminding either would spend a turn asking for something
// that cannot happen.
func TestNoTodoListMeansNoReminder(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{answerTurn("done")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Todo{})})

	if steers := steerTexts(drain(a.Run(context.Background(), "go"))); len(steers) != 0 {
		t.Errorf("got a reminder with no list in the transcript: %q", steers)
	}
}

func TestReminderIsSkippedWhenTheToolIsNotRegistered(t *testing.T) {
	a := newWithEvidence(Config{Client: &fakeClient{}, Registry: tools.NewRegistry(&fakeTool{name: "noop"})})
	a.messages = []llm.Message{todoTurn(`[{"task":"a","status":"in_progress"}]`).Message}

	if notice, ok := a.todoFinishNotice(); ok {
		t.Errorf("notice for an agent without the todo tool: %q", notice)
	}
}

// A rejected write never became the state — the list it carried was refused
// before it ran — so the good list before it is still the plan. Getting this
// wrong would mean reminding the model about items it had already settled.
func TestNewestTodoListIgnoresFailedWrites(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.Block{{
			Type: llm.BlockToolUse, ID: "good", Name: "todo",
			Input: json.RawMessage(`{"todos":[{"task":"kept","status":"completed"}]}`),
		}}},
		{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "good", Text: "ok"}}},
		{Role: llm.RoleAssistant, Content: []llm.Block{{
			Type: llm.BlockToolUse, ID: "bad", Name: "todo",
			Input: json.RawMessage(`{"todos":[{"task":"rejected","status":"in_progress"}]}`),
		}}},
		{Role: llm.RoleUser, Content: []llm.Block{{
			Type: llm.BlockToolResult, ToolUseID: "bad", IsError: true, Text: "at most one task may be in_progress",
		}}},
	}

	todos, ok := newestTodoList(msgs)
	if !ok || len(todos) != 1 || todos[0].Task != "kept" {
		t.Fatalf("newestTodoList = %+v (ok=%v), want the list before the rejected write", todos, ok)
	}
}

// A request for later is pending on purpose. The reminder asks whether its
// moment has come instead of telling the model to settle it, and says that
// nothing has to be written again when it has not.
func TestReminderAsksWhetherAPendingItemIsDue(t *testing.T) {
	a := newWithEvidence(Config{Registry: tools.NewRegistry(&tools.Todo{})})
	a.messages = []llm.Message{todoTurn(`[{"task":"a","status":"completed"},{"task":"After the report works: make the comparison tables","status":"pending"}]`).Message}

	notice, ok := a.todoFinishNotice()
	if !ok {
		t.Fatal("no reminder for a list with a pending item")
	}
	for _, want := range []string{"still has 1 pending item(s)", "that moment has come", "The answer you gave stands either way",
		"write only what you did in addition", "call no tool and reply with nothing",
		"2. [pending] After the report works: make the comparison tables"} {
		if !strings.Contains(notice, want) {
			t.Errorf("reminder does not say %q: %s", want, notice)
		}
	}
}

// The model had answered, the reminder asked whether anything on the list was
// due, and it came back with nothing: the answer it gave is the run's answer,
// and the run costs the one extra request and no second copy of the answer.
func TestNothingDueLeavesTheAnswerStanding(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{
		todoTurn(`[{"task":"When everything works: write the README","status":"pending"}]`),
		answerTurn("the step asked for is done"),
		{Message: llm.Message{Role: llm.RoleAssistant}, StopReason: llm.StopEndTurn},
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Todo{})})

	events := drain(a.Run(context.Background(), "go"))

	if steers := steerTexts(events); len(steers) != 1 {
		t.Fatalf("got %d reminders, want 1: %q", len(steers), steers)
	}
	if got := c.callCount(); got != 3 {
		t.Errorf("model calls = %d, want 3", got)
	}
	last := a.messages[len(a.messages)-1]
	if last.Role != llm.RoleAssistant || last.Text() != "the step asked for is done" {
		t.Errorf("the run ended on %q, want the answer given before the reminder", last.Text())
	}
	for _, e := range events {
		if e.Kind == EventAgentEnd && e.EndReason != EndCompleted {
			t.Errorf("end reason = %q, want completed", e.EndReason)
		}
	}
}

// After a compaction the todo call is gone and the list lives on as text in
// the note the host left (compact_rehydrate.go). It is still the plan: a run
// that ends with it unfinished is reminded like any other, and a list written
// since the compaction is the one that counts.
func TestReminderReadsTheListACompactionCarried(t *testing.T) {
	carried := rehydration{todos: []tools.TodoItem{
		{Task: "build the report", Status: tools.TodoCompleted},
		{Task: "When everything works: write the README", Status: tools.TodoPending},
	}}
	first := llm.UserText(continuationWith("make a report tool", "", "## 1. What was asked\nA report tool.") + carried.note())
	a := newWithEvidence(Config{Registry: tools.NewRegistry(&tools.Todo{})})
	a.messages = []llm.Message{first, llm.UserText("run everything once more"), answerTurn("all four commands pass").Message}

	notice, ok := a.todoFinishNotice()
	if !ok || !strings.Contains(notice, "2. [pending] When everything works: write the README") {
		t.Fatalf("no reminder for the list a compaction carried (ok=%v): %s", ok, notice)
	}

	a.messages = append(a.messages, todoTurn(`[{"task":"When everything works: write the README","status":"completed"}]`).Message)
	if notice, ok := a.todoFinishNotice(); ok {
		t.Errorf("reminded about the carried list after a newer one settled it: %s", notice)
	}
}

// toolTurn is an assistant response that makes one tool call.
func toolTurn(id, name, input string) llm.Response {
	return llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{
			Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(input),
		}}},
		StopReason: llm.StopToolUse,
	}
}

// lastReply is the text of the run's last assistant message.
func lastReply(a *Agent) string {
	for i := len(a.messages) - 1; i >= 0; i-- {
		if a.messages[i].Role == llm.RoleAssistant {
			return a.messages[i].Text()
		}
	}
	return ""
}

// The answer given before the reminder stays the run's answer. What happened
// since decides what is done with the reply that follows, not what the model
// wrote: with nothing changed it is dropped (a model told to reply with nothing
// writes a line instead, and that line must not become the reply the person
// reads), and with something changed it is what the model has to add, and goes
// after the answer (a model that has done one more thing reports that thing,
// and must not leave the answer behind in a draft).
func TestAfterTheReminderTheAnswerStandsAndWhatWasDoneIsAdded(t *testing.T) {
	const waiting = `[{"task":"When everything works: write the README","status":"pending"}]`
	const done = `[{"task":"When everything works: write the README","status":"completed"}]`
	nothing := llm.Response{Message: llm.Message{Role: llm.RoleAssistant}, StopReason: llm.StopEndTurn}
	for _, tc := range []struct {
		name  string
		after []llm.Response // what the model does once reminded
		want  string
	}{
		{"a line saying nothing is due", []llm.Response{answerTurn("The list is right as it stands.")}, "the step is done"},
		{"the same list written again, then that line", []llm.Response{
			toolTurn("t2", "todo", `{"todos":`+waiting+`}`), answerTurn("The pending item still waits."),
		}, "the step is done"},
		{"the same list written again, then nothing", []llm.Response{
			toolTurn("t2", "todo", `{"todos":`+waiting+`}`), nothing,
		}, "the step is done"},
		{"the list tidied, nothing open changed", []llm.Response{
			toolTurn("t2", "todo", `{"todos":[{"task":"the step, with its option","status":"completed"},{"task":"When everything works: write the README","status":"pending"}]}`),
			answerTurn("The step is done; the README still waits."),
		}, "the step is done"},
		{"an open item changed", []llm.Response{
			toolTurn("t2", "todo", `{"todos":`+done+`}`), answerTurn("The README is written as well."),
		}, "the step is done\n\nThe README is written as well."},
		{"due work was done", []llm.Response{
			toolTurn("w1", "noop", `{}`), toolTurn("t2", "todo", `{"todos":`+done+`}`), answerTurn("I also wrote the README, as agreed.\n"),
		}, "the step is done\n\nI also wrote the README, as agreed."},
		{"the model looked around and wrote a line", []llm.Response{
			toolTurn("w1", "noop", `{}`), answerTurn("None of the remaining items are due yet."),
		}, "the step is done\n\nNone of the remaining items are due yet."},
		{"due work was done and nothing said", []llm.Response{
			toolTurn("w1", "noop", `{}`), toolTurn("t2", "todo", `{"todos":`+done+`}`), nothing,
		}, "the step is done"},
		{"the reply holds the answer already", []llm.Response{
			toolTurn("w1", "noop", `{}`), answerTurn("Everything, once more: the step is done, and the README is written."),
		}, "Everything, once more: the step is done, and the README is written."},
		// Too short an answer to call anything a rewrite of it: only holding
		// it whole counts.
		{"a few words of the answer come back", []llm.Response{
			toolTurn("w1", "noop", `{}`), answerTurn("The step is done and so is the README."),
		}, "the step is done\n\nThe step is done and so is the README."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeClient{responses: append([]llm.Response{
				toolTurn("t1", "todo", `{"todos":`+waiting+`}`),
				answerTurn("the step is done"),
			}, tc.after...)}
			a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Todo{}, &fakeTool{name: "noop"})})

			events := drain(a.Run(context.Background(), "go"))

			if steers := steerTexts(events); len(steers) != 1 {
				t.Fatalf("got %d reminders, want 1: %q", len(steers), steers)
			}
			if got := lastReply(a); got != tc.want {
				t.Errorf("the run ended on %q, want %q", got, tc.want)
			}
			if got, want := c.callCount(), 2+len(tc.after); got != want {
				t.Errorf("model calls = %d, want %d", got, want)
			}
			// The reply is one text, whatever was put together.
			last := a.messages[len(a.messages)-1]
			texts := 0
			for _, b := range last.Content {
				if b.Type == llm.BlockText {
					texts++
				}
			}
			if last.Role != llm.RoleAssistant || texts > 1 {
				t.Errorf("the run's reply has %d text blocks, want one", texts)
			}
		})
	}
}

// The answer is the one in force when the reminder went out, and it is kept
// once: a second run in the same conversation starts clean.
// A model that does the due item and then writes its whole answer again, in
// other words here and there, has given the answer: putting the first one in
// front of it would say everything twice. A reply that leaves a good part of
// the answer out is an addition, and the answer stays in front.
func TestAnAnswerWrittenAgainStandsOnItsOwn(t *testing.T) {
	const waiting = `[{"task":"When everything works: write the README","status":"pending"}]`
	const done = `[{"task":"When everything works: write the README","status":"completed"}]`
	const answer = "The alerts command is done and it runs.\n\n" +
		"- weekly/alerts.py compares this week with the week before, by category.\n" +
		"- A fall of more than 15% is reported; for baby goods the line is 20%.\n" +
		"- Products launched less than 28 days ago are left out of both weeks.\n\n" +
		"Result for W20250212: four categories, written to out/alerts-W20250212.txt.\n" +
		"All 48 tests pass."
	const rewritten = "The alerts command is done and it runs, and with the whole tool finished I wrote the README as agreed.\n\n" +
		"- weekly/alerts.py compares this week with the week before, by category.\n" +
		"- A fall of more than 15% is reported; for baby goods the line is 20%.\n" +
		"- Products launched less than 28 days ago are left out of both weeks.\n" +
		"- weekly/README.md now has the section on definitions for finance.\n\n" +
		"Result for W20250212: four categories, written to out/alerts-W20250212.txt. All 48 tests pass."
	const addition = "With the whole tool finished I wrote weekly/README.md as agreed: a section on definitions " +
		"for finance, covering amounts, dates, test rows, the week, stores, categories and the alert lines.\n\n" +
		"Result for W20250212: four categories, written to out/alerts-W20250212.txt. All 48 tests pass."
	for _, tc := range []struct {
		name, reply, want string
	}{
		{"the whole answer again with the new part in it", rewritten, rewritten},
		{"the new part, with the result repeated", addition, answer + "\n\n" + addition},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeClient{responses: []llm.Response{
				toolTurn("t1", "todo", `{"todos":`+waiting+`}`),
				answerTurn(answer),
				toolTurn("w1", "noop", `{}`),
				toolTurn("t2", "todo", `{"todos":`+done+`}`),
				answerTurn(tc.reply),
			}}
			a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Todo{}, &fakeTool{name: "noop"})})

			drain(a.Run(context.Background(), "go"))

			if got := lastReply(a); got != tc.want {
				t.Errorf("the run ended on\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

// What "says it again" is measured by: three quarters of the answer's text,
// wherever it sits in the reply, and never for an answer of a line or two.
func TestRestates(t *testing.T) {
	answer := strings.Repeat("The report is written to out/report.csv, ten categories by revenue. ", 3) +
		"Stores are in out/stores.csv, S08 counted with S07."
	for _, tc := range []struct {
		name, reply string
		want        bool
	}{
		{"the answer itself", answer, true},
		{"the answer between new paragraphs", "Also done: the comparison.\n\n" + answer + "\n\nNothing else is open.", true},
		{"the answer with its lines in another order", "Stores are in out/stores.csv, S08 counted with S07. " +
			strings.Repeat("The report is written to out/report.csv, ten categories by revenue. ", 3), true},
		{"the answer laid out differently", strings.ReplaceAll(answer, ". ", ".\n\n"), true},
		{"half of it", answer[:len(answer)/2], false},
		{"something else of the same length", strings.Repeat("The comparison is in out/compare, before and after the changes. ", 4), false},
		{"nothing", "", false},
	} {
		if got := restates(tc.reply, answer); got != tc.want {
			t.Errorf("%s: restates = %v, want %v", tc.name, got, tc.want)
		}
	}
	if restates("the step is done, all of it", "the step is done") {
		t.Error("an answer of a few words was called rewritten; only holding it whole should count")
	}
}

func TestTheStandingAnswerIsSpentWithItsRun(t *testing.T) {
	const waiting = `[{"task":"When everything works: write the README","status":"pending"}]`
	c := &fakeClient{responses: []llm.Response{
		toolTurn("t1", "todo", `{"todos":`+waiting+`}`),
		answerTurn("the first step is done"),
		answerTurn("Nothing is due."),
		answerTurn("the second step is done"),
		answerTurn("Still nothing is due."),
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Todo{})})

	drain(a.Run(context.Background(), "first"))
	if got := lastReply(a); got != "the first step is done" {
		t.Fatalf("the first run ended on %q", got)
	}
	drain(a.Run(context.Background(), "second"))
	if got := lastReply(a); got != "the second step is done" {
		t.Errorf("the second run ended on %q, want its own answer", got)
	}
}

// An item in progress is different: it has to be settled, and a model that
// answers in words instead may be saying why it cannot be. That reply is kept,
// as it always was.
func TestAReplyAboutAnItemInProgressIsKept(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{
		todoTurn(`[{"task":"run the tests","status":"in_progress"}]`),
		answerTurn("all done"),
		answerTurn("The tests could not be run here: no network."),
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Todo{})})

	drain(a.Run(context.Background(), "go"))

	if got := lastReply(a); got != "The tests could not be run here: no network." {
		t.Errorf("the run ended on %q, want the reply given after the reminder", got)
	}
}

// Whether something waiting is due can be asked at the end of the next run
// just as well, and a person whose message is waiting behind this one should
// not wait an extra round for it. A list with an item in progress is settled
// whoever waits: that one cannot be put off.
func TestTheDueCheckIsNotSentWhileAMessageWaits(t *testing.T) {
	waiting := true
	a := newWithEvidence(Config{Registry: tools.NewRegistry(&tools.Todo{}), InputWaiting: func() bool { return waiting }})
	a.messages = []llm.Message{todoTurn(`[{"task":"When everything works: write the README","status":"pending"}]`).Message}
	if notice, ok := a.todoFinishNotice(); ok {
		t.Errorf("asked whether a pending item is due while a message waits: %s", notice)
	}
	waiting = false
	if _, ok := a.todoFinishNotice(); !ok {
		t.Error("no due check with nobody waiting")
	}

	waiting = true
	a.messages = []llm.Message{todoTurn(`[{"task":"run the tests","status":"in_progress"}]`).Message}
	if _, ok := a.todoFinishNotice(); !ok {
		t.Error("a list with an item in progress was not reminded because a message waits")
	}
}
