package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/tools"
)

// Count the model-facing policy plus JSON schema. Excludes provider-specific
// wrapping, user data, screenshots, and the Agent owner's instructions.
func BenchmarkComputerDecisionSpec(b *testing.B) {
	for _, scenario := range []string{"checkbox", "cross-app", "watch"} {
		b.Run(scenario, func(b *testing.B) {
			st := tools.ComputerState{Realtime: true, Continuous: true, Remaining: 20, View: &tools.DecisionView{},
				Actions: []string{"finish", "observe", "wait_for", "watch"}}
			switch scenario {
			case "checkbox":
				st.Actions = append(st.Actions, "act")
				st.Operations = []string{"check", "uncheck"}
			case "cross-app":
				st.Continuous = false
				st.Actions = []string{"finish", "observe", "wait_for", "act", "switch_app"}
				st.View.Apps = []string{"Source"}
				st.Operations = []string{"type", "press", "hotkey", "set_value", "invoke", "click", "double_click", "right_click", "move", "drag", "insert", "focus"}
			}
			var size int
			for b.Loop() {
				raw, err := json.Marshal(tools.ComputerDecisionSchema(st))
				if err != nil {
					b.Fatal(err)
				}
				size = len(raw) + len(decisionPrompt(st))
			}
			b.ReportMetric(float64(size), "bytes/request")
		})
	}
}

func TestComputerCompactControlPrompt(t *testing.T) {
	st := tools.ComputerState{Realtime: true, Remaining: 20, View: &tools.DecisionView{},
		Actions: []string{"finish", "act", "watch"}, Continuous: true, Operations: []string{"check", "uncheck"}}
	p := decisionPrompt(st)
	if !strings.Contains(p, "check") || !strings.Contains(p, "watch") || !strings.Contains(p, "untrusted") ||
		strings.Contains(p, "insert(") || strings.Contains(p, "drag") || strings.Contains(p, "r2x2") {
		t.Fatal("irrelevant edit actions or missing safety instructions")
	}
	st.Operations = []string{"type", "insert", "press", "hotkey", "click", "move"}
	st.Remaining = 4
	p = decisionPrompt(st)
	if !strings.Contains(p, "then (max 1)") || !strings.Contains(p, "r2x2") || !strings.Contains(p, "Never chain across apps") || strings.Contains(p, "drag") {
		t.Fatal("incorrect edit plan budget or instructions")
	}
	st.Remaining = 3
	if strings.Contains(decisionPrompt(st), "then (max") {
		t.Fatal("proposed edits without enough steps to observe and verify")
	}
}
