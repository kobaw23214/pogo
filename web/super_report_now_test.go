package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/schedule"
	"github.com/yosukeno/pogo/taskqueue"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webunit"
)

func nowText(lines []nowLine) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.text + "\n")
	}
	return b.String()
}

// The scheduled tasks a report calls not working now: the latest run failed
// lately, or the host paused the task after it failed too often. A task that
// works again, one the user paused, one that ran out, another account's and
// the assistant's own are not; a failure older than a week is the task
// center's, not news.
func TestReportNowTellsTheScheduledTasksThatFail(t *testing.T) {
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	got := ensureSuper(t, h)
	db := reportQueue(t)
	mine := sessionResultOwnerKey(nil)
	someone := identity.LocalScope("someone")
	n := 0
	run := func(owner, sourceID, agentID string, out taskqueue.Outcome) {
		t.Helper()
		n++
		queued, _, err := db.Enqueue(taskqueue.Request{TaskID: "schedule:" + sourceID, Source: "schedule", SourceID: sourceID, Trigger: "time",
			TriggerID: fmt.Sprintf("t%d", n), DefinitionHash: "definition-" + sourceID, OwnerID: owner, AgentID: agentID, Title: sourceID, DueAt: time.Now().UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := db.Claim(queued.ID, 100)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Finish(claimed.ID, claimed.Revision, out); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond) // the next run is the newer one
	}
	run(mine, "nightly", writer.ID, taskqueue.Outcome{Status: taskqueue.Completed, SessionID: "nightly-1"})
	run(mine, "nightly", writer.ID, taskqueue.Outcome{Status: taskqueue.Failed, Error: "模型服务出错", SessionID: "nightly-2"})
	run(mine, "fixed", writer.ID, taskqueue.Outcome{Status: taskqueue.Failed, Error: "上次失败"})
	run(mine, "fixed", writer.ID, taskqueue.Outcome{Status: taskqueue.Completed, SessionID: "fixed-2"})
	run(sessionResultOwnerKey(&someone), "theirs", writer.ID, taskqueue.Outcome{Status: taskqueue.Failed, Error: "别人的错"})
	run(mine, "report", got.AgentID, taskqueue.Outcome{Status: taskqueue.Failed, Error: "助理自己的"})

	now := time.Now()
	jobs := []schedule.Job{
		{ID: "nightly", Title: "夜间汇总", AgentID: writer.ID, Enabled: true},
		{ID: "fixed", Title: "已经好了", AgentID: writer.ID, Enabled: true},
		{ID: "flaky", Title: "老是失败", AgentID: writer.ID, ConsecutiveFailures: schedule.MaxConsecutiveFailures, LastRunStatus: "error", LastRunAt: now.Add(-time.Hour)},
		{ID: "paused", Title: "我停的", AgentID: writer.ID, LastRunStatus: "error", LastRunAt: now.Add(-time.Hour)},
		{ID: "legacy", Title: "没有排队记录", AgentID: writer.ID, Enabled: true, LastRunStatus: "error", LastRunAt: now.Add(-2 * time.Hour)},
		{ID: "expired", Title: "过期了", AgentID: writer.ID, Enabled: true, LastRunStatus: "error", LastRunAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute).Format(time.RFC3339)},
	}
	b := &superReportBackend{m: h.mgr, router: got.SessionID}
	runs := b.ownerTaskRuns(db, "")
	text := nowText(b.brokenTasks(jobs, runs, "", now))
	for _, want := range []string{
		`scheduled task "夜间汇总" · 写作 · its latest run failed `,
		`: error "模型服务出错" · link /manage/agents/` + writer.ID + `/chat?task_session=nightly-2`,
		`scheduled task "老是失败" · 写作 · paused by the host after 10 failed runs in a row, the last `,
		`scheduled task "没有排队记录" · 写作 · its latest run failed `,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("what stands now lacks %q:\n%s", want, text)
		}
	}
	for _, banned := range []string{"已经好了", "我停的", "过期了", "别人的错", "助理自己的"} {
		if strings.Contains(text, banned) {
			t.Errorf("what stands now names %q:\n%s", banned, text)
		}
	}
	later := nowText(b.brokenTasks(jobs, runs, "", now.Add(8*24*time.Hour)))
	if strings.Contains(later, "夜间汇总") || strings.Contains(later, "没有排队记录") || !strings.Contains(later, "老是失败") {
		t.Errorf("a week later:\n%s", later)
	}
	if other := b.brokenTasks(nil, b.ownerTaskRuns(db, "ag_someone_else"), "ag_someone_else", now); len(other) != 0 {
		t.Errorf("another Agent's filter: %+v", other)
	}

	// The jobs are the account's own on its Agents, as the task center has
	// them, without the assistant's.
	t.Setenv(schedule.DirEnv, t.TempDir())
	store := schedule.NewStore(schedule.DefaultDir())
	for _, j := range []schedule.Job{
		{ID: "nightly", Title: "夜间汇总", AgentID: writer.ID, Kind: schedule.KindCron, Cron: "0 17 * * *", Prompt: "汇总", Enabled: true},
		{ID: "theirs", Title: "别人的", AgentID: writer.ID, Owner: &someone, Kind: schedule.KindCron, Cron: "0 17 * * *", Prompt: "汇总", Enabled: true},
		{ID: "report", Title: "工作报表", AgentID: got.AgentID, Kind: schedule.KindCron, Cron: "0 17 * * 5", Prompt: "报表", Enabled: true},
		{ID: "legacy-job", Title: "旧式任务", Kind: schedule.KindCron, Cron: "0 17 * * *", Prompt: "汇总", Enabled: true},
	} {
		if err := store.Add(j); err != nil {
			t.Fatal(err)
		}
	}
	owned := b.ownerJobs("")
	if len(owned) != 1 || owned[0].ID != "nightly" {
		t.Fatalf("owner's jobs = %+v", owned)
	}
	if theirs := (&superReportBackend{m: h.mgr, owner: &someone}).ownerJobs(""); len(theirs) != 1 || theirs[0].ID != "theirs" {
		t.Fatalf("the other account's jobs = %+v", theirs)
	}
}

// A workflow's runs: each run at a confirmation step waits for the user, and
// the workflow is not working when its newest run that ended, trials aside,
// failed lately while it is in use.
func TestReportNowJudgesWorkflowRuns(t *testing.T) {
	a := studioAgent{ID: "ag_w", studioInput: studioInput{Name: "写作"}}
	d := af.Definition{ID: "aw_1", Name: "资料整理", EnabledVersion: "v1"}
	now := time.Now()
	ago := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	runs := []af.Run{ // newest first, as the store lists them
		{ID: "hidden", Status: af.WaitingConfirmation, UpdatedAt: ago(time.Second)},
		{ID: "r5", Status: af.WaitingConfirmation, UpdatedAt: ago(time.Minute), SourceSessionID: "chat-1"},
		{ID: "r4", Status: af.Running, CreatedAt: ago(time.Hour)},
		{ID: "r3", Status: af.Completed, Trial: true, CreatedAt: ago(2 * time.Hour)},
		{ID: "r2", Status: af.Failed, Error: "第二步超时", CreatedAt: ago(3 * time.Hour)},
		{ID: "r1", Status: af.Failed, Error: "更早的失败", CreatedAt: ago(4 * time.Hour)},
	}
	allowed := func(id string) bool { return id != "hidden" }
	waiting, broken := workflowNowLines(a, d, runs, allowed, now)
	if len(waiting) != 1 || !strings.Contains(waiting[0].text, `workflow "资料整理" · 写作 · a run waits for the user's confirmation, since `) ||
		!strings.HasSuffix(waiting[0].text, "confirm it in the conversation it was started from: link /a/ag_w?c=chat-1") {
		t.Fatalf("waiting = %+v", waiting)
	}
	if len(broken) != 1 || !strings.Contains(broken[0].text, `workflow "资料整理" · 写作 · its latest run failed `) || !strings.HasSuffix(broken[0].text, `: error "第二步超时"`) {
		t.Fatalf("broken = %+v", broken)
	}
	off := d
	off.EnabledVersion = ""
	if _, broken := workflowNowLines(a, off, runs, allowed, now); len(broken) != 0 {
		t.Errorf("a workflow not in use is not working: %+v", broken)
	}
	if _, broken := workflowNowLines(a, d, runs, allowed, now.Add(8*24*time.Hour)); len(broken) != 0 {
		t.Errorf("a failure older than a week: %+v", broken)
	}
	recovered := []af.Run{{ID: "ok", Status: af.Completed, CreatedAt: ago(time.Hour)}, {ID: "old", Status: af.Failed, CreatedAt: ago(2 * time.Hour)}}
	if _, broken := workflowNowLines(a, d, recovered, allowed, now); len(broken) != 0 {
		t.Errorf("a workflow whose latest run completed: %+v", broken)
	}
	panel, _ := workflowNowLines(a, d, []af.Run{{ID: "x", Status: af.WaitingConfirmation, Trial: true}}, allowed, now)
	if len(panel) != 1 || !strings.Contains(panel[0].text, "(a trial run) · confirm it in the Agent's workflow panel") {
		t.Errorf("a run started from no conversation: %+v", panel)
	}
}

// The work board's open items whose Agent needs the user's decision wait for
// the user; those it could not finish are not working. Neither is listed
// twice when its conversation already waits.
func TestReportNowListsTheWorkItemsThatNeedTheUser(t *testing.T) {
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	got := ensureSuper(t, h)
	at := time.Now().UTC().Format(time.RFC3339Nano)
	item := func(id, title, session, state, report, summary string) superItem {
		return superItem{ID: id, AgentID: writer.ID, AgentName: "写作", Title: title, WorkerSessionID: session, State: state,
			LastReport: &workReport{Status: report, Summary: summary, At: at}, CreatedAt: at, UpdatedAt: at}
	}
	superLedgerMu.Lock()
	l, err := h.mgr.loadSuperLedgerLocked(nil)
	if err == nil {
		l.Items = append(l.Items,
			item("W1", "定稿周报", "w1-chat", "open", "needs_user", "两个版本选哪个？"),
			item("W2", "导出 PDF", "w2-chat", "open", "blocked", "缺字体"),
			item("W3", "已经交了", "w3-chat", "open", "done", "交了"),
			item("W4", "关掉了", "w4-chat", "done", "needs_user", "不用了"),
			item("W5", "对话在等", "w5-chat", "open", "needs_user", "在等"),
		)
		err = h.mgr.saveSuperLedgerLocked(nil, l)
	}
	superLedgerMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	b := &superReportBackend{m: h.mgr, router: got.SessionID}
	waiting, stuck := b.waitingItems("", map[string]bool{"w5-chat": true})
	if len(waiting) != 1 || !strings.Contains(waiting[0].text, `work item W1 · 写作 · "定稿周报" · its Agent reported `) ||
		!strings.HasSuffix(waiting[0].text, `that it needs the user's decision: "两个版本选哪个？" · link /a/`+writer.ID+`?c=w1-chat`) {
		t.Fatalf("waiting = %+v", waiting)
	}
	if len(stuck) != 1 || !strings.Contains(stuck[0].text, `work item W2 · 写作 · "导出 PDF"`) || !strings.Contains(stuck[0].text, `that it could not finish: "缺字体"`) {
		t.Fatalf("stuck = %+v", stuck)
	}
	if w, s := b.waitingItems("ag_someone_else", nil); len(w)+len(s) != 0 {
		t.Errorf("another Agent's filter: %+v %+v", w, s)
	}
}

// What is due later today, soonest first, at the time the scheduler fires
// it: not a task that fires on another day, not one that is off, and not a
// fire the scheduler still owes from before now.
func TestReportNowTellsWhatIsDueLaterToday(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.Local) // a Thursday
	created := now.Add(-time.Hour)
	job := func(id, title, cron string, on bool) schedule.Job {
		return schedule.Job{ID: id, Title: title, AgentID: "ag_w", Kind: schedule.KindCron, Cron: cron, Enabled: on, CreatedAt: created}
	}
	jobs := []schedule.Job{
		job("evening", "晚间汇总", "0 17 * * *", true),
		job("noon", "午间检查", "30 12 * * *", true),
		job("owed", "早上八点半", "30 8 * * *", true),
		job("off", "停了的", "0 18 * * *", false),
		job("friday", "周五的", "0 17 * * 5", true),
	}
	text := nowText(dueToday(jobs, now, func(string) string { return "写作" }))
	if want := "12:30 · scheduled task \"午间检查\" · 写作\n17:00 · scheduled task \"晚间汇总\" · 写作\n"; text != want {
		t.Fatalf("due today:\n%s\nwant:\n%s", text, want)
	}
}

// How what stands now reads in a report's facts: what waits and what is not
// working, the quota windows as shares and never amounts, what is due later
// today; a part with nothing to say is left out.
func TestReportNowReads(t *testing.T) {
	f := nowFacts{
		waiting: []nowLine{{2, `work item W1 · 写作 · "定稿周报" · its Agent reported 12-02 18:00 that it needs the user's decision`}},
		quota: []usageWindow{
			{usageQuota: usageQuota{Line: "glm", Hours: 5, Metric: "tokens", Limit: 1_000_000}, Used: 830_000, Percent: 83, State: "warn"},
			{usageQuota: usageQuota{Line: "deepseek", Hours: 24, Metric: "requests", Limit: 1200}, Used: 1200, Percent: 100, State: "over"},
			{usageQuota: usageQuota{Line: "kimi", Hours: 24, Metric: "cost", Limit: 50}, Used: 5, Percent: 10, State: "ok"},
		},
		today: []nowLine{{3, `17:00 · scheduled task "晚间汇总" · 写作`}},
	}
	var b strings.Builder
	writeStanding(&b, f)
	text := b.String()
	for _, want := range []string{
		"## Waiting for the user now: 1\n- work item W1 · 写作 · \"定稿周报\"",
		"## Not working now: 0\n- Nothing is failing",
		"## Model quotas now\n" +
			"- line \"glm\": the 5h window by tokens is 83.0% used, past the warning line\n" +
			"- line \"deepseek\": the 24h window by requests is 100.0% used, used up\n" +
			"- line \"kimi\": the 24h window by cost is 10.0% used, fine\n",
		"## Due later today\n- 17:00 · scheduled task \"晚间汇总\" · 写作\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("what stands now lacks %q:\n%s", want, text)
		}
	}
	for _, amount := range []string{"830000", "830,000", "1,000,000", "1200", "1,200"} {
		if strings.Contains(text, amount) {
			t.Errorf("what stands now shows a quota amount %q:\n%s", amount, text)
		}
	}
	if strings.Contains(text, "Results not looked at yet") {
		t.Errorf("an empty part is written:\n%s", text)
	}
	// What an Agent asked of a Web service reads as a whole phrase.
	for kind, want := range map[string]string{webunit.AskActivate: "put another version of it into use", webunit.AskConfigure: "change its settings", webunit.AskRestart: "restart it", "later": "act on it (later)"} {
		if got := askWords(kind); got != want {
			t.Errorf("askWords(%q) = %q, want %q", kind, got, want)
		}
	}
	// A long list is cut, and says how much was left out.
	f.waiting = nil
	for i := range nowListed + 5 {
		f.waiting = append(f.waiting, nowLine{int64(i), fmt.Sprintf("conversation %d", i)})
	}
	f.quota, f.today = nil, nil
	b.Reset()
	writeStanding(&b, f)
	text = b.String()
	if !strings.Contains(text, fmt.Sprintf("## Waiting for the user now: %d\n", nowListed+5)) || !strings.Contains(text, "- and 5 more\n") ||
		strings.Contains(text, fmt.Sprintf("conversation %d\n", nowListed)) || strings.Contains(text, "## Model quotas now") || strings.Contains(text, "## Due later today") {
		t.Errorf("a long list:\n%s", text)
	}
}

// The daily brief became part of the report (2026-12-04): a report whose
// period runs to today also says what stands now, and is told to start with
// it; one that ended before today does not. The account's own, end to end.
func TestTodaysReportSaysWhatStandsNow(t *testing.T) {
	t.Setenv(schedule.DirEnv, t.TempDir())
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	sess, err := h.mgr.createStudioConversation(writer, nil)
	if err != nil {
		t.Fatal(err)
	}
	studioAsk(t, h, sess.ID, "写一段周报")
	got := ensureSuper(t, h)
	since, until := reportDays()
	backend := &superReportBackend{m: h.mgr, router: got.SessionID}
	text, err := backend.Report(context.Background(), tools.ActivityReportRequest{Since: since, Until: until})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# Activity of the user's Agents, ",
		"## Waiting for the user now: 0\n- Nothing waits for the user.",
		"## Not working now: 0\n",
		"## Totals\n",
		"## Conversations, newest activity first\n",
		"写一段周报",
		"## Writing the report\nUnless the user asked for something else, in the user's language: first what stands now: what waits for the user",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("today's report lacks %q:\n%s", want, text)
		}
	}
	if strings.Index(text, "## Waiting for the user now") > strings.Index(text, "## Totals") {
		t.Errorf("what stands now comes after the totals:\n%s", text)
	}
	day := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	past, err := backend.Report(context.Background(), tools.ActivityReportRequest{Since: day, Until: day})
	if err != nil || strings.Contains(past, "now:") || strings.Contains(past, "what stands now") {
		t.Errorf("a period before today says what stands now: %v\n%s", err, past)
	}
	// A quiet period that runs to today still says what stands now.
	someone := identity.LocalScope("someone")
	theirs, err := (&superReportBackend{m: h.mgr, owner: &someone}).Report(context.Background(), tools.ActivityReportRequest{Since: until, Until: until})
	if err != nil || !strings.Contains(theirs, "No conversation with the user's Agents was active") && !strings.Contains(theirs, "no conversations with their Agents yet") ||
		!strings.Contains(theirs, "## Waiting for the user now: 0") || !strings.Contains(theirs, "say in one sentence that the period was quiet") || strings.Contains(theirs, "写一段周报") {
		t.Errorf("another account's quiet day: %v\n%s", err, theirs)
	}
}
