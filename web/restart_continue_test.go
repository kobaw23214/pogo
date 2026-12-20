package web

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/schedule"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/taskqueue"
)

// crashedScheduleRun is a scheduled run of an Agent that a process ended in
// the middle of, as the next process finds it: the ledger says the run was
// going, its conversation holds the turn it finished and the mark that a run
// was going, and, if toolsGoing, a tool call that had begun.
type crashedScheduleRun struct {
	run     taskqueue.Run
	session string
}

func crashScheduleRun(t *testing.T, h *harness, dir string, toolsGoing, anotherRun bool) crashedScheduleRun {
	t.Helper()
	a := createStudioAgent(t, h, "Task Agent", "do the task", "ready")
	body := map[string]any{"name": "nightly", "agent_id": a.ID, "prompt": "写日报", "kind": "every", "every_sec": 3600, "timezone": "UTC"}
	agentScheduleResponse(t, h.do("POST", "/api/schedule/jobs", studioBody(body)), 201)
	job, err := schedule.NewStore(dir).Find("nightly")
	if err != nil {
		t.Fatal(err)
	}
	db := taskRunsDB(t, h.mgr)
	// Admitted and claimed before the live pump can see it queued.
	h.mgr.taskRuns.mu.Lock()
	payload, _ := json.Marshal(scheduleTaskPayload{Directory: dir})
	run, _, err := db.Enqueue(taskqueue.Request{TaskID: "schedule:" + job.ID, Source: "schedule", SourceID: job.ID,
		Trigger: schedule.TriggerManual, TriggerID: "manual:before-crash", DefinitionHash: schedule.DefinitionHash(job),
		OwnerID: sessionResultOwnerKey(nil), AgentID: a.ID, Title: job.ID, Payload: payload})
	if err == nil {
		run, err = db.Claim(run.ID, taskRunConcurrency)
	}
	h.mgr.taskRuns.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	runID := run.ID
	if anotherRun {
		runID = "another-run"
	}
	sess, err := h.mgr.createScheduleConversation(a, nil, session.BackgroundTaskIdentity{Source: "schedule",
		TaskID: "schedule:" + job.ID, SourceID: job.ID, AgentID: a.ID, OwnerID: sessionResultOwnerKey(nil), RunID: runID}, "")
	if err != nil {
		t.Fatal(err)
	}
	if run, err = db.AttachSession(run.ID, run.Revision, sess.ID); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	err = sess.store.AppendAll([]llm.Message{
		llm.UserText("写日报"),
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "t1", Name: "read", Input: json.RawMessage(`{"path":"notes.md"}`)}}},
		{Role: llm.RoleUser, Content: []llm.Block{{Type: llm.BlockToolResult, ToolUseID: "t1", Text: "今天合并了三个分支。"}}},
	})
	if err == nil {
		err = sess.store.MarkRunning("run-before-crash")
	}
	if err == nil && toolsGoing {
		err = sess.store.AddToolsRunning([]string{"t2"})
	}
	sess.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	return crashedScheduleRun{run: run, session: sess.ID}
}

// continuationOf is the run admitted to go on after interrupted, if any.
func continuationOf(t *testing.T, db *taskqueue.Store, interrupted string) (taskqueue.Run, bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := db.List(taskqueue.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range runs {
			if r.RetryOf == interrupted {
				return r, true
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return taskqueue.Run{}, false
}

// A scheduled run the process ended in the middle of, after a turn whose
// results were written, goes on once by itself when the server is back: in
// its own conversation, with "继续", as a person would. The interrupted run
// keeps its outcome.
func TestAScheduledRunACrashInterruptedGoesOnInItsConversation(t *testing.T) {
	dir := scheduleEnv(t)
	root, sessions := realTempDir(t), realTempDir(t)
	same := func(c *Config) { c.Cwd, c.SessionDir, c.ScheduleTickInterval = root, sessions, time.Hour }
	first, _ := newStudioHarness(t, []llm.Response{textTurn("unused")}, same)
	crashed := crashScheduleRun(t, first, dir, false, false)
	first.srv.Close()
	first.mgr.Close()

	second, cap := newStudioHarness(t, []llm.Response{textTurn("日报写好了。")}, same)
	db := taskRunsDB(t, second.mgr)
	next, ok := continuationOf(t, db, crashed.run.ID)
	if !ok || next.Trigger != taskqueue.TriggerRestart {
		t.Fatalf("no continuation after the restart: %+v", next)
	}
	done := taskRunsAwait(t, db, next.ID, taskqueue.Completed)
	if done.SessionID != crashed.session || done.Summary != "日报写好了。" {
		t.Errorf("continuation: %+v", done)
	}
	if old, err := db.Get(crashed.run.ID); err != nil || old.Status != taskqueue.Interrupted || old.EndReason != taskqueue.EndControllerRestart {
		t.Errorf("the interrupted run: %+v %v", old, err)
	}
	_, _, histories, _ := cap.snapshot()
	if len(histories) != 1 {
		t.Fatalf("model calls = %d, want 1", len(histories))
	}
	// The task's words, the turn it finished, then "继续": it goes on from
	// where it stopped. (The request may end with the host's state note.)
	asked, read, goOn := -1, -1, -1
	for i, m := range histories[0] {
		switch {
		case m.Role == llm.RoleUser && m.Text() == "写日报" && asked < 0:
			asked = i
		case m.Role == llm.RoleUser && m.Text() == resumePrompt:
			goOn = i
		}
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult && b.ToolUseID == "t1" {
				read = i
			}
		}
	}
	if asked < 0 || read <= asked || goOn <= read {
		t.Errorf("the model was not asked to go on from where the run stopped (task %d, result %d, 继续 %d)", asked, read, goOn)
	}
	// Once: nothing more is admitted for it.
	runs, _ := db.List(taskqueue.Filter{TaskID: "schedule:nightly"})
	if len(runs) != 2 {
		t.Errorf("runs of the task = %d, want the interrupted one and its continuation", len(runs))
	}
}

// Where a tool call had begun when the process ended, what it did is not
// known: the run does not go on by itself, and its continuation says why.
// Nor does one whose conversation someone already went on in, or a
// conversation that is not that run's own.
func TestAScheduledRunDoesNotGoOnWhereItCannotBeSure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		toolsGoing bool
		goneOn     bool
		anotherRun bool
		reason     string
	}{
		{"a tool call was going", true, false, false, "还有工具在执行"},
		{"someone went on in it", false, true, false, "已经有人接着做过了"},
		{"another run's conversation", false, false, true, "不是那次被打断的运行自己的对话"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := scheduleEnv(t)
			root, sessions := realTempDir(t), realTempDir(t)
			same := func(c *Config) { c.Cwd, c.SessionDir, c.ScheduleTickInterval = root, sessions, time.Hour }
			first, _ := newStudioHarness(t, []llm.Response{textTurn("unused")}, same)
			crashed := crashScheduleRun(t, first, dir, tc.toolsGoing, tc.anotherRun)
			if tc.goneOn {
				sess, err := first.mgr.Get(crashed.session)
				if err != nil {
					t.Fatal(err)
				}
				sess.mu.Lock()
				err = sess.store.MarkRunning("")
				sess.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			first.srv.Close()
			first.mgr.Close()

			second, cap := newStudioHarness(t, []llm.Response{textTurn("不该有这一次。")}, same)
			db := taskRunsDB(t, second.mgr)
			next, ok := continuationOf(t, db, crashed.run.ID)
			if !ok {
				t.Fatal("no record of the continuation")
			}
			done := taskRunsAwait(t, db, next.ID, taskqueue.Failed)
			if !strings.Contains(done.Error, tc.reason) {
				t.Errorf("continuation: %+v, want the reason %q", done, tc.reason)
			}
			if _, _, histories, _ := cap.snapshot(); len(histories) != 0 {
				t.Errorf("the model was called %d times", len(histories))
			}
		})
	}
}

// Only an Agent's scheduled run, bound to its conversation, begun within the
// task's time limit, and not itself a continuation, goes on after a crash;
// and only one that a crash interrupted.
func TestOnlyARecentScheduledRunACrashInterruptedGoesOn(t *testing.T) {
	now := time.Now()
	base := taskqueue.Run{Request: taskqueue.Request{Source: "schedule", AgentID: "a1", Trigger: schedule.TriggerManual},
		Status: taskqueue.Interrupted, EndReason: taskqueue.EndControllerRestart, SessionID: "s1", StartedAt: now.Add(-time.Hour).UnixMilli()}
	if !restartContinuable(base, now) {
		t.Fatal("the run that may go on does not")
	}
	for name, change := range map[string]func(*taskqueue.Run){
		"begun past the time limit": func(r *taskqueue.Run) { r.StartedAt = now.Add(-schedule.DefaultJobTimeout - time.Minute).UnixMilli() },
		"a sentinel's":              func(r *taskqueue.Run) { r.Source = "sentinel" },
		"no Agent":                  func(r *taskqueue.Run) { r.AgentID = "" },
		"a workflow's":              func(r *taskqueue.Run) { r.WorkflowID = "w1" },
		"a continuation":            func(r *taskqueue.Run) { r.Trigger = taskqueue.TriggerRestart },
		"no conversation":           func(r *taskqueue.Run) { r.SessionID = "" },
		"stopped, not crashed":      func(r *taskqueue.Run) { r.EndReason = "" },
		"failed":                    func(r *taskqueue.Run) { r.Status = taskqueue.Failed },
	} {
		r := base
		change(&r)
		if restartContinuable(r, now) {
			t.Errorf("%s: goes on", name)
		}
	}
}

// Before a batch of tool calls begins, the conversation's run marker names
// them, and once their results are in the transcript it no longer does:
// what a restart reads to tell whether a tool was going.
func TestAToolCallIsWrittenDownWhileItRuns(t *testing.T) {
	var marker string
	var cleared bool
	cat := func(call string) llm.Response {
		raw, _ := json.Marshal(map[string]string{"command": "cat " + marker})
		return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{
			{Type: llm.BlockToolUse, ID: call, Name: "bash", Input: raw}}}, StopReason: llm.StopToolUse}
	}
	h := newHarness(t, func(n int) (llm.Response, error) {
		switch n {
		case 1:
			return cat("t1"), nil
		case 2:
			// The first batch's results reach the transcript, and t1 comes off.
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if raw, err := os.ReadFile(marker); err == nil && !strings.Contains(string(raw), `"t1"`) {
					cleared = true
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			return cat("t2"), nil
		}
		return textTurn("done"), nil
	})
	id := h.createSession()
	marker = h.session(id).store.Path() + ".running.json"
	h.session(id).SetPolicy(ModeAuto, 0) // reading beside the transcript needs no one to approve it
	h.start(id, "看一下").wait(t, EvRunEnd)
	var outputs []string
	for _, m := range h.session(id).agent.Messages() {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult {
				outputs = append(outputs, b.Text)
			}
		}
	}
	if len(outputs) != 2 || !strings.Contains(outputs[0], `"t1"`) || !strings.Contains(outputs[1], `"t2"`) {
		t.Fatalf("what the calls saw of the marker: %q", outputs)
	}
	if !cleared || strings.Contains(outputs[1], `"t1"`) {
		t.Errorf("t1 stayed after its result was written: cleared %v, %q", cleared, outputs[1])
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("the marker outlived the run: %v", err)
	}
}
