package agent

import (
	"sync"

	"github.com/yosukeno/pogo/llm"
)

// A request beside the run.
//
// Some questions about a conversation are not part of it: "where has it got
// to?", asked while the agent works, should be answered from what the
// conversation holds without becoming a message in it, and without stopping
// the work (web/side_question.go). The cheap way to answer is the way a
// compaction's in-place summary is asked for (compact_inplace.go): the request
// the loop itself sends — same system prompt, same tool declarations, the
// conversation as the messages it is — with one more message at the end. All
// of it but that last message is what the provider's cache already holds.
//
// The loop's state is its own goroutine's while a run is in flight, so the
// request cannot be rebuilt from outside then. Instead the loop leaves a copy
// of each request it sends where anyone may read it (SentRequest), and takes
// it away when the run ends — a request carries pictures as pixels, and a
// conversation nobody is running should not be holding them. Between runs the
// request the loop would send next is built on demand (NextRequest), under
// the same rule as Messages: by whoever knows no run is in flight.

// RequestView is one model request of a conversation: what Client.Stream is
// given. The slices are the caller's to read and not to change.
type RequestView struct {
	System   string
	Messages []llm.Message
	Tools    []llm.ToolSchema
}

// lastSent is the loop's latest request, for readers on other goroutines.
type lastSent struct {
	mu   sync.Mutex
	view *RequestView
}

// noteSent records the request the loop is about to send. The message slice
// is copied: a view may be the history's own backing array, which the loop
// goes on appending to; the messages themselves are never changed once they
// are in it.
func (a *Agent) noteSent(system string, prompt []llm.Message, schemas []llm.ToolSchema) {
	view := &RequestView{
		System:   system,
		Messages: append(make([]llm.Message, 0, len(prompt)), prompt...),
		Tools:    schemas,
	}
	a.sent.mu.Lock()
	a.sent.view = view
	a.sent.mu.Unlock()
}

func (a *Agent) forgetSent() {
	a.sent.mu.Lock()
	a.sent.view = nil
	a.sent.mu.Unlock()
}

// SentRequest is the request the run in flight last sent to the model; false
// when no run is in flight, or the one that is has not sent its first yet.
// Safe to call from any goroutine.
func (a *Agent) SentRequest() (RequestView, bool) {
	a.sent.mu.Lock()
	defer a.sent.mu.Unlock()
	if a.sent.view == nil {
		return RequestView{}, false
	}
	return *a.sent.view, true
}

// NextRequest is the request the loop would send if a run began now, built
// the way a request's messages are — clearing applied as it has been applied,
// speakers named, state notes in place — with the one exception the in-place
// summary makes: pictures go as their references, not as pixels, because
// resolving them is the loop's bookkeeping of which have been retired. A
// conversation that sent pictures therefore shares the cached prefix only up
// to the first of them.
//
// It reads the loop's state and changes none of it. Like Messages, it is for
// when no run is in flight.
func (a *Agent) NextRequest() RequestView {
	view, _ := editContext(a.cachedToolPrompt(a.messages), a.activeContextEditConfig(), a.cleared, a.promptTokens())
	view = a.withStateNotes(speakerView(view))
	return RequestView{
		System:   a.modelSystemPrompt(),
		Messages: append(make([]llm.Message, 0, len(view)), view...),
		Tools:    a.schemas,
	}
}
