package agent

import (
	"context"
	"github.com/yosukeno/pogo/llm"
	"testing"
)

type previewDesk struct {
	decisionDesk
	text string
}

func (*previewDesk) DivePreviewEnabled() bool                  { return true }
func (d *previewDesk) DivePreview(_ context.Context, s string) { d.text = s }

func TestDivePreview(t *testing.T) {
	d := new(previewDesk)
	st := screenDecision()
	st.Realtime, st.FullDesktop = true, true
	st.Actions = []string{"act", "finish"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := llm.Delta{Kind: llm.DeltaToolCallStart, ToolName: "computer", ToolID: "x"}
	args := func(s string) llm.Delta { return llm.Delta{Kind: llm.DeltaToolCallArgs, ToolID: "x", Text: s} }
	stream := diveDeltas(ctx, d, st, false)
	stream(llm.Delta{Kind: llm.DeltaThinking, Text: "hidden"})
	stream(llm.Delta{Kind: llm.DeltaText, Text: "intermediate"})
	stream(start)
	stream(args(`{"action":"act","op":{"text":"private"}}`))
	if d.text != "" {
		t.Fatal("non-answer leaked")
	}
	stream = diveDeltas(ctx, d, st, false)
	stream(start)
	stream(args(`{"action": "finish", "te`))
	stream(args(`xt":"第一句。\n- **项目**`))
	if d.text != "第一句。\n- **项目**" {
		t.Fatal(d.text)
	}
	stream(args(`\u5`))
	stream(args(`97d"}`))
	if d.text != "第一句。\n- **项目**好" {
		t.Fatal(d.text)
	}
	stream = diveDeltas(ctx, d, st, true)
	stream(llm.Delta{Kind: llm.DeltaText, Text: "result"})
	cancel()
	stream(llm.Delta{Kind: llm.DeltaText, Text: "stale"})
	if d.text != "result" {
		t.Fatal(d.text)
	}
}

func TestDesktopFinishAsPlainText(t *testing.T) {
	s := screenDecision()
	envelope := `{"action":"finish","text":"窗口已打开。\n- **栏目**：样例"}`
	for _, suffix := range []string{"", "\n\n（未操作窗口内容。）"} {
		input := envelope + suffix
		resp := llm.Response{StopReason: llm.StopEndTurn, Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: input}}}}
		got, code, _ := prepareComputerDecision(&desktopModelLab{}, s, resp, false, false)
		if code != "" || got.Message.Text() != "窗口已打开。\n- **栏目**：样例"+suffix || len(got.Message.ToolCalls()) != 0 {
			t.Fatal(code, got.Message.Text())
		}
	}
	for _, raw := range []string{`{"action":"act","op":{"kind":"press","key":"enter"}}`, `{"action":"finish","text":"x","op":{}}`, `{"action":"finish","text":"x","text":"y"}`, `{"text":"x"}`, envelope + "\n" + envelope, "例子 " + envelope} {
		if desktopFinishText(raw) != raw {
			t.Fatal("interpreted nonterminal content", raw)
		}
	}
	d := new(previewDesk)
	stream := diveDeltas(t.Context(), d, s, true)
	stream(llm.Delta{Kind: llm.DeltaText, Text: envelope[:6]})
	stream(llm.Delta{Kind: llm.DeltaText, Text: envelope[6:]})
	if d.text != "" {
		t.Fatal("JSON was sent to speech")
	}
}
