package protocol

import (
	"bytes"
	"strings"
	"testing"
)

func TestDesktopFusionWireOptIn(t *testing.T) {
	req := workspaceRequest()
	grant := Message{Type: "lease.granted", ID: "ack", Conn: req.Conn, ReplyTo: req.ID, Lease: req.Lease,
		Fence: req.Fence, Capabilities: []string{"tree", "image"}, Window: "window", TTLMS: req.TTLMS}
	for _, m := range []Message{req, grant} {
		basic, err := Encode(m)
		if err != nil || bytes.Contains(basic, []byte("desktop_fusion")) {
			t.Fatal("legacy message changed", err)
		}
		m.DesktopFusion = true
		testRoundTrip(t, m, `"desktop_fusion":true`)
		for _, v := range []string{"false", "null", "1", `"true"`, `true,"desktop_fusion":true`} {
			wire := string(basic[:len(basic)-1]) + `,"desktop_fusion":` + v + "}"
			if _, err := Decode([]byte(wire)); err != ErrInvalid {
				t.Fatalf("accepted malformed fusion on %s: %s", m.Type, v)
			}
		}
		m.Capabilities = []string{"tree"}
		if _, err := Encode(m); err != ErrInvalid {
			t.Fatal("accepted fusion without image", m.Type)
		}
	}
	req.DesktopFusion = true
	req.Mode = "local_confirm"
	if _, err := Encode(req); err != ErrInvalid {
		t.Fatal("accepted non-realtime fusion")
	}
	if _, err := Encode(Message{Type: "control.open", ID: "m", Conn: "c", DesktopFusion: true}); err != ErrInvalid {
		t.Fatal("accepted desktop access on management command")
	}
}

func TestDesktopOverviewNegotiationAndBounds(t *testing.T) {
	req := workspaceRequest()
	grant := Message{Type: "lease.granted", ID: "ack", Conn: req.Conn, ReplyTo: req.ID, Lease: req.Lease,
		Fence: req.Fence, Capabilities: []string{"tree", "image"}, Window: "window", TTLMS: req.TTLMS}
	for _, m := range []Message{req, grant} {
		m.DesktopOverview = true
		if _, err := Encode(m); err != ErrInvalid {
			t.Fatal("overview without local fusion", m.Type)
		}
		m.DesktopFusion = true
		testRoundTrip(t, m, `"desktop_overview":true`)
	}
	f := &Frame{FrameID: "fg", Revision: 1, Width: 1024, Height: 640, TargetWidth: 512, TargetHeight: 480, SHA256: strings.Repeat("0", 64)}
	m := Message{Type: "observed", ID: "id", Conn: "c", Lease: "l", Fence: 1, Window: "w", ReplyTo: "req", Observation: "o", ValidMS: 1000, Nodes: []Node{}, Frame: f}
	testRoundTrip(t, m, `"target_width":512`, `"target_height":480`)
	for _, bad := range [][2]int{{0, 320}, {500, 0}, {1024, 320}, {2048, 320}, {800, 641}, {-1, 300}} {
		f.TargetWidth, f.TargetHeight = bad[0], bad[1]
		if _, err := Encode(m); err != ErrInvalid {
			t.Errorf("accepted out-of-bounds target %v", bad)
		}
	}
	f.TargetWidth, f.TargetHeight, f.Revision = 512, 480, 0
	if _, err := Encode(m); err != ErrInvalid {
		t.Fatal("accepted target on non-realtime frame")
	}
}
