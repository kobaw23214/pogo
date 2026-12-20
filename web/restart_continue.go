package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/schedule"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/taskqueue"
)

// Going on after a crash.
//
// A run nobody watches, an Agent's scheduled task, that the server's process
// ended in the middle of (a panic, the memory running out, a kill) used to
// stay interrupted until someone looked: the task-run ledger marks it so when
// the server is back (taskqueue.Store.RecoverRuns), and nothing went on. A
// stop the server makes itself is not this case: it records its own outcome
// ("服务停止；执行结果待核查，未自动重跑"), and the release flow stops only an
// idle server.
//
// Now such a run goes on once, by itself, as a person would with the page's
// "继续" after a restart: a new run of the task (taskqueue.TriggerRestart)
// sends "继续" into the same conversation, which holds every turn the run had
// finished before the crash. Only where nothing can have been left half done:
//
//   - no tool call had begun without its result reaching the transcript
//     (session.Store.ToolsWereRunning, written down by toolsStarting before
//     each batch). What such a call did outside is unknown, and that run
//     stays for a person to look at;
//   - the conversation is as the crash left it: nobody went on in it since
//     (session.Store.InterruptedByRestart);
//   - it is that run's own conversation, of the same task, account and Agent,
//     and the task is still enabled and unchanged (executeSchedule);
//   - the run began within the task's time limit (schedule.DefaultJobTimeout):
//     one that would have timed out anyway does not come back hours later;
//   - once: a continuation that is itself interrupted is not continued.
//
// Sentinel runs and workflows are not continued: each keeps its own record
// of where it stopped, and going on with one needs its own rules.

// toolsStarting writes down the tool calls a batch is about to begin
// (agent.Config.ToolsStarting).
func (s *Session) toolsStarting(ids []string) {
	if err := s.store.AddToolsRunning(ids); err != nil {
		sessionLog(s.ID, "").Warn("could not record the tool calls as begun", "err", err)
	}
}

// toolResultIDs are the calls whose results ms carries.
func toolResultIDs(ms []llm.Message) []string {
	var ids []string
	for _, m := range ms {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult && b.ToolUseID != "" {
				ids = append(ids, b.ToolUseID)
			}
		}
	}
	return ids
}

// scheduleContinuation is where a scheduled run interrupted by a crash goes
// on: its conversation, and the run that was interrupted.
type scheduleContinuation struct{ session, run string }

type scheduleContinuationKey struct{}

func withScheduleContinuation(ctx context.Context, c scheduleContinuation) context.Context {
	return context.WithValue(ctx, scheduleContinuationKey{}, c)
}

func scheduleContinuationOf(ctx context.Context) (scheduleContinuation, bool) {
	c, ok := ctx.Value(scheduleContinuationKey{}).(scheduleContinuation)
	return c, ok
}

// restartContinuable reports a run a crash interrupted that may go on once.
func restartContinuable(run taskqueue.Run, now time.Time) bool {
	return run.Status == taskqueue.Interrupted && run.EndReason == taskqueue.EndControllerRestart &&
		run.Source == "schedule" && run.AgentID != "" && run.WorkflowID == "" &&
		run.Trigger != taskqueue.TriggerRestart && run.SessionID != "" && run.StartedAt > 0 &&
		now.Sub(time.UnixMilli(run.StartedAt)) < schedule.DefaultJobTimeout
}

// continueAfterRestart admits the continuation of each run the ledger found
// interrupted by a crash when it opened, once, and only of those that may go
// on. The checks on the conversation are made when the continuation runs
// (restartScheduleSession): that is when it is about to go on in it.
func (r *taskRunRuntime) continueAfterRestart(db *taskqueue.Store) {
	r.mu.Lock()
	recovered := r.recovered
	r.recovered = nil
	r.mu.Unlock()
	now := time.Now()
	for _, run := range recovered {
		if !restartContinuable(run, now) {
			continue
		}
		var payload scheduleTaskPayload
		if json.Unmarshal(run.Payload, &payload) != nil {
			continue
		}
		payload.Continue = run.SessionID
		raw, err := json.Marshal(payload)
		if err != nil {
			continue
		}
		if _, err := db.ContinueAfterRestart(run.ID, run.Revision, raw); err != nil {
			slog.Warn("could not go on after the restart", "task_run", run.ID, "session", run.SessionID, "err", err)
		}
	}
}

// restartScheduleSession is the conversation a scheduled run interrupted by
// a crash goes on in: its own, as the crash left it.
func (m *Manager) restartScheduleSession(ctx context.Context, job schedule.Job, a studioAgent, c scheduleContinuation) (*Session, error) {
	if !validID(c.session) || isBrowserAuthoringID(c.session) {
		return nil, errors.New(scheduleContinueDeletedError)
	}
	if m.Isolation() {
		if m.cfg.Catalog == nil || job.Owner == nil {
			return nil, errors.New("原来的对话账号无法校验，没有自动继续")
		}
		if _, err := m.cfg.Catalog.Get(ctx, *job.Owner, c.session); err != nil {
			return nil, errors.New(scheduleContinueDeletedError)
		}
	}
	sess, err := m.Get(c.session)
	if err != nil {
		if errors.Is(err, ErrNotFound) || os.IsNotExist(err) {
			return nil, errors.New(scheduleContinueDeletedError)
		}
		return nil, fmt.Errorf("原来的对话无法读取，没有自动继续: %w", err)
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	var task *session.BackgroundTaskIdentity
	if meta := sess.store.Meta(); meta != nil {
		task = meta.BackgroundTask
	}
	archived := false
	for _, record := range sess.store.BranchRecords("") {
		if record.Meta != nil && record.Meta.Archived != nil {
			archived = *record.Meta.Archived
		}
	}
	switch {
	case sess.closing:
		return nil, errors.New(scheduleContinueDeletedError)
	case task == nil || task.Source != "schedule" || task.TaskID != "schedule:"+job.ID || task.RunID != c.run ||
		task.OwnerID != sessionResultOwnerKey(job.Owner) || task.AgentID != a.ID || sess.studioID != a.ID:
		return nil, errors.New("这不是那次被打断的运行自己的对话，没有自动继续")
	case archived:
		return nil, errors.New("原来的对话已归档，没有自动继续")
	case !sess.store.InterruptedByRestart():
		return nil, errors.New("重启以后这个对话里已经有人接着做过了，没有自动继续")
	case sess.store.ToolsWereRunning():
		return nil, errors.New("重启时这次运行还有工具在执行，做了什么不确定，没有自动继续，请核查")
	}
	return sess, nil
}
