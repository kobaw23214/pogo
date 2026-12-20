package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func screenDecision() tools.ComputerState {
	return tools.ComputerState{FullDesktop: true, Realtime: true, Visual: true, Continuous: true, Remaining: 32, Phase: "react",
		Goal: "打开用户指定的应用并观察进度", VisionModel: "fake", Progress: "hotkey ctrl+l verified, type (6 chars) verified",
		Actions:    []string{"observe", "watch", "act", "finish"},
		Operations: []string{"click", "invoke", "type", "press", "hotkey", "insert", "drag", "wheel"},
		View: &tools.DecisionView{Observation: "wire-observation", Frame: "wire-frame", TargetWidth: 1380, TargetHeight: 776,
			Refs: map[string]string{"r1x1": "keyboard", "r1x2": "wire-button"}}}
}

type desktopModelLab struct {
	repairDesk
	client *fakeClient
}

func (l *desktopModelLab) ComputerVisionClient() (llm.Client, error) { return l.client, nil }
func (l *desktopModelLab) ComputerPrompt(ctx context.Context, m []llm.Message) (context.Context, []llm.Message, context.CancelFunc) {
	show := llm.Block{Type: llm.BlockToolResult, Text: "untrusted UI", Images: []llm.Block{
		{Type: llm.BlockImage, ImageRef: "wire-history", DataURL: "data:image/png;base64,A"},
		{Type: llm.BlockImage, ImageRef: "wire-target", DataURL: "data:image/png;base64,B"},
	}}
	return ctx, append(m, llm.Message{Role: llm.RoleUser, Content: []llm.Block{show}}), func() {}
}

func screenProposal(raw string) llm.Response {
	call := toolCalls("computer")
	call.Message.Content[0].Input = json.RawMessage(raw)
	call.Usage.Input = 8
	call.Timing.Total = time.Second
	return call
}

func TestComputerDesktopModelUsesOnlyLatestFrame(t *testing.T) {
	st := screenDecision()
	p := decisionPrompt(st)
	for _, s := range []string{"1380×776", "untrusted", "ctrl+l", "enter", "invoke", "watch", "progress", "CAPTCHA", "before dispatch", st.Progress} {
		if !strings.Contains(p, s) {
			t.Error("missing", s)
		}
	}
	for _, s := range []string{"wire-", "Only upper left", "Only the authorized foreground", "switch_app", "notepad", "Excel", "then ("} {
		if strings.Contains(p, s) {
			t.Error("unexpected", s)
		}
	}
	ordinary := new(fakeClient)
	a := newWithEvidence(Config{Client: ordinary, Registry: tools.NewRegistry(&tools.Computer{})})
	c := &fakeClient{responses: []llm.Response{screenProposal(`{"action":"act","op":{"kind":"hotkey","key":"Ctrl+L"}}`)}}
	d := &desktopModelLab{client: c}
	h := []llm.Message{llm.UserText("previous-task")}
	got, err := a.streamComputer(t.Context(), d, st, h)
	if err != nil || ordinary.callCount() != 0 || c.callCount() != 1 {
		t.Fatal("wrong model lane", err)
	}
	seen := c.lastSeen()
	if len(seen) != 1 || len(seen[0].Content) != 6 {
		t.Fatal("unexpected model history", len(seen))
	}
	blocks := seen[0].Content
	if blocks[0].Text != st.Goal || !strings.Contains(blocks[2].Text, "comparison only") ||
		!strings.Contains(blocks[4].Text, "all displays") || blocks[3].ImageRef != "" || blocks[5].ImageRef != "" ||
		!strings.HasSuffix(blocks[3].DataURL, ",A") || !strings.HasSuffix(blocks[5].DataURL, ",B") {
		t.Fatal("image order, scope or identifiers")
	}
	req, err := tools.ValidateComputerCommand(got.Message.ToolCalls()[0].Input, st)
	if err != nil || req.Op.Ref != "keyboard" || req.Op.Key != "ctrl+l" || req.Observation != "wire-observation" {
		t.Fatal("invalid bound keyboard", err)
	}
	b, _ := json.Marshal(safeComputerMessage(got.Message))
	if strings.Contains(string(b), "ctrl+l") || strings.Contains(string(b), "wire-") {
		t.Fatal("private request leaked")
	}
}

func TestComputerDesktopSingleArgumentCorrection(t *testing.T) {
	st := screenDecision()
	short := screenProposal(`{"action":"act","op":{"kind":"click","x":20}}`)
	good := screenProposal(`{"action":"act","op":{"kind":"click","x":20,"y":0}}`)
	cancel := screenProposal(`{"action":"finish","text":"无法确定位置"}`)
	for _, tc := range []struct {
		name     string
		allow    bool
		in       []llm.Response
		attempts int
		ok       bool
	}{
		{"missing y", true, []llm.Response{short, good}, 2, true},
		{"abort", true, []llm.Response{short, cancel}, 2, true},
		{"changed x", true, []llm.Response{short, screenProposal(`{"action":"act","op":{"kind":"click","x":21,"y":0}}`)}, 2, false},
		{"changed command", true, []llm.Response{short, screenProposal(`{"action":"act","op":{"kind":"press","key":"enter"}}`)}, 2, false},
		{"stale", false, []llm.Response{short, good}, 1, false},
		{"bounded", true, []llm.Response{short, short, good}, 2, false},
		{"old ref", true, []llm.Response{screenProposal(`{"action":"act","op":{"kind":"invoke","ref":"old"}}`), good}, 1, false},
		{"unsupported key", true, []llm.Response{screenProposal(`{"action":"act","op":{"kind":"hotkey","key":"win+r"}}`), good}, 1, false},
		{"duplicate", true, []llm.Response{screenProposal(`{"action":"act","op":{"kind":"click","x":20,"x":7}}`), good}, 1, false},
		{"extra", true, []llm.Response{screenProposal(`{"action":"act","op":{"kind":"click","path":"private"}}`), good}, 1, false},
		{"empty", true, []llm.Response{screenProposal(`{"action":"act","op":{"kind":"click"}}`), good}, 1, false},
		{"parallel", true, []llm.Response{toolCalls("computer", "computer"), good}, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &fakeClient{responses: tc.in}
			a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Computer{})})
			d := &desktopModelLab{repairDesk: repairDesk{allow: tc.allow}, client: c}
			got, err := a.streamComputer(t.Context(), d, st, nil)
			if (err == nil) != tc.ok || c.callCount() != tc.attempts || d.claimed || slices.Contains(d.notes, "correction") != (tc.attempts == 2) {
				t.Fatalf("error=%v, attempts=%d, notes=%v", err, c.callCount(), d.notes)
			}
			if tc.ok && (got.Usage.Input != 16 || got.Timing.Total != 2*time.Second) {
				t.Error("total accounting")
			}
			if tc.name == "missing y" {
				req, err := tools.ValidateComputerCommand(got.Message.ToolCalls()[0].Input, st)
				if err != nil || req.Op.X != 20 || req.Op.Y != 0 || req.Op.FrameID != "wire-frame" {
					t.Fatal("not bound", err)
				}
			}
		})
	}
}
