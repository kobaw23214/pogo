package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

type clickModelRig struct {
	previewDesk
	outcome string
}

func (r *clickModelRig) ComputerClickOutcome(_ tools.ComputerState, status string) {
	r.outcome = status
}

func TestDesktopSingleClickOutcome(t *testing.T) {
	st := screenDecision()
	st.SingleClick = true
	st.Actions = []string{"finish", "act"}
	st.Operations = []string{"click"}
	schema, err := json.Marshal(tools.ComputerDecisionSchema(st).InputSchema)
	if err != nil || !strings.Contains(string(schema), "needs_target") || strings.Contains(string(schema), "double_click") {
		t.Fatal("unexpected first decision schema", string(schema))
	}
	for _, tc := range []struct {
		raw, text, status string
		tool, reject      bool
	}{
		{`{"action":"finish","text":"已核对。","outcome":"needs_target"}`, "已核对。", "needs_target", true, false},
		{`{"action":"finish","text":"已核对。","outcome":"failed"}`, "已核对。", "failed", true, false},
		{`{"action":"finish","text":"已核对。","outcome":"completed"}`, "已核对。", "completed", false, false},
		{"\x60\x60\x60json\n" + `{"action":"finish","text":"已核对。","outcome":"failed"}` + "\n\x60\x60\x60", "已核对。", "failed", false, false},
		{`{"action":"finish","text":"已核对。","outcome":"completed","op":{"kind":"click","x":20,"y":0}}`, "", "", true, true},
		{`{"action":"finish","text":"已核对。","outcome":"failed","outcome":"completed"}`, "", "", false, true},
		{`{"action":"finish","text":"已核对。","outcome":"MAYBE"}`, "已核对。", "needs_target", false, false},
		{`{"action":"finish","text":"已核对。"}`, "已核对。", "needs_target", true, false},
		{`{"action":"act","op":{"kind":"click","x":8,"y":5}}`, "", "", false, true},
		{"已经完成 completed", "已经完成 completed", "needs_target", false, false},
	} {
		d := new(clickModelRig)
		r := llm.Response{StopReason: llm.StopEndTurn, Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: tc.raw}}}}
		if tc.tool {
			r = screenProposal(tc.raw)
		}
		resp, code, _ := prepareComputerDecision(d, st, r, false, !tc.tool)
		if tc.reject != (code != "") || d.outcome != tc.status || resp.Message.Text() != tc.text || len(resp.Message.ToolCalls()) > 0 {
			t.Errorf("unexpected result for %q: code=%q text=%q outcome=%q", tc.raw, code, resp.Message.Text(), d.outcome)
		}
	}
}

func TestDesktopSingleClickStreaming(t *testing.T) {
	st := screenDecision()
	st.ClarifiedClick = true
	st.Actions = []string{"finish"}
	d := new(clickModelRig)
	write := diveDeltas(t.Context(), d, st, true)
	for _, s := range []string{`{"action":"finish","text":"`, `已核对。`, `","outcome":"completed"}`} {
		write(llm.Delta{Kind: llm.DeltaText, Text: s})
	}
	if d.text != "已核对。" {
		t.Fatal("unexpected speech", d.text)
	}
}
