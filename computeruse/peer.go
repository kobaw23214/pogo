package computeruse

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yosukeno/pogo/computeruse/ledger"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

const (
	pingInterval    = 15 * time.Second
	renewInterval   = 3 * time.Second
	watchdog        = 10 * time.Second
	writeTimeout    = 2 * time.Second
	approvalTimeout = 2 * time.Minute
)

type call struct {
	kind        string
	visual      bool
	paused      bool
	binding     Binding
	lease       *Lease
	observation string
	op          protocol.Operation
	receipt     ledger.Receipt
	ctx         context.Context
	done        chan outcome
}
type outcome struct {
	lease       *Lease
	observation Observation
	receipt     ledger.Receipt
	err         error
}

// A connection owns a single serial state machine. Joining and reserving
// runs across devices are the only operations requiring the gateway lock.
type peer struct {
	g           *Gateway
	device      ledger.Device
	conn        string
	login       string // fixed by hello for this connection, never reused across reconnects
	ws          *websocket.Conn
	ctx         context.Context
	cancel      context.CancelFunc
	calls       chan *call
	done        chan struct{}
	caps        []string
	liveControl bool // immutable, negotiated in hello
	version     string
	address     string
	slot        atomic.Pointer[frameSlot]
	parent      *peer                                     // immutable split control -> authenticated management connection
	opening     *controlOpening                           // management only, guarded by Gateway.mu
	queries     map[string]chan *protocol.DesktopSnapshot // management only, guarded by Gateway.mu

	preview      *Preview      // management only, guarded by Gateway.mu
	previewWrite sync.Mutex    // serializes preview challenges, never frame delivery
	display      *DiveDisplay  // current management-only dialogue, guarded by Gateway.mu
	displayWrite chan struct{} // v12 only, serializes display traffic across dialogue changes

	// Read by Devices under g.mu. Only this peer writes these.
	ready, busy bool
	state       string

	active  *reservation
	pending *exchange
	// A stop can cross a grant refusal or our own stop acknowledgment.
	// Retain only the previous identifiers to acknowledge that race.
	retiredLease string
	retiredFence int64
}

type reservation struct {
	fusion                   bool
	reference                *pngReference
	lease                    *Lease
	key                      runKey
	caps                     []string
	window                   string
	paused                   bool
	applications             bool
	desktopOverview          bool
	fullDesktop              bool
	batchRemaining           int   // after the first dispatch, only a verified action consumes one
	latestNotice             int64 // highest change event, even while paused
	expiry, renewAt, lastAck time.Time
	renewal                  string
	seq                      int64
	observed                 protocol.Message
	observations             map[string]bool
	validUntil               time.Time
}
type exchange struct {
	call           *call
	message        protocol.Message
	sent, deadline time.Time
	accepted       bool
	approvalErr    error // return to Acquire only after a matching stopped
}

func readMessage(ctx context.Context, ws *websocket.Conn) (protocol.Message, error) {
	typ, data, err := ws.Read(ctx)
	if err != nil || typ != websocket.MessageText {
		return protocol.Message{}, ErrProtocol
	}
	return protocol.Decode(data)
}

func (p *peer) send(m protocol.Message) error {
	return p.write(p.ctx, m)
}

func (p *peer) write(caller context.Context, m protocol.Message) error {
	data, err := protocol.Encode(m)
	if err != nil {
		return err
	}
	parent := p.ctx
	if m.Type == "act" || m.Type == "observe" || m.Type == "lease.renew" || m.Type == "lease.control" {
		parent = p.active.lease.dispatch
	}
	limit := time.Now().Add(writeTimeout)
	if m.Type == "act" {
		if deadline := time.UnixMilli(m.DeadlineMS); deadline.Before(limit) {
			limit = deadline
		}
	}
	ctx, cancel := context.WithDeadline(parent, limit)
	defer cancel()
	unhook := context.AfterFunc(caller, cancel)
	defer unhook()
	if caller.Err() != nil || ctx.Err() != nil {
		return ErrExpired
	}
	return p.ws.Write(ctx, websocket.MessageText, data)
}

func (p *peer) do(ctx context.Context, c *call) outcome {
	c.ctx = ctx
	c.done = make(chan outcome, 1)
	select {
	case p.calls <- c:
		// Once submitted let the actor settle cancellation. Returning early
		// here could discard the only reference to an uncertain action.
		return <-c.done
	case <-ctx.Done():
		return outcome{err: ctx.Err()}
	case <-p.ctx.Done():
		return outcome{err: ErrOffline}
	case <-p.done:
		return outcome{err: ErrOffline}
	}
}

func (p *peer) keepAlive() {
	// Ping waits for a pong, so it must not block processing of control RPCs.
	t := time.NewTicker(pingInterval)
	defer t.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(p.ctx, pingInterval)
		err := p.ws.Ping(ctx)
		cancel()
		if err != nil {
			p.cancel()
			return
		}
	}
}

func (p *peer) serve(helloID string) {
	incoming := make(chan protocol.Message)
	go func() {
		defer p.cancel()
		seen := map[string]bool{helloID: true}
		for {
			m, err := readMessage(p.ctx, p.ws)
			if err != nil || seen[m.ID] || len(seen) >= 65536 {
				return
			}
			seen[m.ID] = true
			select {
			case incoming <- m:
			case <-p.ctx.Done():
				return
			}
		}
	}()
	defer func() {
		p.cancel()
		p.failPending(ErrOffline)
		p.release()
	}()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		if p.parent != nil && p.retiredLease != "" {
			// One lease per control socket. The slot was already detached at
			// the release barrier; no new caller can post work to this socket.
			_ = p.ws.Close(websocket.StatusNormalClosure, "control ended")
			return
		}
		var abandoned, halt <-chan struct{}
		if p.active != nil && !p.stopping() {
			halt = p.active.lease.dispatch.Done()
		}
		if p.pending != nil {
			abandoned = p.pending.call.ctx.Done()
		}
		select {
		case <-p.ctx.Done():
			return
		case <-halt:
			if !p.stop("USER_STOP") {
				return
			}
		case <-tick.C:
			if !p.tick(time.Now()) {
				return
			}
		case <-abandoned:
			if !p.abandon(p.pending.call.ctx.Err()) {
				return
			}
		case c := <-p.calls:
			if !p.start(c) {
				return
			}
		case m := <-incoming:
			if !p.handle(m) {
				p.failPending(ErrProtocol)
				return
			}
		}
	}
}

// Invalidate the handle before permitting another reservation on this device.
func (p *peer) release() {
	a := p.active
	if a == nil {
		return
	}
	p.active = nil
	a.lease.halt()
	a.forgetFrame()
	a.lease.discardChanges()
	// Even a local ledger rejection before a fence is issued consumes a split control socket.
	if p.parent != nil || a.lease.fence != 0 {
		p.retiredLease, p.retiredFence = a.lease.id, a.lease.fence
	}
	p.g.mu.Lock()
	delete(p.g.runs, a.key)
	p.busy = false
	if p.parent != nil {
		p.detachControlLocked()
	}
	p.g.mu.Unlock()
	close(a.lease.done)
}

func (p *peer) tick(now time.Time) bool {
	if x := p.pending; x != nil && !now.Before(x.deadline) {
		return p.abandon(context.DeadlineExceeded)
	}
	a := p.active
	if a == nil || a.window == "" || p.stopping() {
		return true
	}
	// A one-use observation already issued against this reference has
	// its own bounded watchdog. Do not retire it mid-upload.
	if a.reference != nil && now.Sub(a.reference.at) >= referenceLifetime &&
		(p.pending == nil || p.pending.message.Type != "observe") {
		a.forgetFrame()
	}
	if !now.Before(a.expiry) {
		return p.stop("TIMEOUT")
	}
	if now.Sub(a.lastAck) >= watchdog {
		return false
	}
	if a.renewal == "" && !now.Before(a.renewAt) {
		m := p.bound("lease.renew")
		m.ServerTimeMS = now.UnixMilli()
		a.renewal = m.ID
		a.renewAt = now.Add(renewInterval)
		return p.send(m) == nil
	}
	return true
}

func (p *peer) bound(kind string) protocol.Message {
	l := p.active.lease
	return protocol.Message{Type: kind, ID: protocol.NewID(), Conn: p.conn, Lease: l.id, Fence: l.fence}
}

func (p *peer) stopping() bool { return p.pending != nil && p.pending.message.Type == "stop" }

func (p *peer) complete(r outcome) {
	x := p.pending
	if x.call.visual {
		p.slot.Store(nil)
	}
	p.pending = nil
	x.call.done <- r
}

func (p *peer) failPending(reason error) {
	if p.pending == nil {
		return
	}
	c := p.pending.call
	if c.kind == "act" {
		// Never infer non-execution from a missing acknowledgment.
		p.finishAction("unknown", "", errors.Join(ErrUnknown, reason))
		return
	}
	p.complete(outcome{receipt: c.receipt, err: reason})
}

func (p *peer) finishAction(status, evidence string, reason error) error {
	x := p.pending
	r := x.call.receipt
	err := p.g.store.Finish(p.device.Principal, p.device.ID, r.ActionID, status, evidence)
	if err != nil {
		status, evidence = "unknown", ""
		reason = errors.Join(reason, ErrUnknown, err)
	}
	r.Status, r.Evidence = status, evidence
	if !terminal(status) {
		reason = errors.Join(ErrUnknown, reason)
	}
	p.complete(outcome{receipt: r, err: reason})
	return err
}

func (p *peer) exchange(c *call, m protocol.Message, max time.Duration) bool {
	now := time.Now()
	p.pending = &exchange{call: c, message: m, sent: now, deadline: now.Add(max)}
	if m.Type == "lease.request" {
		if until, ok := c.ctx.Deadline(); ok && until.Before(p.pending.deadline) {
			p.pending.deadline = until
		}
	}
	if err := p.write(c.ctx, m); err != nil {
		p.failPending(err)
		return false
	}
	return true
}

// A pending approval has no data-plane effects. Cancel its modal prompt via
// the authenticated connection, keeping the fence occupied until stopped.
// For an abandoned action retain the conservative unknown/disconnect path.
func (p *peer) abandon(cause error) bool {
	if p.pending.message.Type == "lease.request" {
		reason := "USER_STOP"
		if errors.Is(cause, context.DeadlineExceeded) {
			reason = "TIMEOUT"
		}
		return p.stopBecause(reason, cause)
	}
	p.failPending(cause)
	return false
}

// stop preempts any ongoing observation/action. A stopped message acknowledges
// the control barrier only; an interrupted write stays unresolved.
func (p *peer) stop(reason string) bool {
	return p.stopBecause(reason, deviceError{reason, ErrExpired})
}

func (p *peer) stopBecause(reason string, cause error) bool {
	p.active.lease.stopReason = reason
	p.active.lease.halt()
	p.active.forgetFrame()
	m := p.bound("stop")
	m.Reason = reason
	// The node must not wait for the ledger to settle an interrupted action.
	if p.send(m) != nil {
		return false
	}
	now := time.Now()
	stop := &exchange{call: &call{kind: "stop", ctx: p.ctx}, message: m, sent: now, deadline: now.Add(watchdog)}
	if x := p.pending; x != nil && x.message.Type == "lease.request" {
		// Correlate only with the new stop ID, never a late grant. The
		// waiter stays the same but its cancelled context cannot cancel stop.
		stop.call.done = x.call.done
		stop.approvalErr = cause
	} else {
		p.failPending(cause)
		stop.call.done = make(chan outcome, 1)
	}
	p.pending = stop
	return true
}

func refuse(c *call, err error) bool {
	c.done <- outcome{err: err, receipt: c.receipt}
	return true
}

func (p *peer) start(c *call) bool {
	if err := c.ctx.Err(); err != nil {
		return refuse(c, err)
	}
	if p.ctx.Err() != nil {
		return refuse(c, ErrOffline)
	}
	a := p.active
	if c.lease != nil && (a == nil || c.lease != a.lease) {
		return refuse(c, ErrExpired)
	}
	if c.lease != nil && c.lease.dispatch.Err() != nil {
		return refuse(c, ErrExpired)
	}
	if p.pending != nil {
		return refuse(c, ErrBusy)
	}
	if c.kind == "receipt.get" {
		m := protocol.Message{ID: protocol.NewID(), Type: c.kind, Conn: p.conn, ActionID: c.receipt.ActionID}
		return p.exchange(c, m, watchdog)
	}
	if p.state != "ready" {
		return refuse(c, ErrDenied)
	}
	if c.kind == "lease.request" {
		if a != nil {
			return refuse(c, ErrBusy)
		}
		return p.reserve(c)
	}
	if a == nil || a.window == "" || !time.Now().Before(a.expiry) || time.Since(a.lastAck) >= watchdog {
		return refuse(c, ErrExpired)
	}
	m := p.bound(c.kind)
	m.Window = a.window
	if c.kind == "lease.control" {
		if !p.liveControl || a.paused == c.paused {
			return refuse(c, ErrDenied)
		}
		// Block data-plane calls until the exact ACK and discard old refs.
		// Keep the set of seen observation IDs across both transitions.
		a.observed = protocol.Message{}
		a.validUntil = time.Time{}
		a.lease.discardChanges()
		a.forgetFrame()
		m.Mode = "resume"
		if c.paused {
			m.Mode = "pause"
		}
		return p.exchange(c, m, watchdog)
	}
	if a.paused {
		return refuse(c, ErrDenied)
	}
	switch c.kind {
	case "observe":
		if a.fullDesktop && !c.visual {
			return refuse(c, ErrDenied)
		}
		a.observed = protocol.Message{}
		m.Mode = "semantic"
		if c.visual {
			if !slices.Contains(a.caps, "image") {
				return refuse(c, ErrDenied)
			}
			now := time.Now()
			slot := &frameSlot{request: m.ID, until: now.Add(watchdog)}
			m.Mode, m.UploadTicket = "visual", a.offerFrame(slot, randomSecret(), now)
			slot.digest = sha256.Sum256([]byte(m.UploadTicket))
			p.slot.Store(slot)
		} else {
			a.forgetFrame()
		}
		return p.exchange(c, m, watchdog)
	case "act":
		// Leave time for the ledger commit and delivery. A refusal here is
		// pre-dispatch and the caller can take another observation safely.
		cutoff := a.validUntil
		if a.fullDesktop {
			cutoff = cutoff.Add(-250 * time.Millisecond)
		}
		if c.observation == "" || a.observed.Observation != c.observation || !time.Now().Before(cutoff) {
			return refuse(c, ErrStale)
		}
		// Change events never replace a reference. Any decision based
		// on a superseded visual frame must observe again before writing.
		if a.observed.Frame != nil && a.observed.Frame.Revision < a.lease.ViewRevision() {
			return refuse(c, ErrStale)
		}
		if !a.permits(c.op) {
			return refuse(c, ErrDenied)
		}
		// A switch uses invoke. Never carry a reference to another
		// window, even if both applications have identical bounds.
		if c.op.Kind == "invoke" {
			a.forgetFrame()
		}
		m.Observation, m.Op, m.Seq, m.ActionID = c.observation, &c.op, a.seq+1, protocol.NewID()
		// Leave one second of the three-second wire bound for clock skew.
		deadline := time.Now().Add(2 * time.Second)
		if liveUntil := a.lastAck.Add(watchdog); liveUntil.Before(deadline) {
			deadline = liveUntil
		}
		if deadline.After(a.expiry) {
			deadline = a.expiry
		}
		if deadline.After(a.validUntil) {
			deadline = a.validUntil
		}
		if limit, ok := c.ctx.Deadline(); ok && limit.Before(deadline) {
			deadline = limit
		}
		m.DeadlineMS = deadline.UnixMilli()
		if _, err := protocol.Encode(m); err != nil {
			return refuse(c, err)
		}
		if err := p.g.store.Begin(p.device.Principal, p.device.ID, a.key.run, m.ActionID, m.Fence); err != nil {
			return refuse(c, err)
		}
		c.receipt = ledger.Receipt{Run: a.key.run, Fence: m.Fence, ActionID: m.ActionID}
		if a.lease.windowBatch() && a.seq == 0 {
			// Freeze the batch size from the exact observation consumed by
			// the first action. Replacing a reference cannot restart the batch.
			_, a.batchRemaining, _ = protocol.WindowBatchFor(a.observed.Nodes, a.lease.WindowAction())
		}
		a.observed = protocol.Message{}
		a.seq = m.Seq
		if !time.Now().Before(deadline) || c.ctx.Err() != nil || a.lease.dispatch.Err() != nil {
			err := p.g.store.Finish(p.device.Principal, p.device.ID, m.ActionID, "not_executed", "")
			c.receipt.Status = "not_executed"
			refuse(c, errors.Join(ErrExpired, err))
			return false
		}
		return p.exchange(c, m, watchdog)
	}
	return refuse(c, ErrDenied)
}

func (a *reservation) permits(op protocol.Operation) bool {
	if a.lease.windowBatch() {
		if !a.fullDesktop || a.observed.Frame == nil || a.observed.Frame.Revision == 0 ||
			a.observed.Truncated || !slices.Contains(a.caps, "invoke") {
			return false
		}
		state, remaining, ref := protocol.WindowBatchFor(a.observed.Nodes, a.lease.WindowAction())
		return state == "ready" && (a.seq == 0 || remaining == a.batchRemaining) &&
			op == (protocol.Operation{Kind: "invoke", Ref: ref})
	}
	// Never expose batch-only controls through ordinary invoke or generic
	// input, even if the peer supplies an incomplete or malformed batch.
	if protocol.HasWindowBatchControls(a.observed.Nodes) {
		return false
	}
	if a.fullDesktop {
		if a.observed.Frame == nil || a.observed.Frame.Revision == 0 {
			return false
		}
		if protocol.RestrictedDesktop(a.observed.Nodes) {
			return op.Kind == "invoke" && slices.Contains(a.caps, "invoke") &&
				slices.ContainsFunc(a.observed.Nodes, func(n protocol.Node) bool {
					return n.Ref == op.Ref && protocol.DesktopRecoveryButton(n)
				})
		}
		// Full-screen helpers are observation-bound buttons. A helper
		// never accepts a raw application name, URI, path or command.
		switch op.Kind {
		case "invoke":
			return op.Ref != protocol.KeyboardRef && slices.Contains(a.caps, "invoke") &&
				slices.ContainsFunc(a.observed.Nodes, func(n protocol.Node) bool {
					return n.Ref == op.Ref && n.Role == "Button" && slices.Contains(n.Actions, "invoke")
				})
		case "type", "insert", "press", "hotkey":
			if op.Ref != protocol.KeyboardRef {
				return false
			}
		case "click", "double_click", "right_click", "move", "drag", "wheel":
		default:
			return false
		}
	}
	if op.ExtendedInput() && !SupportsWorkspace(a.lease.p.version) {
		return false
	}
	switch op.Kind {
	case "point", "click", "double_click", "right_click", "move", "drag", "wheel":
		if (op.Kind != "point" && a.lease.changes == nil) || !slices.Contains(a.caps, "point") || !slices.Contains(a.caps, "image") {
			return false
		}
		f := a.observed.Frame
		width, height := f.TargetSize()
		if f == nil || f.FrameID != op.FrameID || op.X < 0 || op.Y < 0 || op.X >= width || op.Y >= height {
			return false
		}
		if op.Kind == "wheel" {
			if !slices.Contains(a.caps, "scroll") {
				return false
			}
			if a.fullDesktop {
				return true
			}
			hits := 0
			for _, node := range a.observed.Nodes {
				b := node.Bounds
				if len(b) == 4 && slices.Contains(node.Actions, "scroll") &&
					op.X >= b[0] && op.X < b[0]+b[2] && op.Y >= b[1] && op.Y < b[1]+b[3] {
					hits++
				}
			}
			return hits == 1
		}
		return op.Kind != "drag" || (op.ToX >= 0 && op.ToY >= 0 && op.ToX < width && op.ToY < height)
	case "check", "uncheck", "select", "focus":
		if a.lease.changes == nil || a.observed.Frame == nil || !SupportsControls(a.lease.p.version) {
			return false
		}
		for _, n := range a.observed.Nodes {
			if n.Ref == op.Ref {
				return validControlNode(n, a.caps, true) && slices.Contains(n.Actions, op.Kind)
			}
		}
	case "type", "insert", "press", "hotkey":
		if !a.fullDesktop && protocol.IsDesktopOnlyKey(op.Kind, op.Key) ||
			!a.lease.ExtendedKeyboard() && protocol.IsExtendedDesktopKey(op.Kind, op.Key) ||
			!a.lease.SystemShortcuts() && protocol.IsSystemKey(op.Kind, op.Key) {
			return false
		}
		if a.lease.changes == nil || a.observed.Frame == nil || !slices.Contains(a.caps, "set_value") {
			return false
		}
		for _, n := range a.observed.Nodes {
			if n.Ref == op.Ref {
				return n.Role == "Edit" && slices.Contains(n.Actions, "set_value")
			}
		}
	case "invoke", "scroll", "set_value":
		if !slices.Contains(a.caps, op.Kind) {
			return false
		}
		for _, n := range a.observed.Nodes {
			if n.Ref == op.Ref {
				return slices.Contains(n.Actions, op.Kind)
			}
		}
	}
	return false
}

func (p *peer) reserve(c *call) bool {
	b := c.binding
	for _, v := range b.Capabilities {
		if !slices.Contains(p.caps, v) {
			return refuse(c, ErrDenied)
		}
	}
	m := protocol.Message{Type: c.kind, ID: protocol.NewID(), Conn: p.conn, Lease: protocol.NewID(), Fence: 1,
		Principal: b.Principal, Agent: b.Agent, Revision: b.Revision, Run: b.Run, Session: b.Session,
		ModelRoute: b.ModelRoute, Mode: "local_confirm", Slot: b.Slot, Capabilities: b.Capabilities, TTLMS: b.TTL.Milliseconds()}
	if b.Realtime {
		m.Mode = "realtime"
		m.Workspace = b.Workspace
		m.DesktopFusion = b.DesktopFusion
		m.DesktopOverview = b.DesktopOverview
		m.FullDesktop = b.FullDesktop
		m.CloseVisible = b.CloseVisible
		m.WindowAction = b.WindowAction
		m.ViewInventory = b.ViewInventory
	} else if b.Applications {
		m.Mode = "applications"
	} else if b.Slot != "" {
		m.Mode = "preapproved"
	}
	if _, err := protocol.Encode(m); err != nil {
		return refuse(c, err)
	}
	k := runKey{b.Principal, b.Run}
	p.g.mu.Lock()
	if p.g.runs[k] != nil || p.g.closed {
		p.g.mu.Unlock()
		return refuse(c, ErrBusy)
	}
	p.g.runs[k] = p
	p.busy = true
	p.g.mu.Unlock()
	l := &Lease{p: p, id: m.Lease, done: make(chan struct{})}
	if b.Realtime {
		l.changes = make(chan int64, 1)
	}
	l.dispatch, l.halt = context.WithCancel(p.ctx)
	p.active = &reservation{fusion: b.DesktopFusion, lease: l, key: k, caps: b.Capabilities, applications: b.Applications, desktopOverview: b.DesktopOverview, fullDesktop: b.FullDesktop, observations: make(map[string]bool)}
	writable := slices.ContainsFunc(b.Capabilities, func(v string) bool { return v == "set_value" || v == "invoke" || v == "scroll" || v == "point" })
	reserve := p.g.store.ReserveRun
	if p.parent != nil && ConnectedDesktop(p.version) {
		reserve = p.g.store.ReserveConnectedRun
	}
	f, err := reserve(b.Principal, b.Device, b.Run, writable)
	if err != nil {
		p.release()
		return refuse(c, err)
	}
	m.Fence, l.fence = f, f
	if c.ctx.Err() != nil {
		p.release()
		return refuse(c, c.ctx.Err())
	}
	return p.exchange(c, m, min(approvalTimeout, time.Duration(m.TTLMS)*time.Millisecond))
}
