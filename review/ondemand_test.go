package review

import (
	"fmt"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/agent"
)

// The answer is one JSON object, which models wrap in a fence or in words now
// and then; the list comes out in the page's three severities, in order, with
// paths from the working directory.
func TestParseFindings(t *testing.T) {
	answer := "Here is the review.\n```json\n" + `{"summary": "两处问题。", "findings": [
		{"file": "/work/proj/src/calc.py", "line": "L3", "severity": "nit", "title": "  缺少类型说明  ", "evidence": "第 1 行"},
		{"path": "./src/calc.py", "line": 3, "end_line": 2, "severity": "Critical", "title": "空列表时除以零", "evidence": "average([]) 走到 total / 0"},
		{"file": "src/api.py", "line": 12, "severity": "warning", "title": "超时没有设置"},
		{"file": "", "line": 1, "severity": "high", "title": "没有文件的不算"},
		{"file": "src/x.py", "line": 1, "severity": "high", "title": "   "}
	]}` + "\n```\nThat is all."
	summary, findings, err := ParseFindings(answer, "/work/proj")
	if err != nil {
		t.Fatal(err)
	}
	if summary != "两处问题。" {
		t.Errorf("summary %q", summary)
	}
	want := []Finding{
		{File: "src/calc.py", Line: 3, Severity: SeverityHigh, Title: "空列表时除以零", Evidence: "average([]) 走到 total / 0"},
		{File: "src/api.py", Line: 12, Severity: SeverityMedium, Title: "超时没有设置"},
		{File: "src/calc.py", Line: 3, Severity: SeverityLow, Title: "缺少类型说明", Evidence: "第 1 行"},
	}
	if fmt.Sprint(findings) != fmt.Sprint(want) {
		t.Errorf("findings:\n got %+v\nwant %+v", findings, want)
	}

	// Nothing wrong is an answer; no list at all is not.
	if _, findings, err := ParseFindings(`{"summary": "没问题。", "findings": []}`, ""); err != nil || len(findings) != 0 {
		t.Errorf("an empty list: %v %v", findings, err)
	}
	for _, bad := range []string{"", "PASS", "NEEDS_WORK\n- something", `{"summary": "no list"}`, `{"findings": "none"}`} {
		if _, _, err := ParseFindings(bad, ""); err != ErrUnparsable {
			t.Errorf("%q: %v, want ErrUnparsable", bad, err)
		}
	}

	// At most MaxFindings, the most serious kept.
	var many []string
	for i := 0; i < MaxFindings+5; i++ {
		severity := "low"
		if i >= MaxFindings {
			severity = "high"
		}
		many = append(many, fmt.Sprintf(`{"file": "f%02d.go", "line": %d, "severity": %q, "title": "t%d"}`, i, i+1, severity, i))
	}
	_, findings, err = ParseFindings(`{"findings": [`+strings.Join(many, ",")+`]}`, "")
	if err != nil || len(findings) != MaxFindings || findings[0].Severity != SeverityHigh || findings[4].Severity != SeverityHigh || findings[5].Severity != SeverityLow {
		t.Errorf("the cut: %d findings, first %+v", len(findings), findings[:6])
	}
}

func TestSeverity(t *testing.T) {
	for word, want := range map[string]string{
		"high": SeverityHigh, "P0": SeverityHigh, "Blocker": SeverityHigh, "major": SeverityHigh,
		"medium": SeverityMedium, "warning": SeverityMedium, "": SeverityMedium, "大": SeverityMedium,
		"low": SeverityLow, "nit": SeverityLow, "Suggestion": SeverityLow, "P3": SeverityLow,
	} {
		if got := Severity(word); got != want {
			t.Errorf("Severity(%q) = %q, want %q", word, got, want)
		}
	}
}

// The task quotes the newest patches first within the budget, keeps the
// newest of what the user said, lists the latest commands, and asks for the
// list in the user's language.
func TestOnDemandTask(t *testing.T) {
	big := strings.Repeat("+x\n", maxPatchBytes/3)
	task := OnDemandTask(OnDemandRequest{
		Asked: []string{strings.Repeat("旧", onDemandAskedClip), "把平均值函数写出来"},
		Plan:  "1. 写 calc.py",
		Changes: []agent.ReviewChange{
			{Path: "old.py", Patch: big},
			{Path: "calc.py", Patch: "@@ -0,0 +1,3 @@\n+def average(values):\n"},
			{Path: "huge.bin", TooBig: true},
		},
		Commands:  []agent.ReviewCommand{{Command: "python -m pytest", Status: "exit 1"}},
		TestFiles: []string{"test_calc.py"},
	})
	for _, want := range []string{
		"(earlier messages left out)", "把平均值函数写出来", "<approved_plan>\n1. 写 calc.py\n</approved_plan>",
		"--- calc.py\n@@ -0,0 +1,3 @@\n+def average(values):", "--- huge.bin\n(no patch kept; read the file)",
		"- [exit 1] python -m pytest", "test_calc.py", `"severity": "high" | "medium" | "low"`, "the language the user wrote in",
	} {
		if !strings.Contains(task, want) {
			t.Errorf("the task lacks %q", want)
		}
	}
	if strings.Contains(task, strings.Repeat("旧", 100)) {
		t.Error("an old message past the clip is quoted")
	}
	if !strings.Contains(task, "--- old.py\n(patch not quoted here") {
		t.Error("the oldest patch, past the budget, is quoted anyway")
	}
	if !strings.HasPrefix(OnDemandSystemPrompt("/w"), "You are a code reviewer the user called on.") {
		t.Error("the system prompt's opening changed: the trial's fake model knows the reviewer by it")
	}
}
