// Package sim implements only the in-memory Computer Use demo form. It has
// no access to desktop applications, screenshots, input devices or files.
package sim

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

// Node represents one simulated device. Reuse the same pointer across Run
// calls to retain its fence, receipts and form. Nothing survives process exit.
type Node struct {
	Device string

	running                sync.Mutex
	login, owner, endpoint string
	cert, key              [32]byte
	fence                  int64
	receipts               map[string]receipt
	conns                  map[string]bool
	form                   form
}

type form struct {
	title           string
	saves, position int64
}

type receipt struct {
	digest [32]byte
	status string
}

// The connection owns all authority. Dropping it also drops its window,
// observations and timers. Only Node survives a reconnect.
type session struct {
	node     *Node
	conn     string
	now      func() time.Time
	watchdog time.Duration
	clock    serverClock
	active   *lease
	stopping *protocol.Message
	seen     map[string]bool
}

type lease struct {
	request                      protocol.Message
	window, observation          string
	hardEnd, liveEnd, validUntil time.Time
	seq                          int64
}

const (
	maxEntries    = 65536 // Refuse new work before losing a deduplication record.
	clientVersion = "pogo-sim/1"
)

var capabilities = []string{"tree", "invoke", "set_value", "scroll"}
var errProtocol = errors.New("invalid Computer Use protocol message")

func (n *Node) bind(endpoint string, cert [32]byte) error {
	if n.login == "" {
		n.login = protocol.NewID()
		n.owner, n.endpoint, n.cert = n.Device, endpoint, cert
		rand.Read(n.key[:])
		n.receipts = make(map[string]receipt)
		n.conns = make(map[string]bool)
		n.form.title = "草稿标题"
	}
	if n.Device != n.owner || n.endpoint != endpoint || n.cert != cert {
		return errors.New("simulated node identity changed")
	}
	return nil
}

func (n *Node) open(helloID string, welcome protocol.Message, sent time.Time, now func() time.Time) (*session, error) {
	watchdog := min(10_000, welcome.WatchdogMS)
	if welcome.Type != "welcome" || welcome.ReplyTo != helloID || welcome.Conn == "" ||
		welcome.RenewMS >= watchdog || n.conns[welcome.Conn] || len(n.conns) >= maxEntries {
		return nil, errProtocol
	}
	n.conns[welcome.Conn] = true
	t := now()
	return &session{
		node: n, conn: welcome.Conn, now: now,
		watchdog: time.Duration(watchdog) * time.Millisecond,
		clock:    serverClock{received: t, serverMS: welcome.ServerTimeMS, rtt: t.Sub(sent)},
		seen:     map[string]bool{welcome.ID: true},
	}, nil
}

// The gateway timestamp was sampled between sending hello and receiving
// welcome. Project that interval using only local monotonic elapsed time.
// Neither a fixed wall-clock offset nor a local wall-clock correction matters.
type serverClock struct {
	received time.Time
	serverMS int64
	rtt      time.Duration
	driftMS  int64
}

func (c serverClock) bounds(now time.Time) (int64, int64) {
	elapsed := now.Sub(c.received)
	// The wire timestamp was rounded down to milliseconds. Round the elapsed
	// upper bound up so that an action can never gain a fractional millisecond.
	return c.serverMS + elapsed.Milliseconds(),
		c.serverMS + (elapsed + c.rtt + time.Millisecond - 1).Milliseconds()
}

func (c *serverClock) checkRenewal(now time.Time, serverMS int64) {
	lo, hi := c.bounds(now)
	// A one-way sample includes unknown transit time. It can make the
	// estimate less certain but cannot move the handshake anchor.
	c.driftMS = max(0, lo-serverMS, serverMS-hi)
}

func (c serverClock) checkDeadline(now time.Time, deadlineMS int64) string {
	// Uncertainty is at least the half-width of the handshake interval.
	if c.rtt < 0 || c.rtt > 2*time.Second || c.driftMS > (time.Second-c.rtt/2).Milliseconds() {
		return "CLOCK_SKEW"
	}
	_, latest := c.bounds(now)
	if deadlineMS <= latest+c.driftMS || deadlineMS > latest+3000 {
		return "EXPIRED"
	}
	return ""
}

func (l *lease) expires() time.Time {
	if l.liveEnd.Before(l.hardEnd) {
		return l.liveEnd
	}
	return l.hardEnd
}

func (l *lease) matches(m protocol.Message) bool {
	return l != nil && l.request.Lease == m.Lease && l.request.Fence == m.Fence
}

// expire runs both on the timer and before processing each message so a
// queued renewal cannot revive a timed-out lease.
func (s *session) expire() *protocol.Message {
	l := s.active
	if l != nil && !s.now().Before(l.expires()) {
		s.active = nil
		s.stopping = &protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: s.conn,
			Lease: l.request.Lease, Fence: l.request.Fence, Reason: "TIMEOUT"}
		return s.stopping
	}
	return nil
}

func reply(m protocol.Message, kind string) protocol.Message {
	return protocol.Message{Type: kind, ID: protocol.NewID(), Conn: m.Conn, ReplyTo: m.ID, Lease: m.Lease, Fence: m.Fence, ActionID: m.ActionID}
}

func reject(m protocol.Message, code string) protocol.Message {
	r := protocol.Message{Type: "error", ID: protocol.NewID(), Conn: m.Conn, ReplyTo: m.ID, Code: code}
	if m.Type == "act" {
		r.Status = "not_executed"
		if code == "CONFLICT" {
			r.Status = "unknown"
		}
	}
	return r
}

func (s *session) grant(m protocol.Message) protocol.Message {
	if m.Fence <= s.node.fence {
		return reject(m, "STALE_LEASE")
	}
	s.node.fence = m.Fence
	if s.active != nil || s.stopping != nil {
		return reject(m, "BUSY")
	}
	if m.Mode != "preapproved" || m.Slot != "demo" {
		return reject(m, "DENIED")
	}
	for _, capability := range m.Capabilities {
		if !slices.Contains(capabilities, capability) {
			return reject(m, "CAPABILITY_CHANGED")
		}
	}
	now := s.now()
	l := &lease{request: m, window: protocol.NewID(), hardEnd: now.Add(time.Duration(m.TTLMS) * time.Millisecond), liveEnd: now.Add(s.watchdog)}
	s.active = l
	r := reply(m, "lease.granted")
	r.Window, r.Capabilities, r.TTLMS = l.window, m.Capabilities, m.TTLMS
	return r
}

func (s *session) observe(m protocol.Message) protocol.Message {
	l := s.active
	if m.Window != l.window {
		return reject(m, "TARGET_CHANGED")
	}
	if m.Mode != "semantic" || m.Expand != nil {
		return reject(m, "DENIED")
	}
	now := s.now()
	validMS := min(10_000, l.hardEnd.Sub(now).Milliseconds())
	if validMS < 1 || !now.Before(l.liveEnd) {
		return reject(m, "EXPIRED")
	}
	l.observation = protocol.NewID()
	l.validUntil = now.Add(time.Duration(validMS) * time.Millisecond)
	r := reply(m, "observed")
	r.Window, r.Observation, r.ValidMS = l.window, l.observation, validMS
	f := &s.node.form
	title := []rune(f.title)
	if len(title) > 160 {
		title = title[:160]
		r.Truncated = true
	}
	r.Nodes = []protocol.Node{
		{Ref: "title", Role: "Edit", Name: string(title), Actions: []string{"set_value"}},
		{Ref: "save", Role: "Button", Name: fmt.Sprintf("保存（%d）", f.saves), Actions: []string{"invoke"}},
		{Ref: "list", Role: "List", Name: fmt.Sprintf("清单（%d）", f.position), Actions: []string{"scroll"}},
	}
	for i, node := range r.Nodes {
		if !slices.Contains(l.request.Capabilities, node.Actions[0]) {
			r.Nodes[i].Actions = []string{}
		}
	}
	return r
}

func (n *Node) digest(m protocol.Message) [32]byte {
	// Protocol decoding normalizes field order. Only the transport ID varies
	// on a retry. The receipt retains neither the message nor its input text.
	m.ID = ""
	mac := hmac.New(sha256.New, n.key[:])
	mac.Write([]byte(protocol.Subprotocol))
	_ = json.NewEncoder(mac).Encode(m)
	return [32]byte(mac.Sum(nil))
}

func outcome(m protocol.Message, status string) protocol.Message {
	kind := "result"
	if m.Type == "receipt.get" {
		kind = "receipt"
	}
	r := reply(m, kind)
	r.Status = status
	if status == "verified" {
		r.Evidence = "ui_state"
	}
	return r
}

func (l *lease) permits(op *protocol.Operation) bool {
	if op == nil || !slices.Contains(l.request.Capabilities, op.Kind) {
		return false
	}
	return op.Ref == "title" && op.Kind == "set_value" ||
		op.Ref == "save" && op.Kind == "invoke" ||
		op.Ref == "list" && op.Kind == "scroll"
}

func (f *form) apply(op *protocol.Operation) {
	switch op.Kind {
	case "set_value":
		f.title = op.Text
	case "invoke":
		f.saves++
	case "scroll":
		delta := int64(op.Steps)
		if op.Direction == "up" {
			delta = -delta
		}
		f.position = max(0, f.position+delta)
	}
}

// act holds no background queue. It records and consumes the request before
// acknowledgement, then rechecks deadlines after that potentially blocking
// write. The only side effect is a synchronous in-memory form update.
func (s *session) act(m protocol.Message, send func(protocol.Message) error) (protocol.Message, error) {
	n, l := s.node, s.active
	digest := n.digest(m)
	if previous, ok := n.receipts[m.ActionID]; ok {
		if previous.digest != digest {
			return reject(m, "CONFLICT"), nil
		}
		return outcome(m, previous.status), nil
	}
	now := s.now()
	switch {
	case len(n.receipts) >= maxEntries:
		return reject(m, "BUSY"), nil
	case m.Seq != l.seq+1:
		return reject(m, "CONFLICT"), nil
	case m.Window != l.window:
		return reject(m, "TARGET_CHANGED"), nil
	case m.Observation != l.observation || !now.Before(l.validUntil):
		return reject(m, "STALE_OBSERVATION"), nil
	case !now.Before(l.expires()):
		return reject(m, "EXPIRED"), nil
	case !l.permits(m.Op):
		return reject(m, "DENIED"), nil
	}
	if reason := s.clock.checkDeadline(now, m.DeadlineMS); reason != "" {
		return reject(m, reason), nil
	}
	l.seq, l.observation = m.Seq, ""
	n.receipts[m.ActionID] = receipt{digest, "not_executed"}
	if err := send(reply(m, "accepted")); err != nil {
		return protocol.Message{}, err
	}
	now = s.now()
	if s.active != l || !now.Before(l.expires()) || !now.Before(l.validUntil) || s.clock.checkDeadline(now, m.DeadlineMS) != "" {
		return outcome(m, "not_executed"), nil
	}
	n.form.apply(m.Op)
	n.receipts[m.ActionID] = receipt{digest, "verified"}
	return outcome(m, "verified"), nil
}

// handle accepts only schema-validated gateway messages on this connection.
func (s *session) handle(m protocol.Message, send func(protocol.Message) error) error {
	if m.Conn != s.conn || s.seen[m.ID] || len(s.seen) >= maxEntries {
		return errProtocol
	}
	s.seen[m.ID] = true
	if stop := s.expire(); stop != nil {
		if err := send(*stop); err != nil {
			return err
		}
	}
	switch m.Type {
	case "lease.request":
		return send(s.grant(m))
	case "receipt.get":
		status := s.node.receipts[m.ActionID].status
		if status == "" {
			status = "unknown"
		}
		return send(outcome(m, status))
	case "stopped":
		stop := s.stopping
		if stop == nil || m.ReplyTo != stop.ID || m.Lease != stop.Lease || m.Fence != stop.Fence {
			return errProtocol
		}
		s.stopping = nil
		return nil
	case "stop", "lease.renew", "observe", "act":
	default:
		return errProtocol
	}
	l := s.active
	if !l.matches(m) {
		if m.Type == "stop" && s.stopping != nil && s.stopping.Lease == m.Lease && s.stopping.Fence == m.Fence {
			return send(reply(m, "stopped"))
		}
		return send(reject(m, "STALE_LEASE"))
	}
	switch m.Type {
	case "stop":
		s.active = nil
		return send(reply(m, "stopped"))
	case "lease.renew":
		now := s.now()
		s.clock.checkRenewal(now, m.ServerTimeMS)
		l.liveEnd = now.Add(s.watchdog)
		return send(reply(m, "lease.renewed"))
	case "observe":
		return send(s.observe(m))
	default:
		response, err := s.act(m, send)
		if err != nil {
			return err
		}
		return send(response)
	}
}
