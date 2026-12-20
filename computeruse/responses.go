package computeruse

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

func (a *reservation) matches(m protocol.Message) bool {
	return a != nil && m.Lease == a.lease.id && m.Fence == a.lease.fence
}

// Keep a validated device code separate from the gateway error class.
// Callers that use errors.Is still see a retired grant as unusable.
type deviceError struct {
	code  string
	cause error
}

func (e deviceError) Error() string { return e.code }
func (e deviceError) Unwrap() error { return e.cause }

// DeviceCode returns only a schema-validated stop or rejection code, never
// an underlying transport error or text supplied by a model.
func DeviceCode(err error) string {
	var e deviceError
	if errors.As(err, &e) {
		return e.code
	}
	return ""
}

// Replies from abandoned requests are inert. A response with a matching
// correlation ID but a different target, operation or grant is a protocol fault.
func (p *peer) handle(m protocol.Message) bool {
	if m.Conn != p.conn || p.ctx.Err() != nil {
		return false
	}
	a := p.active
	now := time.Now()
	switch m.Type {
	case "view.changed":
		// These notifications have no reply_to. Never consume an in-flight
		// control or action receipt, or renew a lease on a screen change.
		return p.viewChanged(m, now)
	case "presence":
		p.g.mu.Lock()
		p.state = m.State
		p.g.mu.Unlock()
		if m.State != "ready" && a != nil && !p.stopping() {
			return p.stop("LOCKED")
		}
		return true
	case "stop":
		if !a.matches(m) {
			if m.Lease == p.retiredLease && m.Fence == p.retiredFence {
				// The node can be waiting for our acknowledgment even
				// after its own stopped crossed the wire. Never bind this
				// reply to the current lease or settle its pending call.
				return p.send(protocol.Message{Type: "stopped", ID: protocol.NewID(), Conn: p.conn,
					ReplyTo: m.ID, Lease: m.Lease, Fence: m.Fence}) == nil
			}
			return true
		}
		if a.lease.remoteStopReason == "" {
			a.lease.remoteStopReason = m.Reason
		}
		response := p.bound("stopped")
		response.ReplyTo = m.ID
		ok := p.send(response) == nil
		if !p.stopping() {
			a.lease.confirmed = ok
			stopped := deviceError{m.Reason, ErrExpired}
			if ok && p.pending != nil && p.pending.message.Type == "lease.request" {
				p.release()
				p.complete(outcome{err: errors.Join(ErrApprovalStopped, stopped)})
				return true
			}
			p.failPending(stopped)
			p.release()
		}
		return ok
	case "lease.renewed":
		if !a.matches(m) || a.renewal != m.ReplyTo || p.stopping() {
			return true
		}
		if now.Sub(a.lastAck) >= watchdog || !now.Before(a.expiry) {
			return false
		}
		a.renewal = ""
		a.lastAck = now
		return true
	case "lease.controlled":
		if !p.liveControl {
			return false
		}
	case "lease.granted", "observed", "accepted", "result", "receipt", "stopped", "error":
	default:
		return false
	}
	if m.Type == "error" && a != nil && m.ReplyTo == a.renewal {
		return false
	}
	x := p.pending
	if x == nil || x.message.ID != m.ReplyTo {
		return true
	}
	q := x.message
	if err := x.call.ctx.Err(); err != nil {
		return p.abandon(err)
	}
	if !now.Before(x.deadline) {
		return p.abandon(context.DeadlineExceeded)
	}
	if m.Type == "error" {
		return p.reject(m)
	}
	if q.Type != "receipt.get" && !a.matches(m) {
		return false
	}
	if q.ActionID != m.ActionID {
		return false
	}
	switch q.Type {
	case "lease.control":
		if m.Type != "lease.controlled" || m.Window != q.Window || m.Mode != q.Mode {
			return false
		}
		if a.lease.dispatch.Err() != nil {
			return p.stop("USER_STOP")
		}
		if !now.Before(a.expiry) || now.Sub(a.lastAck) >= watchdog {
			return p.stop("TIMEOUT")
		}
		a.paused = x.call.paused
		p.complete(outcome{})
	case "lease.request":
		if m.Type != "lease.granted" || m.DesktopFusion != q.DesktopFusion || m.DesktopOverview != q.DesktopOverview || m.FullDesktop != q.FullDesktop ||
			m.CloseVisible != q.CloseVisible || m.WindowAction != q.WindowAction || m.ViewInventory != q.ViewInventory ||
			m.TTLMS > q.TTLMS || !permittedGrant(a.caps, m.Capabilities) ||
			(a.applications && !slices.Equal(a.caps, m.Capabilities)) ||
			(a.lease.changes != nil && !slices.Contains(m.Capabilities, "image")) {
			return false
		}
		// The desktop owner can approve fewer actions than offered. From
		// here on both tree validation and dispatch use only that subset.
		a.caps = slices.Clone(m.Capabilities)
		a.lease.caps = a.caps
		a.lease.closeVisible = m.CloseVisible
		a.lease.windowAction = m.WindowAction
		a.lease.viewInventory = m.ViewInventory
		a.window = m.Window
		a.expiry = x.sent.Add(time.Duration(m.TTLMS) * time.Millisecond)
		if !now.Before(a.expiry) {
			return p.stop("TIMEOUT")
		}
		a.renewAt = now.Add(renewInterval)
		a.lastAck = now
		p.complete(outcome{lease: a.lease})
	case "observe":
		if m.Type != "observed" || !validInventoryScope(m.Nodes, a.lease.ViewInventory(), x.call.visual) || m.Window != a.window || (m.Frame != nil) != x.call.visual || a.observations[m.Observation] || !validNodes(m.Nodes, a.caps, SupportsControls(p.version) && a.lease.changes != nil && m.Frame != nil) {
			return false
		}
		if m.Frame != nil && ((m.Frame.Revision > 0) != (a.lease.changes != nil) ||
			(m.Frame.TargetWidth > 0) != a.desktopOverview) {
			return false
		}
		a.observations[m.Observation] = true
		if !now.Before(a.expiry) || now.Sub(a.lastAck) >= watchdog {
			return false
		}
		// The local sampling time is unknown. Charging the complete RTT to
		// the observation is conservative, even without synchronized clocks.
		a.validUntil = x.sent.Add(time.Duration(m.ValidMS) * time.Millisecond)
		if !now.Before(a.validUntil) {
			err := ErrStale
			if a.fullDesktop {
				a.forgetFrame()
				err = deviceError{"STALE_OBSERVATION", errors.Join(ErrStale, ErrRetryObservation)}
			}
			p.complete(outcome{err: err})
			return true
		}
		a.observed = m
		nodes := slices.Clone(m.Nodes)
		width, height := m.Frame.TargetSize()
		for i := range nodes {
			if b := nodes[i].Bounds; len(b) != 0 {
				// Shape and per-element limits were checked by the schema. Bind
				// the rectangle to its exact authorized realtime frame as well.
				if m.Frame == nil || m.Frame.Revision == 0 || b[0]+b[2] > width || b[1]+b[3] > height {
					return false
				}
				nodes[i].Bounds = slices.Clone(b)
			}
			nodes[i].Actions = slices.Clone(nodes[i].Actions)
		}
		obs := Observation{ID: m.Observation, ValidUntil: a.validUntil, Nodes: nodes, Truncated: m.Truncated}
		if x.call.visual && !p.takeFrame(m, &obs) {
			return false
		}
		if obs.Frame != nil && obs.Frame.Revision > a.lease.ViewRevision() {
			a.lease.revision.Store(obs.Frame.Revision)
			a.lease.discardChanges()
		}
		p.complete(outcome{observation: obs})
	case "act":
		if m.Type == "accepted" && !x.accepted {
			x.accepted = true
			return true
		}
		if m.Type != "result" || !x.accepted {
			return false
		}
		if err := p.finishAction(m.Status, m.Evidence, nil); err != nil {
			return false
		}
		if a.lease.windowBatch() {
			if m.Status == "verified" && m.Evidence == "ui_state" {
				a.batchRemaining--
			} else {
				a.batchRemaining = 0 // retain observation and stop, never retry an unverified action
			}
		}
		if !terminal(m.Status) {
			return p.stop("LOCAL_FAILURE")
		}
		// App selection is single-use. A window that came to the foreground
		// must never inherit the picker's grant or the previous observation.
		if a.applications {
			return p.stop("RUN_END")
		}
	case "stop":
		if m.Type != "stopped" || (x.approvalErr != nil && m.UnresolvedActionID != "") {
			return false
		}
		a.lease.confirmed = true
		p.release()
		if x.approvalErr != nil {
			p.complete(outcome{err: errors.Join(ErrApprovalStopped, x.approvalErr)})
		} else {
			p.complete(outcome{})
		}
	case "receipt.get":
		if m.Type != "receipt" {
			return false
		}
		if x.call.receipt.Status == "dispatched" && (m.Status == "unknown" || m.Status == "not_executed") {
			p.complete(outcome{receipt: x.call.receipt, err: ErrUnknown})
			return true
		}
		return p.finishAction(m.Status, m.Evidence, nil) == nil
	default:
		return false
	}
	return true
}

func (p *peer) reject(m protocol.Message) bool {
	x := p.pending
	reason := ErrDenied
	switch m.Code {
	case "STALE_OBSERVATION", "TARGET_CHANGED":
		reason = ErrStale
	case "STALE_LEASE", "EXPIRED":
		reason = ErrExpired
	case "BUSY":
		reason = ErrBusy
	}
	// Only a rejected read on the full desktop can be taken again on
	// this grant. Retire the upload ticket and any delta base first.
	// The caller must recheck authorization and budget each attempt.
	if x.message.Type == "observe" && x.call.visual && p.active.fullDesktop && m.Status == "" &&
		(m.Code == "DESKTOP_UNAVAILABLE" || m.Code == "STALE_OBSERVATION") {
		p.active.forgetFrame()
		p.complete(outcome{err: deviceError{m.Code, errors.Join(reason, ErrRetryObservation)}})
		return true
	}
	reason = deviceError{m.Code, reason}
	switch x.message.Type {
	case "lease.request":
		p.release()
		p.complete(outcome{err: reason})
		return true
	case "act":
		if m.Status != "not_executed" || x.accepted {
			return false
		}
		if err := p.finishAction("not_executed", "", reason); err != nil {
			return false
		}
		// Admission rejections may not have consumed the sequence number
		// on the device. Never guess the next one. Require a fresh grant.
		return p.stop("LOCAL_FAILURE")
	case "observe", "lease.control":
		p.complete(outcome{err: reason})
		return p.stop("LOCAL_FAILURE")
	default:
		p.failPending(reason)
		return false
	}
}

func permittedGrant(requested, granted []string) bool {
	if !slices.Contains(granted, "tree") {
		return false
	}
	for _, v := range granted {
		if !slices.Contains(requested, v) {
			return false
		}
	}
	return true
}

func validNodes(nodes []protocol.Node, caps []string, controls bool) bool {
	parents := make(map[string]string, len(nodes))
	for _, n := range nodes {
		if _, ok := parents[n.Ref]; ok {
			return false
		}
		parents[n.Ref] = n.Parent
		if !validControlNode(n, caps, controls) {
			return false
		}
	}
	for _, n := range nodes {
		cur := n.Parent
		for depth := 0; cur != ""; depth++ {
			parent, ok := parents[cur]
			if !ok || depth >= len(nodes) {
				return false
			}
			cur = parent
		}
	}
	return true
}
