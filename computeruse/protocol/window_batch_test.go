package protocol

import (
	"bytes"
	"strings"
	"testing"
)

func TestWindowBatchWire(t *testing.T) {
	request := workspaceRequest()
	grant := Message{Type: "lease.granted", ID: "g", Conn: request.Conn, ReplyTo: request.ID,
		Lease: request.Lease, Fence: request.Fence, Window: "w", Capabilities: request.Capabilities, TTLMS: request.TTLMS}
	for _, m := range []Message{request, grant} {
		m.FullDesktop, m.DesktopFusion = true, true
		if wire, err := Encode(m); err != nil || bytes.Contains(wire, []byte("close_visible")) {
			t.Fatal("ordinary grant changed", err)
		}
		m.CloseVisible = true
		testRoundTrip(t, m, `"close_visible":true`)
		wire, err := Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		for _, invalid := range []string{"false", "null", "0", `"true"`, `true,"close_visible":true`} {
			if _, err := Decode([]byte(strings.Replace(string(wire), `"close_visible":true`, `"close_visible":`+invalid, 1))); err != ErrInvalid {
				t.Fatal("bad close_visible", invalid)
			}
		}
		m.FullDesktop = false
		if _, err := Encode(m); err != ErrInvalid {
			t.Fatal("per-window batch accepted")
		}
		m.FullDesktop = true
		for _, caps := range [][]string{{"tree", "image"}, {"tree", "invoke"}, {"tree", "image", "invoke", "set_value"}, {"tree", "image", "invoke", "point"}} {
			m.Capabilities = caps
			if _, err := Encode(m); err != ErrInvalid {
				t.Fatal("unexpected batch capabilities", caps)
			}
		}
		m.Capabilities = []string{"invoke", "tree", "image"}
		testRoundTrip(t, m, `"close_visible":true`)
	}
}

func TestWindowBatchEvidence(t *testing.T) {
	root := Node{Ref: batchRef, Role: "Text", Name: "ready:1"}
	button := Node{Ref: "opaque", Role: "Button", Name: batchButton, Actions: []string{"invoke"}}
	meta := []Node{{Ref: "surface", Role: "Text", Name: "Desktop · Window batch"}, {Ref: "desktop_epoch", Role: "Text", Name: "8"}}
	for _, tc := range []struct {
		name, state string
		want        int
	}{
		{"ready:1", "ready", 1}, {"ready:16", "ready", 16}, {"blocked:0", "blocked", 0}, {"blocked:16", "blocked", 16}, {"done:0", "done", 0},
	} {
		marker := root
		marker.Name = tc.name
		nodes := append(meta, marker)
		wantRef := ""
		if tc.state == "ready" {
			nodes = append(nodes, button)
			wantRef = button.Ref
		}
		if state, n, ref := WindowBatch(nodes); state != tc.state || n != tc.want || ref != wantRef {
			t.Errorf("unexpected status %q %d %q", state, n, ref)
		}
	}
	deny := func(nodes ...Node) {
		t.Helper()
		if s, n, ref := WindowBatch(nodes); s != "" || n != 0 || ref != "" {
			t.Fatalf("malformed batch accepted: %+v", nodes)
		}
	}
	deny(root)
	deny(button)
	deny(root, button, root)
	deny(root, button, button)
	deny(root, button, Node{Ref: "second", Role: "Button", Name: batchButton, Actions: []string{"invoke"}})
	deny(root, button, Node{Ref: "other", Role: "Button", Name: "Other", Actions: []string{"invoke"}})
	deny(root, button, Node{Ref: "desktop_restricted", Role: "Text"})
	for _, bad := range []string{"ready:0", "ready:-1", "ready:01", "ready:17", "ready:+1", "ready: 1", "ready:１", "ready:1:2", "ready:1\n", "done:0", "blocked:1", "other:1"} {
		marker := root
		marker.Name = bad
		deny(marker, button)
	}
	for _, change := range []func(*Node){
		func(n *Node) { n.Parent = "surface" }, func(n *Node) { n.State = "selected" },
		func(n *Node) { n.Bounds = []int{0, 0, 2, 2} }, func(n *Node) { n.Role = "Edit" },
		func(n *Node) { n.Actions = []string{"invoke", "scroll"} }, func(n *Node) { n.Ref = "" },
	} {
		m, b := root, button
		change(&m)
		change(&b)
		deny(m, button)
		deny(root, b)
	}
	for _, reserved := range []string{KeyboardRef, batchRef, "surface", "desktop_epoch", "elevated_foreground", "status_count"} {
		b := button
		b.Ref = reserved
		deny(root, b)
	}
}

func TestWindowActionWire(t *testing.T) {
	request := workspaceRequest()
	grant := Message{Type: "lease.granted", ID: "g", Conn: request.Conn, ReplyTo: request.ID, Lease: request.Lease, Fence: request.Fence,
		Window: "window", TTLMS: request.TTLMS, Capabilities: []string{"invoke", "tree", "image"}}
	for _, m := range []Message{request, grant} {
		m.FullDesktop, m.DesktopFusion = true, true
		if wire, err := Encode(m); err != nil || bytes.Contains(wire, []byte("window_action")) {
			t.Fatal("ordinary lease changed", err)
		}
		for _, action := range []string{"close_folders", "minimize_folders", "minimize_visible"} {
			m.WindowAction = action
			testRoundTrip(t, m, `"window_action":"`+action+`"`)
		}
		raw, err := Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{`""`, `"close_visible"`, `"close_folders "`, `"MINIMIZE_VISIBLE"`, `true`, `null`, `"close_folders","window_action":"close_folders"`} {
			if _, err := Decode(bytes.Replace(raw, []byte(`"minimize_visible"`), []byte(bad), 1)); err != ErrInvalid {
				t.Fatalf("invalid %s window action %s", m.Type, bad)
			}
		}
		for _, change := range []func(*Message){
			func(m *Message) { m.CloseVisible = true },
			func(m *Message) { m.FullDesktop = false },
			func(m *Message) { m.DesktopFusion = false },
			func(m *Message) { m.DesktopOverview = true },
			func(m *Message) { m.Capabilities = []string{"tree", "invoke"} },
			func(m *Message) { m.Capabilities = []string{"tree", "image"} },
			func(m *Message) { m.Capabilities = []string{"tree", "image", "invoke", "point"} },
		} {
			bad := m
			change(&bad)
			if _, err := Encode(bad); err != ErrInvalid {
				t.Fatal("invalid scope accepted", bad.Type)
			}
		}
	}
}

func TestWindowBatchActionNamesAreIsolated(t *testing.T) {
	labels := map[string]string{"": "Close visible window", "close_folders": "Close folder window", "minimize_folders": "Minimize folder window", "minimize_visible": "Minimize visible window"}
	root := Node{Role: "Text", Ref: "window_batch", Name: "ready:16"}
	for lease := range labels {
		for candidate, label := range labels {
			b := Node{Role: "Button", Name: label, Ref: "opaque", Actions: []string{"invoke"}}
			if !HasWindowBatchControls([]Node{b}) {
				t.Fatal("ordinary lease could use orphan button", label)
			}
			nodes := []Node{root, b}
			state, n, ref := WindowBatchFor(nodes, lease)
			if candidate == lease {
				if state != "ready" || n != 16 || ref != b.Ref {
					t.Fatal("lost authorized operation", lease)
				}
			} else if state != "" || n != 0 || ref != "" {
				t.Fatal("admitted another operation", lease, label)
			}
			if state, _, _ := WindowBatch(nodes); (state == "ready") != (candidate == "") {
				t.Fatal("legacy batch accepted different action", label)
			}
		}
		for _, status := range []string{"blocked:16", "done:0"} {
			state, _, ref := WindowBatchFor([]Node{{Ref: "window_batch", Role: "Text", Name: status}}, lease)
			if state == "" || ref != "" {
				t.Fatal("bad terminal status", status)
			}
		}
	}
	for _, action := range []string{"close_visible", "close_folders ", "minimize_all", "folders"} {
		if ValidWindowAction(action) {
			t.Fatal(action)
		}
		if state, _, _ := WindowBatchFor([]Node{{Ref: "window_batch", Role: "Text", Name: "done:0"}}, action); state != "" {
			t.Fatal("accepted unsupported terminal", action)
		}
	}
}
