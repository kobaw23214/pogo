package computeruse

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

func TestWorkspaceVersionNegotiation(t *testing.T) {
	for _, version := range []string{"pogo-win/6", "pogo-win-test/6", "pogo-win/7", "pogo-win-test/7", "pogo-win/8", "pogo-win-test/8", "pogo-win/9", "pogo-win-test/9", "pogo-win/10", "pogo-win-test/10", "pogo-win/11", "pogo-win-test/11", "pogo-win/12", "pogo-win-test/12", "pogo-win/13", "pogo-win-test/13", "pogo-win/14", "pogo-win-test/14", "pogo-win/15", "pogo-win-test/15", "pogo-win/16", "pogo-win-test/16", "pogo-win/17", "pogo-win-test/17", "pogo-win/18", "pogo-win-test/18", "pogo-win/19", "pogo-win-test/19", "pogo-win/20", "pogo-win-test/20"} {
		if !SupportsWorkspace(version) || !SupportsRealtime(version) || !SupportsDesktop(version) {
			t.Fatalf("incomplete workspace support for %s", version)
		}
	}
	for _, version := range []string{"", "pogo-win/4", "pogo-win/5", "pogo-win-test/5", "pogo-win/21",
		"pogo-win/60", "pogo-win/6.0", "pogo-win-test/06", "pogo-win/6 "} {
		if SupportsWorkspace(version) {
			t.Errorf("negotiated workspace for %q", version)
		}
	}

	r := newRealtimeLab(t, "pogo-win/5")
	b := r.binding
	b.Workspace = []string{"Source", "Destination"}
	ctx, cancel := context.WithTimeout(r.ctx, time.Second)
	defer cancel()
	if lease, err := r.Acquire(ctx, b); lease != nil || !errors.Is(err, ErrUnsupported) {
		t.Fatal("silently downgraded workspace on v5", err)
	}
	// The rejection must leave no pending control.open or run reservation.
	checkLab(t, r.acquire(r.binding.Capabilities))
	r.stop()
}

func TestWorkspaceInvalidBindingsRejectedBeforeControl(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win-test/6")
	for _, mutate := range []func(*Binding){
		func(b *Binding) { b.Workspace = []string{} },
		func(b *Binding) { b.Workspace = []string{"One"} },
		func(b *Binding) { b.Workspace = []string{"One", "Two", "ONE"} },
		func(b *Binding) { b.Workspace = []string{"One", "../Two"} },
		func(b *Binding) { b.Realtime = false },
		func(b *Binding) { b.Applications = true },
		func(b *Binding) { b.Slot = "slot" },
		func(b *Binding) { b.Capabilities = []string{"tree", "invoke"} },
		func(b *Binding) { b.Capabilities = []string{"tree", "image", "set_value"} },
	} {
		b := r.binding
		b.Workspace = []string{"Source", "Destination"}
		mutate(&b)
		ctx, cancel := context.WithTimeout(r.ctx, time.Second)
		lease, err := r.Acquire(ctx, b)
		cancel()
		if lease != nil || !errors.Is(err, ErrDenied) {
			t.Fatal("invalid workspace reached control negotiation", err)
		}
	}
	r.binding.Workspace = []string{"Source", "Destination"}
	if err := r.acquire([]string{"tree", "invoke"}); !errors.Is(err, ErrProtocol) {
		t.Fatal("accepted nonvisual workspace grant", err)
	}
}

func TestWorkspaceLeaseScopeAndRelease(t *testing.T) {
	r := newRealtimeLab(t, "pogo-win/6")
	for i, names := range [][]string{{"Source", "Destination", "Viewer 3", "Panel-4"}, nil} {
		b := r.binding
		b.Workspace = names
		if i > 0 {
			b.Run = "single-window"
		}
		done := make(chan error, 1)
		go func() {
			lease, err := r.Acquire(r.ctx, b)
			r.lease = lease
			done <- err
		}()
		open := r.read(r.manager, "control.open")
		if open.Workspace != nil {
			t.Fatal("workspace leaked to the management socket")
		}
		r.control = r.connect(ConnectPath, open.ID)
		q := r.read(r.control, "lease.request")
		if q.Mode != "realtime" || q.Conn == open.Conn || !slices.Equal(q.Workspace, names) || q.Run != b.Run {
			t.Fatalf("unexpected workspace grant scope %q for run %q", q.Workspace, q.Run)
		}
		grant := rtReply(q, "lease.granted")
		grant.Capabilities, grant.Window, grant.TTLMS = []string{"tree", "image", "invoke"}, "window", q.TTLMS
		r.send(r.control, grant)
		checkLab(t, <-done)
		if !slices.Equal(r.lease.Capabilities(), grant.Capabilities) || r.lease.Changes() == nil {
			t.Fatal("did not retain the narrowed realtime grant")
		}
		view, err := r.observe(1, nil)
		checkLab(t, err)
		if _, err := r.lease.Act(r.ctx, view.ID, protocol.Operation{Kind: "type", Ref: "field", Text: "test"}); !errors.Is(err, ErrDenied) {
			t.Fatal("workspace bypassed the per-lease input restriction", err)
		}
		r.stop()
	}
}
