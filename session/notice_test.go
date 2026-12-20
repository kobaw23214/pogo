package session

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

func marked(text string, origin llm.Origin) llm.Message {
	m := llm.UserText(text)
	m.Origin = origin
	return m
}

// The message's own word comes before its text: a person who pastes a notice
// back to ask about it has sent a message, and a notice is a notice whether
// or not it begins the usual way.
func TestIsNoticeGoesByTheMessageBeforeItsText(t *testing.T) {
	for _, c := range []struct {
		name string
		m    llm.Message
		want bool
	}{
		{"an unmarked notice of the loop's, as old transcripts hold it", llm.UserText("[pogo] Completion audit: you are about to finish"), true},
		{"an unmarked task notification", llm.UserText("<task-notification>\n[SYSTEM NOTIFICATION - NOT USER INPUT] done\n</task-notification>"), true},
		{"an unmarked ordinary message", llm.UserText("please fix the build"), false},
		{"a marked notice", marked("[pogo] Repeated round", llm.OriginLoop), true},
		{"a marked notice that does not begin the usual way", marked("tool protocol error (missing_tool_call): the reply named a tool and called none", llm.OriginLoop), true},
		{"a person pasting a notice back", marked("[pogo] Completion audit: what does this mean?", llm.OriginPerson), false},
		{"a person pasting a task notification", marked("<task-notification>why did I get this?", llm.OriginPerson), false},
		{"a person's ordinary message", marked("please fix the build", llm.OriginPerson), false},
	} {
		if got := IsNotice(c.m); got != c.want {
			t.Errorf("%s: IsNotice = %v, want %v", c.name, got, c.want)
		}
	}
}

// A background task's report is the harness's but not the loop's: it wakes the
// conversation and begins a turn, which is the difference the callers of
// IsLoopNotice are after.
func TestIsLoopNoticeLeavesTaskNotificationsOut(t *testing.T) {
	for _, c := range []struct {
		name string
		m    llm.Message
		want bool
	}{
		{"an unmarked notice of the loop's", llm.UserText("[pogo] Your previous reply was empty"), true},
		{"text with a blank line before the mark, which the loop never writes", llm.UserText("\n[pogo] Your previous reply was empty"), false},
		{"an unmarked task notification", llm.UserText("<task-notification>\ndone\n</task-notification>"), false},
		{"a marked notice", marked("tool protocol error (bad_arguments): …", llm.OriginLoop), true},
		{"a person pasting a notice back", marked("[pogo] Your previous reply was empty — why?", llm.OriginPerson), false},
		{"an ordinary message", llm.UserText("hello"), false},
	} {
		if got := IsLoopNotice(c.m); got != c.want {
			t.Errorf("%s: IsLoopNotice = %v, want %v", c.name, got, c.want)
		}
	}
}

// The mark is part of the transcript: it has to be there after a reload, or
// everything that reads a saved conversation is back to guessing from text.
// And a message that has none is written as it always was, so an older build
// reading a newer transcript, or the other way round, sees nothing new.
func TestOriginSurvivesTheTranscriptAndIsAbsentWhenUnset(t *testing.T) {
	dir := t.TempDir()
	store, err := Create(dir, dir, "model")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []llm.Message{
		marked("[pogo] is this a notice?", llm.OriginPerson),
		marked("[pogo] Repeated round", llm.OriginLoop),
		llm.UserText("plain"),
	} {
		if err := store.Append(m); err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := Open(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	msgs := reopened.Messages("")
	if len(msgs) != 3 {
		t.Fatalf("%d messages after reopening, want 3", len(msgs))
	}
	if msgs[0].Origin != llm.OriginPerson || msgs[1].Origin != llm.OriginLoop || msgs[2].Origin != "" {
		t.Errorf("origins after reopening = %q, %q, %q", msgs[0].Origin, msgs[1].Origin, msgs[2].Origin)
	}
	if IsNotice(msgs[0]) || !IsNotice(msgs[1]) || IsNotice(msgs[2]) {
		t.Errorf("after reopening: person %v, loop %v, plain %v", IsNotice(msgs[0]), IsNotice(msgs[1]), IsNotice(msgs[2]))
	}
	raw, err := json.Marshal(llm.UserText("plain"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"role":"user","content":[{"type":"text","text":"plain"}]}` {
		t.Errorf("an unmarked message is written as %s: a field that was not there before", raw)
	}
}

// Whatever is the loop's notice is a notice: the two readings must not come
// apart on any message, marked or not, or a caller that asks one question
// and a caller that asks the other would disagree about the same line.
func TestEveryLoopNoticeIsANotice(t *testing.T) {
	texts := []string{
		"[pogo] Repeated round", " [pogo] Repeated round", "\n[pogo] x", "[pogo]", "[pogo] ",
		"<task-notification>done</task-notification>", " <task-notification>", "tool protocol error (x)", "hello", "",
	}
	for _, text := range texts {
		for _, origin := range []llm.Origin{"", llm.OriginLoop, llm.OriginPerson} {
			m := marked(text, origin)
			if IsLoopNotice(m) && !IsNotice(m) {
				t.Errorf("%q marked %q is the loop's notice and not a notice", text, origin)
			}
			if origin == "" && IsNotice(m) != IsHarnessNotice(text) {
				t.Errorf("%q unmarked: IsNotice = %v, the text alone says %v", text, IsNotice(m), IsHarnessNotice(text))
			}
		}
	}
}

// pastedAndCorrected is a conversation with the two messages that their text
// alone gets wrong: a person's message that begins the way the loop's notices
// do, and the loop's correction after a broken tool call, which does not.
// Beside them, one of each read by its text as before.
func pastedAndCorrected(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	store, err := Create(dir, dir, "model")
	if err != nil {
		t.Fatal(err)
	}
	said := func(text string) llm.Message {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: text}}}
	}
	for _, m := range []llm.Message{
		marked("how does the audit work?", llm.OriginPerson), // 1
		said("a1"),
		marked("[pogo] Completion audit: what does this line mean?", llm.OriginPerson), // 2
		said("a2"),
		marked("tool protocol error (missing_calls): no tools in this response were executed.", llm.OriginLoop), // 3
		said("a3"),
		llm.UserText("[pogo] Repeated round: your last 3 rounds of tool calls were identical"), // 4, as an older transcript holds one
		said("a4"),
		marked("tool protocol error (bad_arguments): no tools in this response were executed.", llm.OriginLoop), // 5
		said("a5"),
	} {
		if err := store.Append(m); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

// An exchange ends where the next thing a person sent begins, and a notice in
// the middle of the answer does not end it. Both used to be decided by the
// text: the pasted notice was swallowed into the first answer, and the
// correction would have cut one short had it come before a person's message.
func TestAnExchangeEndsAtWhatAPersonSentWhateverItBeginsWith(t *testing.T) {
	store := pastedAndCorrected(t)
	first, ok := store.ExchangeMessages(1)
	if !ok || len(first) != 2 || first[1].Message.Text() != "a1" {
		t.Fatalf("the first exchange is %d messages, want the question and a1: %+v", len(first), first)
	}
	question, answer, ok := store.ExchangeSpan(2)
	if !ok || question != "[pogo] Completion audit: what does this line mean?" {
		t.Fatalf("the second exchange opens with %q", question)
	}
	if answer != "a2\n\na3\n\na4\n\na5" {
		t.Errorf("the second exchange answers %q: a notice, marked or read by its text, does not end an exchange", answer)
	}
}

// The sidebar's count is of what a person sent. The pasted notice is one; the
// loop's corrections are not, though nothing in their text says so.
func TestTheMessageCountIsOfWhatPeopleSent(t *testing.T) {
	store := pastedAndCorrected(t)
	infos, err := List(filepath.Dir(store.Path()))
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 {
		t.Fatalf("%d sessions listed, want 1", len(infos))
	}
	if infos[0].Messages != 2 {
		t.Errorf("%d user messages counted, want 2: the question and the pasted notice", infos[0].Messages)
	}

	// A conversation that opens with the pasted notice is one that was used,
	// and is called by it; read by its text it had no message and no title.
	dir := t.TempDir()
	opened, err := Create(dir, dir, "model")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []llm.Message{
		marked("[pogo] Completion audit: what does this line mean?", llm.OriginPerson),
		marked("tool protocol error (missing_calls): no tools in this response were executed.", llm.OriginLoop),
	} {
		if err := opened.Append(m); err != nil {
			t.Fatal(err)
		}
	}
	infos, err = List(filepath.Dir(opened.Path()))
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || infos[0].Messages != 1 || !strings.HasPrefix(infos[0].Title, "[pogo] Completion audit") {
		t.Errorf("listed as %+v, want one message and the pasted notice as the title", infos)
	}
}

// A receipt names the input that delegated the action. A notice of the loop's
// in the middle of a run is not a new input, so what follows it still belongs
// to the brief; a message a person sent is one, so what follows it does not —
// and neither depends on how the message is worded.
func TestReceiptsFollowWhoseTheInputWas(t *testing.T) {
	receipts := func(between llm.Message) []ToolReceipt {
		t.Helper()
		store, err := Create(t.TempDir(), "", "test")
		if err != nil {
			t.Fatal(err)
		}
		brief := llm.UserText("first brief")
		brief.InboxID, brief.RunID = "brief-w1", "first"
		for _, m := range []llm.Message{
			brief,
			between,
			{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, Name: "send", ID: "c1"}}},
			{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "c1", Details: json.RawMessage("1")}}},
		} {
			if err := store.Append(m); err != nil {
				t.Fatal(err)
			}
		}
		return store.ToolReceipts("send")
	}

	correction := marked("tool protocol error (missing_calls): no tools in this response were executed.", llm.OriginLoop)
	if got := receipts(correction); len(got) != 1 || got[0].InboxID != "brief-w1" || got[0].RunID != "first" {
		t.Errorf("after the loop's correction the receipt is %+v, want the brief's", got)
	}

	pasted := marked("[pogo] Completion audit: send it to bob as well", llm.OriginPerson)
	pasted.RunID = "second"
	if got := receipts(pasted); len(got) != 1 || got[0].InboxID != "" || got[0].RunID != "second" {
		t.Errorf("after a person's message the receipt is %+v, want that message's and not the brief's", got)
	}

	// Unmarked, both are read as they were: by the text and the inbox id.
	old := llm.UserText("[pogo] Repeated round")
	if got := receipts(old); len(got) != 1 || got[0].InboxID != "brief-w1" {
		t.Errorf("after an unmarked notice the receipt is %+v, want the brief's", got)
	}
}
