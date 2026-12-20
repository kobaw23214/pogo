package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

func emptyNotices(events []Event) int {
	n := 0
	for _, e := range events {
		if e.Kind == EventSteer && e.Text == emptyReplyNotice {
			n++
		}
	}
	return n
}

func TestEmptyReply(t *testing.T) {
	text := func(s string) llm.Block { return llm.Block{Type: llm.BlockText, Text: s} }
	tests := []struct {
		name    string
		content []llm.Block
		want    bool
	}{
		{name: "nothing at all", want: true},
		{name: "an empty text block", content: []llm.Block{text("")}, want: true},
		{name: "whitespace", content: []llm.Block{text(" \n\t")}, want: true},
		{name: "thinking alone", content: []llm.Block{{Type: llm.BlockThinking, Text: "should I answer"}}, want: true},
		{name: "text", content: []llm.Block{text("好了")}},
		{name: "thinking then text", content: []llm.Block{{Type: llm.BlockThinking, Text: "hm"}, text("好了")}},
		{name: "a tool call", content: []llm.Block{{Type: llm.BlockToolUse, ID: "c1", Name: "echo"}}},
		{name: "an image", content: []llm.Block{{Type: llm.BlockImage}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := emptyReply(llm.Message{Role: llm.RoleAssistant, Content: tt.content}); got != tt.want {
				t.Errorf("emptyReply = %v, want %v", got, tt.want)
			}
		})
	}
}

// The first empty reply is asked about, once, and a model that then answers
// finishes normally.
func TestEmptyReplyIsAskedForOnce(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{final(""), final("做完了，改了两处。")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	events := drain(a.Run(context.Background(), "go"))
	end := endOf(t, events)
	if end.EndReason != EndCompleted || end.Err != nil {
		t.Fatalf("EndReason = %q, err = %v; want completed", end.EndReason, end.Err)
	}
	if n := c.callCount(); n != 2 {
		t.Errorf("model calls = %d, want 2", n)
	}
	if n := emptyNotices(events); n != 1 {
		t.Errorf("notices = %d, want 1", n)
	}
	last := c.lastSeen()
	if got := last[len(last)-1]; got.Role != llm.RoleUser || got.Text() != emptyReplyNotice {
		t.Errorf("the second request does not end with the notice: %+v", got)
	}
	if !session.IsHarnessNotice(emptyReplyNotice) {
		t.Error("the notice is not marked as a loop notice")
	}
}

// A second empty reply ends the run under its own reason: not completed, an
// error to show, and a disposition that keeps a driver from starting over.
func TestSecondEmptyReplyEndsTheRunUnfinished(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{final(""), final("  ")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	events := drain(a.Run(context.Background(), "go"))
	end := endOf(t, events)
	if end.EndReason != EndEmptyReply {
		t.Fatalf("EndReason = %q, want %q (err: %v)", end.EndReason, EndEmptyReply, end.Err)
	}
	if end.Err == nil || !strings.Contains(end.Err.Error(), "again") {
		t.Errorf("err = %v, want it to say the reply was empty again", end.Err)
	}
	if got := end.EndReason.Disposition(); got != DispositionIntervene {
		t.Errorf("disposition = %q, want %q", got, DispositionIntervene)
	}
	if n := c.callCount(); n != 2 {
		t.Errorf("model calls = %d, want 2: one notice, then the end", n)
	}
	if n := emptyNotices(events); n != 1 {
		t.Errorf("notices = %d, want 1", n)
	}
}

// The notice is spent once per run. Work in between does not buy another: a
// later empty reply ends the run without a second notice.
func TestEmptyReplyNoticeIsSpentOncePerRun(t *testing.T) {
	echo := &fakeTool{name: "echo"}
	c := &fakeClient{responses: []llm.Response{final(""), toolCalls("echo"), final("")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(echo)})

	events := drain(a.Run(context.Background(), "go"))
	if end := endOf(t, events); end.EndReason != EndEmptyReply {
		t.Fatalf("EndReason = %q, want %q (err: %v)", end.EndReason, EndEmptyReply, end.Err)
	}
	if n := c.callCount(); n != 3 {
		t.Errorf("model calls = %d, want 3", n)
	}
	if n := emptyNotices(events); n != 1 {
		t.Errorf("notices = %d, want 1", n)
	}
}

// A new run on the same agent gets its own notice.
func TestEmptyReplyNoticeIsPerRun(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{final(""), final("第一次的答案"), final(""), final("第二次的答案")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	for i := range 2 {
		events := drain(a.Run(context.Background(), "go"))
		if end := endOf(t, events); end.EndReason != EndCompleted {
			t.Fatalf("run %d: EndReason = %q, want completed (err: %v)", i+1, end.EndReason, end.Err)
		}
		if n := emptyNotices(events); n != 1 {
			t.Errorf("run %d: notices = %d, want 1", i+1, n)
		}
	}
}

// Thinking is not an answer: a reply of thinking alone is empty.
func TestThinkingAloneIsAnEmptyReply(t *testing.T) {
	thinking := llm.Response{
		Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			{Type: llm.BlockThinking, Text: "the user wants the report; I already have it"},
		}},
		StopReason: llm.StopEndTurn,
	}
	c := &fakeClient{responses: []llm.Response{thinking, thinking}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	if end := endOf(t, drain(a.Run(context.Background(), "go"))); end.EndReason != EndEmptyReply {
		t.Fatalf("EndReason = %q, want %q (err: %v)", end.EndReason, EndEmptyReply, end.Err)
	}
}

// With no turn left to ask in, the run still does not end as completed.
func TestEmptyReplyOnTheLastTurnEndsUnfinished(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{final("")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(), MaxTurns: 1})

	events := drain(a.Run(context.Background(), "go"))
	end := endOf(t, events)
	if end.EndReason != EndEmptyReply {
		t.Fatalf("EndReason = %q, want %q (err: %v)", end.EndReason, EndEmptyReply, end.Err)
	}
	if end.Err == nil || !strings.Contains(end.Err.Error(), "no turn was left") {
		t.Errorf("err = %v, want it to say no turn was left", end.Err)
	}
	if n := emptyNotices(events); n != 0 {
		t.Errorf("notices = %d, want none: there was no turn to deliver one in", n)
	}
}

// Something the user queued while the empty reply was being produced comes
// first: the run goes on with their message and the notice stays unspent.
func TestQueuedMessageComesBeforeTheEmptyReplyNotice(t *testing.T) {
	var a *Agent
	c := &fakeClient{responses: []llm.Response{final(""), final("好的，改成这样。")}}
	c.onStream = func(n int) {
		if n == 1 && !a.Steer("顺便把标题也改了") {
			t.Error("steering was refused mid-run")
		}
	}
	a = newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	events := drain(a.Run(context.Background(), "go"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q, want completed (err: %v)", end.EndReason, end.Err)
	}
	if n := emptyNotices(events); n != 0 {
		t.Errorf("notices = %d, want none", n)
	}
}

// A reply the output cap cut before any text is max_tokens, not an empty reply:
// it keeps its own end reason and earns no notice.
func TestTruncatedReplyWithNoTextIsNotAnEmptyReply(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{{
		Message:    llm.Message{Role: llm.RoleAssistant},
		StopReason: llm.StopMaxTokens,
	}}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry()})

	events := drain(a.Run(context.Background(), "go"))
	if end := endOf(t, events); end.EndReason != EndMaxTokens {
		t.Fatalf("EndReason = %q, want %q (err: %v)", end.EndReason, EndMaxTokens, end.Err)
	}
	if n := emptyNotices(events); n != 0 {
		t.Errorf("notices = %d, want none", n)
	}
}

// Nothing to add is an answer too. The model had answered, a reminder sent the
// loop round once more, and the model, with nothing to add, replied with
// nothing. The answer it had given stands: the run is completed and ends on
// that answer, and the one notice that asks for an answer is not spent on it.
func TestEmptyReplyToAFinishReminderLeavesTheAnswerStanding(t *testing.T) {
	const answer = "改好了，sum 现在支持负数。"
	c := &fakeClient{responses: []llm.Response{
		auditWrite("w1", "pkg/sum.go"),
		final(answer),
		final(""),
	}}
	a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true})

	events := drain(a.Run(context.Background(), "把 sum 改成支持负数"))
	end := endOf(t, events)
	if end.EndReason != EndCompleted || end.Err != nil {
		t.Fatalf("EndReason = %q, err = %v; want completed: the answer was given before the reminder", end.EndReason, end.Err)
	}
	if n := len(audits(events)); n != 1 {
		t.Fatalf("audits = %d, want 1: the case needs the reminder to have been sent", n)
	}
	if n := emptyNotices(events); n != 0 {
		t.Errorf("notices asking for an answer = %d, want none: there is an answer", n)
	}
	if n := c.callCount(); n != 3 {
		t.Errorf("model calls = %d, want 3", n)
	}
	msgs := a.Messages()
	if last := msgs[len(msgs)-1]; last.Role != llm.RoleAssistant || last.Text() != answer {
		t.Errorf("the conversation does not end on the answer, so whoever reads the run's last reply reads nothing: %+v", last)
	}
}

// Work done after the reminder changes that. What was said before it is no
// longer the last word, so going quiet then is asked about like any empty
// reply, and a second one ends the run unfinished.
func TestEmptyReplyAfterMoreWorkIsNotAStandingAnswer(t *testing.T) {
	c := &fakeClient{responses: []llm.Response{
		auditWrite("w1", "pkg/sum.go"),
		final("改好了。"),
		auditBash("b1"),
		final(""),
		final(""),
	}}
	a := newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true})

	events := drain(a.Run(context.Background(), "把 sum 改成支持负数"))
	if end := endOf(t, events); end.EndReason != EndEmptyReply {
		t.Fatalf("EndReason = %q, want %q (err: %v)", end.EndReason, EndEmptyReply, end.Err)
	}
	if n := emptyNotices(events); n != 1 {
		t.Errorf("notices = %d, want 1", n)
	}
}

// So does a message from the user. The empty reply to the reminder leaves the
// answer standing; the empty reply to what the user then said does not, and is
// asked about.
func TestEmptyReplyToANewMessageIsNotAStandingAnswer(t *testing.T) {
	var a *Agent
	c := &fakeClient{responses: []llm.Response{
		auditWrite("w1", "pkg/sum.go"),
		final("改好了。"),
		final(""),
		final(""),
		final("标题也改了。"),
	}}
	c.onStream = func(n int) {
		if n == 3 && !a.Steer("顺便把标题也改了") {
			t.Error("steering was refused mid-run")
		}
	}
	a = newWithEvidence(Config{Client: c, Registry: auditTools(0), VerifyFinish: true})

	events := drain(a.Run(context.Background(), "把 sum 改成支持负数"))
	if end := endOf(t, events); end.EndReason != EndCompleted {
		t.Fatalf("EndReason = %q, want completed (err: %v)", end.EndReason, end.Err)
	}
	if n := emptyNotices(events); n != 1 {
		t.Errorf("notices = %d, want 1: the reply to the user's message was empty", n)
	}
	if n := c.callCount(); n != 5 {
		t.Errorf("model calls = %d, want 5: the user's message has to be answered", n)
	}
	msgs := a.Messages()
	if last := msgs[len(msgs)-1]; last.Text() != "标题也改了。" {
		t.Errorf("the conversation ends on %q", last.Text())
	}
}
