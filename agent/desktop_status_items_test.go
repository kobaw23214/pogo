package agent

import (
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

func TestDesktopStatusItems(t *testing.T) {
	st := screenDecision()
	policy := desktopPolicy(st)
	st.View.StatusItems = "48"
	if desktopPolicy(st) != policy || !strings.Contains(desktopStatus(st), "status bar: 48 items") {
		t.Fatal("count missing or caching prefix changed")
	}
	d := new(previewDesk)
	partial := diveDeltas(t.Context(), d, st, true)
	partial(llm.Delta{Kind: llm.DeltaText, Text: "已打开。底部显示共有 **4"})
	partial(llm.Delta{Kind: llm.DeltaText, Text: "0 个项目**。"})
	if d.text != "已打开。底部显示共有 **" {
		t.Fatal("unverified spoken draft", d.text)
	}
	for _, resp := range []llm.Response{
		screenProposal(`{"action":"finish","text":"已打开。底部显示共有 **40 个项目**。可见 40 行。"}`),
		{StopReason: llm.StopEndTurn, Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "已打开。底部显示共有 **40 个项目**。可见 40 行。"}}}},
	} {
		out, code, _ := prepareComputerDecision(&desktopModelLab{}, st, resp, false, resp.StopReason == llm.StopEndTurn)
		if code != "" || out.Message.Text() != "已打开。底部显示共有 **48 个项目**。可见 40 行。" || len(out.Message.ToolCalls()) != 0 {
			t.Fatal(code, out.Message.Text())
		}
	}
	if got := CheckDesktopStatusClaim("The status bar shows 40 items.", "0"); got != "The status bar shows 0 items." {
		t.Fatal(got)
	}
	for _, text := range []string{"可见40个项目。", "其中40个文件。", "之前状态栏显示 40 个项目。", "状态栏显示 40 个项目已选中。", "文件大小 40 MB。", "状态栏显示 40 项，另一状态栏显示 8 项。", "状态栏显示 48 项。"} {
		if got := CheckDesktopStatusClaim(text, "48"); got != text {
			t.Error(got)
		}
	}
	st.View.DesktopRestricted = true
	if foregroundItems(st) != "" {
		t.Fatal("restricted data")
	}
	st.View.DesktopRestricted = false
	for _, raw := range []string{"", "-1", "001", "1\nclick", "1000000000"} {
		st.View.StatusItems = raw
		if foregroundItems(st) != "" {
			t.Fatal(raw)
		}
	}
}
