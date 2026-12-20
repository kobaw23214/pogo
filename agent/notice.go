package agent

import (
	"context"

	"github.com/yosukeno/pogo/llm"
)

// notify puts one of the loop's own notices into the conversation and
// announces it: a reminder at the finish, a checkpoint, word that a reply was
// cut off or broke the tool protocol.
//
// It is the one door for them. A notice goes into the history in the user's
// role, the only place a provider lets the host speak mid-run, and so it is
// marked as the loop's on the message itself (llm.OriginLoop). The text says
// so too (NoticePrefix), for the model and for transcripts written before the
// mark existed, but text is something a person can type; the mark is not.
// The event carries the message as the history holds it, so what a persister
// writes and what a page folds are that message and not a second one made
// from its text.
func (a *Agent) notify(ctx context.Context, out chan<- Event, text string) {
	m := loopNotice(text)
	a.messages = append(a.messages, m)
	a.emit(ctx, out, Event{Kind: EventSteer, Text: text, Message: m})
}

// loopNotice is a notice as the conversation holds it.
func loopNotice(text string) llm.Message {
	m := llm.UserText(text)
	m.Origin = llm.OriginLoop
	return m
}
