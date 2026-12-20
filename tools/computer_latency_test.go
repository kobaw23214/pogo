package tools

import (
	"bytes"
	"slices"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

func TestComputerStableDesktopSchema(t *testing.T) {
	s := desktopState()
	s.ExtendedKeyboard = true
	s.View.DesktopField = true
	before, _ := llm.ToolsWireJSON([]llm.ToolSchema{ComputerDecisionSchema(s)})
	slices.Reverse(s.Operations)
	slices.Reverse(s.Actions)
	ops, actions := slices.Clone(s.Operations), slices.Clone(s.Actions)
	after, _ := llm.ToolsWireJSON([]llm.ToolSchema{ComputerDecisionSchema(s)})
	if !bytes.Equal(before, after) || !slices.Equal(ops, s.Operations) || !slices.Equal(actions, s.Actions) {
		t.Fatal("unstable or mutated grant")
	}
	for _, ops := range [][]string{{"press"}, {"click", "double_click"}, {"wheel"}, {"invoke"}} {
		s.Operations = ops
		op := ComputerDecisionSchema(s).InputSchema["properties"].(map[string]any)["op"].(map[string]any)
		if op["anyOf"] != nil || !slices.Equal(op["required"].([]string), append([]string{"kind"}, DesktopOperationFields(ops[0])...)) {
			t.Fatal("incomplete single form", ops)
		}
	}
}
