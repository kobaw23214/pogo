package web

import (
	"log/slog"
	"time"

	rt "github.com/yosukeno/pogo/computeruse/realtime"
	"github.com/yosukeno/pogo/tools"
)

func (t *computerTask) ComputerDecisionDiagnostic(category string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ctx.Err() != nil || t.realtime == nil {
		return
	}
	w := &t.workspace
	switch category {
	case "structured":
		w.structured = true
	case "correction":
		w.corrections++
	case "normalized":
		w.repairs++
	case "model_schema", "model_thinking", "model_parameters", "model_tools", "model_vision",
		"repeated_operation", "shape", "scope", "action", "finish", "extra_fields", "missing_value", "value_type", "value_format", "value_policy", "call_shape", "validation", "protocol", "binding",
		"missing_argument", "invalid_argument", "key_unavailable", "invalid_coordinates", "repair_mismatch", "vision_unavailable", "state_changed":
		w.lastRejection = category
	default:
		return
	}
	if category != "structured" {
		// Only host-issued identifiers and bounded categories. Never log tool
		// arguments, model text, image data, UI labels or bearer tickets.
		slog.Info("computer decision", "run", t.run, "decision", w.decisions, "event", category)
	}
}

// The regular three-replan limit still applies to unproductive attempts.
// Only a rejected key can use a bounded credit for earlier verified progress.
func (w *workspace) canReplan(category string) bool {
	return w.replans < 3 || (category == "key_unavailable" && w.replans < 6 && w.replans-w.history.recoveredKeys < 3)
}

// RejectedComputerDecision is called only on a terminal model proposal
// failure, before any review, admission or receipt. Invalidate the epoch
// so the turn boundary discards this response and claims a fresh observe.
func (t *computerTask) RejectedComputerDecision(s tools.ComputerState, category string) {
	switch category {
	case "repeated_operation", "missing_argument", "invalid_argument", "invalid_coordinates", "binding", "key_unavailable", "extra_fields", "call_shape", "shape", "repair_mismatch", "validation":
	default:
		return
	}
	if !s.FullDesktop || s.OneClick() || s.Phase != "react" || s.Remaining < 3 || !t.authorized() {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	w := &t.workspace
	if !t.vision.fullDesktop || t.realtime == nil || t.realtime.Phase() != rt.Deciding ||
		t.ctx.Err() != nil || !time.Now().Before(t.expires) || t.lease == nil || t.obsoleteLocked() ||
		t.live.cancelModel == nil || t.live.inflight != nil || t.live.final || w.reporting ||
		w.replannedStep || !w.canReplan(category) || w.next != nil || len(w.remaining) > 0 ||
		s.View == nil || s.View != w.view || s.LastCall != t.callID || t.image == nil ||
		s.VisionModel == "" || s.VisionModel != t.vision.model ||
		(t.live.lastAction != "" && t.live.lastAction != "verified" && t.live.lastAction != "not_executed") {
		return
	}
	select {
	case <-t.lease.Done():
		return
	default:
	}
	if !t.realtime.RejectProposal() {
		return
	}
	w.replans++
	w.replannedStep = true
	if category == "key_unavailable" {
		w.history.rejectKey(w.nodes, t.vision.currentLayout)
	}
	if category == "key_unavailable" || category == "repeated_operation" && w.history.lastKey != "" {
		w.pointerFallback = true
	}
	w.discard()
	t.clearViewLocked()
	hint := "Rejected " + category + " before dispatch. Nothing sent. Replan from the new image using one supported operation with exact parameters. Do not repeat earlier verified actions."
	if category == "repeated_operation" {
		hint = "Blocked a repeated proposal before dispatch. Prior input may already have taken effect. Verify the fresh image and existing field or destination, then finish or use a different route. Never resend earlier input."
	}
	t.driver.progress = append(t.driver.progress, hint)
	slog.Info("computer decision", "run", t.run, "decision", w.decisions, "event", "reobserve", "cause", category)
}

func (w *workspace) diagnostics(details map[string]any) {
	// Log only state transitions. The letter, UI labels and window
	// identifiers never belong in a durable receipt.
	if w.desktop && w.navigation.root != "" && w.view != nil {
		switch {
		case w.reporting && w.view.CurrentLocation == w.navigation.root:
			details["location_state"] = "confirmed"
		case w.navigation.ref != "":
			details["location_state"] = "available"
		case w.navigation.attempted:
			details["location_state"] = "alternate"
		default:
			details["location_state"] = "unconfirmed"
		}
	}
	if w.lastRejection != "" {
		details["last_rejection"] = w.lastRejection
	}
	for name, value := range map[string]int{"corrections": w.corrections, "repairs": w.repairs,
		"replans": w.replans, "not_executed": w.nonDeliveries, "fast_steps": w.fastSteps} {
		if value > 0 {
			details[name] = value
		}
	}
}

func (t *computerTask) AllowComputerCorrection(s tools.ComputerState) bool {
	if !t.authorized() {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	w := &t.workspace
	if t.ctx.Err() != nil || t.lease == nil || !time.Now().Before(t.expires) || t.obsoleteLocked() ||
		t.realtime == nil || t.realtime.Phase() != rt.Deciding || t.live.cancelModel == nil || t.live.inflight != nil ||
		w.reporting || w.next != nil || len(w.remaining) > 0 ||
		s.View == nil || s.View != w.view || s.ViewRevision != t.lease.ViewRevision() || t.image == nil || t.callID != s.LastCall ||
		s.VisionModel == "" || s.VisionModel != t.vision.model {
		return false
	}
	if t.vision.fullDesktop {
		if !s.FullDesktop || w.corrections >= 3 || (t.live.lastAction != "" && t.live.lastAction != "verified") || !time.Now().Add(500*time.Millisecond).Before(t.vision.validUntil) {
			return false
		}
	} else if t.live.lastAction != "" || w.corrections != 0 || !t.decisionLocked().AllowTransfer {
		return false
	}
	select {
	case <-t.lease.Done():
		return false
	default:
		return true
	}
}
