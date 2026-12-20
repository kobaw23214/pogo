package agent

import (
	"context"
	"encoding/json"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
	"slices"
	"testing"
	"time"
)

type repairDesk struct {
	decisionDesk
	allow bool
	notes []string
}

func (d *repairDesk) ComputerDecisionDiagnostic(k string)                 { d.notes = append(d.notes, k) }
func (d *repairDesk) AllowComputerCorrection(st tools.ComputerState) bool { return d.allow }
func TestComputerCorrectionBeforeDispatch(t *testing.T) {
	st := tools.ComputerState{Goal: "从 Panel 读取四位数字，切换到 Editor，在「名称」里输入「客户」，按 End 键，再插入刚才读到的四位数字，单击一次「预览」。只回复结果。", AllowTransfer: true, Realtime: true, Phase: "react", Remaining: 12, Actions: []string{"switch_app", "finish"}, View: &tools.DecisionView{SourceApp: "Panel", Apps: []string{"Editor"}, Observation: "fresh"}}
	makeCall := func(raw string) llm.Response {
		x := toolCalls("computer")
		x.Message.Content[0].Input = json.RawMessage(raw)
		x.Usage.Input = 8
		x.Timing.Total = time.Second
		return x
	}
	short := makeCall(`{"action":"transfer","text":"012"}`)
	good := makeCall(`{"action":"transfer","text":"0012"}`)
	tests := []struct {
		name   string
		allow  bool
		in     []llm.Response
		expect int
		ok     bool
	}{
		{"single repair", true, []llm.Response{short, good}, 2, true},
		{"bounded", true, []llm.Response{short, short, good}, 2, false},
		{"stale", false, []llm.Response{short, good}, 1, false},
		{"multiple commands", true, []llm.Response{toolCalls("computer", "computer"), good}, 1, false},
		{"foreign destination", true, []llm.Response{makeCall(`{"action":"transfer","app":"unknown","text":"1234"}`), good}, 1, false},
		{"unknown tool", true, []llm.Response{toolCalls("shell"), good}, 1, false},
		{"deliberate refusal", true, []llm.Response{makeCall(`{"action":"finish","text":"无法读取"}`), good}, 1, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeClient{responses: tc.in}
			a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Computer{})})
			d := &repairDesk{allow: tc.allow}
			got, err := a.streamComputer(t.Context(), d, st, nil)
			if (err == nil) != tc.ok || c.callCount() != tc.expect || d.claimed || slices.Contains(d.notes, "correction") != (tc.expect == 2) {
				t.Fatalf("err=%v calls=%d diagnostics=%v", err, c.callCount(), d.notes)
			}
			if tc.ok && tc.expect == 2 {
				if got.Usage.Input != 16 || got.Timing.Total != 2*time.Second || len(got.Message.ToolCalls()) != 1 {
					t.Fatal("usage or attempts missing")
				}
				req, err := tools.ValidateComputerCommand(got.Message.ToolCalls()[0].Input, st)
				if err != nil || req.Text != "0012" || req.Observation != "fresh" || req.App != "Editor" {
					t.Fatal("bad validated command", err)
				}
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	c := &fakeClient{responses: []llm.Response{short, good}, onStream: func(int) { cancel() }}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Computer{})})
	if _, err := a.streamComputer(ctx, &repairDesk{allow: true}, st, nil); err == nil || c.callCount() != 1 {
		t.Fatal("retried after cancellation")
	}
}
