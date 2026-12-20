package computeruse_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/ledger"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/computeruse/sim"
	"github.com/yosukeno/pogo/internal/culabcert"
)

type fleet struct {
	*cu.Gateway
	url   string
	ctx   context.Context
	ca    *culabcert.CA
	certs map[string]*tls.Config
	db    *ledger.Store
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func testFleet(t *testing.T, count int) *fleet {
	t.Helper()
	db, err := ledger.Open(":memory:")
	check(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	g := cu.New(db)
	srv := httptest.NewUnstartedServer(g)
	ca, err := culabcert.New(srv.Listener.Addr().(*net.TCPAddr).IP)
	check(t, err)
	srv.TLS = cu.ServerTLS(ca.Server, ca.Pool)
	srv.StartTLS()
	f := &fleet{g, "wss://" + srv.Listener.Addr().String() + cu.ConnectPath, ctx, ca, make(map[string]*tls.Config), db}
	var nodes sync.WaitGroup
	t.Cleanup(func() {
		g.Close()
		cancel()
		srv.Close()
		nodes.Wait()
		check(t, db.Close())
	})
	for i := range count {
		id := fmt.Sprintf("pc%d", i)
		cert, err := ca.Issue(id)
		check(t, err)
		check(t, db.Register(ledger.Device{ID: id, Principal: "alice", Fingerprint: cu.Fingerprint(cert.Leaf)}))
		cfg := &tls.Config{RootCAs: ca.Pool, Certificates: []tls.Certificate{cert}}
		f.certs[id] = cfg
		nodes.Go(func() {
			n := &sim.Node{Device: id}
			_ = n.Run(ctx, f.url, cfg)
		})
	}
	for {
		active, err := f.Devices("alice")
		check(t, err)
		ready := 0
		for _, d := range active {
			if d.State == "ready" {
				ready++
			}
		}
		if ready == count {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("missing simulator")
		case <-time.After(time.Millisecond):
		}
	}
	return f
}

func binding(i int) cu.Binding {
	return cu.Binding{Principal: "alice", Device: fmt.Sprintf("pc%d", i), Agent: "agent", Revision: "v1",
		Session: protocol.NewID(), Run: protocol.NewID(), ModelRoute: "local", Slot: "demo", TTL: time.Minute,
		Capabilities: []string{"tree", "invoke", "set_value", "scroll"}}
}

func TestGatewayAuthenticationAndRevocation(t *testing.T) {
	f := testFleet(t, 2)
	rogue, err := f.ca.Issue("pc0")
	check(t, err)
	other, err := culabcert.New(net.ParseIP("127.0.0.1"))
	check(t, err)
	for _, trial := range []struct {
		id  string
		cfg *tls.Config
	}{
		{"pc1", f.certs["pc0"]}, // valid certificate, wrong ID
		{"pc0", f.certs["pc0"]}, // no duplicate live connection
		{"pc0", &tls.Config{RootCAs: f.ca.Pool, Certificates: []tls.Certificate{rogue}}},
		{"pc0", &tls.Config{RootCAs: other.Pool, Certificates: f.certs["pc0"].Certificates}},
	} {
		n := &sim.Node{Device: trial.id}
		if err = n.Run(f.ctx, f.url, trial.cfg); err == nil || f.ctx.Err() != nil {
			t.Fatal("unexpected authentication outcome", err)
		}
	}
	if ds, err := f.Devices("bob"); err != nil || len(ds) != 0 {
		t.Fatal("foreign device visible")
	}
	b := binding(0)
	b.Principal = "bob"
	if _, err = f.Acquire(f.ctx, b); !errors.Is(err, cu.ErrOffline) {
		t.Fatal("foreign device routed", err)
	}
	if err = f.Revoke("bob", "pc0"); err == nil {
		t.Fatal("foreign revocation")
	}
	l, err := f.Acquire(f.ctx, binding(0))
	check(t, err)
	check(t, f.Revoke("alice", "pc0"))
	select {
	case <-l.Done():
	case <-f.ctx.Done():
		t.Fatal("revocation did not interrupt live lease")
	}
	if _, err = l.Observe(f.ctx); err == nil {
		t.Fatal("revoked lease still usable")
	}
	if err = (&sim.Node{Device: "pc0"}).Run(f.ctx, f.url, f.certs["pc0"]); err == nil {
		t.Fatal("revoked certificate reconnected")
	}
	ds, err := f.Devices("alice")
	check(t, err)
	if len(ds) != 1 || ds[0].Device != "pc1" {
		t.Fatal("revocation crossed devices")
	}
}

func TestReservationAndObservationIsolation(t *testing.T) {
	f := testFleet(t, 2)
	a := binding(0)
	first, err := f.Acquire(f.ctx, a)
	check(t, err)
	same := a
	same.Device = "pc1"
	if _, err = f.Acquire(f.ctx, same); !errors.Is(err, cu.ErrBusy) {
		t.Fatal(err)
	}
	if _, err = f.Acquire(f.ctx, binding(0)); !errors.Is(err, cu.ErrBusy) {
		t.Fatal(err)
	}
	second, err := f.Acquire(f.ctx, binding(1))
	check(t, err)
	o, err := first.Observe(f.ctx)
	check(t, err)
	other, err := second.Observe(f.ctx)
	check(t, err)
	op := protocol.Operation{Kind: "set_value", Text: "范围测试", Ref: "title"}
	if _, err = first.Act(f.ctx, other.ID, op); !errors.Is(err, cu.ErrStale) {
		t.Fatal(err)
	}
	o.Nodes[0].Actions[0] = "invoke"
	if _, err = first.Act(f.ctx, o.ID, protocol.Operation{Kind: "invoke", Ref: "title"}); !errors.Is(err, cu.ErrDenied) {
		t.Fatal("caller modified permissions")
	}
	receipt, err := first.Act(f.ctx, o.ID, op)
	check(t, err)
	if receipt.Status != "verified" || receipt.Run != a.Run {
		t.Fatal(receipt)
	}
	if _, err = first.Act(f.ctx, o.ID, op); !errors.Is(err, cu.ErrStale) {
		t.Fatal("reused observation", err)
	}
	if _, err = f.Reconcile(f.ctx, "alice", "pc1", receipt.ActionID); err == nil {
		t.Fatal("cross-device receipt")
	}
	if _, err = f.Reconcile(f.ctx, "bob", "pc0", receipt.ActionID); err == nil {
		t.Fatal("cross-account receipt")
	}
	got, err := f.Reconcile(f.ctx, "alice", "pc0", receipt.ActionID)
	check(t, err)
	if got != receipt {
		t.Fatal("receipt changed")
	}
	o, err = second.Observe(f.ctx)
	check(t, err)
	if o.Nodes[0].Name == op.Text {
		t.Fatal("input crossed devices")
	}
	check(t, first.Stop(f.ctx))
	check(t, second.Stop(f.ctx))
	if _, err = f.Acquire(f.ctx, same); !errors.Is(err, ledger.ErrRunBound) {
		t.Fatal("run migrated", err)
	}
	later, err := f.Acquire(f.ctx, a)
	check(t, err)
	if later.Fence() <= first.Fence() {
		t.Fatal("reused fence")
	}
	if err = first.Stop(f.ctx); !errors.Is(err, cu.ErrExpired) {
		t.Fatal("old lease could stop its successor", err)
	}
	check(t, later.Stop(f.ctx))
}

func TestConcurrentLimitAndIndependentFailures(t *testing.T) {
	f := testFleet(t, 6)
	var live, peak, executed atomic.Int32
	barrier := make(chan struct{})
	var reached sync.Once
	work := func(ctx context.Context, l *cu.Lease) error {
		n := live.Add(1)
		defer live.Add(-1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		if n == 2 {
			reached.Do(func() { close(barrier) })
		}
		select {
		case <-barrier:
		case <-ctx.Done():
			return ctx.Err()
		}
		executed.Add(1)
		_, err := l.Observe(ctx)
		return err
	}
	var jobs []cu.Job
	for i := range 7 {
		jobs = append(jobs, cu.Job{Binding: binding(i), Execute: work})
	}
	jobs[2].Binding.Slot = "not_approved"
	jobs = append(jobs, cu.Job{Binding: binding(1), Execute: work})
	got := f.Schedule(f.ctx, 2, jobs)
	for i, err := range got {
		want := map[int]error{2: cu.ErrDenied, 6: cu.ErrOffline, 7: cu.ErrBusy}[i]
		if !errors.Is(err, want) {
			t.Fatalf("device %d: got %v, expected %v", i, err, want)
		}
	}
	if peak.Load() != 2 || executed.Load() != 5 {
		t.Fatalf("peak=%d executed=%d", peak.Load(), executed.Load())
	}
	ds, err := f.Devices("alice")
	check(t, err)
	for _, d := range ds {
		if d.Busy {
			t.Fatal("stuck", d.Device)
		}
	}
}

func TestCancelStopsBeforeSlowTaskReturns(t *testing.T) {
	f := testFleet(t, 1)
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	results := f.Schedule(ctx, 1, []cu.Job{{Binding: binding(0), Execute: func(_ context.Context, l *cu.Lease) error {
		cancel()
		select {
		case <-l.Done():
			return nil
		case <-f.ctx.Done():
			return errors.New("not stopped")
		}
	}}})
	if !errors.Is(results[0], context.Canceled) || f.ctx.Err() != nil {
		t.Fatal(results)
	}
	newLease, err := f.Acquire(f.ctx, binding(0))
	check(t, err)
	check(t, newLease.Stop(f.ctx))
}

func TestReadOnlyAndHardExpiry(t *testing.T) {
	f := testFleet(t, 1)
	b := binding(0)
	b.Capabilities = []string{"tree"}
	b.TTL = time.Second
	l, err := f.Acquire(f.ctx, b)
	check(t, err)
	o, err := l.Observe(f.ctx)
	check(t, err)
	if _, err = l.Act(f.ctx, o.ID, protocol.Operation{Kind: "invoke", Ref: "save"}); !errors.Is(err, cu.ErrDenied) {
		t.Fatal(err)
	}
	select {
	case <-l.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("hard lease outlived timeout")
	}
	if _, err = l.Observe(f.ctx); err == nil {
		t.Fatal("expired lease")
	}
	next, err := f.Acquire(f.ctx, binding(0))
	check(t, err)
	check(t, next.Stop(f.ctx))
}
