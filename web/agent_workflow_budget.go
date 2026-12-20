package web

import (
	"context"
	"errors"
	"sync"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/prefs"
)

// awExecutionLimit is how long one execution of a workflow may spend
// executing when the settings have not said otherwise (prefs.json
// workflow_time_limit_minutes, the workflow page of the settings). Until
// 2026-12 it was a fixed fifteen minutes, which stopped longer flows that were
// still working. Two hours is the ceiling on one conversation run
// (DefaultRunTimeout), which bounds each Agent step of a flow anyway.
//
// An execution is the stretch from a start, or from a "confirm and continue",
// to the next confirmation or the end: the time a run waits for its person at
// a confirmation step is not inside any execution, and each continuation
// starts a budget of its own.
const awExecutionLimit = 2 * time.Hour

var (
	// errAWExecutionTimeout is what errors.Is matches. The cause a budget
	// records is an awTimeoutError, whose text names the limit it ran under.
	errAWExecutionTimeout = errors.New("工作流执行超时")
	errAWEventRevoked     = errors.New("事件来源授权已失效，流程执行已中断")
)

// awTimeoutError is the cause of an execution its budget stopped. Its text,
// which the run, its step and the step's conversation all record, names the
// limit in force when the execution started, so a later change of the setting
// never rewrites why an earlier run stopped.
type awTimeoutError struct{ limit time.Duration }

func (e awTimeoutError) Error() string {
	return "工作流执行超时，已达到 " + spokenDuration(e.limit) + "有效执行时间上限"
}

func (e awTimeoutError) Is(target error) bool { return target == errAWExecutionTimeout }

// awTimeoutMessage is what to record for a context its budget stopped.
func awTimeoutMessage(ctx context.Context) string {
	var timeout awTimeoutError
	if errors.As(context.Cause(ctx), &timeout) {
		return timeout.Error()
	}
	return errAWExecutionTimeout.Error()
}

// SetWorkflowTimeLimit applies the settings' limit on one workflow execution,
// in minutes; 0, or a value outside prefs.WorkflowTimeLimitBound, means the
// default. Nothing running is touched: an execution keeps the limit it started
// with, and the next one to start (a new run, a retry, the stretch after a
// confirmation) reads the new value.
func (m *Manager) SetWorkflowTimeLimit(minutes int) {
	if minutes < 0 || minutes > prefs.WorkflowTimeLimitBound {
		minutes = 0
	}
	m.workflowLimit.Store(int64(time.Duration(minutes) * time.Minute))
}

// workflowTimeLimit is the limit an execution starting now runs under: the
// live setting, read at each start, or the default.
func (m *Manager) workflowTimeLimit() time.Duration {
	if d := time.Duration(m.workflowLimit.Load()); d > 0 {
		return d
	}
	return awExecutionLimit
}

// workflowTimeLimitSetting is the saved override in whole minutes, 0 for the
// default.
func (m *Manager) workflowTimeLimitSetting() int {
	return int(time.Duration(m.workflowLimit.Load()) / time.Minute)
}

type awBudgetKey struct{}

// A workflow spends wall time once, even with parallel branches. Only time
// when every occupied execution slot is in a 429 wait is free. A sequential
// agent step runs directly without a slot, and is the sole worker. Time an
// Agent step spends waiting at a tool's approval card is spent: the step is
// still executing.
type awExecutionBudget struct {
	mu      sync.Mutex
	limit   time.Duration
	left    time.Duration
	since   time.Time
	workers int
	waiting int
	timer   *time.Timer
	cancel  context.CancelCauseFunc
	closed  bool
}

func newAWExecutionBudget(parent context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if limit <= 0 {
		limit = awExecutionLimit
	}
	ctx, cancel := context.WithCancelCause(parent)
	b := &awExecutionBudget{limit: limit, left: limit, since: time.Now(), cancel: cancel}
	b.mu.Lock()
	b.timer = time.AfterFunc(limit, b.expire)
	b.mu.Unlock()
	return context.WithValue(ctx, awBudgetKey{}, b), func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.closed = true
		b.timer.Stop()
		cancel(nil)
	}
}

func (b *awExecutionBudget) expire() {
	b.mu.Lock()
	defer b.mu.Unlock()
	// A timer may already have fired on another goroutine while a worker
	// paused or resumed the budget. Only the current deadline can expire it.
	if !b.closed && !b.since.IsZero() && time.Since(b.since) >= b.left {
		b.closed = true
		b.cancel(awTimeoutError{b.limit})
	}
}

func (b *awExecutionBudget) change(workers, waiting int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.workers += workers
	b.waiting += waiting
	now := time.Now()
	if !b.since.IsZero() && now.Sub(b.since) >= b.left {
		b.closed = true
		b.timer.Stop()
		b.cancel(awTimeoutError{b.limit})
		return
	}
	paused := b.waiting > 0 && b.waiting >= b.workers
	if paused && !b.since.IsZero() {
		b.left -= now.Sub(b.since)
		b.since = time.Time{}
		b.timer.Stop()
	} else if !paused && b.since.IsZero() {
		b.since = now
		b.timer.Reset(b.left)
	}
}

func awPauseForRateLimit(ctx context.Context) func() {
	b, _ := ctx.Value(awBudgetKey{}).(*awExecutionBudget)
	if b == nil {
		return func() {}
	}
	b.change(0, 1)
	return func() { b.change(0, -1) }
}

// The first cause survives child cancellation and the race between the model
// completing its abort and the workflow receiving ctx.Done.
func awExecutionStopped(ctx context.Context, r *taskRunRuntime) (status, message string) {
	switch {
	case errors.Is(context.Cause(ctx), errAWExecutionTimeout):
		return af.Failed, awTimeoutMessage(ctx)
	case errors.Is(context.Cause(ctx), errAWEventRevoked):
		return af.Interrupted, errAWEventRevoked.Error()
	case stoppingServer(ctx) || (r.ctx != nil && r.ctx.Err() != nil):
		return af.Interrupted, "服务停止，执行结果待核查；未自动重跑"
	default:
		return af.Cancelled, "本次执行已取消"
	}
}
