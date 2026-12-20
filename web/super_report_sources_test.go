package web

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/taskqueue"
	"github.com/yosukeno/pogo/tools"
)

// reportQueue is an execution queue of the test's own, so the host's worker
// never picks up the runs a test puts in it.
func reportQueue(t *testing.T) *taskqueue.Store {
	t.Helper()
	db, err := taskqueue.Open(filepath.Join(t.TempDir(), "runs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func reportToday() (from, to int64) {
	since, until := reportDays()
	return dayBounds(since, until)
}

// The runs of scheduled tasks and watches that started in the period, the
// owner's alone: not another account's, not a workflow's execution segment,
// not the assistant's own scheduled report.
func TestActivityReportCountsTheScheduledRuns(t *testing.T) {
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	got := ensureSuper(t, h)
	db := reportQueue(t)
	mine := sessionResultOwnerKey(nil)
	someone := identity.LocalScope("someone")
	n := 0
	enqueue := func(owner, source, sourceID, agentID, title, workflow string) taskqueue.Run {
		t.Helper()
		n++
		run, _, err := db.Enqueue(taskqueue.Request{TaskID: source + ":" + sourceID, Source: source, SourceID: sourceID, Trigger: "time",
			TriggerID: fmt.Sprintf("t%d", n), DefinitionHash: "definition-" + sourceID, OwnerID: owner, AgentID: agentID, WorkflowID: workflow,
			Title: title, DueAt: time.Now().UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	finish := func(run taskqueue.Run, out taskqueue.Outcome) {
		t.Helper()
		claimed, err := db.Claim(run.ID, 100)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Finish(claimed.ID, claimed.Revision, out); err != nil {
			t.Fatal(err)
		}
	}
	first := enqueue(mine, "schedule", "brief", writer.ID, "每日简报", "")
	finish(first, taskqueue.Outcome{Status: taskqueue.Completed, SessionID: "brief-run-1"})
	// The failed run is the later one. Two runs made in the same millisecond tie, and the report then takes the
	// latest by run ID, which is random: wait the first one's millisecond out.
	for time.Now().UnixMilli() <= first.CreatedAt {
		time.Sleep(time.Millisecond)
	}
	finish(enqueue(mine, "schedule", "brief", writer.ID, "每日简报", ""), taskqueue.Outcome{Status: taskqueue.Failed, Error: "模型服务出错"})
	enqueue(mine, "sentinel", "w1", writer.ID, "盯着构建", "")
	enqueue(sessionResultOwnerKey(&someone), "schedule", "theirs", writer.ID, "别人的任务", "")
	enqueue(mine, "schedule", "segment", writer.ID, "工作流的一段", "aw_1")
	enqueue(mine, "schedule", "report", got.AgentID, "工作报表", "")

	b := &superReportBackend{m: h.mgr, router: got.SessionID}
	from, to := reportToday()
	tasks := b.periodTaskRuns(db, "", from, to)
	if len(tasks) != 2 {
		t.Fatalf("tasks = %d, want the brief and the watch", len(tasks))
	}
	since, until := reportDays()
	text := renderActivityReport(activityFacts{req: tools.ActivityReportRequest{Since: since, Until: until}, all: 1, from: from, to: to, now: time.Now(), tasks: tasks})
	for _, want := range []string{
		"- Scheduled tasks and watches: 3 runs in 2 tasks (1 completed, 1 failed, 1 queued).",
		"## Scheduled tasks and watches that ran",
		`- "每日简报" · scheduled task · 写作 · 2 runs (1 completed, 1 failed) · latest `,
		`, failed · error "模型服务出错"`,
		`- "盯着构建" · watch · 写作 · 1 run (1 queued)`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the facts lack %q:\n%s", want, text)
		}
	}
	for _, banned := range []string{"别人的任务", "工作流的一段", "工作报表"} {
		if strings.Contains(text, banned) {
			t.Errorf("the facts name %q:\n%s", banned, text)
		}
	}
	if past := b.periodTaskRuns(db, "", 0+1, time.Now().AddDate(0, 0, -3).UnixMilli()); len(past) != 0 {
		t.Errorf("runs from before the period: %d", len(past))
	}
	if other := b.periodTaskRuns(db, "ag_someone_else", from, to); len(other) != 0 {
		t.Errorf("another Agent's filter kept %d tasks", len(other))
	}
}

// Workflow runs of the owner's workflows in the period, trial runs counted
// apart.
func TestActivityReportCountsTheWorkflowRuns(t *testing.T) {
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	got := ensureSuper(t, h)
	db := reportQueue(t)
	key := sessionResultOwnerKey(nil)
	steps := []af.Step{{ID: "collect", Kind: "agent", Task: "整理资料", OutputFile: "notes.md"}}
	d, _, err := db.AWEdit(key, writer.ID, af.EditRequest{Action: "create", RequestID: "c1", Name: "资料整理", Steps: steps})
	if err != nil {
		t.Fatal(err)
	}
	if d, err = db.AWEnable(key, writer.ID, d.ID, d.Revision, d.DefinitionHash, true); err != nil {
		t.Fatal(err)
	}
	admit := func(id string, trial bool) {
		t.Helper()
		run := af.Run{ID: id, OwnerID: key, AgentID: writer.ID, WorkflowID: d.ID, VersionID: d.DefinitionHash, Definition: d,
			AgentFingerprint: "capability-fingerprint", AgentSnapshot: json.RawMessage(`{"revision":1,"tools":["read","write"]}`),
			Inputs: map[string]string{}, Trial: trial, SourceSessionID: "source-chat", Workspace: "agents/agent/workflow-runs/" + id}
		if _, _, _, err := db.AWAdmit(run, "admit-"+id); err != nil {
			t.Fatal(err)
		}
	}
	admit("run-trial", true)
	admit("run-real", false)
	someone := identity.LocalScope("someone")
	if _, _, err := db.AWEdit(sessionResultOwnerKey(&someone), writer.ID, af.EditRequest{Action: "create", RequestID: "c2", Name: "别人的流程", Steps: steps}); err != nil {
		t.Fatal(err)
	}

	b := &superReportBackend{m: h.mgr, router: got.SessionID}
	from, to := reportToday()
	flows := b.periodWorkflowRuns(db, []studioAgent{writer}, "", from, to)
	if len(flows) != 1 || flows[0].name != "资料整理" || flows[0].total != 1 || flows[0].trials != 1 {
		t.Fatalf("flows = %+v", flows)
	}
	since, until := reportDays()
	text := renderActivityReport(activityFacts{req: tools.ActivityReportRequest{Since: since, Until: until}, all: 1, from: from, to: to, now: time.Now(), flows: flows})
	for _, want := range []string{
		"- Workflow runs: 1 in 1 workflow (1 queued), and 1 trial run.",
		"## Workflow runs",
		`- "资料整理" · 写作 · 1 run (1 queued), 1 trial run · latest `,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the facts lack %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "别人的流程") {
		t.Errorf("another account's workflow is in the facts:\n%s", text)
	}
	if past := b.periodWorkflowRuns(db, []studioAgent{writer}, "", 1, time.Now().AddDate(0, 0, -3).UnixMilli()); len(past) != 0 {
		t.Errorf("runs from before the period: %+v", past)
	}
}

// Model usage is the account's own over the period's days, by Agent.
func TestActivityReportCountsTheUsage(t *testing.T) {
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	sess, err := h.mgr.createStudioConversation(writer, nil)
	if err != nil {
		t.Fatal(err)
	}
	studioAsk(t, h, sess.ID, "写一段周报")
	got := ensureSuper(t, h)
	b := &superReportBackend{m: h.mgr, router: got.SessionID}
	since, until := reportDays()
	u := b.periodUsage(since, until, "")
	if u.total.Calls == 0 || len(u.agents) == 0 || u.agents[0].name != "写作" {
		t.Fatalf("usage = %+v", u)
	}
	if only := b.periodUsage(since, until, "ag_someone_else"); only.total.Calls != 0 {
		t.Errorf("another Agent's usage: %+v", only)
	}
	someone := identity.LocalScope("someone")
	if theirs := (&superReportBackend{m: h.mgr, owner: &someone}).periodUsage(since, until, ""); theirs.total.Calls != 0 {
		t.Errorf("another account sees this one's usage: %+v", theirs)
	}
	text, err := b.Report(context.Background(), tools.ActivityReportRequest{Since: since, Until: until})
	if err != nil || !strings.Contains(text, fmt.Sprintf("- Model usage: %s;", plural(int(u.total.Calls), "call"))) {
		t.Fatalf("report = %q (%v)", text, err)
	}
}

// How the Web services and usage read in the facts, and that a period with
// only them is not an empty one.
func TestActivityReportWritesWebServicesAndUsage(t *testing.T) {
	from, to := reportToday()
	since, until := reportDays()
	f := activityFacts{req: tools.ActivityReportRequest{Since: since, Until: until, Period: "this_week"}, all: 3, from: from, to: to, now: time.Now(),
		sites: []activitySite{{name: "报名网站", agent: "写作", labels: []string{"v26.12.2-rc.1", "v26.12.3-rc.1"}, failed: 1, current: "v26.12.2-rc.1", state: "running"}},
		usage: activityUsage{total: usageSum{Calls: 12, Input: 34567, CacheRead: 20000, Output: 4567, Cost: 1.5, PricedCalls: 10},
			agents: []activityAgentUsage{{name: "写作", sum: usageSum{Calls: 8, Input: 30000, Output: 4000, Cost: 1.2, PricedCalls: 7}}, {name: "我的助理", sum: usageSum{Calls: 4, Input: 4567, Output: 567}}}},
	}
	text := renderActivityReport(f)
	for _, want := range []string{
		"# Activity of the user's Agents, this week, " + since + " to " + until,
		"- Web services: 2 new versions in 1 service; 1 of them failed to go into use.",
		"- Model usage: 12 calls; 34,567 input tokens, 20,000 read from cache, 4,567 output tokens; cost 1.50 in the unit the models are priced in, for 10 of the calls.",
		`- "报名网站" · 写作 · 2 new versions: v26.12.2-rc.1, v26.12.3-rc.1 · 1 of them failed to go into use · in use now v26.12.2-rc.1 · running`,
		"## Model usage by Agent",
		"- 写作: 8 calls; 30,000 input, 4,000 output tokens; cost 1.20",
		"- 我的助理: 4 calls; 4,567 input, 567 output tokens",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the facts lack %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "No conversation with") {
		t.Errorf("a period with new versions reads as an empty one:\n%s", text)
	}
	// Usage alone is not activity: the report itself spends some.
	f.sites = nil
	if text := renderActivityReport(f); !strings.Contains(text, "No conversation with the user's Agents was active in this period") {
		t.Errorf("a period with only usage:\n%s", text)
	}
}
