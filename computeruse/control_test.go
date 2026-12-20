package computeruse_test

import (
	"context"
	"errors"
	"testing"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
)

func controlAck(q protocol.Message) protocol.Message {
	r := faultReply(q, "lease.controlled")
	r.Mode, r.Window = q.Mode, q.Window
	return r
}

func (n *faultNode) control(l *cu.Lease, mode string) {
	n.t.Helper()
	_, err := faultRPC(n, "lease.control", func() (struct{}, error) {
		return struct{}{}, l.SetPaused(n.ctx, mode == "pause")
	}, func(q protocol.Message) {
		if q.Window != "window" || q.Mode != mode || q.Fence != l.Fence() {
			n.t.Fatal("control was not scoped to the live window")
		}
		// A stale answer with an unrelated request ID must not settle our
		// live control request, even when the lease and window still match.
		wrong := controlAck(q)
		wrong.ReplyTo, wrong.Window = protocol.NewID(), "wrong"
		n.send(wrong)
		n.send(controlAck(q))
	})
	faultCheck(n.t, err)
}

func TestLiveControlConnectionBound(t *testing.T) {
	n := faultSetupVersion(t, "pogo-win/1")
	old := n.acquire()
	devices, err := n.g.Devices(n.b.Principal)
	faultCheck(t, err)
	if old.SupportsControl() || devices[0].LiveControl || !errors.Is(old.SetPaused(n.ctx, true), cu.ErrDenied) {
		t.Fatal("legacy device was sent a control request")
	}
	n.ws.CloseNow()
	n.waitDetached()
	n.connectVersion("pogo-win/2")
	current := n.acquire()
	devices, err = n.g.Devices(n.b.Principal)
	faultCheck(t, err)
	if !current.SupportsControl() || !devices[0].LiveControl || old.SupportsControl() || old.SetPaused(n.ctx, true) == nil {
		t.Fatal("control negotiation was not bound to one connection")
	}
	n.control(current, "pause")
	n.ws.CloseNow()
	n.waitDetached()
	n.connectVersion("pogo-win/21")
	next := n.acquire()
	if next.SupportsControl() || !errors.Is(next.SetPaused(n.ctx, true), cu.ErrDenied) {
		t.Fatal("unsupported handshake retained control support")
	}
}

func TestLiveControlBarrier(t *testing.T) {
	n := faultSetupVersion(t, "pogo-win/2")
	l := n.acquire()
	o, err := faultRPC(n, "observe", func() (cu.Observation, error) {
		return l.Observe(n.ctx)
	}, func(q protocol.Message) {
		if !errors.Is(l.SetPaused(n.ctx, true), cu.ErrBusy) {
			t.Fatal("control bypassed in-flight observation")
		}
		r := faultReply(q, "observed")
		r.Window, r.Observation, r.ValidMS = q.Window, protocol.NewID(), 10000
		r.Nodes = []protocol.Node{{Ref: "button", Role: "Button", Name: "Test", Actions: []string{"invoke"}}}
		n.send(r)
	})
	faultCheck(t, err)
	n.control(l, "pause")
	if err := l.SetPaused(n.ctx, true); !errors.Is(err, cu.ErrDenied) {
		t.Fatal("duplicate pause", err)
	}
	if _, err := l.Observe(n.ctx); !errors.Is(err, cu.ErrDenied) {
		t.Fatal("paused observation", err)
	}
	if _, err := l.ObserveVisual(n.ctx); !errors.Is(err, cu.ErrDenied) {
		t.Fatal("paused visual observation", err)
	}
	op := protocol.Operation{Kind: "invoke", Ref: "button"}
	if _, err := l.Act(n.ctx, o.ID, op); !errors.Is(err, cu.ErrDenied) {
		t.Fatal("paused action", err)
	}
	if _, err := n.g.Acquire(n.ctx, n.b); !errors.Is(err, cu.ErrBusy) {
		t.Fatal("paused lease released device", err)
	}
	n.control(l, "resume")
	if _, err := l.Act(n.ctx, o.ID, op); !errors.Is(err, cu.ErrStale) {
		t.Fatal("pre-pause observation survived resume", err)
	}
	for seq := int64(1); seq <= 2; seq++ {
		if seq > 1 {
			n.control(l, "pause")
			n.control(l, "resume")
		}
		_, err := n.act(l, func(q protocol.Message) {
			if q.Seq != seq || q.Fence != l.Fence() {
				t.Fatal("control reset action sequence or fence")
			}
			n.send(faultReply(q, "accepted"))
			if !errors.Is(l.SetPaused(n.ctx, true), cu.ErrBusy) {
				t.Fatal("control preempted an admitted action")
			}
			r := faultReply(q, "result")
			r.Status, r.Evidence = "verified", "ui_state"
			n.send(r)
		})
		faultCheck(t, err)
	}
}

func TestLiveControlBadAck(t *testing.T) {
	for _, field := range []string{"conn", "lease", "fence", "window", "mode", "type"} {
		t.Run(field, func(t *testing.T) {
			n := faultSetupVersion(t, "pogo-win/2")
			l := n.acquire()
			_, err := faultRPC(n, "lease.control", func() (struct{}, error) {
				return struct{}{}, l.SetPaused(n.ctx, true)
			}, func(q protocol.Message) {
				r := controlAck(q)
				switch field {
				case "conn":
					r.Conn = protocol.NewID()
				case "lease":
					r.Lease = protocol.NewID()
				case "fence":
					r.Fence++
				case "window":
					r.Window = "other"
				case "mode":
					r.Mode = "resume"
				case "type":
					r = faultReply(q, "stopped")
				}
				n.send(r)
			})
			if !errors.Is(err, cu.ErrProtocol) {
				t.Fatal("incorrect control reply accepted", err)
			}
			n.waitDetached()
			if l.StopConfirmed() || l.SetPaused(n.ctx, false) == nil {
				t.Fatal("invalid response kept lease usable")
			}
		})
	}
}

func TestLiveControlRenewAndStop(t *testing.T) {
	t.Parallel()
	n := faultSetupVersion(t, "pogo-win/2")
	l := n.acquire()
	n.control(l, "pause")
	renew := n.read("lease.renew")
	if renew.Fence != l.Fence() {
		t.Fatal("renewal lost fence")
	}
	n.send(faultReply(renew, "lease.renewed"))
	done := make(chan error, 1)
	go func() { done <- l.SetPaused(n.ctx, false) }()
	resume := n.read("lease.control")
	if _, err := l.Observe(n.ctx); !errors.Is(err, cu.ErrBusy) {
		t.Fatal("observation admitted before resume ACK", err)
	}
	_, err := faultRPC(n, "stop", func() (struct{}, error) {
		return struct{}{}, l.Stop(n.ctx)
	}, func(q protocol.Message) {
		n.send(controlAck(resume))
		n.send(faultReply(q, "stopped"))
	})
	faultCheck(t, err)
	if !errors.Is(<-done, cu.ErrExpired) || !l.StopConfirmed() {
		t.Fatal("late resume succeeded after stop")
	}
}

func TestLiveControlTimeout(t *testing.T) {
	t.Parallel()
	n := faultSetupVersion(t, "pogo-win/2")
	n.b.TTL = time.Second
	l := n.acquire()
	n.control(l, "pause")
	stop := n.read("stop")
	if stop.Reason != "TIMEOUT" || stop.Fence != l.Fence() {
		t.Fatal("pause changed the hard expiry")
	}
	n.send(faultReply(stop, "stopped"))
	select {
	case <-l.Done():
	case <-n.ctx.Done():
		t.Fatal("paused lease not stopped")
	}
	if !l.StopConfirmed() || !errors.Is(l.SetPaused(n.ctx, false), cu.ErrExpired) {
		t.Fatal("expired lease could resume")
	}
}

func TestLiveControlCancelled(t *testing.T) {
	n := faultSetupVersion(t, "pogo-win/2")
	l := n.acquire()
	wait, cancel := context.WithCancel(n.ctx)
	defer cancel()
	_, err := faultRPC(n, "lease.control", func() (struct{}, error) {
		return struct{}{}, l.SetPaused(wait, true)
	}, func(protocol.Message) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled control request", err)
	}
	n.waitDetached()
	if l.StopConfirmed() {
		t.Fatal("transport failure marked stopped")
	}
}

func TestLiveControlRemoteStop(t *testing.T) {
	n := faultSetupVersion(t, "pogo-win/2")
	l := n.acquire()
	n.control(l, "pause")
	_, err := faultRPC(n, "lease.control", func() (struct{}, error) {
		return struct{}{}, l.SetPaused(n.ctx, false)
	}, func(q protocol.Message) {
		stop := protocol.Message{Type: "stop", ID: protocol.NewID(), Conn: q.Conn, Lease: q.Lease, Fence: q.Fence, Reason: "USER_TAKEOVER"}
		n.send(stop)
		n.send(controlAck(q))
		ack := n.read("stopped")
		if ack.ReplyTo != stop.ID || ack.Fence != stop.Fence || ack.Lease != stop.Lease {
			t.Fatal("takeover not acknowledged")
		}
	})
	if !errors.Is(err, cu.ErrExpired) {
		t.Fatal("takeover allowed resume", err)
	}
	select {
	case <-l.Done():
	case <-n.ctx.Done():
		t.Fatal("interrupted grant not released")
	}
	if !l.StopConfirmed() || l.RemoteStopReason() != "USER_TAKEOVER" {
		t.Fatal("takeover not recorded")
	}
	next := n.acquire()
	if next.Fence() <= l.Fence() || !errors.Is(l.SetPaused(n.ctx, true), cu.ErrExpired) {
		t.Fatal("old control message could target the next grant")
	}
	n.control(next, "pause")
}
