package computeruse

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

func TestDesktopFusionVersionAndScope(t *testing.T) {
	for _, version := range []string{"pogo-win/8", "pogo-win-test/8", "pogo-win/9", "pogo-win-test/9", "pogo-win/10", "pogo-win-test/10", "pogo-win/11", "pogo-win-test/11", "pogo-win/12", "pogo-win-test/12", "pogo-win/13", "pogo-win-test/13", "pogo-win/14", "pogo-win-test/14", "pogo-win/15", "pogo-win-test/15", "pogo-win/16", "pogo-win-test/16", "pogo-win/17", "pogo-win-test/17", "pogo-win/18", "pogo-win-test/18", "pogo-win/19", "pogo-win-test/19", "pogo-win/20", "pogo-win-test/20"} {
		if !SupportsDesktopFusion(version) || !SupportsControls(version) {
			t.Errorf("missing fusion support for %q", version)
		}
	}
	for _, version := range []string{"", "pogo-win/6", "pogo-win/7", "pogo-win-test/7", "pogo-win/21", "pogo-win/08", "pogo-win/8.0", "pogo-win-test/8 "} {
		if SupportsDesktopFusion(version) {
			t.Errorf("unexpected fusion support for %q", version)
		}
	}
	for _, version := range []string{"pogo-win/7", "pogo-win/8"} {
		r := newRealtimeLab(t, version)
		b := r.binding
		b.DesktopFusion = true
		want := ErrUnsupported
		if version == "pogo-win/8" {
			b.Realtime = false
			want = ErrDenied
		}
		ctx, cancel := context.WithTimeout(r.ctx, time.Second)
		lease, err := r.Acquire(ctx, b)
		cancel()
		if lease != nil || !errors.Is(err, want) {
			t.Fatalf("bad scope accepted, got %v; want %v", err, want)
		}
		// Unsupported selection may not open a control, arm the next
		// run or poison subsequent ordinary realtime grants.
		checkLab(t, r.acquire(r.binding.Capabilities))
		r.stop()
	}
}

func TestDesktopFusionGrantMustMatch(t *testing.T) {
	for _, tc := range []struct {
		name          string
		request, echo bool
	}{
		{"local opt-in", true, true}, {"silent downgrade", true, false}, {"unsolicited upgrade", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRealtimeLab(t, "pogo-win-test/8")
			b := r.binding
			b.DesktopFusion = tc.request
			b.Capabilities = []string{"tree", "image"}
			done := make(chan error, 1)
			go func() {
				l, err := r.Acquire(r.ctx, b)
				r.lease = l
				done <- err
			}()
			open := r.read(r.manager, "control.open")
			if open.DesktopFusion {
				t.Fatal("management channel received capture scope")
			}
			r.control = r.connect(ConnectPath, open.ID)
			q := r.read(r.control, "lease.request")
			if q.Mode != "realtime" || q.DesktopFusion != tc.request {
				t.Fatal("incorrect request scope")
			}
			grant := rtReply(q, "lease.granted")
			grant.Window, grant.TTLMS, grant.Capabilities, grant.DesktopFusion = "bound", q.TTLMS, q.Capabilities, tc.echo
			r.send(r.control, grant)
			err := <-done
			if tc.echo != tc.request {
				if !errors.Is(err, ErrProtocol) || r.lease != nil {
					t.Fatalf("mismatch must fail closed: %v", err)
				}
				return
			}
			checkLab(t, err)
			if r.lease.Changes() == nil {
				t.Fatal("no realtime stream")
			}
			if _, err := r.lease.Act(r.ctx, "unknown", protocol.Operation{Kind: "invoke", Ref: "edit"}); err == nil {
				t.Fatal("unexpected action authority")
			}
			r.stop()
		})
	}
}

func TestDesktopOverviewGrantsAndGeometry(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		request, echo, target, outside bool
	}{
		{"overview", true, true, true, false},
		{"missing echo", true, false, true, false},
		{"unsolicited echo", false, true, false, false},
		{"missing target dimensions", true, true, false, false},
		{"unexpected target dimensions", false, false, true, false},
		{"overview node", true, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRealtimeLab(t, "pogo-win/8")
			b := r.binding
			b.DesktopFusion = true
			b.DesktopOverview = tc.request
			done := make(chan error, 1)
			go func() { l, err := r.Acquire(r.ctx, b); r.lease = l; done <- err }()
			open := r.read(r.manager, "control.open")
			r.control = r.connect(ConnectPath, open.ID)
			q := r.read(r.control, "lease.request")
			if !q.DesktopFusion || q.DesktopOverview != tc.request {
				t.Fatal("lost overview scope")
			}
			grant := rtReply(q, "lease.granted")
			grant.Window, grant.TTLMS, grant.Capabilities = "window", q.TTLMS, q.Capabilities
			grant.DesktopFusion, grant.DesktopOverview = true, tc.echo
			r.send(r.control, grant)
			err := <-done
			if tc.request != tc.echo {
				if !errors.Is(err, ErrProtocol) || r.lease != nil {
					t.Fatalf("accepted mismatched overview: %v", err)
				}
				return
			}
			checkLab(t, err)
			width, height := 0, 0
			if tc.target {
				width, height = 12, 9
			}
			bounds := []int{1, 1, 3, 2}
			if tc.outside {
				bounds[0] = 10
			}
			o, err := r.observeTarget(1, width, height, bounds)
			if tc.target != tc.request || tc.outside {
				if !errors.Is(err, ErrProtocol) || o.Frame != nil || len(o.Pixels) != 0 {
					t.Fatalf("invalid frame reached host: %v", err)
				}
				return
			}
			checkLab(t, err)
			if o.Frame.Width != 16 || o.Frame.Height != 12 || o.Frame.TargetWidth != width || o.Frame.TargetHeight != height {
				t.Fatal("lost target metadata or changed upload dimensions")
			}
			for _, op := range []protocol.Operation{
				{Kind: "click", X: 12, Y: 0}, {Kind: "click", X: 0, Y: 9},
				{Kind: "drag", X: 0, Y: 1, ToX: 1, ToY: 9}, {Kind: "drag", X: 1, Y: 1, ToX: 12, ToY: 0},
			} {
				op.FrameID = o.Frame.FrameID
				if _, err := r.lease.Act(r.ctx, o.ID, op); !errors.Is(err, ErrDenied) {
					t.Fatal("overview action dispatched", err)
				}
			}
			r.stop()
		})
	}
}
