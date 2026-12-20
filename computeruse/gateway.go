// Package computeruse implements Pogo's v1 device control plane. Only the
// authenticated host calls its scheduling API. HTTP exposes no command API.
package computeruse

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yosukeno/pogo/computeruse/ledger"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"nhooyr.io/websocket"
)

const (
	ConnectPath    = "/node/v1/connect"
	ManagementPath = "/node/v1/management"
	PreviewPath    = "/node/v1/preview"
)

var (
	ErrOffline     = errors.New("computer unavailable")
	ErrBusy        = errors.New("computer or run already in use")
	ErrDenied      = errors.New("computer capability denied")
	ErrExpired     = errors.New("computer lease expired")
	ErrStale       = errors.New("computer observation no longer current")
	ErrUnknown     = errors.New("computer action requires reconciliation")
	ErrProtocol    = errors.New("invalid computer protocol response")
	ErrUnsupported = errors.New("computer client does not support the requested mode")
	// ErrRetryObservation marks only an uncommitted full-desktop read on
	// a still-open grant. It never applies to a write or renewal.
	ErrRetryObservation = errors.New("desktop observation can be refreshed")
	// ErrApprovalStopped marks a request cancelled before Acquire returned
	// a lease, with a stop barrier confirmed by the device. The original
	// cancellation or deadline error is also available via errors.Is.
	ErrApprovalStopped = errors.New("computer approval stopped")
)

// Binding must be derived from the signed-in user's explicit selection, not
// from model arguments. A nonempty Slot requests a local pre-approval.
type Binding struct {
	Workspace                                                          []string // v6, first app must own the foreground when the grant begins
	Principal, Device, Agent, Revision, Session, Run, ModelRoute, Slot string
	Capabilities                                                       []string
	TTL                                                                time.Duration
	Applications                                                       bool   // dedicated v4 application picker, never ordinary UIA access
	Realtime                                                           bool   // v5+ foreground window changes with explicit visual permission
	DesktopFusion                                                      bool   // v8+ local fusion
	DesktopOverview                                                    bool   // separate read-only desktop context, never extra actions
	FullDesktop                                                        bool   // v10, whole virtual screen instead of a single fixed window
	CloseVisible                                                       bool   // v18, explicit host authorization for the visible-window batch only
	WindowAction                                                       string // v19, explicit alternative to CloseVisible, never derived from a node
	ViewInventory                                                      string // v20, optional read scope for visual observations
}

type DeviceStatus struct {
	Device, State    string
	Version, Address string
	Busy             bool
	LiveControl      bool
	Managed          bool `json:"managed"`
	ControlConnected bool `json:"control_connected"`
	Capabilities     []string
}

type runKey struct{ principal, run string }

type Gateway struct {
	store    *ledger.Store
	mu       sync.Mutex
	peers    map[string]*peer // v1/2 combined sockets and v3+ ephemeral control sockets
	managers map[string]*peer // v3+ management sockets only
	runs     map[runKey]*peer
	closed   bool
	ctx      context.Context
	cancel   context.CancelFunc
	workers  sync.WaitGroup
}

// New uses one gateway per ledger. Call Close before closing the store.
func New(store *ledger.Store) *Gateway {
	ctx, cancel := context.WithCancel(context.Background())
	return &Gateway{store: store, peers: make(map[string]*peer), managers: make(map[string]*peer), runs: make(map[runKey]*peer), ctx: ctx, cancel: cancel}
}

// Close waits for in-flight writes to be marked uncertain before returning.
func (g *Gateway) Close() {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		g.workers.Wait()
		return
	}
	g.closed = true
	var idle sync.WaitGroup
	for _, p := range g.managers {
		p.cancelPreviewLocked()
		idle.Go(func() { _ = p.ws.Close(websocket.StatusNormalClosure, "shutdown") })
	}
	for _, p := range g.peers {
		if p.busy || !p.ready {
			p.cancel()
		} else {
			idle.Go(func() { _ = p.ws.Close(websocket.StatusNormalClosure, "shutdown") })
		}
	}
	g.mu.Unlock()
	idle.Wait()
	g.cancel()
	g.workers.Wait()
}

func Fingerprint(cert *x509.Certificate) string {
	digest := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(digest[:])
}

// ServerTLS is for the dedicated device listener only.
func ServerTLS(pair tls.Certificate, clients *x509.CertPool) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{pair}, ClientCAs: clients, ClientAuth: tls.RequireAndVerifyClientCert, NextProtos: []string{"http/1.1"}}
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	isManager := r.URL.Path == ManagementPath
	isPreview := r.URL.Path == PreviewPath
	if (!isManager && !isPreview && r.URL.Path != ConnectPath) || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	wire := deviceSubprotocol(r.Header)
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 ||
		r.URL.RawQuery != "" || r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" ||
		r.Header.Get("X-Forwarded-Client-Cert") != "" || wire == "" {
		http.Error(w, "device authentication required", http.StatusForbidden)
		return
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		http.Error(w, "closing", 503)
		return
	}
	g.workers.Add(1)
	g.mu.Unlock()
	defer g.workers.Done()
	cert := r.TLS.PeerCertificates[0]
	d, err := g.store.Authenticate(Fingerprint(cert))
	if err != nil || !time.Now().Before(cert.NotAfter) {
		http.Error(w, "device unavailable", 403)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wire}})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(protocol.MaxBytes)
	ctx, cancel := context.WithDeadline(g.ctx, cert.NotAfter)
	defer cancel()
	handshake, finish := context.WithTimeout(ctx, 5*time.Second)
	defer finish()
	hello, err := readMessage(handshake, ws)
	if isPreview {
		if err == nil && hello.Type == "preview.hello" {
			finish()
			g.servePreview(ws, d, hello)
		}
		return
	}
	if err != nil || hello.Type != "hello" || hello.Device != d.ID {
		return
	}
	address, _, _ := net.SplitHostPort(r.RemoteAddr)
	if !net.ParseIP(address).IsPrivate() {
		address = ""
	}
	split := hello.ClientVersion == "pogo-win/3" || hello.ClientVersion == "pogo-win-test/3" || SupportsDesktop(hello.ClientVersion)
	if isManager && !split {
		return
	}
	p := &peer{g: g, device: d, conn: protocol.NewID(), login: hello.Login, ws: ws, ctx: ctx, cancel: cancel,
		version: hello.ClientVersion, address: address,
		liveControl: split || hello.ClientVersion == "pogo-win/2" || hello.ClientVersion == "pogo-win-test/2",
		calls:       make(chan *call), done: make(chan struct{}), state: hello.State, caps: hello.Capabilities}
	// Atomically reserve the channel and recheck the certificate against
	// revocation. A split /connect can only consume a live manager's demand.
	if !g.attach(p, isManager, split) {
		return
	}
	defer g.detach(p, isManager)
	welcome := protocol.Message{Type: "welcome", ID: protocol.NewID(), ReplyTo: hello.ID, Conn: p.conn,
		PingMS: pingInterval.Milliseconds(), RenewMS: renewInterval.Milliseconds(), WatchdogMS: watchdog.Milliseconds(), ServerTimeMS: time.Now().UnixMilli()}
	if err := p.send(welcome); err != nil {
		return
	}
	finish()
	g.mu.Lock()
	p.ready = true
	if p.parent != nil {
		// This handoff is also serialized against cancellation, timeout and
		// replacement of the managing connection.
		o := p.parent.opening
		if o == nil || o.child != p || o.ctx.Err() != nil || p.ctx.Err() != nil || p.parent.state != "ready" {
			g.mu.Unlock()
			return
		}
		o.ready <- p
	}
	g.mu.Unlock()
	go p.keepAlive()
	if isManager {
		p.serveManagement(hello.ID)
	} else {
		p.serve(hello.ID)
	}
}

// Revoke disconnects only the caller's own registered device.
func (g *Gateway) Revoke(principal, device string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.store.Revoke(principal, device); err != nil {
		return err
	}
	if p := g.peers[device]; p != nil && p.device.Principal == principal {
		p.cancel()
	}
	if m := g.managers[device]; m != nil && m.device.Principal == principal {
		delete(g.managers, device)
		m.ready = false
		m.cancelOpeningLocked()
		m.invalidateDesktopLocked()
		go func() { _ = m.ws.Close(websocket.StatusPolicyViolation, "revoked"); m.cancel() }()
	}
	return nil
}

func (g *Gateway) Devices(principal string) ([]DeviceStatus, error) {
	all, err := g.store.List(principal)
	if err != nil {
		return nil, err
	}
	out := make([]DeviceStatus, 0, len(all))
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, d := range all {
		x := DeviceStatus{Device: d.ID, State: "offline"}
		control := g.peers[d.ID]
		p := g.managers[d.ID]
		if p == nil && control != nil && control.parent == nil {
			p = control
		}
		if p != nil && p.device == d && p.ready && p.ctx.Err() == nil {
			x.Managed = p != control
			x.ControlConnected = control != nil && control.ready && control.ctx.Err() == nil
			x.State, x.Capabilities = p.state, slices.Clone(p.caps)
			x.Busy = p.busy || x.Managed && (p.opening != nil || control != nil)
			x.LiveControl = p.liveControl
			x.Version, x.Address = p.version, p.address
		}
		out = append(out, x)
	}
	return out, nil
}

func (g *Gateway) lookup(principal, device string) (*peer, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.peers[device]
	if g.closed || p == nil || !p.ready || p.device.Principal != principal || p.ctx.Err() != nil {
		return nil, ErrOffline
	}
	return p, nil
}

// Lease is an opaque, connection-bound handle. An old handle cannot route
// commands to a replacement connection even if the device ID is unchanged.
type Lease struct {
	p             *peer
	id            string
	fence         int64
	caps          []string // immutable after the node grants a subset of the request
	closeVisible  bool     // immutable, published only on an exactly matching grant
	windowAction  string   // likewise for a v19 scoped action
	viewInventory string   // v20, immutable after exact echo
	done          chan struct{}
	changes       chan int64 // one writer (the peer actor), never closed; observe Done for revocation
	revision      atomic.Int64
	// Cancellation immediately prevents new data-plane sends, even while
	// the device actor is waiting for storage. The stop RPC uses p.ctx.
	dispatch         context.Context
	halt             context.CancelFunc
	confirmed        bool   // read only after done is closed
	remoteStopReason string // validated protocol code, published by closing done
	stopReason       string // gateway stop, published by closing done
}

func (l *Lease) Done() <-chan struct{}  { return l.done }
func (l *Lease) Fence() int64           { return l.fence }
func (l *Lease) Capabilities() []string { return slices.Clone(l.caps) }

// SupportsControl reflects this exact connection's handshake, even if the
// device subsequently reconnects with a different client.
func (l *Lease) SupportsControl() bool { return l.p.liveControl }

// SetPaused changes the state of an existing grant. A successful return
// requires a matching device acknowledgement. Neither transition renews
// the grant or retains a writable observation. Stop can preempt either.
func (l *Lease) SetPaused(ctx context.Context, paused bool) error {
	return l.p.do(ctx, &call{kind: "lease.control", lease: l, paused: paused}).err
}

// RemoteStopReason reports the first stop sent by this lease's authenticated
// node. It is empty while the lease is open and for transport failures or
// gateway-only stops. This says nothing about outstanding action receipts.
func (l *Lease) RemoteStopReason() string {
	select {
	case <-l.done:
		return l.remoteStopReason
	default:
		return ""
	}
}

// StopReason also covers gateway-initiated stops (e.g. locked presence
// during model inference) and distinguishes a lost connection from expiry.
func (l *Lease) StopReason() string {
	select {
	case <-l.done:
		if l.remoteStopReason != "" {
			return l.remoteStopReason
		}
		if l.stopReason != "" {
			return l.stopReason
		}
		return ErrOffline.Error()
	default:
		return ""
	}
}

type Observation struct {
	Edges DesktopEdges `json:"-"`
	// ValidUntil is the local monotonic dispatch cutoff, never a peer clock.
	ValidUntil time.Time `json:"-"`
	WireBytes  int       // Encoded HTTP body size, prior to lossless reconstruction.
	ID         string
	Nodes      []protocol.Node
	Truncated  bool
	Frame      *protocol.Frame
	Pixels     []byte
	MIME       string
}

func (g *Gateway) Acquire(ctx context.Context, b Binding) (*Lease, error) {
	b.Capabilities = slices.Clone(b.Capabilities)
	b.Workspace = slices.Clone(b.Workspace)
	if b.ViewInventory != "" && (!b.FullDesktop || b.CloseVisible || b.WindowAction != "" ||
		(b.ViewInventory != "windows" && b.ViewInventory != "folders" && b.ViewInventory != "tabs")) {
		return nil, ErrDenied
	}
	if b.WindowAction != "" && (b.CloseVisible || !protocol.ValidWindowAction(b.WindowAction)) {
		return nil, ErrDenied
	}
	if b.CloseVisible || b.WindowAction != "" {
		if !b.FullDesktop || !slices.Contains(b.Capabilities, "tree") || !slices.Contains(b.Capabilities, "image") || !slices.Contains(b.Capabilities, "invoke") {
			return nil, ErrDenied
		}
		// A general-purpose desktop selection may request keyboard and
		// pointer access. Never carry either onto this dedicated grant.
		b.Capabilities = []string{"tree", "image", "invoke"}
	}
	if b.FullDesktop && (!b.DesktopFusion || b.DesktopOverview || b.Workspace != nil) {
		return nil, ErrDenied
	}
	if b.DesktopFusion && !b.Realtime || b.DesktopOverview && !b.DesktopFusion {
		return nil, ErrDenied
	}
	if b.Workspace != nil && (!b.Realtime || !slices.Contains(b.Capabilities, "invoke") || !protocol.ValidWorkspace(b.Workspace)) {
		return nil, ErrDenied
	}
	if b.Applications && (b.Slot != "" || !slices.Equal(b.Capabilities, []string{"tree", "invoke"})) {
		return nil, ErrDenied
	}
	if b.Realtime && (b.Applications || b.Slot != "" || !slices.Contains(b.Capabilities, "tree") || !slices.Contains(b.Capabilities, "image")) {
		return nil, ErrDenied
	}
	p, err := g.openControl(ctx, b)
	if err != nil {
		return nil, err
	}
	r := p.do(ctx, &call{kind: "lease.request", binding: b})
	if r.lease == nil && p.parent != nil {
		p.finishUnleased()
	}
	return r.lease, r.err
}

func (l *Lease) Observe(ctx context.Context) (Observation, error) {
	r := l.p.do(ctx, &call{kind: "observe", lease: l})
	return r.observation, r.err
}

// Act never retries. An uncertain dispatch returns ErrUnknown and its
// ActionID. Use Reconcile on the same device after a reconnect.
func (l *Lease) Act(ctx context.Context, observation string, op protocol.Operation) (ledger.Receipt, error) {
	r := l.p.do(ctx, &call{kind: "act", lease: l, observation: observation, op: op})
	return r.receipt, r.err
}

// StopConfirmed distinguishes an acknowledged local takeover or stop from
// a disconnected peer. Neither case authorizes a new action on this handle.
func (l *Lease) StopConfirmed() bool {
	select {
	case <-l.done:
		return l.confirmed
	default:
		return false
	}
}

func (l *Lease) Stop(ctx context.Context) error {
	select {
	case <-l.done:
		return ErrExpired
	default:
	}
	l.halt()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-l.done:
		if !l.confirmed {
			return ErrOffline
		}
		return nil
	}
}

func (g *Gateway) Reconcile(ctx context.Context, principal, device, action string) (ledger.Receipt, error) {
	receipt, err := g.store.Lookup(principal, device, action)
	if err != nil {
		return ledger.Receipt{}, err
	}
	if terminal(receipt.Status) {
		return receipt, nil
	}
	p, err := g.openControl(ctx, Binding{Principal: principal, Device: device})
	if err != nil {
		return receipt, err
	}
	r := p.do(ctx, &call{kind: "receipt.get", receipt: receipt})
	if p.parent != nil {
		p.finishUnleased()
	}
	return r.receipt, r.err
}

func terminal(status string) bool { return status == "verified" || status == "not_executed" }
