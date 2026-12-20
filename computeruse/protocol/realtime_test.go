package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRealtimeOperationShape(t *testing.T) {
	const start = `{"type":"act","id":"a","conn":"c","lease":"l","fence":2,"window":"w","observation":"o","action_id":"action","seq":1,"deadline_ms":100,"op":`
	for _, raw := range []string{
		`{"kind":"drag","frame_id":"f","x":0,"y":0,"to_x":0}`,
		`{"kind":"drag","frame_id":"f","x":0,"y":0,"to_x":0,"to_y":4096}`,
		`{"kind":"click","frame_id":"f","x":0,"y":0,"to_x":1}`,
		`{"kind":"move","frame_id":"f","x":0,"y":0,"ref":"r"}`,
		`{"kind":"right_click","frame_id":"f","x":0}`,
		`{"kind":"double_click","ref":"f","x":1,"y":1}`,
		`{"kind":"type","ref":"r","text":"bad\u009f"}`,
		`{"kind":"type","text":"unbound"}`,
		`{"kind":"insert","ref":"f","text":"a\nb"}`,
		`{"kind":"insert","ref":"f","text":""}`,
		`{"kind":"wheel","frame_id":"f","x":0,"direction":"down","steps":1}`,
		`{"kind":"wheel","ref":"r","direction":"down","steps":1}`,
		`{"kind":"wheel","frame_id":"f","x":0,"y":1,"direction":"right","steps":1}`,
		`{"kind":"wheel","frame_id":"f","x":0,"y":0,"direction":"up","steps":6}`,
		`{"kind":"wheel","frame_id":"f","x":0,"y":0,"direction":"up","steps":0}`,
		`{"kind":"press","ref":"r","key":"enter"}`,
		`{"kind":"press","ref":"r","key":"ctrl+a"}`,
		`{"kind":"hotkey","ref":"r","key":"ctrl+a","text":"extra"}`,
		`{"kind":"hotkey","ref":"r","key":"alt+tab"}`,
		`{"kind":"toggle","ref":"r"}`,
		`{"kind":"check"}`,
		`{"kind":"check","ref":"f","key":"space"}`,
		`{"kind":"uncheck","ref":"f","text":"extra"}`,
		`{"kind":"select","ref":"f","x":0,"y":0}`,
		`{"kind":"focus","ref":"f","frame_id":"f"}`,
		`{"kind":"hotkey","ref":"r","key":"ctrl+v"}`,
	} {
		if _, err := Decode([]byte(start + raw + "}")); err != ErrInvalid {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, op := range []Operation{
		{Kind: "check", Ref: "f"}, {Kind: "uncheck", Ref: "f"}, {Kind: "select", Ref: "f"}, {Kind: "focus", Ref: "f"},
		{Kind: "drag", FrameID: "f"}, {Kind: "click", FrameID: "f"}, {Kind: "double_click", FrameID: "f"}, {Kind: "right_click", FrameID: "f"}, {Kind: "move", FrameID: "f"},
		{Kind: "type", Ref: "r", Text: "样例"}, {Kind: "press", Ref: "r", Key: "home"}, {Kind: "hotkey", Ref: "r", Key: "ctrl+a"},
		{Kind: "insert", Ref: "r", Text: "中文"}, {Kind: "wheel", FrameID: "f", Direction: "down", Steps: 5},
		{Kind: "press", Ref: "r", Key: "delete"}, {Kind: "press", Ref: "r", Key: "backspace"},
		{Kind: "hotkey", Ref: "r", Key: "shift+left"}, {Kind: "hotkey", Ref: "r", Key: "shift+right"},
		{Kind: "hotkey", Ref: "r", Key: "shift+home"}, {Kind: "hotkey", Ref: "r", Key: "shift+end"},
		{Kind: "hotkey", Ref: "r", Key: "ctrl+left"}, {Kind: "hotkey", Ref: "r", Key: "ctrl+right"},
	} {
		data, err := json.Marshal(op)
		if err != nil {
			t.Fatal(err)
		}
		m, err := Decode([]byte(start + string(data) + "}"))
		if err != nil || m.Op == nil || *m.Op != op {
			t.Errorf("lost field on %s", data)
		}
	}
}

func TestRealtimeStrictFramesAndNotifications(t *testing.T) {
	const notice = `{"type":"view.changed","id":"id","conn":"c","lease":"l","fence":1,"window":"w","seq":1}`
	for _, bad := range []string{
		strings.Replace(notice, `"seq":1`, `"seq":0`, 1),
		strings.Replace(notice, `"seq":1`, `"seq":2,"reply_to":"id"`, 1),
		strings.Replace(notice, `"window":"w",`, "", 1),
		strings.Replace(notice, `"seq":1`, `"seq":2,"text":"extra"`, 1),
		strings.Replace(notice, `"seq":1`, `"seq":2,"seq":3`, 1),
	} {
		if _, err := Decode([]byte(bad)); err != ErrInvalid {
			t.Fatal("accepted malformed notification", bad)
		}
	}
	m := Message{Type: "observed", ID: "id", Conn: "c", Lease: "l", Fence: 1, Window: "w", ReplyTo: "req", Observation: "o", ValidMS: 1000,
		Nodes: []Node{{Ref: "target", Role: "Edit", Bounds: []int{0, 0, 4096, 4096}}}, Frame: &Frame{FrameID: "f", Revision: 1, Width: 4096, Height: 4096, SHA256: strings.Repeat("0", 64)}}
	testRoundTrip(t, m, `"bounds":[0,0,4096,4096]`, `"revision":1`)
	for _, b := range [][]int{{1, 2, 3}, {1, 2, 3, 4, 5}, {0, 0, 0, 1}, {0, 0, 1, 0}, {0, 0, 4097, 1}, {0, 4096, 1, 1}, {-1, 0, 2, 2}} {
		m.Nodes[0].Bounds = b
		if _, err := Encode(m); err != ErrInvalid {
			t.Fatal("accepted malformed bounds", b)
		}
	}
}
