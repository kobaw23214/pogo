package web

import (
	"context"
	"errors"
	"slices"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/tools"
)

// A realtime session comes from the picker or a direct user screen request
// on a connected desktop. Tool output and remote pages cannot enable it.
func (t *computerTask) realtimeStateLocked(st tools.ComputerState) tools.ComputerState {
	s := t.realtime
	st.Realtime = true
	st.FullDesktop = t.vision.fullDesktop
	st.AppEntryExpired = st.FullDesktop && t.workspace.appEntryExpired
	st.Continuous = t.vision.continuous
	st.VisionModel = t.vision.model
	st.View = t.workspace.view
	st.ViewRevision = s.Progress().Presented
	st.Reason = s.Reason()
	st.Actions = []string{"finish"}
	st.Phase = "report"
	if st.FullDesktop && st.View != nil && st.View.PreviousTargetClosed && !st.SnapshotOnly &&
		t.live.lastAction == "verified" && s.Phase() == rt.Deciding {
		st.Phase = "result"
		st.Receipt = "verified"
		return st
	}
	// Only a current, accepted snapshot can be narrated. A foreground
	// change cannot authorize another capture or the continuous observer's
	// best-effort review of an unstable sample.
	if st.SnapshotOnly && s.Progress().Observations > 0 && s.Phase() != rt.Deciding {
		st.Phase, st.Reason = "ended", "STALE_OBSERVATION"
		return st
	}
	// A write costs two slots: dispatch plus the next observation. If
	// only the read remains, NeedFrame may still claim it. At a settled
	// frame no further action is allowed and the final answer uses that
	// image, even when its capture exhausted the last slot.
	if st.FullDesktop && st.Remaining < 2 && s.Phase() == rt.Deciding {
		if t.image != nil && st.View != nil && t.lease != nil && st.ViewRevision == t.lease.ViewRevision() {
			st.Phase = "result"
			st.Reason = "Final read-only observation. Report only effects verified by receipts and the current frame. Describe any remaining visible work."
			if t.workspace.batch.enabled {
				st.WindowBatch = true
				st.WindowAction = t.workspace.batch.action
				st.WindowBatchReport = t.workspace.batch.report(st.Goal)
			}
		} else {
			st.Reason = "No current frame is available. Report only verified receipts."
		}
		return st
	}
	if st.Remaining <= 0 {
		st.Reason = "Step budget exhausted. Report verified effects only."
		return st
	}
	switch s.Phase() {
	case rt.NeedFrame:
		st.Phase = "capture"
		st.Actions = []string{"observe"}
		if s.CanClaim() {
			st.Initial = &tools.ComputerRequest{Action: "observe", Visual: true}
		}
	case rt.Review:
		st.Phase = "review"
	case rt.Deciding:
		if st.OneClick() {
			// Always return before workspace plans, shortcut or app fallbacks.
			// A restricted view can still answer from its visible pixels.
			st.Phase = "result"
			if !t.clickAttempted && (st.SingleClick || st.ReferenceGoal != "") && t.control && t.lease != nil &&
				t.image != nil && st.View != nil && !st.View.DesktopRestricted && !st.View.DesktopProtected &&
				!t.workspace.reporting && slices.Contains(t.lease.Capabilities(), "point") {
				st.Phase = "react"
				st.Actions = []string{"finish", "act"}
				st.Operations = []string{"click"}
			}
			return st
		}
		st.Phase = "watch"
		st.ReadLimit = st.FullDesktop && t.workspace.reads.limited()
		if !st.ReadLimit {
			st.Actions = append(st.Actions, "observe")
		}
		if !st.FullDesktop {
			st.Actions = append(st.Actions, "wait_for")
		}
		if !st.ReadLimit && st.Continuous && t.vision.waits < maxVisualWaits && st.Remaining > 1 {
			st.Actions = append(st.Actions, "watch")
		}
		if t.control && t.lease != nil {
			st.Phase = "react"
			st.Actions = append(st.Actions, "act")
			caps := t.lease.Capabilities()
			st.Operations = liveOperations(caps)
			if st.FullDesktop {
				t.desktopOperations(&st, caps)
				if t.workspace.next != nil {
					st.Phase = "sequence"
					if !t.workspace.claimed {
						st.Initial = t.workspace.next
					}
				}
				return st
			}
			if t.workspace.enabled {
				if slices.Contains(caps, "set_value") {
					st.Operations = append(st.Operations, "insert")
				}
				if slices.Contains(caps, "point") && slices.Contains(caps, "scroll") {
					st.Operations = append(st.Operations, "wheel")
				}
				if st.View != nil && len(st.View.Apps) > 0 && slices.Contains(caps, "invoke") {
					st.Actions = append(st.Actions, "switch_app")
				}
				t.frameOperations(&st, caps)
				if t.workspace.next != nil {
					st.Phase = "sequence"
					if !t.workspace.claimed {
						st.Initial = t.workspace.next
					}
				}
			}
		}
	case rt.Paused, rt.Acting, rt.Watching:
		st.Phase = string(s.Phase())
		st.Actions = nil
	}
	return st
}

func liveOperations(caps []string) []string {
	var verbs []string
	if slices.Contains(caps, "set_value") {
		verbs = append(verbs, "type", "press", "hotkey", "set_value")
	}
	if slices.Contains(caps, "invoke") {
		verbs = append(verbs, "invoke")
	}
	if slices.Contains(caps, "scroll") {
		verbs = append(verbs, "scroll")
	}
	if slices.Contains(caps, "point") && slices.Contains(caps, "image") {
		verbs = append(verbs, "click", "double_click", "right_click", "move", "drag")
	}
	return verbs
}

// This goroutine is independent of model calls. A stream of change
// notifications cannot queue an unbounded number of uploads or decisions.
func (t *computerTask) watchDesktop(l *cu.Lease) {
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-l.Done():
			t.mu.Lock()
			if t.lease == l {
				t.vision.retireScene()
			}
			t.mu.Unlock()
			return
		case seq := <-l.Changes():
			t.mu.Lock()
			if t.ctx.Err() != nil || t.lease != l {
				t.mu.Unlock()
				return
			}
			// Only a new capture or a lost foreground/pixel binding
			// advances a full desktop revision. A capture retires the
			// scene before starting, so a newer notice while it is still
			// published invalidates both consumers, even during a watch pair.
			scene := t.vision.scene
			lostScene := scene != nil && seq > scene.revision
			if lostScene {
				t.vision.retireScene()
			}
			if !t.live.final {
				// A change before a provisional frame has settled cannot
				// establish a temporal pair. Drop the speculative decision.
				now := time.Now()
				// A terminal readback has no further actions or temporal
				// comparisons. Cancel it immediately even after settling if
				// the final image changes during the provider request.
				readback := t.workspace.reporting && t.realtime.Phase() == rt.Deciding
				if !lostScene && t.vision.continuous && t.workspace.next == nil && !readback && !now.Before(t.vision.settlingUntil) {
					// An observation is a sample. Preserve it for watch and
					// comparisons, but advance the write barrier immediately.
					t.realtime.Notice(seq)
					if t.realtime.Phase() != rt.Paused && seq > t.vision.noticedRevision {
						t.vision.noticedRevision, t.vision.noticedAt = seq, now
					}
				} else if t.realtime.Changed(seq) {
					t.workspace.discard()
					t.clearViewLocked()
					if t.live.cancelModel != nil {
						t.live.cancelModel()
					}
				}
				// wait_for also tracks changes in non-continuous sessions.
				t.vision.signal()
			}
			t.mu.Unlock()
		}
	}
}

func (t *computerTask) clearViewLocked() {
	t.vision.forget()
	t.clearCurrentFrameLocked()
}

func (t *computerTask) clearCurrentFrameLocked() {
	t.inventory = desktopInventory{}
	t.vision.retireScene()
	t.vision.motion = nil
	t.vision.clearSettlement()
	t.data, t.image, t.callID, t.marker = "", nil, "", ""
	t.workspace.clearFrame()
	t.vision.currentDigest = ""
	t.vision.currentLayout = ""
	t.vision.currentEdges = cu.DesktopEdges{}
	t.vision.validUntil = time.Time{}
}

var errIncompleteView = errors.New("no complete authorized realtime frame")

func completeLiveView(o cu.Observation) bool {
	return o.Frame != nil && o.Frame.Revision > 0 && o.Frame.SHA256 != "" && !o.Truncated && len(o.Pixels) > 0
}

// Count actual round trips, even when the candidate is discarded. The
// transport, device capture and server-side validation all run outside mu.
func (t *computerTask) captureView(ctx context.Context, l *cu.Lease) (cu.Observation, error) {
	start := time.Now()
	o, err := l.ObserveVisual(ctx)
	elapsed := time.Since(start)
	t.mu.Lock()
	t.vision.captures++
	if o.WireBytes > 0 {
		t.vision.wireBytes += int64(o.WireBytes)
		t.vision.frameBytes += int64(len(o.Pixels))
		if o.WireBytes < len(o.Pixels) {
			t.vision.deltas++
		}
	}
	t.vision.captureTime += elapsed
	t.mu.Unlock()
	return o, err
}

func (t *computerTask) recordVisualWait(start time.Time) {
	elapsed := time.Since(start)
	t.mu.Lock()
	t.vision.waitTime += elapsed
	t.mu.Unlock()
}

// Hints can coalesce or arrive before the last capture. Always check the
// watermark, preserve periodic authorization checks, and fall back to a
// fresh semantic read even if the pixels never change.
func (t *computerTask) waitForLabelChange(ctx context.Context, l *cu.Lease, last int64, until time.Time) error {
	defer t.recordVisualWait(time.Now())
	for l.ViewRevision() <= last && time.Now().Before(until) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-l.Done():
			return cu.ErrExpired
		case <-t.vision.wake:
		case <-time.After(min(75*time.Millisecond, time.Until(until))):
		}
		if err := t.checkStep(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Only a verified edit in an admitted same-window sequence can use the
// next complete capture immediately. The host must still present its
// revision, rebind the control and admit the next action on that lease.
func (t *computerTask) pendingFusionStep(l *cu.Lease) bool {
	if !t.vision.desktopFusion || !t.vision.continuous {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return l != nil && t.lease == l && t.realtime != nil && t.realtime.Phase() == rt.NeedFrame &&
		!t.realtime.CanClaim() && t.live.lastAction == "verified" &&
		t.workspace.enabled && t.workspace.next == nil && len(t.workspace.remaining) > 0
}

func (t *computerTask) realtimeView(ctx context.Context, l *cu.Lease, req tools.ComputerRequest) (cu.Observation, error) {
	if t.vision.fullDesktop {
		return t.desktopView(ctx, l, req.Action == "watch")
	}
	intermediate := req.Action == "observe" && t.pendingFusionStep(l)
	if t.vision.continuous && !intermediate && (req.Action == "watch" || req.Action == "observe") {
		return t.continuousView(ctx, l, req.Action == "watch")
	}
	// One fresh capture per decision. If waiting for a named control,
	// coalesce notifications and inspect only changed frames, with a bounded
	// fallback for semantic changes that don't affect the pixels.
	start := time.Now()
	var last int64
	for read := 0; read < 6; read++ {
		if read > 0 {
			if err := t.waitForLabelChange(ctx, l, last, start.Add(time.Duration(read)*600*time.Millisecond)); err != nil {
				return cu.Observation{}, err
			}
		}
		if err := t.checkStep(ctx); err != nil {
			return cu.Observation{}, err
		}
		o, err := t.captureView(ctx, l)
		if err != nil {
			return cu.Observation{}, err
		}
		if !completeLiveView(o) {
			clear(o.Pixels)
			return cu.Observation{}, errIncompleteView
		}
		last = o.Frame.Revision
		if intermediate && last != l.ViewRevision() {
			// A change crossed the upload. Coalesce it using the regular
			// steady-frame path. Never redispatch the preceding operation.
			clear(o.Pixels)
			return t.continuousView(ctx, l, false)
		}
		if req.Action != "wait_for" || slices.ContainsFunc(o.Nodes, func(n protocol.Node) bool { return n.Name == req.Field }) {
			return o, nil
		}
		clear(o.Pixels)
		if time.Since(start) > 3*time.Second {
			break
		}
	}
	return cu.Observation{}, errors.New("requested label did not appear in the authorized window")
}

func (t *computerTask) endRealtimeStep(err error) {
	if err == nil || errors.Is(err, errObsoleteComputerCall) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.realtime == nil || t.obsoleteLocked() {
		return
	}
	code := cu.DeviceCode(err)
	switch code {
	case "BUSY":
		code = cu.ErrBusy.Error()
	case "DENIED":
		code = cu.ErrDenied.Error()
	case "STALE_CONN":
		code = cu.ErrOffline.Error()
	case "EXPIRED", "STALE_LEASE":
		code = "TIMEOUT"
	case "BAD_MESSAGE":
		code = cu.ErrProtocol.Error()
	case "":
		switch {
		case errors.Is(err, cu.ErrStale) && t.realtime.Phase() == rt.NeedFrame:
			// A stale proposal invalidated before dispatch has already
			// transitioned to a fresh host observation.
			return
		case errors.Is(err, cu.ErrStale):
			code = "STALE_OBSERVATION"
		case errors.Is(err, cu.ErrExpired), errors.Is(err, context.DeadlineExceeded):
			code = "TIMEOUT"
		case errors.Is(err, errIncompleteView):
			code = "DESKTOP_UNAVAILABLE"
		default:
			for _, cause := range []error{cu.ErrOffline, cu.ErrBusy, cu.ErrDenied, cu.ErrProtocol, cu.ErrUnsupported} {
				if errors.Is(err, cause) {
					code = cause.Error()
					break
				}
			}
		}
	}
	if code != "" {
		// The device's stop ACK and the tool return can race. Keep
		// a specific rejection even if the stop has already settled.
		if t.reason == "" || t.reason == "LOCAL_FAILURE" {
			t.reason = code
		}
		t.stopLocked(code)
		return
	}
	if t.ctx.Err() != nil {
		return
	}
	t.clearViewLocked()
	t.workspace.discard()
	t.realtime.Halt("The current step failed. Report the limitation. Do not retry.")
}
