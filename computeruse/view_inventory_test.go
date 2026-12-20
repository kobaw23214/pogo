package computeruse

import (
	"errors"
	"testing"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

func TestViewInventoryNegotiation(t *testing.T) {
	for _, v := range []string{"pogo-win/19", "pogo-win-test/19", "pogo-win/020", "pogo-win/20.0", "pogo-win-test/20 ", "pogo-win/21"} {
		if SupportsViewInventory(v) {
			t.Fatal("unsupported version", v)
		}
	}
	for _, v := range []string{"pogo-win/20", "pogo-win-test/20"} {
		if !SupportsViewInventory(v) || !SupportsWindowActions(v) || !SupportsWindowBatch(v) || !SupportsPreview(v) || !SupportsFullDesktop(v) {
			t.Fatal("lost capability", v)
		}
	}
	r := newRealtimeLab(t, "pogo-win/19")
	b := r.binding
	b.ViewInventory = "folders"
	b.FullDesktop, b.DesktopFusion = true, true
	if _, err := r.Acquire(r.ctx, b); !errors.Is(err, ErrUnsupported) {
		t.Fatal("downgraded inventory", err)
	}
	for _, change := range []func(*Binding){
		func(b *Binding) { b.FullDesktop = false },
		func(b *Binding) { b.DesktopFusion = false },
		func(b *Binding) { b.Realtime = false },
		func(b *Binding) { b.Applications = true },
		func(b *Binding) { b.CloseVisible = true },
		func(b *Binding) { b.WindowAction = "close_folders" },
		func(b *Binding) { b.Capabilities = []string{"tree"} },
		func(b *Binding) { b.Capabilities = []string{"image"} },
		func(b *Binding) { b.ViewInventory = "files" },
	} {
		bad := b
		change(&bad)
		if _, err := r.Acquire(r.ctx, bad); !errors.Is(err, ErrDenied) {
			t.Fatal("unexpected inventory scope", err)
		}
	}
}

func TestViewInventoryExactEcho(t *testing.T) {
	for _, tc := range []struct{ request, reply string }{{"windows", "tabs"}, {"folders", ""}, {"", "folders"}} {
		r := newRealtimeLab(t, "pogo-win/20")
		b := r.binding
		b.FullDesktop, b.DesktopFusion, b.ViewInventory = true, true, tc.request
		done := make(chan error, 1)
		go func() { l, err := r.Acquire(r.ctx, b); r.lease = l; done <- err }()
		open := r.read(r.manager, "control.open")
		r.control = r.connect(ConnectPath, open.ID)
		q := r.read(r.control, "lease.request")
		if q.ViewInventory != tc.request {
			t.Fatal("wrong scope")
		}
		grant := rtReply(q, "lease.granted")
		grant.FullDesktop, grant.DesktopFusion, grant.ViewInventory = true, true, tc.reply
		grant.Capabilities, grant.Window, grant.TTLMS = b.Capabilities, "window", q.TTLMS
		r.send(r.control, grant)
		if err := <-done; !errors.Is(err, ErrProtocol) || r.lease != nil {
			t.Fatal("accepted scope change", err)
		}
	}
}

func TestViewInventoryObservation(t *testing.T) {
	header := protocol.Node{Ref: "inventory", Role: "Text", Name: "folders:complete:1:1"}
	row := protocol.Node{Ref: "inventory_1", Role: "Text", Name: "1:1:0:1:Demo"}
	for _, tc := range []struct {
		scope string
		valid bool
		nodes []protocol.Node
	}{
		{"folders", true, []protocol.Node{header, row}},
		{"windows", true, nil},
		{"tabs", true, []protocol.Node{{Ref: "inventory", Role: "Text", Name: "tabs:partial:1:1"}, {Ref: "inventory_1", Role: "Text", Name: "1:0:0:0:Title"}}},
		{"tabs", false, []protocol.Node{header, row}},
		{"", false, []protocol.Node{header, row}},
		{"folders", false, []protocol.Node{row}},
		{"folders", false, []protocol.Node{header, {Ref: "inventory_1", Role: "Button", Name: "1:1:0:1:Demo", Actions: []string{"invoke"}}}},
	} {
		r := newRealtimeLab(t, "pogo-win/20")
		r.binding.FullDesktop, r.binding.DesktopFusion, r.binding.ViewInventory = true, true, tc.scope
		grant := r.binding.Capabilities
		if tc.scope != "tabs" {
			grant = []string{"tree", "image"}
		}
		checkLab(t, r.acquire(grant))
		if r.lease.ViewInventory() != tc.scope {
			t.Fatal("wrong scope")
		}
		_, err := r.observe(1, nil, tc.nodes...)
		if tc.valid {
			checkLab(t, err)
			r.stop()
		} else if !errors.Is(err, ErrProtocol) {
			t.Fatal("accepted mismatched inventory", err)
		}
	}
	if validInventoryScope([]protocol.Node{header, row}, "folders", false) {
		t.Fatal("inventory without matching frame")
	}
}
