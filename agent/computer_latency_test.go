package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

type desktopCacheLab struct{ desktopModelLab }

func (d *desktopCacheLab) ComputerPrompt(ctx context.Context, m []llm.Message) (context.Context, []llm.Message, context.CancelFunc) {
	show := llm.Block{Type: llm.BlockToolResult, Text: "untrusted label", Images: []llm.Block{
		{Type: llm.BlockImage, ImageW: 256, ImageH: 128, DataURL: "data:image/png;base64,A"},
		{Type: llm.BlockImage, ImageW: 1380, ImageH: 776, DataURL: "data:image/png;base64,B"},
	}}
	return ctx, append(m, llm.Message{Role: llm.RoleUser, Content: []llm.Block{show}}), func() {}
}
func TestComputerDesktopCachePrefixAndBounds(t *testing.T) {
	st := screenDecision()
	st.View.ForegroundDetail = true
	before := desktopPolicy(st)
	st.Progress = "verified latest step"
	st.Receipt = "verified"
	st.View.ScreenMode = "Monitor filled"
	st.Corrections = []string{"new correction"}
	if desktopPolicy(st) != before || strings.Contains(before, st.Progress) {
		t.Fatal("dynamic status in system")
	}
	for _, tc := range []struct {
		arg string
		ok  bool
	}{
		{`{"action":"act","op":{"kind":"click","x":767,"y":510}}`, true},
		{`{"action":"act","op":{"kind":"click","x":1380,"y":510}}`, false},
	} {
		c := &fakeClient{responses: []llm.Response{screenProposal(tc.arg)}}
		a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(&tools.Computer{})})
		d := &desktopCacheLab{desktopModelLab{client: c}}
		_, err := a.streamComputer(t.Context(), d, st, nil)
		if (err == nil) != tc.ok {
			t.Fatal("projection gate", tc.arg, err)
		}
		blocks := c.lastSeen()[0].Content
		if !strings.HasPrefix(blocks[0].Text, st.Goal) || !strings.Contains(blocks[0].Text, "new correction") ||
			!strings.Contains(blocks[1].Text, st.Progress) || !strings.Contains(blocks[1].Text, "1380×776") ||
			!strings.Contains(blocks[1].Text, "Do not toggle F11") || !strings.Contains(blocks[4].Text, "foreground detail") ||
			strings.Contains(blocks[4].Text, "all displays") || st.View.TargetWidth != 1380 {
			t.Fatal("incorrect current status")
		}
	}
}
