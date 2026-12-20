package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// runPersisted drives a run the way a host does: every event goes to a
// persister as it passes, and what the persister wrote is returned beside the
// events.
func runPersisted(a *Agent, first llm.Message) (events []Event, saved []llm.Message) {
	p := NewTurnPersister(func(ms []llm.Message) error {
		saved = append(saved, ms...)
		return nil
	}, nil)
	p.Add(first)
	for e := range a.RunMessage(context.Background(), first) {
		p.OnEvent(e)
		events = append(events, e)
	}
	return events, saved
}

func loopMarked(msgs []llm.Message) []llm.Message {
	var out []llm.Message
	for _, m := range msgs {
		if m.Origin == llm.OriginLoop {
			out = append(out, m)
		}
	}
	return out
}

// A notice is the loop's on the message itself, in each of the three places a
// reader may meet it: the history the next request is built from, the event a
// page folds, and the transcript a persister writes. The opening message is
// the driver's, and the loop says nothing about whose that is.
func TestANoticeIsMarkedAsTheLoopsWhereverItIsRead(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{final(""), final("做完了。")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	events, saved := runPersisted(a, llm.UserText("go"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q, want completed", end.EndReason)
	}

	history := a.Messages()
	if got := loopMarked(history); len(got) != 1 || got[0].Role != llm.RoleUser || got[0].Text() != emptyReplyNotice {
		t.Fatalf("in the history, marked as the loop's: %+v; want the one notice", got)
	}
	if history[0].Origin != "" {
		t.Errorf("the opening message is marked %q: the loop does not know whose it is", history[0].Origin)
	}

	steers := eventsOf(events, EventSteer)
	if len(steers) != 1 {
		t.Fatalf("%d steer events, want 1", len(steers))
	}
	if m := steers[0].Message; m.Origin != llm.OriginLoop || m.Role != llm.RoleUser || m.Text() != steers[0].Text || steers[0].Text != emptyReplyNotice {
		t.Errorf("the event carries %+v beside the text %q; want the notice as the history holds it", m, steers[0].Text)
	}

	if got := loopMarked(saved); len(got) != 1 || got[0].Text() != emptyReplyNotice {
		t.Fatalf("persisted, marked as the loop's: %+v; want the one notice", got)
	}
	if len(saved) != len(history) {
		t.Fatalf("persisted %d messages, the history has %d", len(saved), len(history))
	}
	for i := range saved {
		if saved[i].Origin != history[i].Origin || saved[i].Text() != history[i].Text() {
			t.Errorf("message %d: persisted (%q, %q), history (%q, %q)", i, saved[i].Origin, saved[i].Text(), history[i].Origin, history[i].Text())
		}
	}
	raw, err := json.Marshal(loopMarked(saved)[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"origin":"loop"`) {
		t.Errorf("the notice is written as %s, without its mark", raw)
	}

	// The model reads what it always read: the mark is the host's bookkeeping.
	last := c.lastSeen()
	if got := last[len(last)-1]; got.Role != llm.RoleUser || got.Text() != emptyReplyNotice {
		t.Errorf("the second request does not end with the notice: %+v", got)
	}
}

// The correction after a broken tool call is the one notice whose text does
// not begin the way the others do, so by its text it was a person's message
// to everything outside the three places that knew its wording. The mark does
// not depend on the wording.
func TestTheToolProtocolNoticeIsMarkedThoughItsTextIsNot(t *testing.T) {
	issue := &llm.ToolProtocolIssue{Code: "missing_calls", Hint: "Return a complete tool call using the declared tool protocol."}
	broken := llm.Response{
		Message:       llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "I will call the tool."}}},
		StopReason:    llm.StopEndTurn,
		ProtocolIssue: issue,
	}
	c := &fakeClient{responses: []llm.Response{broken, final("done.")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	events, saved := runPersisted(a, llm.UserText("go"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q, want completed", end.EndReason)
	}
	for name, msgs := range map[string][]llm.Message{"history": a.Messages(), "persisted": saved} {
		got := loopMarked(msgs)
		if len(got) != 1 || got[0].Text() != issue.Error() {
			t.Fatalf("%s, marked as the loop's: %+v; want the correction", name, got)
		}
		if !strings.HasPrefix(got[0].Text(), toolProtocolNoticePrefix) || session.IsHarnessNotice(got[0].Text()) {
			t.Fatalf("the correction reads %q: this test is about a notice the text does not give away", got[0].Text())
		}
		if !session.IsNotice(got[0]) || !session.IsLoopNotice(got[0]) {
			t.Errorf("%s: the correction is not a notice by its mark", name)
		}
	}
}

// What a driver steers in keeps what the driver said about it. A person's
// message that begins like a notice stays a person's, and one the driver did
// not classify stays unclassified: the loop marks only what it wrote.
func TestSteeringKeepsTheOriginItCameWith(t *testing.T) {
	var a *Agent
	pasted := llm.UserText(NoticePrefix + "Completion audit: what does this line mean?")
	pasted.Origin = llm.OriginPerson
	c := &fakeClient{onStream: func(n int) {
		if n == 1 && (!a.SteerMessage(pasted) || !a.Steer("and one more thing")) {
			t.Error("steering was refused mid-run")
		}
	}}
	a = newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	events, saved := runPersisted(a, llm.UserText("go"))
	steers := eventsOf(events, EventSteer)
	if len(steers) != 2 {
		t.Fatalf("%d steer events, want 2", len(steers))
	}
	for name, msgs := range map[string][]llm.Message{
		"history": a.Messages(), "persisted": saved, "events": {steers[0].Message, steers[1].Message},
	} {
		var person, unmarked []llm.Message
		for _, m := range msgs {
			switch {
			case m.Role != llm.RoleUser:
			case m.Origin == llm.OriginPerson:
				person = append(person, m)
			case m.Origin == "" && m.Text() == "and one more thing":
				unmarked = append(unmarked, m)
			}
		}
		if len(person) != 1 || person[0].Text() != pasted.Text() || len(unmarked) != 1 {
			t.Errorf("%s: a person's %+v, unclassified %+v", name, person, unmarked)
		}
		if len(loopMarked(msgs)) != 0 {
			t.Errorf("%s: the loop marked a message it did not write: %+v", name, loopMarked(msgs))
		}
		if len(person) == 1 && (session.IsNotice(person[0]) || session.IsLoopNotice(person[0]) || !session.IsHarnessNotice(person[0].Text())) {
			t.Errorf("%s: the pasted notice is read as the loop's", name)
		}
	}
}

// The session package reads an unmarked transcript by the same opening the
// loop writes. It cannot import this package, so the two are held together
// here: a change to NoticePrefix that left session behind would turn every
// notice in every older transcript into something a person said.
func TestSessionReadsTheLoopsPrefix(t *testing.T) {
	for _, text := range []string{
		emptyReplyNotice, interruptedNotice, hostRepetitionNotice, NoticePrefix + "anything",
	} {
		m := llm.UserText(text)
		if !session.IsLoopNotice(m) || !session.IsNotice(m) {
			t.Errorf("unmarked %q is not read as the loop's notice", text)
		}
	}
	if m := loopNotice("no prefix at all"); !session.IsLoopNotice(m) || !session.IsNotice(m) || m.Role != llm.RoleUser {
		t.Errorf("a marked notice without the prefix is not read as one: %+v", m)
	}
}

// notify is the one place the loop writes a notice, and the steering path the
// one other place a steer event is made. A notice appended to the history by
// hand would be a message without the mark, read by its text again; this
// fails when a third place appears, so that it goes through notify instead.
func TestNoticesAreWrittenInOnePlace(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(src), "Kind: EventSteer"); n > 0 {
			found[name] = n
		}
	}
	want := map[string]int{"notice.go": 1, "loop.go": 1}
	if len(found) != len(want) {
		t.Fatalf("steer events are made in %v, want %v: a notice goes through (*Agent).notify", found, want)
	}
	for name, n := range want {
		if found[name] != n {
			t.Errorf("%s makes %d steer events, want %d: a notice goes through (*Agent).notify", name, found[name], n)
		}
	}
}

// pastedAndCorrected is a conversation with the two messages their text alone
// gets wrong — a person's message that begins the way a notice does, and the
// loop's correction after a broken tool call, marked as the loop's — and one
// notice of each wording as a transcript from before the mark holds them.
//
//	0 user      the opening request
//	1 assistant
//	2 user      loop-marked correction        (text: a person's, by the old reading)
//	3 assistant
//	4 user      person-marked "[pogo] …"      (text: a notice, by the old reading)
//	5 assistant
//	6 user      unmarked "[pogo] …"           (a notice, as it always was)
//	7 assistant
//	8 user      unmarked correction           (a turn of its own to nextTurnStart, as it always was)
//	9 assistant
func pastedAndCorrected() []llm.Message {
	said := func(text string) llm.Message {
		return llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: text}}}
	}
	person := func(text string) llm.Message {
		m := llm.UserText(text)
		m.Origin = llm.OriginPerson
		return m
	}
	const correction = "tool protocol error (missing_calls): no tools in this response were executed. Return a complete tool call."
	return []llm.Message{
		person("tidy the importer"),
		said("a1"),
		loopNotice(correction),
		said("a2"),
		person(NoticePrefix + "Completion audit: never touch vendor/ while you are at it"),
		said("a3"),
		llm.UserText(NoticePrefix + "Repeated round: your last 3 rounds of tool calls were identical"),
		said("a4"),
		llm.UserText(correction),
		said("a5"),
	}
}

const pastedWords = NoticePrefix + "Completion audit: never touch vendor/ while you are at it"

// What a compaction carries over word for word is what people said. A
// constraint somebody phrased as a quoted notice is one of those and was being
// dropped with the notices; the loop's correction is not one and needs no
// wording known here to be left out.
func TestCompactionCarriesAPersonsWordsWhateverTheyBeginWith(t *testing.T) {
	msgs := pastedAndCorrected()

	later, omitted := laterRequests(msgs, rehydration{})
	if omitted != 0 || len(later) != 1 || later[0] != pastedWords {
		t.Errorf("carried after the opening request: %q (omitted %d), want only the pasted notice", later, omitted)
	}
	span, omitted := spanRequests(msgs)
	if omitted != 0 || len(span) != 2 || span[0] != "tidy the importer" || span[1] != pastedWords {
		t.Errorf("carried from a part being replaced: %q (omitted %d), want the request and the pasted notice", span, omitted)
	}
	if asked := askedIn(msgs, "tidy the importer"); len(asked) != 2 || asked[1] != pastedWords {
		t.Errorf("what the reviewer is told was asked: %q", asked)
	}
	if facts := CollectConversationFacts(msgs); len(facts.Asked) != 2 || facts.Asked[1] != pastedWords {
		t.Errorf("what a review by hand is told was asked: %q", facts.Asked)
	}
}

// A turn begins at what somebody sent, and a compaction can be aimed there.
// The loop's notices are written into the middle of a turn and begin none.
func TestATurnBeginsAtAPersonsMessageAndNotAtANotice(t *testing.T) {
	msgs := pastedAndCorrected()
	if got := nextTurnStart(msgs, 0); got != 4 {
		t.Errorf("the turn after the first begins at %d, want 4: past the correction, at the pasted notice", got)
	}
	// Unmarked, as before: a "[pogo] " message begins no turn, and the
	// correction, which the text does not give away, does.
	if got := nextTurnStart(msgs, 4); got != 8 {
		t.Errorf("the turn after the pasted notice begins at %d, want 8", got)
	}
	for at, want := range map[int]bool{0: true, 2: false, 4: true, 6: false} {
		if got := aimable(msgs, at); got != want {
			t.Errorf("aimable(%d) = %v, want %v: %q", at, got, want, msgs[at].Text())
		}
	}
}

// harnessMessage asks the message before its text, and for a message that says
// nothing reads the text as every caller did.
func TestHarnessMessageGoesByTheMarkFirst(t *testing.T) {
	person := func(text string) llm.Message {
		m := llm.UserText(text)
		m.Origin = llm.OriginPerson
		return m
	}
	const notification = "<task-notification>\ndone\n</task-notification>"
	const correction = "tool protocol error (bad_arguments): no tools in this response were executed."
	for _, c := range []struct {
		name string
		m    llm.Message
		want bool
	}{
		{"a marked notice", loopNotice(NoticePrefix + "Turn checkpoint"), true},
		{"a marked correction", loopNotice(correction), true},
		{"a person pasting a notice", person(NoticePrefix + "Turn checkpoint: what is this?"), false},
		{"a person pasting a correction", person(correction + " — why?"), false},
		{"a person pasting a task notification", person(notification), false},
		{"an unmarked notice", llm.UserText(NoticePrefix + "Turn checkpoint"), true},
		{"an unmarked correction", llm.UserText(correction), true},
		{"an unmarked task notification", llm.UserText(notification), true},
		{"an unmarked ordinary message", llm.UserText("hello"), false},
	} {
		if got := harnessMessage(c.m); got != c.want {
			t.Errorf("%s: harnessMessage = %v, want %v", c.name, got, c.want)
		}
	}
}
