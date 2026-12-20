package web

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/schedule"
)

var scheduleContinueWaitTimeout = 10 * time.Minute

// scheduleContinueRetry is how often a busy conversation with no run to wait on is looked at again.
var scheduleContinueRetry = 250 * time.Millisecond

const scheduleContinueBusyError = "原来的对话一直在运行，这次没有打断它"
const scheduleContinueDeletedError = "原来的对话已删除，这次没有运行"

// Resolve only the sealed target. Nothing on a failed validation can create a
// conversation or write to another one; a loaded session is not proof of life.
func (m *Manager) continueScheduleSession(ctx context.Context, job schedule.Job) (*Session, error) {
	id := job.ContinueSessionID
	if !validID(id) || isBrowserAuthoringID(id) {
		return nil, errors.New(scheduleContinueDeletedError)
	}
	binding, ok := m.studio.binding(id)
	if !ok {
		return nil, errors.New(scheduleContinueDeletedError)
	}
	if binding.Agent.ID != job.AgentID {
		return nil, errors.New("原来的对话不在这个 Agent 下了，这次没有运行")
	}
	if binding.Owner != nil && binding.Owner.IsRoom() {
		return nil, errors.New("原来的对话是群聊会话，这次没有运行")
	}
	if m.roomPrimary != nil {
		if _, isRoom := m.roomPrimary(id); isRoom {
			return nil, errors.New("原来的对话是群聊会话，这次没有运行")
		}
	}
	if sessionResultOwnerKey(binding.Owner) != sessionResultOwnerKey(job.Owner) {
		return nil, errors.New("原来的对话不属于这个任务的账号，这次没有运行")
	}
	if m.Isolation() {
		if m.cfg.Catalog == nil || job.Owner == nil {
			return nil, errors.New("原来的对话账号无法校验，这次没有运行")
		}
		// Get excludes catalog tombstones, just as ownsSession does on creation.
		if _, err := m.cfg.Catalog.Get(ctx, *job.Owner, id); err != nil {
			return nil, errors.New(scheduleContinueDeletedError)
		}
	}
	sess, err := m.Get(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) || os.IsNotExist(err) {
			return nil, errors.New(scheduleContinueDeletedError)
		}
		return nil, fmt.Errorf("原来的对话无法读取，这次没有运行: %w", err)
	}
	sess.mu.Lock()
	closing, path := sess.closing, sess.store.Path()
	agentID := sess.studioID
	ownerKey := sessionResultOwnerKey(sess.owner)
	archived, room := false, false
	for _, record := range sess.store.BranchRecords("") {
		if record.Meta == nil {
			continue
		}
		if record.Meta.Archived != nil {
			archived = *record.Meta.Archived
		}
		room = room || record.Meta.Room != ""
	}
	sess.mu.Unlock()
	if closing {
		return nil, errors.New(scheduleContinueDeletedError)
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil, errors.New(scheduleContinueDeletedError)
		}
		return nil, fmt.Errorf("原来的对话无法读取，这次没有运行: %w", err)
	}
	if ownerKey != sessionResultOwnerKey(job.Owner) {
		return nil, errors.New("原来的对话不属于这个任务的账号，这次没有运行")
	}
	if agentID != job.AgentID {
		return nil, errors.New("原来的对话不在这个 Agent 下了，这次没有运行")
	}
	if room {
		return nil, errors.New("原来的对话是群聊会话，这次没有运行")
	}
	if archived {
		return nil, errors.New("原来的对话已归档，这次没有运行")
	}
	if err := m.rejectBackgroundConversation(id); err != nil {
		return nil, fmt.Errorf("原来的对话是后台任务会话，这次没有运行: %w", err)
	}
	return sess, nil
}

// Only admission has the ten-minute ceiling. Stop its timer when this run is
// captured; its execution then retains the task's ordinary context/deadline.
func (m *Manager) startAgentScheduleInput(ctx context.Context, job schedule.Job, sess *Session, prompt string, files []string, parts []MessageInputPart, receipt *scheduleRunReceipt, validOwner func(*identity.Scope) bool) (string, *activeRun, error) {
	startCtx, cancelStart := context.WithCancel(ctx)
	var timer *time.Timer
	if job.ContinueSessionID != "" {
		timer = time.AfterFunc(scheduleContinueWaitTimeout, cancelStart)
		defer timer.Stop()
	}
	var original *activeRun
	defer func() {
		if original == nil {
			cancelStart()
		}
	}()
	startError := func() error {
		if ctx.Err() != nil {
			return fmt.Errorf("任务执行已取消或超时: %w", ctx.Err())
		}
		return errors.New(scheduleContinueBusyError)
	}
	for {
		if startCtx.Err() != nil {
			return "", nil, startError()
		}
		if job.ContinueSessionID != "" {
			current, err := m.continueScheduleSession(startCtx, job)
			if err != nil {
				if startCtx.Err() != nil {
					return "", nil, startError()
				}
				return "", nil, err
			}
			if current != sess {
				return "", nil, errors.New("原来的对话已重新载入，这次没有运行")
			}
		}
		if !validOwner(job.Owner) {
			return "", nil, errors.New("任务账号已不可用")
		}
		runID, err := sess.startOrderedInputContext(startCtx, prompt, files, parts, job.InputLayout, "", mcpobserve.Metadata{TaskID: job.ID}, "", func(run *activeRun) {
			original = run
			run.observe = receipt.observe
			cancelRun := run.cancel
			run.cancel = func() { cancelRun(); cancelStart() }
			if timer != nil {
				timer.Stop()
			}
		})
		if err == nil {
			return runID, original, nil
		}
		if startCtx.Err() != nil {
			return "", nil, startError()
		}
		if job.ContinueSessionID == "" || !errors.Is(err, ErrRunActive) {
			if job.ContinueSessionID != "" && errors.Is(err, ErrNotFound) {
				err = errors.New(scheduleContinueDeletedError)
			}
			return "", nil, err
		}
		// Reading done is safe under the session lock. Never call Cancel on
		// this run: it belongs to the user, not to the waiting task.
		sess.mu.Lock()
		var done <-chan struct{}
		if sess.active != nil {
			done = sess.active.done
		} else if sess.compacting {
			done = sess.compactDone
		}
		sess.mu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-startCtx.Done():
				return "", nil, startError()
			}
		} else {
			// A queued input may hold the activation slot without an activeRun.
			// Each pass re-reads the conversation, so look again only now and then.
			retry := time.NewTimer(scheduleContinueRetry)
			select {
			case <-retry.C:
			case <-startCtx.Done():
				retry.Stop()
				return "", nil, startError()
			}
		}
	}
}

func (s *studioStore) markScheduleContinuation(job schedule.Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.data.Bindings[job.ContinueSessionID]
	if !ok || b.Agent.ID != job.AgentID || sessionResultOwnerKey(b.Owner) != sessionResultOwnerKey(job.Owner) {
		return errors.New("原来的对话绑定已更改，这次没有运行")
	}
	if b.ScheduleContinuation {
		return nil
	}
	b.ScheduleContinuation = true
	next := s.data
	next.Bindings = maps.Clone(s.data.Bindings)
	next.Bindings[job.ContinueSessionID] = b
	if err := s.save(next); err != nil {
		return err
	}
	s.data = next
	return nil
}

func (m *Manager) scheduleContinuesConversation(id string) bool {
	b, ok := m.studio.binding(id)
	return ok && b.ScheduleContinuation
}
