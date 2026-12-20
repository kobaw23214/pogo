package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// recordingClient answers from a script and keeps the system prompt and the
// history of every request, which is what these tests are about.
type recordingClient struct {
	mu        sync.Mutex
	responses []llm.Response
	systems   []string
	histories [][]llm.Message
}

func (c *recordingClient) Model() string { return "fake" }

func (c *recordingClient) Stream(
	_ context.Context, system string, history []llm.Message, _ []llm.ToolSchema, _ func(llm.Delta),
) (llm.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.systems = append(c.systems, system)
	c.histories = append(c.histories, append([]llm.Message(nil), history...))
	if len(c.responses) == 0 {
		return llm.Response{
			Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "done"}}},
			StopReason: llm.StopEndTurn,
		}, nil
	}
	r := c.responses[0]
	c.responses = c.responses[1:]
	return r, nil
}

// noteTexts are the state notes in one request, in order.
func noteTexts(history []llm.Message) []string {
	var out []string
	for _, m := range history {
		if IsStateNote(m) {
			out = append(out, m.Text())
		}
	}
	return out
}

func stateAgent(c llm.Client, state *string, reg *tools.Registry) *Agent {
	if reg == nil {
		reg = tools.NewRegistry()
	}
	return newWithEvidence(Config{Client: c, Registry: reg, SystemPrompt: SystemPrompt("/work"),
		RuntimePrompt: func() string { return *state }})
}

// The system prompt carries the state as it was when the agent was built and
// never changes. A session whose state stays the same sends no notes at all;
// a change arrives as one note, in front of the request it applies to, and the
// transcript never holds it.
func TestSessionStateIsFrozenInThePromptAndChangesArriveAsNotes(t *testing.T) {
	state := "File access: limited to the working directory."
	c := &recordingClient{}
	a := stateAgent(c, &state, nil)

	drain(a.Run(context.Background(), "first request"))
	drain(a.Run(context.Background(), "second request"))
	state = "File access: full access is enabled."
	drain(a.Run(context.Background(), "third request"))

	if len(c.systems) != 3 || c.systems[0] != c.systems[1] || c.systems[1] != c.systems[2] {
		t.Fatal("the system prompt changed during the conversation")
	}
	if !strings.HasSuffix(c.systems[0], "\n\nFile access: limited to the working directory.") {
		t.Errorf("the system prompt does not end with the state it was built with:\n%s", c.systems[0])
	}
	for i := 0; i < 2; i++ {
		if got := noteTexts(c.histories[i]); len(got) != 0 {
			t.Errorf("request %d carries notes although the state had not changed: %q", i+1, got)
		}
	}
	third := c.histories[2]
	if !reflect.DeepEqual(third[:len(c.histories[1])], c.histories[1]) {
		t.Errorf("the third request does not extend the second:\n%v\n%v", texts(c.histories[1]), texts(third))
	}
	n := len(third)
	if third[n-2].Text() != stateNoteOpening+"File access: full access is enabled." || third[n-1].Text() != "third request" {
		t.Fatalf("third request ends %v, want the note and then the request", texts(third[n-2:]))
	}
	for _, m := range a.Messages() {
		if IsStateNote(m) || strings.HasPrefix(m.Text(), NoticePrefix) {
			t.Errorf("a state note entered the conversation history: %q", m.Text())
		}
	}
}

// Each later change supersedes the note before it: that note becomes the fixed
// marker, the newest is the only account sent, and nothing before the old note
// moves — so a request extends the one before it up to that note.
func TestStateNotesReplaceOnlyWhatChanged(t *testing.T) {
	state := "board: item 1 open"
	c := &recordingClient{}
	a := stateAgent(c, &state, nil)

	drain(a.Run(context.Background(), "one"))
	state = "board: item 1 done"
	drain(a.Run(context.Background(), "two"))
	state = "board: item 1 done, item 2 open"
	drain(a.Run(context.Background(), "three"))

	r2, r3 := c.histories[1], c.histories[2]
	at := -1
	for i, m := range r2 {
		if IsStateNote(m) {
			at = i
		}
	}
	if at < 0 || !reflect.DeepEqual(r3[:at], r2[:at]) || !reflect.DeepEqual(r3[at+1:len(r2)], r2[at+1:]) {
		t.Fatalf("the third request changed more than the superseded note:\n%v\n%v", texts(r2), texts(r3))
	}
	notes := noteTexts(r3)
	if len(notes) != 2 || notes[0] != stateNoteSuperseded || notes[1] != stateNoteOpening+"board: item 1 done, item 2 open" {
		t.Fatalf("notes in the third request = %q", notes)
	}
	if strings.Contains(strings.Join(texts(r3), "\n"), "board: item 1 done\n") {
		t.Error("the outdated state is still sent")
	}
	// The same history again carries the same bytes.
	if again := a.withStateNotes(a.cachedToolPrompt(a.Messages())); !reflect.DeepEqual(noteTexts(again), notes) {
		t.Errorf("the notes are not a pure function of the history and the state: %q", noteTexts(again))
	}
	// Going back to the state the prompt was built with is a change too: the
	// note in force says otherwise, so it has to be replaced.
	state = "board: item 1 open"
	drain(a.Run(context.Background(), "four"))
	if notes := noteTexts(c.histories[3]); notes[len(notes)-1] != stateNoteOpening+"board: item 1 open" {
		t.Errorf("returning to the baseline was not reported: %q", notes)
	}
}

// A state that changes while tools are running is not reported in that run: the
// request after the tool results ends with the tool results and extends the
// request before it exactly. The next run reports it, in front of its message.
func TestStateChangedDuringARunIsReportedAtTheNextRunsStart(t *testing.T) {
	state := "board: empty"
	tool := &fakeTool{name: "step", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		state = "board: one item"
		return tools.Result{Text: "stepped"}, nil
	}}
	c := &recordingClient{responses: []llm.Response{toolCalls("step")}}
	a := stateAgent(c, &state, tools.NewRegistry(tool))

	drain(a.Run(context.Background(), "go"))
	if len(c.histories) != 2 {
		t.Fatalf("%d requests, want 2", len(c.histories))
	}
	first, second := c.histories[0], c.histories[1]
	if len(noteTexts(second)) != 0 || !hasToolResult(second[len(second)-1]) || !reflect.DeepEqual(second[:len(first)], first) {
		t.Fatalf("second request = %v; want the first, the call and its results, and no note", texts(second))
	}

	drain(a.Run(context.Background(), "and then"))
	third := c.histories[2]
	n := len(third)
	if third[n-2].Text() != stateNoteOpening+"board: one item" || third[n-1].Text() != "and then" {
		t.Fatalf("the next run starts %v; want the note and then its message", texts(third[n-2:]))
	}
	if !reflect.DeepEqual(third[:n-2], a.Messages()[:n-2]) {
		t.Errorf("the note moved something before it: %v", texts(third))
	}
}

// The rule the first version broke: whatever the state does and whenever, a
// note is never the last message of a request, a note stands directly in front
// of something said (never between a call and its results), and the requests of
// one run differ only by what the run appended — the notes in them are the same
// bytes in the same places.
func TestAStateNoteIsNeverTheLastMessageOfARequest(t *testing.T) {
	state := "board: 0"
	bump := 0
	tool := &fakeTool{name: "step", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		bump++
		state = fmt.Sprintf("board: %d", bump)
		return tools.Result{Text: "stepped"}, nil
	}}
	done := llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "done"}}},
		StopReason: llm.StopEndTurn,
	}
	c := &recordingClient{responses: []llm.Response{
		toolCalls("step"), toolCalls("step"), done, // run 1: the state changes twice while it works
		toolCalls("step"), done, // run 2
		done, // run 3: nothing changes
		done, // run 4: the state is withdrawn before it
	}}
	a := stateAgent(c, &state, tools.NewRegistry(tool))
	runs := [][2]int{} // first and last request of each run
	for i, prompt := range []string{"one", "two", "three", "four"} {
		if i == 3 {
			state = ""
		}
		from := len(c.histories)
		drain(a.Run(context.Background(), prompt))
		runs = append(runs, [2]int{from, len(c.histories) - 1})
	}
	if len(c.histories) != 7 {
		t.Fatalf("%d requests, want 7", len(c.histories))
	}
	for i, h := range c.histories {
		if IsStateNote(h[len(h)-1]) {
			t.Errorf("request %d ends with a state note: %v", i+1, texts(h))
		}
		for k, m := range h {
			if !IsStateNote(m) {
				continue
			}
			if next := h[k+1]; next.Role != llm.RoleUser || hasToolResult(next) || IsStateNote(next) {
				t.Errorf("request %d: the note at %d is not in front of something said: %v", i+1, k, texts(h))
			}
		}
	}
	for r, span := range runs {
		for i := span[0] + 1; i <= span[1]; i++ {
			prev, cur := c.histories[i-1], c.histories[i]
			if !reflect.DeepEqual(cur[:len(prev)], prev) {
				t.Errorf("run %d: request %d does not extend request %d:\n%v\n%v", r+1, i+1, i, texts(prev), texts(cur))
			}
		}
	}
	// What each run was told: the state as it stood when the run began.
	want := []string{"", stateNoteOpening + "board: 2", stateNoteOpening + "board: 3", stateNoteEmpty}
	for r, span := range runs {
		notes := noteTexts(c.histories[span[1]])
		got := ""
		if len(notes) > 0 {
			got = notes[len(notes)-1]
		}
		if got != want[r] {
			t.Errorf("run %d was told %q, want %q", r+1, got, want[r])
		}
	}
	// A run that begins with the state as the model was last told adds no note
	// and changes none: its request is the one before it, extended.
	drain(a.Run(context.Background(), "five"))
	last, before := c.histories[len(c.histories)-1], c.histories[len(c.histories)-2]
	if !reflect.DeepEqual(noteTexts(last), noteTexts(before)) || !reflect.DeepEqual(last[:len(before)], before) {
		t.Errorf("a run with the state unchanged did not repeat the notes exactly:\n%v\n%v", texts(before), texts(last))
	}
}

// A note says before anything else that it is background and not to be
// answered. The exact words are free; these are the ones a model has to find.
func TestStateNotesSayTheyAreNotToBeAnswered(t *testing.T) {
	for name, text := range map[string]string{"current": stateNoteOpening, "superseded": stateNoteSuperseded, "withdrawn": stateNoteEmpty} {
		if !strings.HasPrefix(text, NoticePrefix+"Background from the host") {
			t.Errorf("the %s note does not open as background from the host: %q", name, text)
		}
		if !strings.Contains(strings.ToLower(text), "reply") {
			t.Errorf("the %s note does not say it needs no reply: %q", name, text)
		}
	}
	for _, want := range []string{"nobody is speaking to you", "Do not reply", "mention it to the user"} {
		if !strings.Contains(stateNoteOpening, want) || !strings.Contains(stateNoteEmpty, want) {
			t.Errorf("the note's opening lacks %q", want)
		}
	}
}

// withStateNotes only ever places a note in front of a message. One anchored
// at the end of the view, or past it, is left out rather than put last.
func TestStateNoteWithNothingAfterItIsLeftOut(t *testing.T) {
	a := newWithEvidence(Config{Client: &recordingClient{}, Registry: tools.NewRegistry()})
	view := []llm.Message{llm.UserText("one"), llm.UserText("two")}
	a.stateNotes = []stateNote{{at: 1, text: "kept"}, {at: 2, text: "at the end"}, {at: 9, text: "past it"}}
	got := a.withStateNotes(view)
	if want := []string{"one", stateNoteSuperseded, "two"}; !reflect.DeepEqual(texts(got), want) {
		t.Fatalf("view = %q, want %q", texts(got), want)
	}
	// And the next run does not take a note that lost its place for what the
	// model was last told.
	a.messages = view
	a.runtimePrompt = func() string { return "at the end" }
	a.stateBaseline = ""
	a.stateNotes = []stateNote{{at: 9, text: "at the end"}}
	if !a.refreshRuntimePrompt() || len(a.stateNotes) != 1 || a.stateNotes[0].at != 2 {
		t.Fatalf("notes after the refresh = %+v, want the state reported again at the boundary", a.stateNotes)
	}
}

// Once the day is no longer the one the system prompt states, the state says
// what today is. The system prompt keeps its date.
func TestStateNoteSaysTodayAfterTheDateChanges(t *testing.T) {
	state := ""
	c := &recordingClient{}
	a := stateAgent(c, &state, nil)
	drain(a.Run(context.Background(), "today"))
	if got := noteTexts(c.histories[0]); len(got) != 0 {
		t.Fatalf("the prompt's own day produced notes: %q", got)
	}

	later := time.Now().Add(49 * time.Hour)
	a.clock = func() time.Time { return later }
	drain(a.Run(context.Background(), "two days later"))
	if c.systems[1] != c.systems[0] {
		t.Error("the system prompt changed with the date")
	}
	stated := promptDay(c.systems[0])
	notes := noteTexts(c.histories[1])
	if stated == "" || len(notes) != 1 || !strings.Contains(notes[0], "Today is "+later.Format(promptDayLayout)) ||
		!strings.Contains(notes[0], "("+stated+")") {
		t.Fatalf("notes after the date changed = %q (the prompt states %q)", notes, stated)
	}
}

// A state that goes from something to nothing still has to take back what the
// system prompt says.
func TestStateNoteWithdrawsAStateThatEmptied(t *testing.T) {
	state := "File access: full access is enabled."
	c := &recordingClient{}
	a := stateAgent(c, &state, nil)
	drain(a.Run(context.Background(), "one"))
	state = ""
	drain(a.Run(context.Background(), "two"))
	if notes := noteTexts(c.histories[1]); len(notes) != 1 || notes[0] != stateNoteEmpty {
		t.Fatalf("notes = %q, want the baseline withdrawn", notes)
	}
}

// Replacing the history drops the notes, whose positions meant something only
// in the old one; the next request reports the state again at the new tail,
// because it still differs from the baseline.
func TestReplacingTheHistoryReportsTheStateAfresh(t *testing.T) {
	state := "board: item 1 open"
	c := &recordingClient{}
	a := stateAgent(c, &state, nil)
	state = "board: item 1 done"
	drain(a.Run(context.Background(), "one"))
	a.SetMessages([]llm.Message{llm.UserText("restored")})
	drain(a.Run(context.Background(), "two"))
	notes := noteTexts(c.histories[1])
	if len(notes) != 1 || notes[0] != stateNoteOpening+"board: item 1 done" {
		t.Fatalf("notes after SetMessages = %q, want one fresh report", notes)
	}
}

func TestPromptDay(t *testing.T) {
	if got := promptDay(SystemPrompt("/w")); got != time.Now().Format(promptDayLayout) {
		t.Errorf("promptDay of a built prompt = %q", got)
	}
	for _, p := range []string{"", "You are a helper.", "\n<env>\ndate: not-a-date\n</env>\n", "date: 2026-01-01"} {
		if got := promptDay(p); got != "" {
			t.Errorf("promptDay(%q) = %q, want none", p, got)
		}
	}
}

func texts(msgs []llm.Message) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.Text()
		if out[i] == "" && hasToolResult(m) {
			out[i] = "<tool results>"
		}
	}
	return out
}

func hasToolResult(m llm.Message) bool {
	for _, b := range m.Content {
		if b.Type == llm.BlockToolResult {
			return true
		}
	}
	return false
}
