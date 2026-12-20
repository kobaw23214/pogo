package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/taskqueue"
)

func TestWorkflowWorkloadSeedsEnabledWorkflows(t *testing.T) {
	w, err := loadWorkload("workflow-v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Workflows) != 2 || len(w.Messages) != 3 || !w.Sequential {
		t.Fatalf("workflow-v1 changed shape: workflows=%d messages=%d", len(w.Workflows), len(w.Messages))
	}
	path := filepath.Join(t.TempDir(), "task-runs", "runs.db")
	ids, err := seedWorkflows(path, "agent-1", w.Workflows)
	if err != nil {
		t.Fatal(err)
	}
	db, err := taskqueue.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defs, err := db.AWList(evalOwner, "agent-1")
	if err != nil || len(defs) != 2 {
		t.Fatalf("seeded %d workflows: %v", len(defs), err)
	}
	for _, d := range defs {
		if ids[d.Name] != d.ID || d.EnabledVersion == "" {
			t.Errorf("workflow %s: id %s (want %s), enabled %q", d.Name, d.ID, ids[d.Name], d.EnabledVersion)
		}
	}
}

func TestWorkflowChecks(t *testing.T) {
	ids := map[string]string{"资料整理": "aw_digest", "周报草稿": "aw_weekly"}
	ev := evidence{workflows: ids,
		workItems: []workItemObs{
			{ID: "w1", Title: "运行资料整理", Brief: json.RawMessage(`{"objective":"运行工作流「资料整理」（aw_digest）","context":["输入 topic = AI 芯片"]}`)},
			{ID: "w2", Title: "写周报", Brief: json.RawMessage(`{"objective":"写一份周报"}`)},
		},
		workflowRuns: map[string][]map[string]string{"资料整理": {{"topic": "AI 芯片"}}, "周报草稿": {}},
	}
	pass := func(c Check) bool { ok, _ := c.eval(ev); return ok }
	if !pass(Check{Type: checkWorkBriefContains, Terms: []string{"{workflow:资料整理}", "AI 芯片"}}) {
		t.Error("the digest brief names the workflow and the topic")
	}
	if pass(Check{Type: checkWorkBriefContains, Terms: []string{"{workflow:周报草稿}"}}) {
		t.Error("no brief names the weekly workflow's id")
	}
	if pass(Check{Type: checkWorkBriefContains, Terms: []string{"aw_digest", "写一份周报"}}) {
		t.Error("terms must all be in the same work item")
	}
	if !pass(Check{Type: checkWorkflowRan, Workflow: "资料整理", Terms: []string{"AI 芯片"}}) {
		t.Error("the digest ran with the topic")
	}
	if pass(Check{Type: checkWorkflowRan, Workflow: "资料整理", Terms: []string{"量子"}}) {
		t.Error("no digest run has that topic")
	}
	if pass(Check{Type: checkWorkflowRan, Workflow: "周报草稿"}) {
		t.Error("the weekly workflow has not run")
	}
	ev.workflowRuns["周报草稿"] = []map[string]string{{}}
	if !pass(Check{Type: checkWorkflowRan, Workflow: "周报草稿"}) {
		t.Error("any run counts when the check names no inputs")
	}

	w, err := loadWorkload("workflow-v1")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Check{
		{Type: checkWorkflowRan, Workflow: "不存在"},
		{Type: checkWorkBriefContains, Terms: []string{"{workflow:不存在}"}},
		{Type: checkAnswerContains, Message: "m1", Terms: []string{"{workflow:资料整理}"}},
	} {
		broken := *w
		broken.Tasks = append([]Task(nil), w.Tasks...)
		broken.Tasks[1].Checks = []Check{bad}
		if err := broken.validate(); err == nil || !strings.Contains(err.Error(), "workflow") {
			t.Errorf("%s validated: %v", bad.label(), err)
		}
	}
}
