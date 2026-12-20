package protocol

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func workspaceRequest() Message {
	return Message{
		Type: "lease.request", ID: "m", Conn: "c", Lease: "l", Fence: 1,
		Principal: "owner", Agent: "a", Revision: "r", Session: "s", Run: "run",
		ModelRoute: "model", Mode: "realtime", TTLMS: 10000,
		Capabilities: []string{"tree", "image", "invoke"},
	}
}

func TestWorkspaceNamesAndWireOrder(t *testing.T) {
	m := workspaceRequest()
	ordinary, err := Encode(m)
	if err != nil || bytes.Contains(ordinary, []byte(`"workspace"`)) {
		t.Fatal("single-window request must omit workspace", err)
	}
	for _, names := range [][]string{
		{"Z", "A"},
		{"Viewer-1.1", "App B", "_Panel"},
		{"9", "Window_2", "Window_3", strings.Repeat("x", 64)},
	} {
		if !ValidWorkspace(names) {
			t.Fatalf("rejected valid workspace %q", names)
		}
		m.Workspace = names
		wire, err := Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Decode(wire)
		if err != nil || !slices.Equal(got.Workspace, names) {
			t.Fatalf("lost foreground-first workspace order %q: %q %v", names, got.Workspace, err)
		}
	}

	if ValidWorkspace(nil) {
		t.Fatal("missing list cannot authorize multiple windows")
	}
	invalid := [][]string{{}, {"One"}, {"A", "B", "C", "D", "E"}, {"A", "A"}, {"A", "B", "a"}}
	for _, name := range []string{"", " B", "B ", ".B", "-B", "B\n", "B\tC", "B\x00", "B*", "B:C",
		"测试", "B\u00a0", "B/C", `C:\B`, "B|C", strings.Repeat("x", 65)} {
		invalid = append(invalid, []string{"Source", name})
	}
	for _, names := range invalid {
		if ValidWorkspace(names) {
			t.Errorf("accepted invalid workspace %q", names)
		}
		m.Workspace = names
		if _, err := Encode(m); err != ErrInvalid {
			t.Errorf("encoded invalid workspace %q: %v", names, err)
		}
	}
	for _, raw := range []string{`null`, `[]`, `"a,b"`, `["a",42]`, `["a",null]`, `["a",{"name":"b"}]`,
		`["First","FIRST"]`, `["A","B "]`, `["a","b"],"workspace":["b","c"]`} {
		wire := string(ordinary[:len(ordinary)-1]) + `,"workspace":` + raw + `}`
		if _, err := Decode([]byte(wire)); err != ErrInvalid {
			t.Errorf("decoded malformed workspace %s: %v", raw, err)
		}
	}
}

func TestWorkspaceOnlyForRealtimeLeaseRequests(t *testing.T) {
	for _, mutate := range []func(*Message){
		func(m *Message) { m.Mode = "local_confirm" },
		func(m *Message) { m.Mode, m.Slot = "preapproved", "slot" },
		func(m *Message) { m.Mode, m.Capabilities = "applications", []string{"tree", "invoke"} },
		func(m *Message) { m.Capabilities = []string{"tree", "image", "set_value"} },
		func(m *Message) { m.Capabilities = []string{"tree", "invoke"} },
		func(m *Message) { m.Capabilities = []string{"image", "invoke"} },
		func(m *Message) { *m = Message{Type: "control.open", ID: "m", Conn: "c"} },
		func(m *Message) {
			*m = Message{Type: "lease.granted", ID: "m", Conn: "c", Lease: "l", Fence: 1,
				ReplyTo: "r", Window: "w", Capabilities: m.Capabilities, TTLMS: m.TTLMS}
		},
	} {
		m := workspaceRequest()
		mutate(&m)
		m.Workspace = []string{"Source", "Destination"}
		if _, err := Encode(m); err != ErrInvalid {
			t.Errorf("accepted workspace in %s %s with %q", m.Type, m.Mode, m.Capabilities)
		}
	}
}
