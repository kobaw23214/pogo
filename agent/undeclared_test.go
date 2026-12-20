package agent

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func namesOf(schemas []llm.ToolSchema) []string {
	out := make([]string, len(schemas))
	for i, s := range schemas {
		out[i] = s.Name
	}
	return out
}

func call(name, id, input string) llm.Response {
	return llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(input)}}},
		StopReason: llm.StopToolUse,
	}
}

// undeclaredTool runs when called and is never declared.
type undeclaredTool struct{ *fakeTool }

func (undeclaredTool) Undeclared() bool { return true }

func TestUndeclaredToolsRunButAreNeverDeclared(t *testing.T) {
	old := undeclaredTool{&fakeTool{name: "old_name"}}
	c := &viewClient{responses: []llm.Response{call("old_name", "c1", `{}`)}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&fakeTool{name: "new_name"}, old)})
	drain(a.Run(context.Background(), "go"))
	for n := range 2 {
		if got := namesOf(c.requestSchemas(n)); !slices.Equal(got, []string{"new_name"}) {
			t.Errorf("request %d declares %v", n+1, got)
		}
	}
	if len(old.callArgs()) != 1 {
		t.Errorf("the undeclared tool ran %d times, want 1", len(old.callArgs()))
	}
}
