package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	json "github.com/go-json-experiment/json"
	cu "github.com/yosukeno/pogo/computeruse"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// One instance per one-use ticket, always under computerTask.mu. The
// browser revision is independent of both the Agent revision and the
// device fence. No tickets, observations or model calls are transferable.
type computerLive struct {
	proposedOutcome                 string // provisional until the final view and epoch checks
	draft                           string
	enabled, final, single, refresh bool
	version, modelVersion           int
	phase                           string
	hold                            chan struct{}
	inflight                        chan struct{}
	cancelModel                     context.CancelFunc
	pending                         []llm.Message
	editCount                       int
	lastAction                      string
}

func (t *computerTask) oneClick() bool { return t.singleClick || t.clarifiedClick }

// The response is still provisional here. A late model reply cannot carry
// a successful outcome across navigation, an interruption, or a fresh turn.
func (t *computerTask) ComputerClickOutcome(st tools.ComputerState, outcome string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.oneClick() || !st.OneClick() || t.live.cancelModel == nil || t.obsoleteLocked() ||
		st.View == nil || st.View != t.workspace.view || t.image == nil || t.ctx.Err() != nil {
		return
	}
	switch outcome {
	case "completed", "needs_target", "failed":
		t.live.proposedOutcome = outcome
	}
}

// Caller holds t.mu. A missing model status is not proof of a target
// match. In particular, no amount of model prose can override a receipt.
func (t *computerTask) clickOutcomeLocked() string {
	if !t.oneClick() {
		return ""
	}
	if t.clickAttempted {
		switch t.live.lastAction {
		case "verified":
		case "not_executed":
			return "failed"
		default:
			return "uncertain"
		}
	}
	if t.reason != "" {
		return "failed"
	}
	if t.clickOutcome == "" {
		return "needs_target"
	}
	return t.clickOutcome
}

type diveDraft struct {
	Run  string `json:"run"`
	Text string `json:"text"`
}

func (t *computerTask) DivePreviewEnabled() bool { return t.display != nil }

func (t *computerTask) DivePreview(ctx context.Context, text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := &t.live
	if t.display != nil && v.enabled && v.version == v.modelVersion && v.cancelModel != nil && ctx.Err() == nil && t.ctx.Err() == nil && t.state == "active" && v.hold == nil {
		v.draft = text
	}
}

type computerState struct {
	Draft      *diveDraft   `json:"dive_reply,omitempty"`
	Realtime   *rt.Progress `json:"realtime,omitempty"`
	State      string       `json:"state"`
	Device     string       `json:"device"`
	Reason     string       `json:"reason,omitempty"`
	Revision   int          `json:"revision,omitempty"`
	Edits      int          `json:"edits,omitempty"`
	LastAction string       `json:"last_action,omitempty"`
}

func (t *computerTask) stateLocked() computerState {
	r := computerState{State: t.state, Device: t.device, Reason: t.reason, LastAction: t.live.lastAction, Edits: t.live.editCount}
	if t.realtime != nil {
		p := t.realtime.Progress()
		p.FullDesktop = t.vision.fullDesktop
		p.VisionModel = t.vision.model
		p.DesktopFusion = t.vision.desktopFusion
		p.DesktopOverview = t.vision.desktopOverview
		p.Samples = t.vision.samples
		p.Projections = t.vision.projections
		p.OmittedPixels = t.vision.omittedPixels
		p.Waits = t.vision.waits
		p.RepeatReads, p.CoalescedReads = t.vision.repeatReads, t.vision.coalescedReads
		p.StaticReads, p.MotionReads, p.ReadLimits = t.vision.staticReads, t.vision.motionReads, t.vision.readLimits
		p.Captures = t.vision.captures
		p.UploadBytes = t.vision.wireBytes
		p.FrameBytes = t.vision.frameBytes
		p.DeltaFrames = t.vision.deltas
		p.CaptureMS = t.vision.captureTime.Milliseconds()
		p.WaitMS = t.vision.waitTime.Milliseconds()
		p.OverlapMS = t.vision.overlapTime.Milliseconds()
		p.Structured = t.workspace.structured
		p.Repairs, p.Corrections = t.workspace.repairs, t.workspace.corrections
		p.LastRejection = t.workspace.lastRejection
		p.ExecutionMS = t.workspace.executionMS
		p.Reporting = t.workspace.reporting && t.state == "active" && t.ctx.Err() == nil && (t.snapshotOnly || t.live.lastAction == "verified") && !t.live.final
		if t.state == "active" {
			p.ActiveApp = t.workspace.active
		}
		p.Decisions = t.workspace.decisions
		p.DecisionMS = t.workspace.decisionMS
		p.FastSteps = t.workspace.fastSteps
		r.Realtime = &p
	}
	if t.lease != nil && t.lease.RemoteStopReason() != "" {
		r.Reason = t.lease.RemoteStopReason()
	}
	if t.canChangeLocked() {
		r.Revision = t.live.version
		if t.live.phase != "" {
			r.State = t.live.phase
		}
	}
	return r
}

func (t *computerTask) canChangeLocked() bool {
	if t.realtime != nil && (t.realtime.Phase() == rt.Review || t.realtime.Phase() == rt.Reporting || t.realtime.Phase() == rt.Ended) {
		return false
	}
	return t.live.enabled && !t.live.final && !t.live.single && t.run != "" &&
		(t.state == "connecting" || t.state == "active") && t.ctx.Err() == nil && time.Now().Before(t.expires)
}

type computerChange struct {
	Ticket      string             `json:"ticket"`
	Revision    int                `json:"revision"`
	Action      string             `json:"action"`
	Text        *string            `json:"text,omitempty"`
	Amendment   string             `json:"amendment,omitempty"`
	DiveContext []diveContextEntry `json:"dive_context,omitempty"`
	DiveFocus   string             `json:"dive_focus,omitempty"`
}

func (c computerChange) contextual() bool {
	return c.Amendment != "" || c.DiveContext != nil || c.DiveFocus != ""
}

func (s *Server) computerControl(w http.ResponseWriter, r *http.Request) {
	var req computerChange
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil || json.Unmarshal(body, &req, json.RejectUnknownMembers(true)) != nil ||
		req.Ticket == "" || req.Revision < 1 || (req.Action != "pause" && req.Action != "steer" && req.Action != "resume") ||
		(req.Action == "steer") != (req.Text != nil) ||
		req.contextual() && (req.Action != "steer" || (req.Amendment != "" && req.Amendment != "append" && req.Amendment != "replace") ||
			!validDiveContext(req.DiveContext) || !validDiveFocus(req.DiveFocus, "", req.DiveContext)) ||
		req.Text != nil && (strings.TrimSpace(*req.Text) == "" || utf8.RuneCountInString(*req.Text) > 512 || strings.IndexFunc(*req.Text, unicode.IsControl) >= 0 || strings.ContainsAny(*req.Text, "\u2028\u2029")) {
		writeErr(w, http.StatusBadRequest, cu.ErrDenied)
		return
	}
	t := s.taskFor(w, r, req.Ticket)
	if t == nil {
		return
	}
	if !t.authorized() {
		t.stop()
		writeErr(w, http.StatusForbidden, cu.ErrDenied)
		return
	}
	t.mu.Lock()
	ok := t.changeLocked(req)
	reply := t.stateLocked()
	t.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusConflict, cu.ErrDenied)
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

func (t *computerTask) changeLocked(req computerChange) bool {
	v := &t.live
	if !t.canChangeLocked() || req.Revision != v.version {
		return false
	}
	switch req.Action {
	case "pause":
		if v.phase != "" {
			return false
		}
		v.hold = make(chan struct{})
		v.phase = "pausing"
		v.refresh = true
		t.clearViewLocked()
		if t.realtime != nil {
			t.workspace.discard()
			t.workspace.forgetHandoff()
			t.realtime.Pause()
			t.vision.signal()
		}
		if v.cancelModel != nil {
			v.cancelModel()
		}
		go t.transition(true, v.inflight)
	case "steer":
		if v.phase != "paused" || v.editCount >= 16 {
			return false
		}
		if req.contextual() && (!t.control || !t.visual || t.snapshotOnly || t.realtime == nil ||
			!t.vision.fullDesktop || !t.vision.continuous || !t.vision.desktopFusion || t.vision.observerConfig == nil) {
			return false
		}
		m := llm.UserText(strings.TrimSpace(*req.Text))
		sentByPerson(&m)
		v.pending = append(v.pending, m)
		if t.driver.enabled {
			t.driver.edits = append(t.driver.edits, strings.TrimSpace(*req.Text))
		}
		if req.DiveContext != nil {
			t.diveContext = desktopDiveContext(req.DiveContext, req.DiveFocus)
		}
		if req.Amendment == "append" {
			t.driver.additions++
			// Keep duplicate-input guards for the unfinished task, but never
			// continue typing or submitting into a pre-interruption field.
			t.workspace.history.pending = [32]byte{}
			t.workspace.history.pendingAddress = false
		} else {
			t.driver.additions = 0
			t.workspace.history = desktopHistory{}
		}
		t.workspace.forgetHandoff()
		t.workspace.reporting, t.workspace.executionMS = false, 0
		t.workspace.navigation = desktopNavigation{}
		t.workspace.appEntryExpired = false
		t.workspace.pointerFallback = false
		t.workspace.reads = desktopReads{}
		v.editCount++
		t.display.edit(t.run, *req.Text)
	case "resume":
		if v.phase != "paused" {
			return false
		}
		v.phase = "resuming"
		go t.transition(false, nil)
	default:
		return false
	}
	v.version++
	return true
}

// The HTTP handler never waits for Windows. The initial pause closes
// admission immediately. Drain the one admitted command (including an
// approval dialog) before invalidating the device snapshot. A lost ACK
// ends the lease, it cannot be interpreted as permission to continue.
func (t *computerTask) transition(pause bool, previous chan struct{}) {
	if previous != nil {
		select {
		case <-previous:
		case <-t.ctx.Done():
			return
		}
	}
	t.mu.Lock()
	l := t.lease
	t.mu.Unlock()
	if !t.authorized() {
		t.stop()
		return
	}
	if l != nil {
		ctx, cancel := context.WithTimeout(t.ctx, 5*time.Second)
		err := l.SetPaused(ctx, pause)
		cancel()
		if err != nil {
			t.mu.Lock()
			if t.ctx.Err() == nil {
				t.reason = "CONTROL_UNCONFIRMED"
			}
			t.mu.Unlock()
			t.stop()
			return
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ctx.Err() != nil {
		return
	}
	v := &t.live
	v.version++
	t.display.pause(t.run, pause)
	if pause {
		v.phase = "paused"
		t.timing.pause = time.Now()
		t.recordComputer("paused", "", "")
	} else {
		v.phase = ""
		t.timing.endPause(time.Now())
		t.recordComputer("resumed", "", "")
		if t.realtime != nil {
			t.realtime.Resume()
		}
		close(v.hold)
		v.hold = nil
	}
}

// StartComputerTurn runs only on the agent loop. A correction is committed
// as a real user message at a valid turn boundary, never inside a tool pair.
// Stopping wakes all waits. A final report after release has no UI access.
func (t *computerTask) StartComputerTurn(parent context.Context) (context.Context, []llm.Message, func(bool) bool) {
	t.mu.Lock()
	v := &t.live
	for v.hold != nil && t.ctx.Err() == nil && parent.Err() == nil {
		hold := v.hold
		t.mu.Unlock()
		select {
		case <-parent.Done():
		case <-t.ctx.Done():
		case <-hold:
		}
		t.mu.Lock()
	}
	defer t.mu.Unlock()
	if !v.enabled || parent.Err() != nil || t.ctx.Err() != nil {
		return parent, nil, nil
	}
	version := v.version
	var epoch uint64
	if t.realtime != nil {
		epoch = t.realtime.Epoch()
	}
	v.draft, v.proposedOutcome = "", ""
	v.modelVersion = version
	edits := v.pending
	v.pending = nil
	var req context.Context
	var cancel context.CancelFunc
	// Never let a slow tool proposal consume the lifetime of its frame.
	// Epoch invalidation below discards even a provider ignoring cancellation.
	if t.vision.fullDesktop && t.realtime != nil && t.realtime.Phase() == rt.Deciding && !t.vision.validUntil.IsZero() {
		req, cancel = context.WithDeadline(parent, t.vision.validUntil.Add(-350*time.Millisecond))
	} else {
		req, cancel = context.WithCancel(parent)
	}
	v.cancelModel = cancel
	settle := t.vision.settlingUntil
	lease := t.lease
	return req, edits, func(final bool) bool {
		if !settle.IsZero() {
			t.awaitFusionSettle(req, settle)
		}
		cancel()
		t.mu.Lock()
		defer t.mu.Unlock()
		v.cancelModel = nil
		v.draft = ""
		if version != v.version || t.realtime != nil && epoch != t.realtime.Epoch() {
			return false
		}
		if t.realtime != nil && t.ctx.Err() != nil {
			// A stopped desktop has no live inference to retry. Let the agent
			// render its local stop report once instead of a provider error.
			return false
		}
		if !final && parent.Err() == nil && t.expireProposalLocked(time.Now()) {
			return false
		}
		var overlap time.Duration
		if !settle.IsZero() {
			overlap = t.vision.pendingOverlap
			t.vision.clearSettlement()
			if parent.Err() != nil || t.ctx.Err() != nil || lease == nil || t.lease != lease || time.Now().Before(settle) {
				return false
			}
			select {
			case <-lease.Done():
				return false
			default:
			}
			// The gateway watermark can advance before watchDesktop has
			// processed its notice. Only a known post-settle change can
			// be retained for a subsequent temporal comparison.
			latest := t.lease.ViewRevision()
			if latest != t.realtime.Progress().Presented {
				overlap = 0
			}
			if (t.workspace.reporting || latest != t.vision.noticedRevision || t.vision.noticedAt.Before(settle)) && t.realtime.Changed(latest) {
				t.workspace.discard()
				t.clearViewLocked()
				return false
			}
		}
		// Don't accept a single-frame answer if the window changed
		// mid-inference. Keep the ordered pair for the next decision.
		// A temporal pair may tolerate animation, but a full-desktop
		// foreground invalidation takes precedence over both samples.
		if final && t.vision.continuous && t.lease != nil && (t.vision.fullDesktop || !t.hasComparisonLocked()) && t.realtime.Changed(t.lease.ViewRevision()) {
			if t.vision.fullDesktop {
				t.workspace.discard()
				t.clearViewLocked()
				return false
			}
			if !t.workspace.reporting {
				t.rememberViewLocked()
			}
			t.workspace.discard()
			t.clearCurrentFrameLocked()
			return false
		}
		t.vision.overlapTime += overlap
		v.final = final
		if final && t.realtime != nil {
			t.clickOutcome = v.proposedOutcome
			t.clearViewLocked()
			t.workspace.discard()
			t.workspace.forgetHandoff()
		}
		return true
	}
}

var errObsoleteComputerCall = errors.New("Superseded by operator control. No new action sent. Observe again after resuming and follow the latest user instruction.")

func (t *computerTask) obsoleteLocked() bool {
	return t.live.enabled && (t.live.hold != nil || t.live.version != t.live.modelVersion)
}

// A complete model response may still be awaiting review or have multiple
// sequential calls queued when the operator pauses. Check each admission.
func (t *computerTask) beginComputerCall(req tools.ComputerRequest) (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := &t.live
	if t.obsoleteLocked() || v.inflight != nil || !t.vision.settlingUntil.IsZero() || v.refresh && (req.Action == "act" || req.Action == "fill") {
		return nil, errObsoleteComputerCall
	}
	if req.Action == "fill" && (!t.selection.named || t.selection.confirmed) && t.control {
		// The original one-field operation never transfers its narrower grant
		// into a multi-step session. Stop remains available during approval.
		v.single = true
	}
	// Retire the borrowed view before starting a refresh or an input.
	// This never cancels the actor's own model or an admitted action.
	t.vision.retireScene()
	done := make(chan struct{})
	v.inflight = done
	return func() {
		t.mu.Lock()
		v.inflight = nil
		close(done)
		t.mu.Unlock()
	}, nil
}
