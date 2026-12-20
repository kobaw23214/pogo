package protocol

import (
	"bytes"
	"strings"
	"testing"
)

func TestViewInventoryWire(t *testing.T) {
	request := workspaceRequest()
	grant := Message{Type: "lease.granted", ID: "g", Conn: request.Conn, ReplyTo: request.ID, Lease: request.Lease, Fence: request.Fence, Window: "w", Capabilities: request.Capabilities, TTLMS: request.TTLMS}
	for _, m := range []Message{request, grant} {
		m.FullDesktop, m.DesktopFusion = true, true
		if raw, err := Encode(m); err != nil || bytes.Contains(raw, []byte("view_inventory")) {
			t.Fatal("scope on unrequested message", err)
		}
		for _, scope := range []string{"windows", "folders", "tabs"} {
			m.ViewInventory = scope
			testRoundTrip(t, m, `"view_inventory":"`+scope+`"`)
		}
		raw, err := Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{`""`, `"Tabs"`, `"tabs "`, `"files"`, `true`, `null`, `"tabs","view_inventory":"tabs"`} {
			if _, err := Decode([]byte(strings.Replace(string(raw), `"view_inventory":"tabs"`, `"view_inventory":`+value, 1))); err != ErrInvalid {
				t.Fatal("invalid inventory", value)
			}
		}
		for _, invalid := range []func(*Message){
			func(m *Message) { m.FullDesktop = false },
			func(m *Message) { m.DesktopFusion = false },
			func(m *Message) { m.DesktopOverview = true },
			func(m *Message) { m.CloseVisible = true },
			func(m *Message) { m.WindowAction = "close_folders" },
			func(m *Message) { m.Capabilities = []string{"tree", "point"} },
			func(m *Message) { m.Capabilities = []string{"image"} },
		} {
			wrong := m
			invalid(&wrong)
			if _, err := Encode(wrong); err != ErrInvalid {
				t.Fatal("invalid inventory scope accepted")
			}
		}
	}
}
