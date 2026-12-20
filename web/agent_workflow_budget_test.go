package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/prefs"
)

// These tests use virtual minutes and the real timer implementation, including
// parent cancellation while the workflow has no pending budget timer.
func TestWorkflowBudgetCountsOnlyActiveTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, closeBudget := newAWExecutionBudget(context.Background(), 15*time.Minute)
		defer closeBudget()
		ctx = awExecutionSlotsContext(ctx)
		slot := func() func() {
			end, err := awAcquireExecutionSlot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			return end
		}
		endA, endB := slot(), slot()
		time.Sleep(8 * time.Minute)
		retryA := awPauseForRateLimit(ctx)
		time.Sleep(5 * time.Minute) // B is executing: 13 minutes spent
		retryB := awPauseForRateLimit(ctx)
		time.Sleep(30 * time.Minute) // both waiting
		retryB()
		endB() // A is still waiting
		time.Sleep(30 * time.Minute)
		retryA()
		time.Sleep(2*time.Minute - time.Nanosecond)
		if ctx.Err() != nil {
			t.Fatal("charged overlapping or elapsed rate-limit waits")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if !errors.Is(context.Cause(ctx), errAWExecutionTimeout) {
			t.Fatalf("budget failed to expire at exactly 15 active minutes: %v", context.Cause(ctx))
		}
		if st, msg := awExecutionStopped(ctx, &taskRunRuntime{}); st != af.Failed || msg != "工作流执行超时，已达到 15 分钟有效执行时间上限" {
			t.Fatalf("a 15-minute budget was recorded as %s, %q", st, msg)
		}
		endA()
	})
}

// With no limit given, an execution has two hours, and what it records names
// the limit it ran under rather than a fixed number.
func TestWorkflowBudgetDefaultsToTwoHoursAndNamesItsLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, closeBudget := newAWExecutionBudget(context.Background(), 0)
		defer closeBudget()
		time.Sleep(2*time.Hour - time.Nanosecond)
		if ctx.Err() != nil {
			t.Fatal("the default budget expired before two hours")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		st, msg := awExecutionStopped(ctx, &taskRunRuntime{})
		if !errors.Is(context.Cause(ctx), errAWExecutionTimeout) || st != af.Failed || msg != "工作流执行超时，已达到 2 小时有效执行时间上限" {
			t.Fatalf("default budget ended as %s, %q (cause %v)", st, msg, context.Cause(ctx))
		}
	})
	for limit, want := range map[time.Duration]string{
		90 * time.Minute: "工作流执行超时，已达到 90 分钟有效执行时间上限",
		24 * time.Hour:   "工作流执行超时，已达到 24 小时有效执行时间上限",
	} {
		if got := (awTimeoutError{limit}).Error(); got != want {
			t.Errorf("limit %s reads %q, want %q", limit, got, want)
		}
	}
}

// setWorkflowLimitForTest puts a limit shorter than a minute in the one live
// setting every execution reads at its start (SetWorkflowTimeLimit's).
func (m *Manager) setWorkflowLimitForTest(d time.Duration) {
	m.workflowLimit.Store(int64(d))
}

// The settings' limit: 0 and values out of bounds fall back to the default.
// That executions read it at their start is TestAgentWorkflowResumeSequence
// FromTheTimedOutStep's to show, with a run.
func TestWorkflowTimeLimitFollowsTheSetting(t *testing.T) {
	m := &Manager{}
	if got := m.workflowTimeLimit(); got != 2*time.Hour {
		t.Fatalf("no setting: %s, want 2h", got)
	}
	m.SetWorkflowTimeLimit(30)
	if got := m.workflowTimeLimit(); got != 30*time.Minute {
		t.Fatalf("30-minute setting: %s", got)
	}
	for _, back := range []int{0, -1, prefs.WorkflowTimeLimitBound + 1} {
		m.SetWorkflowTimeLimit(30)
		m.SetWorkflowTimeLimit(back)
		if got := m.workflowTimeLimit(); got != 2*time.Hour {
			t.Fatalf("setting %d: %s, want the default", back, got)
		}
	}
	m.SetWorkflowTimeLimit(prefs.WorkflowTimeLimitBound)
	if got := m.workflowTimeLimit(); got != 24*time.Hour {
		t.Fatalf("largest setting: %s", got)
	}
	if got := m.workflowTimeLimitSetting(); got != prefs.WorkflowTimeLimitBound {
		t.Fatalf("the saved minutes read back as %d", got)
	}
}

func TestWorkflowBudgetCancellationWhileWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancelCause(context.Background())
		ctx, closeBudget := newAWExecutionBudget(parent, 0)
		defer closeBudget()
		resume := awPauseForRateLimit(ctx)
		time.Sleep(30 * time.Minute)
		if ctx.Err() != nil {
			t.Fatal("single agent spent its budget during the cooldown")
		}
		cancel(errAWEventRevoked)
		resume()
		st, msg := awExecutionStopped(ctx, &taskRunRuntime{})
		if st != af.Interrupted || msg != errAWEventRevoked.Error() {
			t.Fatalf("revocation became %s, %s", st, msg)
		}
	})
}

func TestWorkflowTimeoutRecordedOnRunStepAndExecution(t *testing.T) {
	for _, shape := range []string{"sequence", "graph", "iteration"} {
		t.Run(shape, func(t *testing.T) {
			h := newMultiuserHarness(t, nil, func(cfg *Config) {
				cfg.NewClient = func(c config.Resolved, _ func(llm.RetryInfo)) llm.Client {
					return &heldClient{model: c.Model, each: hang}
				}
			})
			h.mgr.setWorkflowLimitForTest(750 * time.Millisecond)
			a := awTestAgent(t, h, "执行时限验收")
			source := h.studioConversationAs(aliceToken, a.ID)
			step := af.Step{ID: "review", Kind: "agent", Task: "Review the input"}
			d := af.Definition{Name: "执行时限", Steps: []af.Step{step}}
			switch shape {
			case "graph":
				d.Graph = &af.Graph{Version: 1, Edges: []af.Edge{{Source: af.GraphInput, Target: step.ID}, {Source: step.ID, Target: af.GraphOutput}}}
			case "iteration":
				d.Steps = []af.Step{{ID: "each", Kind: "iteration", Iteration: &af.IterationSpec{Items: af.CodeBinding{Type: "array", Value: json.RawMessage(`["first","second"]`)}, Body: &step, Concurrency: 1, OnItemError: "continue"}}}
			}
			d = awCreateCodeDefinition(t, h, a, d, "create")
			start := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "trial", "request_id": "trial", "workflow_id": d.ID, "source_session_id": source, "expected_revision": d.Revision, "expected_hash": d.DefinitionHash}, http.StatusOK), "run")
			end := awGraphWaitTerminal(t, h, a, d, start.ID, af.Failed)
			st := end.Steps[0]
			if !strings.Contains(end.Error, "超时") || st.Status != af.Failed || st.Summary != end.Error {
				t.Fatalf("timeout was not recorded on the run and step: %s, %+v", end.Error, st)
			}
			sessionID := st.SessionID
			if shape == "iteration" {
				if st.Repeat == nil || len(st.Repeat.Items) != 2 || st.Repeat.Items[0].Error != end.Error || st.Repeat.Items[1].Status != af.Skipped {
					t.Fatalf("iteration did not stop at its time limit: %+v", st.Repeat)
				}
				sessionID = st.Repeat.Items[0].SessionID
			}
			lastRun := h.session(sessionID).hub.Snapshot().Run
			if lastRun.AbortReason != abortTimeLimit || lastRun.Error != end.Error {
				t.Fatalf("session did not report the workflow timeout: %+v", lastRun)
			}
			owner := identity.LocalScope("alice")
			db := taskRunsDB(t, h.mgr)
			deadline := time.Now().Add(3 * time.Second)
			for {
				segs, err := db.AWExecutions(sessionResultOwnerKey(&owner), a.ID, d.ID, start.ID)
				if err != nil || len(segs) != 1 {
					t.Fatalf("read queue outcome: %+v, %v", segs, err)
				}
				if segs[0].Status == af.Failed && segs[0].Error == end.Error && segs[0].EndReason == "timeout" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("timeout missing from queue outcome: %+v", segs[0])
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
