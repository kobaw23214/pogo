package computeruse_test

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/ledger"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/internal/culabcert"
	"nhooyr.io/websocket"
)

// Drive the node half of a real, mutually authenticated connection in the
// test goroutine. Each RPC checks the next wire request, so an accidental
// replay of act during reconciliation also fails the test.
type faultNode struct {
	t        *testing.T
	ctx      context.Context
	db       *ledger.Store
	g        *cu.Gateway
	b        cu.Binding
	client   *http.Client
	url      string
	ws       *websocket.Conn
	conn     string
	detached chan struct{}
}

func faultCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func faultSetup(t *testing.T) *faultNode {
	t.Helper()
	return faultSetupVersion(t, "test")
}

func faultSetupVersion(t *testing.T, version string) *faultNode {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	db, err := ledger.Open(filepath.Join(t.TempDir(), "ledger.sqlite"))
	faultCheck(t, err)
	t.Cleanup(func() { faultCheck(t, db.Close()) })
	n := &faultNode{t: t, ctx: ctx, db: db, g: cu.New(db), detached: make(chan struct{}, 1),
		b: cu.Binding{Principal: "acct", Device: "pc", Agent: "test", Revision: "v1", Session: "chat", Run: "run_a", ModelRoute: "local", Capabilities: []string{"tree", "invoke"}, TTL: time.Minute}}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.g.ServeHTTP(w, r)
		n.detached <- struct{}{}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(n.g.Close)
	ca, err := culabcert.New(srv.Listener.Addr().(*net.TCPAddr).IP)
	faultCheck(t, err)
	cert, err := ca.Issue(n.b.Device)
	faultCheck(t, err)
	faultCheck(t, db.Register(ledger.Device{ID: n.b.Device, Principal: n.b.Principal, Fingerprint: cu.Fingerprint(cert.Leaf)}))
	srv.TLS = cu.ServerTLS(ca.Server, ca.Pool)
	srv.StartTLS()
	n.client = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: ca.Pool, Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13,
	}}}
	t.Cleanup(n.client.CloseIdleConnections)
	n.url = "wss://" + srv.Listener.Addr().String() + cu.ConnectPath
	n.connectVersion(version)
	return n
}

func (n *faultNode) connect() {
	n.t.Helper()
	n.connectVersion("test")
}

func (n *faultNode) connectVersion(version string) {
	n.t.Helper()
	ws, _, err := websocket.Dial(n.ctx, n.url, &websocket.DialOptions{HTTPClient: n.client, Subprotocols: []string{protocol.Subprotocol}})
	faultCheck(n.t, err)
	n.t.Cleanup(func() { ws.CloseNow() })
	n.ws = ws
	hello := protocol.Message{Type: "hello", ID: protocol.NewID(), Device: n.b.Device, Login: "login", ClientVersion: version, Capabilities: n.b.Capabilities, State: "ready"}
	n.send(hello)
	welcome := n.read("welcome")
	if welcome.ReplyTo != hello.ID || welcome.Conn == n.conn {
		n.t.Fatal("welcome did not establish a new connection")
	}
	n.conn = welcome.Conn
	// The gateway publishes readiness after writing welcome.
	for {
		devices, err := n.g.Devices(n.b.Principal)
		faultCheck(n.t, err)
		if len(devices) == 1 && devices[0].State == "ready" {
			return
		}
		select {
		case <-n.ctx.Done():
			n.t.Fatal("gateway did not publish readiness")
		case <-time.After(time.Millisecond):
		}
	}
}

func (n *faultNode) waitDetached() {
	n.t.Helper()
	select {
	case <-n.detached:
	case <-n.ctx.Done():
		n.t.Fatal("gateway failed to retire the old connection")
	}
}

func (n *faultNode) send(m protocol.Message) {
	n.t.Helper()
	data, err := protocol.Encode(m)
	faultCheck(n.t, err)
	faultCheck(n.t, n.ws.Write(n.ctx, websocket.MessageText, data))
}

func (n *faultNode) read(kind string) protocol.Message {
	n.t.Helper()
	for {
		typ, data, err := n.ws.Read(n.ctx)
		faultCheck(n.t, err)
		m, err := protocol.Decode(data)
		faultCheck(n.t, err)
		if typ != websocket.MessageText || (kind != "welcome" && m.Conn != n.conn) {
			n.t.Fatal("unexpected connection or message format")
		}
		if m.Type == "lease.renew" && kind != m.Type {
			n.send(faultReply(m, "lease.renewed"))
			continue
		}
		if m.Type != kind {
			n.t.Fatalf("expected %s, received %s", kind, m.Type)
		}
		return m
	}
}

func faultReply(q protocol.Message, kind string) protocol.Message {
	return protocol.Message{Type: kind, ID: protocol.NewID(), ReplyTo: q.ID, Conn: q.Conn, Lease: q.Lease, Fence: q.Fence, ActionID: q.ActionID}
}

func faultRPC[T any](n *faultNode, kind string, invoke func() (T, error), respond func(protocol.Message)) (T, error) {
	n.t.Helper()
	done := make(chan struct{})
	var value T
	var err error
	go func() {
		defer close(done)
		value, err = invoke()
	}()
	respond(n.read(kind))
	select {
	case <-done:
		return value, err
	case <-n.ctx.Done():
		n.t.Fatalf("no completion for %s", kind)
	}
	panic("unreachable")
}

func (n *faultNode) acquire() *cu.Lease {
	n.t.Helper()
	l, err := faultRPC(n, "lease.request", func() (*cu.Lease, error) {
		return n.g.Acquire(n.ctx, n.b)
	}, func(q protocol.Message) {
		r := faultReply(q, "lease.granted")
		r.Window, r.Capabilities, r.TTLMS = "window", q.Capabilities, q.TTLMS
		n.send(r)
	})
	faultCheck(n.t, err)
	return l
}

func (n *faultNode) act(l *cu.Lease, respond func(protocol.Message)) (ledger.Receipt, error) {
	n.t.Helper()
	o, err := faultRPC(n, "observe", func() (cu.Observation, error) {
		return l.Observe(n.ctx)
	}, func(q protocol.Message) {
		r := faultReply(q, "observed")
		r.Window, r.Observation, r.ValidMS = q.Window, protocol.NewID(), 10000
		r.Nodes = []protocol.Node{{Ref: "button", Role: "Button", Name: "Test", Actions: []string{"invoke"}}}
		n.send(r)
	})
	faultCheck(n.t, err)
	return faultRPC(n, "act", func() (ledger.Receipt, error) {
		return l.Act(n.ctx, o.ID, protocol.Operation{Kind: "invoke", Ref: "button"})
	}, func(q protocol.Message) {
		r, err := n.db.Lookup(n.b.Principal, n.b.Device, q.ActionID)
		faultCheck(n.t, err)
		if r.Status != "pending" || r.Run != n.b.Run || r.Fence != q.Fence || q.Observation != o.ID {
			n.t.Fatal("act sent without a matching durable pending receipt")
		}
		respond(q)
	})
}

func (n *faultNode) reconcile(id string, wrongID bool) (ledger.Receipt, error) {
	n.t.Helper()
	return faultRPC(n, "receipt.get", func() (ledger.Receipt, error) {
		return n.g.Reconcile(n.ctx, n.b.Principal, n.b.Device, id)
	}, func(q protocol.Message) {
		if q.ActionID != id || q.Lease != "" {
			n.t.Fatal("reconciliation requested a different action or active lease")
		}
		r := faultReply(q, "receipt")
		if wrongID {
			r.ActionID = protocol.NewID()
		}
		r.Status, r.Evidence = "verified", "application_receipt"
		n.send(r)
	})
}

func TestFaultReconcileAfterDisconnect(t *testing.T) {
	for _, fault := range []string{"lost_after_accept", "wrong_result_id", "wrong_receipt_id", "wrong_fence", "result_without_accept"} {
		t.Run(fault, func(t *testing.T) {
			n := faultSetup(t)
			old := n.acquire()
			var action string
			got, err := n.act(old, func(q protocol.Message) {
				action = q.ActionID
				if fault != "result_without_accept" {
					n.send(faultReply(q, "accepted"))
				}
				if fault == "lost_after_accept" || fault == "wrong_receipt_id" {
					n.ws.CloseNow()
					return
				}
				r := faultReply(q, "result")
				r.Status, r.Evidence = "verified", "ui_state"
				switch fault {
				case "wrong_result_id":
					r.ActionID = protocol.NewID()
				case "wrong_fence":
					r.Fence++
				}
				n.send(r)
			})
			if !errors.Is(err, cu.ErrUnknown) || got.ActionID != action || got.Status != "unknown" || got.Evidence != "" {
				t.Fatalf("uncertain action returned %+v, %v", got, err)
			}
			n.waitDetached()
			select {
			case <-old.Done():
			default:
				t.Fatal("old lease survived disconnection")
			}
			n.connect()
			if _, err := old.Observe(n.ctx); err == nil {
				t.Fatal("stale lease reached the replacement connection")
			}
			n.b.Run = "run_b"
			if _, err := n.g.Acquire(n.ctx, n.b); !errors.Is(err, ledger.ErrUnresolved) {
				t.Fatalf("new run bypassed unresolved action: %v", err)
			}
			if fault == "wrong_receipt_id" {
				bad, err := n.reconcile(action, true)
				if err == nil || bad.Status == "verified" {
					t.Fatalf("wrong receipt treated as success: %+v, %v", bad, err)
				}
				n.waitDetached()
				n.connect()
				if _, err := n.g.Acquire(n.ctx, n.b); !errors.Is(err, ledger.ErrUnresolved) {
					t.Fatalf("wrong receipt unblocked writes: %v", err)
				}
			}
			result, err := n.reconcile(action, false)
			faultCheck(t, err)
			want := ledger.Receipt{ActionID: action, Run: "run_a", Fence: old.Fence(), Status: "verified", Evidence: "application_receipt"}
			if result != want {
				t.Fatalf("receipt changed action attribution: %+v", result)
			}
			fresh := n.acquire()
			if fresh.Fence() <= old.Fence() {
				t.Fatal("reused old lease generation")
			}
		})
	}
}

func TestFaultStaleRepliesCannotSettleAction(t *testing.T) {
	n := faultSetup(t)
	l := n.acquire()
	got, err := n.act(l, func(q protocol.Message) {
		n.send(faultReply(q, "accepted"))
		// Valid but unrelated late responses, including repeated correlation
		// IDs and plausible verified outcomes. Only the final frame matches.
		for i := range 1000 {
			r := faultReply(q, "result")
			r.Status, r.Evidence = "verified", "ui_state"
			r.ReplyTo = protocol.NewID()
			if i%2 == 0 {
				r.ReplyTo = "retired_rpc"
			}
			if i%3 == 0 {
				r.Lease = "retired_lease"
			}
			if i%5 == 0 {
				r.Fence++
			}
			if i%7 == 0 {
				r.ActionID = "retired_action"
			}
			n.send(r)
		}
		r := faultReply(q, "result")
		r.Status = "not_executed"
		n.send(r)
	})
	faultCheck(t, err)
	if got.Status != "not_executed" || got.Evidence != "" {
		t.Fatalf("late response replaced matching result: %+v", got)
	}
	saved, err := n.db.Lookup(n.b.Principal, n.b.Device, got.ActionID)
	faultCheck(t, err)
	if saved != got {
		t.Fatalf("wrong persisted result: %+v", saved)
	}
}

// A caller giving up waiting for stop does not retract the stop signal.
func TestFaultStopWithCancelledWaiter(t *testing.T) {
	n := faultSetup(t)
	l := n.acquire()
	receipt, err := n.act(l, func(q protocol.Message) {
		n.send(faultReply(q, "accepted"))
		wait, cancel := context.WithCancel(n.ctx)
		cancel()
		if err := l.Stop(wait); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		stop := n.read("stop")
		if stop.Lease != q.Lease || stop.Fence != q.Fence {
			t.Fatal("stop sent to a different grant")
		}
		// A late result cannot turn stopping into another execution.
		late := faultReply(q, "result")
		late.Status, late.Evidence = "verified", "ui_state"
		n.send(late)
		stopped := faultReply(stop, "stopped")
		stopped.UnresolvedActionID = q.ActionID
		n.send(stopped)
	})
	if !errors.Is(err, cu.ErrUnknown) || receipt.Status != "unknown" {
		t.Fatalf("%+v %v", receipt, err)
	}
	select {
	case <-l.Done():
	case <-n.ctx.Done():
		t.Fatal("no stop barrier")
	}
	if _, err = n.g.Acquire(n.ctx, n.b); !errors.Is(err, ledger.ErrUnresolved) {
		t.Fatal("uncertain action unlocked", err)
	}
	if _, err = n.reconcile(receipt.ActionID, false); err != nil {
		t.Fatal(err)
	}
}

func TestFaultDispatchedCannotBecomeNotExecuted(t *testing.T) {
	n := faultSetup(t)
	l := n.acquire()
	receipt, err := n.act(l, func(q protocol.Message) {
		n.send(faultReply(q, "accepted"))
		r := faultReply(q, "result")
		r.Status = "dispatched"
		n.send(r)
		n.send(faultReply(n.read("stop"), "stopped"))
	})
	if !errors.Is(err, cu.ErrUnknown) || receipt.Status != "dispatched" {
		t.Fatalf("%+v %v", receipt, err)
	}
	select {
	case <-l.Done():
	case <-n.ctx.Done():
		t.Fatal("no stop barrier")
	}
	got, err := faultRPC(n, "receipt.get", func() (ledger.Receipt, error) {
		return n.g.Reconcile(n.ctx, n.b.Principal, n.b.Device, receipt.ActionID)
	}, func(q protocol.Message) {
		r := faultReply(q, "receipt")
		r.Status = "not_executed"
		n.send(r)
	})
	if !errors.Is(err, cu.ErrUnknown) || got != receipt {
		t.Fatalf("dispatch downgraded: %+v %v", got, err)
	}
	if _, err = n.g.Acquire(n.ctx, n.b); !errors.Is(err, ledger.ErrUnresolved) {
		t.Fatal("contradictory receipt unlocked writes", err)
	}
}

func TestFaultDeviceTakeoverAndPresence(t *testing.T) {
	n := faultSetup(t)
	l := n.acquire()
	n.send(protocol.Message{Type: "presence", ID: protocol.NewID(), Conn: n.conn, State: "locked"})
	stop := n.read("stop")
	if stop.Reason != "LOCKED" {
		t.Fatal(stop.Reason)
	}
	n.send(faultReply(stop, "stopped"))
	select {
	case <-l.Done():
	case <-n.ctx.Done():
		t.Fatal("no stop on lock")
	}
	if _, err := n.g.Acquire(n.ctx, n.b); !errors.Is(err, cu.ErrDenied) {
		t.Fatal("new grant while locked", err)
	}
	n.send(protocol.Message{Type: "presence", ID: protocol.NewID(), Conn: n.conn, State: "ready"})
	for {
		list, err := n.g.Devices("acct")
		faultCheck(t, err)
		if list[0].State == "ready" {
			break
		}
		select {
		case <-n.ctx.Done():
			t.Fatal("did not return to ready")
		case <-time.After(time.Millisecond):
		}
	}
	if _, err := l.Observe(n.ctx); err == nil {
		t.Fatal("unlock restored previous authority")
	}
	// A new conversation can reserve a fresh lease. The device can stop it.
	n.b.Run = "second_run"
	var grant protocol.Message
	fresh, err := faultRPC(n, "lease.request", func() (*cu.Lease, error) { return n.g.Acquire(n.ctx, n.b) }, func(q protocol.Message) {
		grant = faultReply(q, "lease.granted")
		grant.Capabilities, grant.Window, grant.TTLMS = q.Capabilities, "w2", q.TTLMS
		n.send(grant)
	})
	faultCheck(t, err)
	n.send(protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: n.conn, Lease: grant.Lease, Fence: grant.Fence, Reason: "USER_TAKEOVER"})
	barrier := n.read("stopped")
	if barrier.Fence != fresh.Fence() {
		t.Fatal("wrong lease on device takeover")
	}
	select {
	case <-fresh.Done():
	case <-n.ctx.Done():
		t.Fatal("lease still open")
	}
	if !fresh.StopConfirmed() || fresh.RemoteStopReason() != "USER_TAKEOVER" {
		t.Fatal("local takeover and stopped exchange not acknowledged")
	}
}

func TestFaultComputerGrantSubset(t *testing.T) {
	for _, tc := range []struct {
		name    string
		granted []string
		accept  bool
	}{
		{"read only", []string{"tree"}, true},
		{"additional action", []string{"tree", "scroll"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := faultSetup(t)
			l, err := faultRPC(n, "lease.request", func() (*cu.Lease, error) {
				return n.g.Acquire(n.ctx, n.b)
			}, func(q protocol.Message) {
				r := faultReply(q, "lease.granted")
				r.Window, r.Capabilities, r.TTLMS = "window", tc.granted, q.TTLMS
				n.send(r)
			})
			if !tc.accept {
				if err == nil || l != nil {
					t.Fatal("unexpected capability accepted")
				}
				return
			}
			faultCheck(t, err)
			received := l.Capabilities()
			if len(received) != 1 || received[0] != "tree" {
				t.Fatal("lease did not reflect user's subset")
			}
			received[0] = "invoke"
			if l.Capabilities()[0] != "tree" {
				t.Fatal("caller changed granted scope")
			}
			_, err = faultRPC(n, "observe", func() (cu.Observation, error) {
				return l.Observe(n.ctx)
			}, func(q protocol.Message) {
				r := faultReply(q, "observed")
				r.Window, r.Observation, r.ValidMS = q.Window, protocol.NewID(), 10000
				r.Nodes = []protocol.Node{{Ref: "button", Role: "Button", Name: "Test", Actions: []string{"invoke"}}}
				n.send(r)
			})
			if err == nil {
				t.Fatal("node expanded its grant in an observation")
			}
		})
	}
}
