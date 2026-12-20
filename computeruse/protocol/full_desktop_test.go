package protocol

import (
	"slices"
	"strings"
	"testing"
)

func TestFullDesktopRequiresDedicatedVisualGrant(t *testing.T) {
	req := workspaceRequest()
	grant := Message{Type: "lease.granted", ID: "grant", Conn: req.Conn, ReplyTo: req.ID, Lease: req.Lease,
		Fence: req.Fence, Window: "virtual", Capabilities: []string{"tree", "image"}, TTLMS: req.TTLMS}
	for _, m := range []Message{req, grant} {
		m.FullDesktop = true
		if _, err := Encode(m); err != ErrInvalid {
			t.Fatal("desktop without fusion", m.Type)
		}
		m.DesktopFusion = true
		testRoundTrip(t, m, `"full_desktop":true`, `"desktop_fusion":true`)
		raw, err := Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"false", "null", "1", `"true"`, `true,"full_desktop":true`} {
			if _, err := Decode([]byte(strings.Replace(string(raw), `"full_desktop":true`, `"full_desktop":`+bad, 1))); err != ErrInvalid {
				t.Fatalf("accepted %s %s", m.Type, bad)
			}
		}
		m.DesktopOverview = true
		if _, err := Encode(m); err != ErrInvalid {
			t.Fatal("simultaneous composite and whole desktop")
		}
		m.DesktopOverview = false
		m.Workspace = []string{"X", "Y"}
		if _, err := Encode(m); err != ErrInvalid {
			t.Fatal("simultaneous workspace and whole desktop")
		}
		m.Workspace = nil
		m.Capabilities = []string{"tree"}
		if _, err := Encode(m); err != ErrInvalid {
			t.Fatal("accepted desktop without image grant")
		}
	}
	req.FullDesktop, req.DesktopFusion, req.Mode = true, true, "local_confirm"
	if _, err := Encode(req); err != ErrInvalid {
		t.Fatal("desktop on ordinary grant")
	}
}

func TestFullDesktopKeyboardContract(t *testing.T) {
	m := Message{Type: "act", ID: "q", Conn: "c", Lease: "l", Fence: 1, Window: "w", Observation: "o", ActionID: "x", Seq: 1, DeadlineMS: 3}
	for _, kind := range []string{"press", "hotkey"} {
		window := AllowedKeys(kind, false)
		if !slices.Equal(window, KeysForSession(kind, false, true)) || !slices.Equal(AllowedKeys(kind, true), KeysForSession(kind, true, false)) {
			t.Fatal("expanded keyboard outside v11 full desktop")
		}
		for _, key := range KeysForGrant(kind, true, true, true) {
			if IsExtendedDesktopKey(kind, key) == slices.Contains(AllowedKeys(kind, true), key) {
				t.Fatal("wrong negotiated key scope", kind, key)
			}
			m.Op = &Operation{Kind: kind, Key: key, Ref: KeyboardRef}
			testRoundTrip(t, m, `"ref":"keyboard"`)
			other := "hotkey"
			if kind == other {
				other = "press"
			}
			m.Op.Kind = other
			if _, err := Encode(m); err != ErrInvalid {
				t.Errorf("accepted mismatched %s %q", other, key)
			}
			m.Op.Kind = kind
			m.Op.Ref = "field"
			_, err := Encode(m)
			if (err == ErrInvalid) != IsDesktopOnlyKey(kind, key) || IsDesktopOnlyKey(kind, key) == slices.Contains(window, key) {
				t.Errorf("bad keyboard scope for %s %q: %v", kind, key, err)
			}
		}
		for _, key := range []string{"win+r", "ctrl+v", "ctrl+alt+delete", "f13", "ctrl+shift+i", "x", ""} {
			m.Op = &Operation{Kind: kind, Key: key, Ref: KeyboardRef}
			if _, err := Encode(m); err != ErrInvalid {
				t.Errorf("accepted %s %s", kind, key)
			}
		}
	}
}
