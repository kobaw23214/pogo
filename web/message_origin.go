package web

import (
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// Whose a user-role message is (llm.Message.Origin), as this package sets it
// and reads it.
//
// The loop marks its own notices. This package marks the other certain case:
// a message that reached the server in a person's own request — the page's
// send, its steer, an inbox item it submitted. Everything else that starts or
// joins a run is left unmarked — a scheduled prompt, a hand-off the assistant
// wrote, a wake, a background task's report — and is read by its text and its
// ids as before: those are written by the host or by a model, and which of
// them count as someone's words is a different question for each reader.
//
// The mark is set where the request is still in hand, never worked out later
// from the message: a prompt that merely looks typed is exactly what it is
// there to tell apart.

// sentByPerson marks m as what a person sent.
func sentByPerson(m *llm.Message) {
	m.Origin = llm.OriginPerson
}

// wireNotice is session.IsNotice for a message as a page holds it: the
// harness's — a notice of the loop's, a task notification — rather than a
// person's send. The message's own word first, its text only when it has none.
func wireNotice(m Message) bool {
	return session.IsNotice(llm.Message{Role: llm.RoleUser, Content: m.Content, Origin: m.Origin})
}
