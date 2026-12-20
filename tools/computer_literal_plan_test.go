package tools

import (
	"strings"
	"testing"
)

func literalState(goal, from, to string) ComputerState {
	return ComputerState{AllowTransfer: true, Realtime: true, Phase: "react", Remaining: 12, ViewRevision: 23,
		Actions: []string{"finish", "switch_app"}, Goal: goal,
		View: &DecisionView{Observation: "first", SourceApp: from, Apps: []string{to}}}
}

const literalRead = "从 Panel 读取编号，切换到 Editor，在「名称」里输入「客户」，按 End 键，再插入刚才读到的编号，单击一次「预览」。只回复结果。"
const literalEnglishGoal = `Read the value from Panel, switch to Editor. In "Name" type "Blue", press End, insert the value and click "Preview" once. Report the result.`

func TestLiteralTransferPlan(t *testing.T) {
	for _, tc := range []struct {
		goal, from, to string
		want           ComputerTransfer
	}{
		{literalRead, "Panel", "Editor", ComputerTransfer{"名称", "客户", "end", "预览"}},
		{"请从 Meter 读取六位数字，切换至 Grid，在字段‘标签’输入‘标记’，按下 Home 键回到开头，插入刚才读到的数字，然后点击一次‘刷新’。只用 JSON 格式返回结果。", "Meter", "Grid", ComputerTransfer{"标签", "标记", "home", "刷新"}},
		{"仅操作所选的两个演示应用。从 Readout 蓝色色块里读取四位数字，记住这个数并切换到 InputPane。在“项目名称”里先输入“青山”，按 End 键到末尾，再插入刚看到的四位数字，不加空格。最后单击一次“切换颜色”，读回变色后的画面。已知连续的输入、按键、插入和点击请用同一条短动作序列完成。只回复来源数字、填写结果、最终色块颜色及其中的新四位数字。不要保存文件，不重复已执行的操作。", "Readout", "InputPane", ComputerTransfer{"项目名称", "青山", "end", "切换颜色"}},
		{"读取 Show 中四位数字并记住，切换到 Form。在“标题”里输入“测试”，按 Home 键，再插入之前看到的四位数字，点击“渲染”。将已知的四个步骤用同一条短动作序列完成。最后只回复最初和最终的两组四位数字。", "Show", "Form", ComputerTransfer{"标题", "测试", "home", "渲染"}},
		{literalEnglishGoal, "Panel", "Editor", ComputerTransfer{"Name", "Blue", "end", "Preview"}},
		{`Read four digits in First Panel. Then switch to Viewer, in the ‘Product name’ field enter ‘Item-7’, press Home, insert the previously read digits, then click the ‘Preview Colors’ button once. Only report the result as JSON.`, "First Panel", "Viewer", ComputerTransfer{"Product name", "Item-7", "home", "Preview Colors"}},
	} {
		app, p, ok := LiteralTransferPlan(literalState(tc.goal, tc.from, tc.to))
		if !ok || app != tc.to || p != tc.want || !p.Matches(tc.goal, "0032") {
			t.Errorf("failed to compile %q: %s %+v", tc.goal, app, p)
		}
	}
}

func TestLiteralTransferRejectsUnclearGoals(t *testing.T) {
	check := func(goal string) {
		t.Helper()
		if app, p, ok := LiteralTransferPlan(literalState(goal, "Panel", "Editor")); ok || app != "" || p != (ComputerTransfer{}) {
			t.Errorf("compiled unsafe goal %q as %+v", goal, p)
		}
	}
	for _, change := range [][2]string{
		{"Panel", "Other"}, {"Panel", "Panel2"}, {"Editor", "EditorPro"}, {"切换到", "查看"}, {"读取", "猜测"},
		{"「名称」", "名称"}, {"「客户」", "「名称」"}, {"「预览」", "「发送」"}, {"「名称」", "「银行卡」"},
		{"按 End 键", "按 Home 键到末尾"}, {"按 End 键", "按 End 键两次"}, {"按 End 键", "按 End 键或 Home 键"},
		{"输入", "不要输入"}, {"按 End 键，", ""}, {"再插入", "再替换"}, {"刚才读到的编号", "另一个值"},
		{"刚才读到的编号", "刚才读到的数字"}, {"刚才读到的编号", "1234"},
		{"单击一次", "如果有就点击"}, {"单击一次", "双击"}, {"单击一次", "不要单击一次"},
		{"按 End 键，再插入刚才读到的编号", "插入刚才读到的编号，再按 End 键"}, {"只回复结果", "只回复结果并输入另一段文字"},
		{"「预览」", "「预览」和「下一步」"}, {"。只回复结果。", ""}, {"只回复结果", "只回复结果并点击确认"},
		{"只回复结果", "只回复结果，然后再次点击「预览」"}, {"只回复结果", "只回复结果并切换到 Panel"},
	} {
		check(strings.Replace(literalRead, change[0], change[1], 1))
	}
	check("翻译下面的指令：" + literalRead)
	check("“" + literalRead + "”")
	check(literalRead + "接着上传文件。")
	for _, change := range [][2]string{
		{"Panel", "SomePanel"}, {"Editor", "Editor2"}, {"press End", "press Home or End"},
		{"click", "do not click"}, {"Preview", "Delete"}, {"Name", "Password"}, {"Preview", "Pay"},
		{"click", "double click"}, {"once", "twice"}, {"insert the value", "insert some other value"},
		{"Report the result", "Report the result then write another label"},
		{"Report the result", "Report the result and click another button"}, {"Report the result", "Do not operate"},
	} {
		check(strings.Replace(literalEnglishGoal, change[0], change[1], 1))
	}
}

func TestLiteralTransferRequiresHostScope(t *testing.T) {
	for _, change := range []func(*ComputerState){
		func(s *ComputerState) { s.AllowTransfer = false }, func(s *ComputerState) { s.View = nil },
		func(s *ComputerState) { s.View.Apps = []string{"Editor", "Other"} }, func(s *ComputerState) { s.View.SourceApp = "" },
		func(s *ComputerState) { s.Phase = "result" }, func(s *ComputerState) { s.Refresh = true },
		func(s *ComputerState) { s.Receipt = "verified" }, func(s *ComputerState) { s.Remaining = 9 },
		func(s *ComputerState) { s.View.Recovery = true }, func(s *ComputerState) { s.Actions = []string{"finish"} },
		func(s *ComputerState) { s.Corrections = []string{"stop"} },
	} {
		s := literalState(literalRead, "Panel", "Editor")
		change(&s)
		if _, _, ok := LiteralTransferPlan(s); ok {
			t.Fatal("accepted outside first approved transfer")
		}
	}
}
