package web

import (
	"slices"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

type diveRecorder struct {
	start   time.Time
	pause   time.Time
	steps   []session.DiveStep
	partial bool
}

// The task mutex also orders timing with pause, stop and last-action receipts.
// Keep the recorder alive until the agent loop drains a cancelled model call.
func (t *computerTask) startDiveTiming(at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.timing = diveRecorder{start: at}
}

func (r *diveRecorder) record(start, end time.Time, step session.DiveStep) {
	if r.start.IsZero() {
		return
	}
	if len(r.steps) >= 384 || start.Before(r.start) || end.Before(start) {
		r.partial = true
		return
	}
	step.AtMS = start.Sub(r.start).Milliseconds()
	step.DurationMS = end.Sub(r.start).Milliseconds() - step.AtMS
	r.steps = append(r.steps, step)
}

func (t *computerTask) diveTiming(runID, endReason string) *session.DiveTiming {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := &t.timing
	if r.start.IsZero() || len(r.steps) == 0 || runID == "" || t.run != runID {
		return nil
	}
	now := time.Now()
	r.endPause(now)
	out := &session.DiveTiming{RunID: runID, TotalMS: now.Sub(r.start).Milliseconds(), Steps: slices.Clone(r.steps), Partial: r.partial}
	if !t.oneClick() {
		return out
	}
	out.Outcome = t.clickOutcomeLocked()
	switch {
	case r.partial || t.reason != "" || t.live.editCount != 0 || len(t.driver.edits) != 0:
		out.Outcome = "uncertain"
	case endReason == string(agent.EndComputerDecision) && out.Outcome != "uncertain":
		// The model proposed an invalid next step. It cannot have
		// been dispatched. Earlier receipts are checked independently.
		out.Outcome = "failed"
	case endReason != string(agent.EndCompleted):
		out.Outcome = "uncertain"
	}
	return out
}

func (t *computerTask) ComputerDecisionTiming(s agent.ComputerDecisionSample) {
	t.mu.Lock()
	defer t.mu.Unlock()
	a, u := s.Timing, s.Usage
	step := session.DiveStep{Kind: "model", Status: s.Outcome, CallID: s.CallID, Model: s.Model, Attempt: s.Attempt, HTTPAttempts: a.Attempts,
		HTTPStatus: s.HTTPStatus, AttemptMS: a.AttemptTotal.Milliseconds(), TTFBMS: a.TTFB.Milliseconds(), TTFTMS: a.TTFT.Milliseconds(),
		FirstOutputMS: a.FirstOutput.Milliseconds(), LastContentMS: a.LastContent.Milliseconds(), ThinkingMS: a.Thinking.Milliseconds(),
		GenerationMS: a.Generation.Milliseconds(), UsageReported: s.UsageReported, Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, Reasoning: u.Reasoning}
	t.timing.record(s.StartedAt, s.EndedAt, step)
}

func (r *diveRecorder) endPause(end time.Time) {
	if !r.pause.IsZero() {
		r.record(r.pause, end, session.DiveStep{Kind: "pause"})
		r.pause = time.Time{}
	}
}

func diveToolKind(action string) string {
	switch action {
	case "observe", "watch", "wait_for", "list_apps", "active_window", "list_windows", "list_devices", "device_info", "status":
		return "observe"
	}
	return "act"
}

func (t *computerTask) timeComputerTool(callID string, req tools.ComputerRequest) func(tools.Result, error) {
	start := time.Now()
	t.mu.Lock()
	beforeCapture, beforeWait := t.vision.captureTime, t.vision.waitTime
	t.mu.Unlock()
	kind := diveToolKind(req.Action)
	return func(result tools.Result, err error) {
		end := time.Now()
		t.mu.Lock()
		defer t.mu.Unlock()
		step := session.DiveStep{Kind: kind, CallID: callID, CaptureMS: (t.vision.captureTime - beforeCapture).Milliseconds(), WaitMS: (t.vision.waitTime - beforeWait).Milliseconds()}
		if err != nil {
			step.Status = "failed"
		} else if d, ok := result.Details.(map[string]any); ok {
			switch d["status"] {
			case "not_executed", "dispatched", "unknown", "incomplete":
				step.Status = "failed"
			}
		}
		t.timing.record(start, end, step)
	}
}
