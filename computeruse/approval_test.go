package computeruse_test

import (
	"context"
	"errors"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/ledger"
	"github.com/yosukeno/pogo/computeruse/protocol"
)

func approvalReply(q protocol.Message) protocol.Message {
	r := faultReply(q, "lease.granted")
	r.Window, r.Capabilities, r.TTLMS = "window", q.Capabilities, q.TTLMS
	return r
}

// Exercise the real WSS actor. The shorter hard TTL exercises the same clock
// as the two-minute limit without sleeping for two minutes in the test suite.
func TestFaultApprovalStopBarrier(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason string
		cause  error
	}{
		{"approval expiry", "TIMEOUT", context.DeadlineExceeded},
		{"caller deadline", "TIMEOUT", context.DeadlineExceeded},
		{"caller cancelled", "USER_STOP", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := faultSetup(t)
			wait, cancel := context.WithCancel(n.ctx)
			defer cancel()
			switch tc.name {
			case "approval expiry":
				n.b.TTL = time.Second
			case "caller deadline":
				var end context.CancelFunc
				wait, end = context.WithTimeout(wait, 250*time.Millisecond)
				defer end()
			}

			type result struct {
				lease *cu.Lease
				err   error
			}
			done := make(chan result, 1)
			go func() {
				l, err := n.g.Acquire(wait, n.b)
				done <- result{l, err}
			}()
			request := n.read("lease.request")
			if tc.name == "caller cancelled" {
				cancel()
			}
			stop := n.read("stop")
			if stop.Lease != request.Lease || stop.Fence != request.Fence || stop.Reason != tc.reason {
				t.Fatal("wrong stop target or cause")
			}

			// Even a crossed stop and a stale grant must not complete our own
			// stop. The returned acknowledgment proves both were processed.
			n.send(approvalReply(request))
			crossed := protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: n.conn,
				Lease: request.Lease, Fence: request.Fence, Reason: "USER_TAKEOVER"}
			n.send(crossed)
			if ack := n.read("stopped"); ack.ReplyTo != crossed.ID || ack.Lease != request.Lease || ack.Fence != request.Fence {
				t.Fatal("crossed stop not acknowledged")
			}
			select {
			case <-done:
				t.Fatal("approval settled before the matching stopped")
			default:
			}
			if _, err := n.g.Acquire(n.ctx, n.b); !errors.Is(err, cu.ErrBusy) {
				t.Fatal("new reservation before the stop barrier", err)
			}
			n.send(faultReply(stop, "stopped"))
			select {
			case r := <-done:
				if r.lease != nil || !errors.Is(r.err, cu.ErrApprovalStopped) || !errors.Is(r.err, tc.cause) {
					t.Fatal("approval cause or stop confirmation lost", r.err)
				}
			case <-n.ctx.Done():
				t.Fatal("no approval result")
			}

			// The same connection must accept the successor; no reconnect or
			// renewal of the previous authority is permitted.
			n.b.TTL = time.Minute
			fresh := n.acquire()
			if fresh.Fence() <= request.Fence || fresh.RemoteStopReason() != "" {
				t.Fatal("successor reused approval state")
			}
			n.send(approvalReply(request))
			crossed.ID = protocol.NewID()
			n.send(crossed)
			if ack := n.read("stopped"); ack.ReplyTo != crossed.ID || ack.Lease != request.Lease || ack.Fence != request.Fence {
				t.Fatal("late peer stop was bound to a new lease")
			}
			if fresh.RemoteStopReason() != "" {
				t.Fatal("late stop propagated to successor")
			}
			_, err := faultRPC(n, "observe", func() (cu.Observation, error) {
				return fresh.Observe(n.ctx)
			}, func(q protocol.Message) {
				if q.Lease == request.Lease || q.Fence != fresh.Fence() {
					t.Fatal("stale approval became active")
				}
				r := faultReply(q, "observed")
				r.Window, r.Observation, r.ValidMS = q.Window, protocol.NewID(), 10000
				n.send(r)
			})
			faultCheck(t, err)
		})
	}
}

func TestFaultApprovalInvalidStopped(t *testing.T) {
	for _, variant := range []string{"wrong lease", "wrong fence", "unexpected action", "error", "no acknowledgement"} {
		t.Run(variant, func(t *testing.T) {
			n := faultSetup(t)
			ctx, cancel := context.WithCancel(n.ctx)
			defer cancel()
			lease, err := faultRPC(n, "lease.request", func() (*cu.Lease, error) {
				return n.g.Acquire(ctx, n.b)
			}, func(q protocol.Message) {
				cancel()
				stop := n.read("stop")
				r := faultReply(stop, "stopped")
				switch variant {
				case "wrong lease":
					r.Lease = protocol.NewID()
				case "wrong fence":
					r.Fence++
				case "unexpected action":
					r.UnresolvedActionID = protocol.NewID()
				case "error":
					r = protocol.Message{Type: "error", ID: protocol.NewID(), ReplyTo: stop.ID, Conn: n.conn, Code: "DENIED"}
				case "no acknowledgement":
					n.ws.CloseNow()
					return
				}
				n.send(r)
			})
			if lease != nil || err == nil || errors.Is(err, cu.ErrApprovalStopped) {
				t.Fatal("unconfirmed stop was trusted", err)
			}
			n.waitDetached()
		})
	}
}

func TestFaultRemoteStopBeforeGrant(t *testing.T) {
	n := faultSetup(t)
	lease, err := faultRPC(n, "lease.request", func() (*cu.Lease, error) {
		return n.g.Acquire(n.ctx, n.b)
	}, func(q protocol.Message) {
		stop := protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: n.conn, Lease: q.Lease, Fence: q.Fence, Reason: "LOCKED"}
		n.send(stop)
		if ack := n.read("stopped"); ack.ReplyTo != stop.ID || ack.Fence != q.Fence {
			t.Fatal("local stop not acknowledged")
		}
		n.send(approvalReply(q))
	})
	if lease != nil || !errors.Is(err, cu.ErrApprovalStopped) || !errors.Is(err, cu.ErrExpired) {
		t.Fatal("device stop did not cancel the approval", err)
	}
	_ = n.acquire()
}

// A write can already have taken effect when its caller cancels. The
// non-destructive approval timeout policy must never apply to this path.
func TestFaultCancelledActionKeepsWriteBarrier(t *testing.T) {
	n := faultSetup(t)
	l := n.acquire()
	o, err := faultRPC(n, "observe", func() (cu.Observation, error) {
		return l.Observe(n.ctx)
	}, func(q protocol.Message) {
		r := faultReply(q, "observed")
		r.Window, r.Observation, r.ValidMS = q.Window, protocol.NewID(), 10000
		r.Nodes = []protocol.Node{{Ref: "button", Role: "Button", Name: "Test", Actions: []string{"invoke"}}}
		n.send(r)
	})
	faultCheck(t, err)

	ctx, cancel := context.WithCancel(n.ctx)
	defer cancel()
	receipt, err := faultRPC(n, "act", func() (ledger.Receipt, error) {
		return l.Act(ctx, o.ID, protocol.Operation{Kind: "invoke", Ref: "button"})
	}, func(q protocol.Message) {
		n.send(faultReply(q, "accepted"))
		cancel()
	})
	if !errors.Is(err, cu.ErrUnknown) || errors.Is(err, cu.ErrApprovalStopped) || receipt.Status != "unknown" {
		t.Fatalf("cancelled write %+v: %v", receipt, err)
	}
	n.waitDetached()
	if l.StopConfirmed() || l.RemoteStopReason() != "" {
		t.Fatal("transport loss was reported as a confirmed local takeover")
	}
	n.connect()
	saved, err := n.db.Lookup(n.b.Principal, n.b.Device, receipt.ActionID)
	faultCheck(t, err)
	if saved.Status != "unknown" {
		t.Fatal("uncertain write missing from ledger")
	}
	n.b.Run = "another"
	if _, err := n.g.Acquire(n.ctx, n.b); !errors.Is(err, ledger.ErrUnresolved) {
		t.Fatal("uncertain write was not fenced", err)
	}
}
