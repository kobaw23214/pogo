package agent

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// asideClient keeps every request whole and answers from a script. A step of
// the script may wait: the request is recorded before it is called, outside
// the lock, so a test can read what was sent while the call is in flight.
type asideClient struct {
	mu     sync.Mutex
	script []func() llm.Response
	sent   []sentRequest
}

func (c *asideClient) Model() string { return "fake" }

func (c *asideClient) Stream(_ context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	var names []string
	for _, s := range schemas {
		names = append(names, s.Name)
	}
	c.mu.Lock()
	c.sent = append(c.sent, sentRequest{system: system, history: append([]llm.Message(nil), history...), tools: names})
	var next func() llm.Response
	if len(c.script) > 0 {
		next, c.script = c.script[0], c.script[1:]
	}
	c.mu.Unlock()
	if next == nil {
		return said("done"), nil
	}
	return next(), nil
}

func (c *asideClient) requests() []sentRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]sentRequest(nil), c.sent...)
}

func toolNames(schemas []llm.ToolSchema) []string {
	var names []string
	for _, s := range schemas {
		names = append(names, s.Name)
	}
	return names
}

// While a run is in flight, SentRequest is the request the run last sent —
// the whole of it, read from another goroutine — and when the run is over
// there is none.
func TestSentRequestIsWhatTheRunLastSent(t *testing.T) {
	inFlight, release := make(chan struct{}), make(chan struct{})
	c := &asideClient{script: []func() llm.Response{
		func() llm.Response { return toolCalls("step") },
		func() llm.Response {
			close(inFlight)
			<-release
			return said("the work is done")
		},
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&fakeTool{name: "step"}), SystemPrompt: SystemPrompt("/work")})
	if _, ok := a.SentRequest(); ok {
		t.Fatal("a request before any run")
	}
	events := a.Run(context.Background(), "build the thing")
	done := make(chan struct{})
	go func() { drain(events); close(done) }()

	<-inFlight
	view, ok := a.SentRequest()
	if !ok {
		t.Fatal("no request while the run's second call is in flight")
	}
	sent := c.requests()
	if len(sent) != 2 {
		t.Fatalf("%d requests so far, want 2", len(sent))
	}
	last := sent[1]
	if view.System != last.system || !reflect.DeepEqual(toolNames(view.Tools), last.tools) || len(view.Tools) == 0 {
		t.Errorf("the view's system prompt and tools are not the request's: %v vs %v", toolNames(view.Tools), last.tools)
	}
	if !reflect.DeepEqual(view.Messages, last.history) {
		t.Errorf("the view's messages are not the request's:\n%v\n%v", texts(view.Messages), texts(last.history))
	}
	// The request, the call, its result: what the model saw last.
	if len(view.Messages) != 3 {
		t.Errorf("the view has %d messages, want the request, the call and its result", len(view.Messages))
	}

	close(release)
	<-done
	if _, ok := a.SentRequest(); ok {
		t.Error("the request is still kept after the run ended")
	}
}

// Between runs, NextRequest is the request a run starting now would send:
// it begins with what the last request carried and adds the answer, and the
// next run's first request begins with it — which is what lets a question
// asked beside the conversation read it from the provider's cache, and leave
// the cache as the next run needs it.
func TestNextRequestIsThePrefixOfTheNextRun(t *testing.T) {
	c := &asideClient{script: []func() llm.Response{
		func() llm.Response { return toolCalls("step") },
		func() llm.Response { return said("the work is done") },
	}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&fakeTool{name: "step"}), SystemPrompt: SystemPrompt("/work")})
	drain(a.Run(context.Background(), "build the thing"))

	before := append([]llm.Message(nil), a.Messages()...)
	next := a.NextRequest()
	sent := c.requests()
	last := sent[len(sent)-1]
	if next.System != last.system || !reflect.DeepEqual(toolNames(next.Tools), last.tools) {
		t.Errorf("the next request's system prompt and tools differ from the last request's")
	}
	if len(next.Messages) != len(last.history)+1 || !reflect.DeepEqual(next.Messages[:len(last.history)], last.history) {
		t.Fatalf("the next request does not begin with the last request and add the answer:\n%v\n%v", texts(last.history), texts(next.Messages))
	}
	if again := a.NextRequest(); !reflect.DeepEqual(again, next) {
		t.Error("asking twice gave two different requests")
	}
	if !reflect.DeepEqual(a.Messages(), before) {
		t.Error("building the request changed the conversation")
	}

	drain(a.Run(context.Background(), "now test it"))
	first := c.requests()[len(sent)]
	if len(first.history) <= len(next.Messages) || !reflect.DeepEqual(first.history[:len(next.Messages)], next.Messages) {
		t.Fatalf("the next run's first request does not begin with NextRequest:\n%v\n%v", texts(next.Messages), texts(first.history))
	}
}
