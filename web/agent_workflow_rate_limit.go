package web

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"slices"
	"time"

	"github.com/yosukeno/pogo/agent"
	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
)

// Each step starts on the frozen default, including a later step that shares
// a sequence session with a step that had to finish on its backup.
func (r *taskRunRuntime) startWorkflowAgentStep(ctx context.Context, run af.Run, snap awExecutionSnapshot, s *Session, prompt string, capture func(*activeRun)) (string, error) {
	if s.Model().Model != snap.Agent.Model {
		if _, err := s.SetModel(snap.Agent.Model); err != nil {
			return "", err
		}
	}
	s.agent.SetTurnLimitOverride(32)
	return s.startOrderedInputContext(ctx, prompt, nil, nil, "", "", mcpobserve.Metadata{TaskID: run.ID}, "", func(active *activeRun) {
		active.pluginInput.bindWorkflowFiles(run)
		active.workflowModelRecovery = r.workflowRateLimitRecovery(run, snap, s, active)
		capture(active)
	})
}

func waitWorkflowRateLimit(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// The loop writes this receipt at the recovery boundary. The workflow reads
// it after active.done, so a revoked capability cannot become an item failure
// that a collection configured to continue is allowed to skip.
type workflowRecoveryStop struct {
	status string
	err    error
}

func (r *taskRunRuntime) workflowRecoveryAllowed(ctx context.Context, run af.Run, snap awExecutionSnapshot) (string, error) {
	db, err := r.database(false)
	if err != nil || db == nil {
		return af.Interrupted, errors.New("内部流程执行存储不可用")
	}
	current, err := db.AWRun(run.OwnerID, run.AgentID, run.WorkflowID, run.ID)
	if err != nil {
		return af.Interrupted, err
	}
	// AWCancel persists this before it signals the running queue segment.
	if current.CancelRequested || current.Status == af.Cancelled {
		return af.Cancelled, errors.New("本次执行已停止")
	}
	if current.Status != af.Running || current.VersionID != run.VersionID {
		return af.Interrupted, errors.New("工作流步骤已停止")
	}
	if err := r.awRepeatCheck(ctx, current, snap); err != nil {
		return af.Interrupted, err
	}
	return "", nil
}

func (r *taskRunRuntime) workflowRateLimitRecovery(run af.Run, snap awExecutionSnapshot, s *Session, active *activeRun) agent.ModelRecovery {
	var cooledTurn int
	var usingBackup bool
	return func(ctx context.Context, turn int, configureTools func(string, bool)) (bool, error) {
		stop := func(status string, err error) (bool, error) {
			if ctx.Err() != nil {
				var message string
				status, message = awExecutionStopped(ctx, r)
				err = errors.New(message)
			}
			active.workflowRecoveryStop = &workflowRecoveryStop{status: status, err: err}
			return false, err
		}
		if ctx.Err() != nil {
			return stop(af.Cancelled, ctx.Err())
		}
		if usingBackup {
			return false, nil
		}
		retryPrimary := turn != cooledTurn
		if retryPrimary {
			cooledTurn = turn
			delay := time.Minute + rand.N(time.Minute)
			s.hub.Publish(retryEvent(llm.RetryInfo{Kind: llm.RetryStatus, Status: http.StatusTooManyRequests,
				Attempt: 1, Max: 1, Delay: delay, Reason: "工作流步骤遇到限流，将在原会话重试当前模型"}))
			wait := r.m.cfg.workflowRateLimitWait
			if wait == nil {
				wait = waitWorkflowRateLimit
			}
			endWait := llm.ObserveRateLimitWait(ctx, delay)
			err := wait(ctx, delay)
			endWait()
			if err != nil {
				return stop(af.Interrupted, err)
			}
		}
		if status, err := r.workflowRecoveryAllowed(ctx, run, snap); err != nil {
			return stop(status, err)
		}
		if retryPrimary {
			return true, nil
		}

		fallback := snap.Agent.fallbackModel()
		if !snap.Agent.fallbackFits(fallback) {
			return false, nil
		}
		cfg, err := config.Resolve(fallback)
		if err != nil {
			return stop(af.Interrupted, err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if ctx.Err() != nil {
			return stop(af.Cancelled, ctx.Err())
		}
		if s.closing || s.active != active {
			return stop(af.Interrupted, errors.New("工作流步骤已停止"))
		}
		if !slices.Contains(s.studioModels, cfg.Model) || s.cfg.Model == cfg.Model {
			return false, nil
		}
		switched, err := s.mgr.studio.setWorkflowFallback(s.ID, cfg.Model)
		if err != nil {
			return stop(af.Interrupted, err)
		}
		if !switched {
			return false, nil
		}
		cfg = applyStudioEffortFor(cfg, s.assistant)
		configureTools(cfg.Model, cfg.SeesImages)
		s.installModelLocked(cfg)
		usingBackup = true
		return true, nil
	}
}
