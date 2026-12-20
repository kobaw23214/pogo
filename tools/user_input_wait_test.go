package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/mcpobserve"
)

type blockingBrokerFixture struct{ asked int }

func (b *blockingBrokerFixture) Ask(context.Context, UserInputRequest) (map[string][]string, error) {
	b.asked++
	return map[string][]string{"scope": {"Local only"}}, nil
}

// One question tool, two ways: waiting (the default) asks and blocks, wait
// false registers and returns, through the broker the old async tool used.
func TestRequestUserInputWaitsUnlessToldNotTo(t *testing.T) {
	blocking, async := &blockingBrokerFixture{}, &asyncUserInputBrokerFixture{}
	tool := &RequestUserInput{Broker: blocking, Async: async}
	ctx := mcpobserve.WithMetadata(context.Background(), mcpobserve.Metadata{ToolCallID: "call-1", RunID: "run-1"})

	args := validUserInputArguments()
	if _, err := tool.Execute(ctx, json.RawMessage(args)); err != nil || blocking.asked != 1 || async.request.CallID != "" {
		t.Fatalf("default: err %v, blocking asked %d, async asked %q", err, blocking.asked, async.request.CallID)
	}
	explicit := strings.Replace(args, "{", `{"wait":true,`, 1)
	if _, err := tool.Execute(ctx, json.RawMessage(explicit)); err != nil || blocking.asked != 2 {
		t.Fatalf("wait true: err %v, blocking asked %d", err, blocking.asked)
	}

	noWait := strings.Replace(args, "{", `{"wait":false,`, 1)
	result, err := tool.Execute(ctx, json.RawMessage(noWait))
	if err != nil {
		t.Fatal(err)
	}
	details, ok := result.Details.(UserInputDetails)
	if blocking.asked != 2 || async.request.CallID != "call-1" || !ok || !details.Async || details.Status != "pending" {
		t.Fatalf("wait false: blocking asked %d, async %+v, details %+v", blocking.asked, async.request, result.Details)
	}

	if err := tool.ValidateArgs(json.RawMessage(strings.Replace(args, "{", `{"wait":"no",`, 1))); err == nil {
		t.Error("a wait that is not a boolean was accepted")
	}
	if _, err := (&RequestUserInput{Broker: blocking}).Execute(ctx, json.RawMessage(noWait)); err == nil || !strings.Contains(err.Error(), "ask with wait true") {
		t.Errorf("wait false without an async broker: %v", err)
	}
}

// The registry declares one question tool and keeps the old name running.
func TestOneQuestionToolIsDeclared(t *testing.T) {
	registry := New(Options{Cwd: t.TempDir(), UserInput: &blockingBrokerFixture{}, AsyncUserInput: &asyncUserInputBrokerFixture{}})
	var declared []string
	for _, tool := range registry.Declarable() {
		declared = append(declared, tool.Name())
	}
	joined := " " + strings.Join(declared, " ") + " "
	if !strings.Contains(joined, " "+RequestUserInputName+" ") || strings.Contains(joined, RequestUserInputAsyncName) {
		t.Errorf("declared: %v", declared)
	}
	old, ok := registry.Get(RequestUserInputAsyncName)
	if !ok || Declared(old) {
		t.Errorf("the old name: registered %v, declared %v", ok, ok && Declared(old))
	}
	if !strings.Contains((&RequestUserInput{}).Description(), "Set wait to false") {
		t.Error("the description does not say how not to wait")
	}
}
