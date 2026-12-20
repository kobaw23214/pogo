package sim

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

type message = protocol.Message

type fixture struct {
	t  *testing.T
	s  *session
	at time.Time
}

func simulated(t *testing.T) *fixture {
	t.Helper()
	n := &Node{Device: "win_1"}
	if err := n.bind("lab", [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, at: time.Unix(1797465600, 0)}
	welcome := message{Type: "welcome", ID: "welcome", Conn: "c", ReplyTo: "hello", ServerTimeMS: f.at.UnixMilli(), WatchdogMS: 10000, RenewMS: 3000}
	s, err := n.open("hello", welcome, f.at, func() time.Time { return f.at })
	if err != nil {
		t.Fatal(err)
	}
	f.s = s
	return f
}

func (f *fixture) exchange(m message, want string) message {
	f.t.Helper()
	m.ID, m.Conn = protocol.NewID(), f.s.conn
	var got []string
	var response message
	if _, err := protocol.Encode(m); err != nil {
		f.t.Fatalf("bad fixture %s", m.Type)
	}
	err := f.s.handle(m, func(r message) error {
		if _, err := protocol.Encode(r); err != nil {
			f.t.Fatalf("invalid %s reply", r.Type)
		}
		if r.Conn != m.Conn || r.Type != "stop" && r.ReplyTo != m.ID {
			f.t.Fatal("reply escaped binding")
		}
		kind := r.Type
		if r.Type == "error" {
			kind = r.Code
		}
		got = append(got, kind)
		response = r
		return nil
	})
	if err != nil || strings.Join(got, ",") != want {
		f.t.Fatalf("%s: got %v %v, want %s", m.Type, got, err, want)
	}
	return response
}

func grantRequest(fence int64) message {
	return message{Type: "lease.request", Lease: protocol.NewID(), Fence: fence, Principal: "acct", Agent: "bot", Revision: "rev",
		Session: "session", Run: "run", ModelRoute: "model", Capabilities: capabilities, Mode: "preapproved", Slot: "demo", TTLMS: 60000}
}

func (f *fixture) bound(kind string) message {
	m := f.s.active.request
	return message{Type: kind, Lease: m.Lease, Fence: m.Fence}
}

func (f *fixture) observe() message {
	f.t.Helper()
	m := f.bound("observe")
	m.Window, m.Mode = f.s.active.window, "semantic"
	return f.exchange(m, "observed")
}

func (f *fixture) action(op protocol.Operation) message {
	m := f.bound("act")
	l := f.s.active
	m.Seq, m.Window, m.Observation = l.seq+1, l.window, l.observation
	m.ActionID, m.Op, m.DeadlineMS = protocol.NewID(), &op, f.at.UnixMilli()+3000
	return m
}

func TestGrantAndObservationScope(t *testing.T) {
	f := simulated(t)
	m := grantRequest(1)
	m.Slot = "other"
	f.exchange(m, "DENIED")
	m.Slot = "demo"
	f.exchange(m, "STALE_LEASE")
	m = grantRequest(2)
	m.Capabilities = []string{"tree", "image"}
	f.exchange(m, "CAPABILITY_CHANGED")
	m = grantRequest(3)
	m.Mode, m.Slot = "local_confirm", ""
	f.exchange(m, "DENIED")
	m = grantRequest(4)
	m.Capabilities = []string{"tree"}
	f.exchange(m, "lease.granted")
	f.exchange(grantRequest(5), "BUSY")
	for _, n := range f.observe().Nodes {
		if len(n.Actions) > 0 {
			t.Fatal("read-only grant included a write")
		}
	}
	f.exchange(f.action(protocol.Operation{Kind: "invoke", Ref: "save"}), "DENIED")
	visual := f.bound("observe")
	visual.Mode, visual.Window, visual.UploadTicket = "visual", f.s.active.window, "test"
	f.exchange(visual, "DENIED")
	stop := f.bound("stop")
	stop.Reason = "RUN_END"
	f.exchange(stop, "stopped")
	f.exchange(grantRequest(5), "STALE_LEASE")
	f.exchange(grantRequest(6), "lease.granted")
	f.exchange(stop, "STALE_LEASE")
	if f.s.active == nil {
		t.Fatal("late stop cancelled a new lease")
	}
}

func TestAtMostOnceAndReadback(t *testing.T) {
	f := simulated(t)
	f.exchange(grantRequest(1), "lease.granted")
	f.observe()
	op := protocol.Operation{Kind: "invoke", Ref: "save"}
	write := f.action(op)
	f.observe()
	f.exchange(write, "STALE_OBSERVATION")
	write = f.action(op)
	wrong := write
	wrong.Window = "wrong"
	f.exchange(wrong, "TARGET_CHANGED")
	wrong = write
	wrong.Seq = 3
	f.exchange(wrong, "CONFLICT")
	wrong = write
	wrong.Op = &protocol.Operation{Kind: "invoke", Ref: "title"}
	f.exchange(wrong, "DENIED")
	wrong = write
	wrong.DeadlineMS = f.at.UnixMilli()
	f.exchange(wrong, "EXPIRED")
	result := f.exchange(write, "accepted,result")
	if result.Status != "verified" || result.Evidence != "ui_state" {
		t.Fatal("missing effect evidence")
	}
	f.at = f.at.Add(4 * time.Second)
	f.exchange(write, "result") // duplicate even after deadline
	write.Op = &protocol.Operation{Kind: "scroll", Ref: "list", Direction: "up", Steps: 1}
	f.exchange(write, "CONFLICT")
	stale := f.action(op)
	stale.Observation = write.Observation
	f.exchange(stale, "STALE_OBSERVATION")
	if f.observe().Nodes[1].Name != "保存（1）" {
		t.Fatal("duplicate dispatch")
	}
	text := strings.Repeat("字", 161)
	write = f.action(protocol.Operation{Kind: "set_value", Ref: "title", Text: text})
	f.exchange(write, "accepted,result")
	changed := f.observe()
	if !changed.Truncated || changed.Nodes[0].Name != strings.Repeat("字", 160) {
		t.Fatal("title not bounded by characters")
	}
	f.exchange(f.action(protocol.Operation{Kind: "scroll", Ref: "list", Direction: "down", Steps: 3}), "accepted,result")
	if f.observe().Nodes[2].Name != "清单（3）" {
		t.Fatal("missing scroll effect")
	}
	receipt := f.exchange(message{Type: "receipt.get", ActionID: write.ActionID}, "receipt")
	if receipt.Status != "verified" || receipt.Evidence != "ui_state" || receipt.Nodes != nil || receipt.Op != nil {
		t.Fatal("invalid receipt")
	}
	if f.exchange(message{Type: "receipt.get", ActionID: "missing"}, "receipt").Status != "unknown" {
		t.Fatal("invented receipt")
	}
}

func TestRenewCannotExtendAuthority(t *testing.T) {
	f := simulated(t)
	g := grantRequest(1)
	g.TTLMS = 13000
	f.exchange(g, "lease.granted")
	f.observe()
	old := f.action(protocol.Operation{Kind: "invoke", Ref: "save"})
	f.at = f.at.Add(5 * time.Second)
	renew := f.bound("lease.renew")
	renew.ServerTimeMS = f.at.Add(4 * time.Second).UnixMilli()
	f.exchange(renew, "lease.renewed")
	f.exchange(f.action(*old.Op), "CLOCK_SKEW")
	renew.ServerTimeMS = f.at.UnixMilli()
	f.exchange(renew, "lease.renewed")
	f.at = f.at.Add(5 * time.Second)
	now := f.action(*old.Op)
	f.exchange(now, "STALE_OBSERVATION")
	f.at = f.at.Add(3 * time.Second)
	renew.ServerTimeMS = f.at.UnixMilli()
	f.exchange(renew, "stop,STALE_LEASE")
	if f.s.active != nil || f.s.stopping.Reason != "TIMEOUT" {
		t.Fatal("hard deadline extended")
	}
	f = simulated(t)
	f.exchange(grantRequest(1), "lease.granted")
	f.at = f.at.Add(9 * time.Second)
	f.exchange(message{Type: "receipt.get", ActionID: "missing"}, "receipt")
	f.observe()
	f.at = f.at.Add(time.Second)
	if stop := f.s.expire(); stop == nil || stop.Reason != "TIMEOUT" {
		t.Fatal("activity revived watchdog")
	}
}

func TestAcceptedBeforeEffect(t *testing.T) {
	for _, drop := range []bool{false, true} {
		f := simulated(t)
		f.exchange(grantRequest(1), "lease.granted")
		f.observe()
		write := f.action(protocol.Operation{Kind: "invoke", Ref: "save"})
		write.ID, write.Conn = protocol.NewID(), f.s.conn
		fail := errors.New("simulated loss")
		err := f.s.handle(write, func(r message) error {
			if r.Type == "accepted" {
				if _, ok := f.s.node.receipts[write.ActionID]; !ok || f.s.node.form.saves != 0 {
					t.Fatal("incorrect registration order")
				}
				if drop {
					return fail
				}
				f.at = f.at.Add(4 * time.Second)
			} else if r.Status != "not_executed" {
				t.Fatal("expired after acceptance")
			}
			return nil
		})
		if errors.Is(err, fail) != drop || f.s.node.form.saves != 0 || f.s.node.receipts[write.ActionID].status != "not_executed" {
			t.Fatal("late dispatch")
		}
	}
}

func TestDeadlinesUseGatewayClock(t *testing.T) {
	for _, offset := range []time.Duration{-2500 * time.Millisecond, 2500 * time.Millisecond} {
		t.Run(offset.String(), func(t *testing.T) {
			f := simulated(t)
			const rtt = 80 * time.Millisecond
			serverNow := func() int64 { return f.at.Add(-offset).UnixMilli() }
			welcome := message{Type: "welcome", ID: "welcome-2", Conn: "new", ReplyTo: "hello", RenewMS: 3000, WatchdogMS: 10000,
				ServerTimeMS: serverNow() - 40}
			s, err := f.s.node.open("hello", welcome, f.at.Add(-rtt), func() time.Time { return f.at })
			if err != nil {
				t.Fatal(err)
			}
			f.s = s
			f.exchange(grantRequest(1), "lease.granted")
			f.observe()
			op := protocol.Operation{Kind: "invoke", Ref: "save"}
			m := f.action(op)
			for _, delta := range []int64{-1, 0, 40, 3041} {
				m.DeadlineMS = serverNow() + delta
				f.exchange(m, "EXPIRED")
			}
			m.DeadlineMS = serverNow() + 3000
			f.exchange(m, "accepted,result")

			f.at = f.at.Add(3 * time.Second)
			renew := f.bound("lease.renew")
			renew.ServerTimeMS = serverNow() - 30
			f.exchange(renew, "lease.renewed")
			f.observe()
			m = f.action(op)
			m.DeadlineMS = serverNow() + 3000
			f.exchange(m, "accepted,result")

			// A delayed renewal cannot move the clock back to revive a stale command.
			f.at = f.at.Add(3 * time.Second)
			renew.ServerTimeMS = serverNow() - 400
			f.exchange(renew, "lease.renewed")
			f.observe()
			m = f.action(op)
			m.DeadlineMS = serverNow() - 100
			f.exchange(m, "EXPIRED")
			m.DeadlineMS = serverNow() + 3000
			f.exchange(m, "accepted,result")

			f.at = f.at.Add(3 * time.Second)
			renew.ServerTimeMS = serverNow() + 1200
			f.exchange(renew, "lease.renewed")
			f.observe()
			m = f.action(op)
			m.DeadlineMS = serverNow() + 3000
			f.exchange(m, "CLOCK_SKEW")
			if f.s.node.form.saves != 3 || f.s.clock.serverMS != welcome.ServerTimeMS {
				t.Fatal("renewal changed time anchor or allowed unsafe writes")
			}
		})
	}
}

func TestSlowHandshakeCannotBeRecalibratedByOneWayRenewal(t *testing.T) {
	f := simulated(t)
	welcome := message{Type: "welcome", ID: "welcome-2", Conn: "slow", ReplyTo: "hello", RenewMS: 3000, WatchdogMS: 10000,
		ServerTimeMS: f.at.UnixMilli() - 1200}
	s, err := f.s.node.open("hello", welcome, f.at.Add(-2400*time.Millisecond), func() time.Time { return f.at })
	if err != nil {
		t.Fatal(err)
	}
	f.s = s
	f.exchange(grantRequest(1), "lease.granted")
	f.observe()
	op := protocol.Operation{Kind: "invoke", Ref: "save"}
	f.exchange(f.action(op), "CLOCK_SKEW")
	f.at = f.at.Add(3 * time.Second)
	renew := f.bound("lease.renew")
	renew.ServerTimeMS = f.at.UnixMilli()
	f.exchange(renew, "lease.renewed")
	f.exchange(f.action(op), "CLOCK_SKEW")
	if f.s.node.form.saves != 0 {
		t.Fatal("renewal removed handshake uncertainty")
	}
}
