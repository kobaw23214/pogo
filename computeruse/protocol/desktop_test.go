package protocol

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestDesktopWire(t *testing.T) {
	m := Message{Type: "desktop.snapshot", ID: "a", Conn: "c", ReplyTo: "q"}
	testRoundTrip(t, m, `"truncated":false`, `"apps":[]`)
	app := DesktopApp{Name: strings.Repeat("中", 64)}
	m.Apps = slices.Repeat([]DesktopApp{app}, 64)
	m.Truncated = true
	testRoundTrip(t, m, `"truncated":true`, `"active":false`)
	m.Apps[40].Active = true
	testRoundTrip(t, m, `"active":true`)
	m.Apps = append(m.Apps, app)
	if _, err := Encode(m); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted more than 64 windows")
	}
	m.Apps = m.Apps[:1]
	for _, name := range []string{"", " ", " x", "x ", "\u3000", "a\nb", "a\u0085", "a\u2028", "a\x7f", strings.Repeat("中", 65), `C:\foo`, "/home", "url:test"} {
		m.Apps[0].Name = name
		if _, err := Encode(m); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted name %q", name)
		}
	}
	for _, body := range []string{
		`"apps":[]`, `"truncated":false`, `"apps":null,"truncated":false`,
		`"apps":[{"name":"a"}],"truncated":false`,
		`"apps":[{"name":"a","active":false,"hwnd":"1"}],"truncated":false`,
		`"apps":[{"name":"a","active":false,"active":true}],"truncated":false`,
	} {
		if _, err := Decode([]byte(`{"type":"desktop.snapshot","id":"a","conn":"c","reply_to":"q",` + body + `}`)); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestApplicationsModeWire(t *testing.T) {
	m := Message{Type: "lease.request", ID: "m", Conn: "c", Lease: "l", Fence: 1, Principal: "p", Agent: "a", Revision: "r", Session: "s", Run: "r", ModelRoute: "m", Mode: "applications", TTLMS: 10000, Capabilities: []string{"tree", "invoke"}}
	testRoundTrip(t, m, `"mode":"applications"`)
	m.Slot = "x"
	if _, err := Encode(m); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted slot")
	}
	m.Slot = ""
	for _, caps := range [][]string{{"tree"}, {"tree", "set_value"}, {"invoke", "tree"}, {"tree", "invoke", "image"}} {
		m.Capabilities = caps
		if _, err := Encode(m); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted capabilities %q", caps)
		}
	}
}

// Measures the gateway's strict JSON validation and binding only. No TLS,
// desktop enumeration, model inference, or control socket is involved.
func BenchmarkDesktopSnapshotDecode(b *testing.B) {
	for _, count := range []int{1, 8, 64} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			m := Message{Type: "desktop.snapshot", ID: NewID(), Conn: NewID(), ReplyTo: NewID(),
				Apps: slices.Repeat([]DesktopApp{{Name: "Notepad"}}, count)}
			m.Apps[0].Active = true
			wire, err := Encode(m)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(wire)))
			for b.Loop() {
				if _, err := Decode(wire); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
