package review

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestParseVerdict(t *testing.T) {
	tests := []struct {
		answer   string
		pass     bool
		findings string
		bad      bool
	}{
		{answer: "PASS", pass: true},
		{answer: "  PASS\nlooks right", pass: true},
		{answer: "NEEDS_WORK\n- settings.json 没改\n- sender.py 还在读旧名字", findings: "- settings.json 没改\n- sender.py 还在读旧名字"},
		{answer: "NEEDS_WORK", bad: true},
		{answer: "pass", bad: true},
		{answer: "I think it passes.\nPASS", bad: true},
		{answer: "", bad: true},
	}
	for _, tt := range tests {
		pass, findings, err := ParseVerdict(tt.answer)
		if (err != nil) != tt.bad || pass != tt.pass || findings != tt.findings {
			t.Errorf("ParseVerdict(%q) = %v, %q, %v", tt.answer, pass, findings, err)
		}
	}
}

// The reviewer is given focused material, and all of it: the user's words in
// order, each change, each command with how it ended, and the fact about tests.
func TestTaskHoldsWhatTheReviewerIsGiven(t *testing.T) {
	task := Task(agent.FinishReviewRequest{
		Round: 1,
		Asked: []string{"把 timeout 改名叫 timeout_seconds", "旧名字不再支持"},
		Changes: []agent.ReviewChange{
			{Path: "app/config.py", Patch: "@@ -1 +1 @@\n-timeout\n+timeout_seconds\n"},
			{Path: "data/big.csv", TooBig: true},
		},
		Commands:  []agent.ReviewCommand{{Command: "python3 -m unittest", Status: "exit 0"}, {Command: "sleep\n 600", Status: "timed out"}},
		TestFiles: []string{"app/test_config.py"},
	})
	for _, want := range []string{
		"<request>\n把 timeout 改名叫 timeout_seconds\n\n(later, the user added:)\n旧名字不再支持\n</request>",
		"Changes (2):",
		"--- app/config.py\n@@ -1 +1 @@\n-timeout\n+timeout_seconds\n",
		"--- data/big.csv\n(no patch kept; read the file)",
		"- [exit 0] python3 -m unittest\n",
		"- [timed out] sleep 600\n",
		"Test files among the changed files, going by their names: app/test_config.py.",
		"First line of your answer: exactly PASS or NEEDS_WORK.",
	} {
		if !strings.Contains(task, want) {
			t.Errorf("the task lacks %q:\n%s", want, task)
		}
	}
	if strings.Contains(task, "second look") {
		t.Errorf("round one is worded as a second look:\n%s", task)
	}

	nothingRun := Task(agent.FinishReviewRequest{Round: 1, Asked: []string{"x"}, Changes: []agent.ReviewChange{{Path: "a"}}})
	for _, want := range []string{"(none: nothing was run)", "going by their names: none."} {
		if !strings.Contains(nothingRun, want) {
			t.Errorf("the task lacks %q:\n%s", want, nothingRun)
		}
	}
}

// Round two is told what round one found and that it is looking only at what
// changed since.
func TestTaskForTheSecondLook(t *testing.T) {
	task := Task(agent.FinishReviewRequest{
		Round: 2, Asked: []string{"改名"}, Earlier: "- settings.json 没改",
		Changes: []agent.ReviewChange{{Path: "app/settings.json", Patch: "@@"}},
	})
	for _, want := range []string{"<earlier_findings>\n- settings.json 没改\n</earlier_findings>", "only those made since then", "Changes (1):"} {
		if !strings.Contains(task, want) {
			t.Errorf("the task lacks %q:\n%s", want, task)
		}
	}
}

// What is quoted is bounded; what is not quoted is named, so that the
// reviewer knows to read it.
func TestTaskBoundsThePatchesItQuotes(t *testing.T) {
	huge := strings.Repeat("+line\n", maxPatchBytes/6+10)
	task := Task(agent.FinishReviewRequest{Round: 1, Asked: []string{"x"}, Changes: []agent.ReviewChange{
		{Path: "small.go", Patch: "@@ small"}, {Path: "huge.go", Patch: huge}, {Path: "after.go", Patch: "@@ after"},
	}})
	if len(task) > maxPatchBytes {
		t.Errorf("the task is %d bytes", len(task))
	}
	for _, want := range []string{"--- small.go\n@@ small", "--- huge.go\n(patch not quoted here,", "--- after.go\n@@ after"} {
		if !strings.Contains(task, want) {
			t.Errorf("the task lacks %q", want)
		}
	}
}

// scripted is a model that answers from a script and records what it was sent.
type scripted struct {
	mu      sync.Mutex
	replies []llm.Response
	systems []string
	tools   [][]string
}

func (*scripted) Model() string { return "scripted" }

func (s *scripted) Stream(_ context.Context, system string, _ []llm.Message, schemas []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.systems = append(s.systems, system)
	var names []string
	for _, schema := range schemas {
		names = append(names, schema.Name)
	}
	s.tools = append(s.tools, names)
	i := len(s.systems) - 1
	if i >= len(s.replies) {
		i = len(s.replies) - 1
	}
	return s.replies[i], nil
}

func say(text string) llm.Response {
	return llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: text}}},
		StopReason: llm.StopEndTurn, Usage: llm.Usage{Input: 40, Output: 4},
	}
}

func read(path string) llm.Response {
	args, _ := json.Marshal(map[string]string{"path": path})
	return llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "r1", Name: "read", Input: args}}},
		StopReason: llm.StopToolUse, Usage: llm.Usage{Input: 30, Output: 3},
	}
}

// A round end to end: a fresh agent that can only read looks at a file and
// gives its verdict, and what that cost comes back with it.
func TestRunReadsAndGivesAVerdict(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "config.py"), []byte("DEFAULTS = {'timeout': 30}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := &scripted{replies: []llm.Response{read("config.py"), say("NEEDS_WORK\n- config.py 里还是旧名字 timeout")}}
	cfg := Config{Client: model, Registry: tools.New(tools.Options{Cwd: cwd, ReadOnly: true}), Cwd: cwd}

	verdict, err := Run(context.Background(), cfg, agent.FinishReviewRequest{Round: 1, Asked: []string{"改名"}, Changes: []agent.ReviewChange{{Path: "config.py"}}})
	if err != nil {
		t.Fatal(err)
	}
	if verdict.Pass || verdict.Findings != "- config.py 里还是旧名字 timeout" {
		t.Errorf("verdict = %+v", verdict)
	}
	if verdict.Usage.Input != 70 || verdict.Usage.Output != 7 {
		t.Errorf("usage = %+v", verdict.Usage)
	}
	if len(model.systems) != 2 || !strings.Contains(model.systems[0], "You are a reviewer.") || !strings.Contains(model.systems[0], cwd) {
		t.Errorf("system prompts = %q", model.systems)
	}
	// It can look and cannot touch.
	declared := strings.Join(model.tools[0], " ")
	for _, name := range []string{"write", "edit", "bash", tools.SubmitPlanName, tools.RequestUserInputName} {
		if strings.Contains(" "+declared+" ", " "+name+" ") {
			t.Errorf("the reviewer was given %s: %s", name, declared)
		}
	}
	if !strings.Contains(" "+declared+" ", " read ") {
		t.Errorf("the reviewer cannot read: %s", declared)
	}
}

// An answer that is no verdict is an error, and still reports what it cost.
func TestRunWithoutAVerdictIsAnError(t *testing.T) {
	cwd := t.TempDir()
	model := &scripted{replies: []llm.Response{say("看起来没什么问题。")}}
	verdict, err := Run(context.Background(), Config{Client: model, Registry: tools.New(tools.Options{Cwd: cwd, ReadOnly: true}), Cwd: cwd},
		agent.FinishReviewRequest{Round: 1, Asked: []string{"x"}, Changes: []agent.ReviewChange{{Path: "a"}}})
	if err == nil || verdict.Pass || verdict.Usage.Input != 40 {
		t.Errorf("verdict = %+v, err = %v", verdict, err)
	}
}

// A reviewer that never stops reading is stopped: MaxTurns model calls, and
// then whatever it last said is not a verdict.
func TestRunIsBoundedInCalls(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	model := &scripted{replies: []llm.Response{read("a.txt")}}
	_, err := Run(context.Background(), Config{Client: model, Registry: tools.New(tools.Options{Cwd: cwd, ReadOnly: true}), Cwd: cwd},
		agent.FinishReviewRequest{Round: 1, Asked: []string{"x"}, Changes: []agent.ReviewChange{{Path: "a.txt"}}})
	if err == nil {
		t.Error("a reviewer that gave no verdict passed")
	}
	if n := len(model.systems); n != MaxTurns {
		t.Errorf("model calls = %d, want %d", n, MaxTurns)
	}
}

// An approved plan is given to the reviewer as written and as part of what
// was asked: where it differs from the request, the plan is what the user saw
// and agreed to.
func TestTaskCarriesTheApprovedPlan(t *testing.T) {
	const plan = "1. 只改 app/config.py\n2. 旧名字保留一个版本，打印弃用提示"
	req := agent.FinishReviewRequest{
		Round: 1, Asked: []string{"把 timeout 改名叫 timeout_seconds"}, Plan: plan,
		Changes: []agent.ReviewChange{{Path: "app/config.py", Patch: "@@ -1 +1 @@\n-timeout\n+timeout_seconds\n"}},
	}
	task := Task(req)
	for _, want := range []string{
		"<request>\n把 timeout 改名叫 timeout_seconds\n</request>",
		"<approved_plan>\n" + plan + "\n</approved_plan>",
		"hold the changes to the plan",
		"Decide whether the changes do what the user asked and what the plan they approved says.",
	} {
		if !strings.Contains(task, want) {
			t.Errorf("the task lacks %q:\n%s", want, task)
		}
	}
	if strings.Index(task, "<approved_plan>") < strings.Index(task, "</request>") || strings.Index(task, "<approved_plan>") > strings.Index(task, "Changes (1):") {
		t.Errorf("the plan does not sit between the request and the changes:\n%s", task)
	}

	req.Plan = ""
	if plain := Task(req); strings.Contains(plain, "approved_plan") || strings.Contains(plain, "the plan") ||
		!strings.Contains(plain, "Decide whether the changes do what the user asked. First line") {
		t.Errorf("a task without a plan speaks of one:\n%s", plain)
	}

	// A run that nobody started in words, reviewed against its plan alone.
	req.Plan, req.Asked = plan, nil
	alone := Task(req)
	if strings.Contains(alone, "<request>") || !strings.Contains(alone, "<approved_plan>\n"+plan) ||
		!strings.Contains(alone, "Decide whether the changes do what the plan the user approved says.") {
		t.Errorf("a task with a plan and no request:\n%s", alone)
	}
}
