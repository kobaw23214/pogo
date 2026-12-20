package protocol

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestSchemaSync(t *testing.T) {
	want, err := os.ReadFile("../../docs/design/computer-use-v1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, schemaJSON) {
		t.Fatal("copy docs/design/computer-use-v1.schema.json into computeruse/protocol and retest")
	}
}

func TestDocumentedExamples(t *testing.T) {
	b, err := os.ReadFile("../../docs/design/computer-use-v1.examples.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Valid, Invalid []json.RawMessage
	}
	if err := json.Unmarshal(b, &cases); err != nil || len(cases.Invalid) == 0 {
		t.Fatal("missing or malformed protocol examples", err)
	}
	seen := map[string]bool{}
	for i, raw := range cases.Valid {
		m, err := Decode(raw)
		if err != nil {
			t.Fatalf("valid[%d] decode: %v", i, err)
		}
		seen[m.Type] = true
		out, err := Encode(m)
		if err != nil {
			t.Fatalf("valid[%d] encode: %v", i, err)
		}
		var before, after map[string]any
		if json.Unmarshal(raw, &before) != nil || json.Unmarshal(out, &after) != nil || !reflect.DeepEqual(before, after) {
			t.Fatalf("valid[%d] lost fields in round trip", i)
		}
	}
	for typ := range validators() {
		if !seen[typ] {
			t.Errorf("no example for %s", typ)
		}
	}
	for i, raw := range cases.Invalid {
		if _, err := Decode(raw); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid[%d] accepted", i)
		}
	}
}

func TestZeroFields(t *testing.T) {
	observation := Message{
		Type: "observed", ID: "m", Conn: "c", ReplyTo: "r", Lease: "l", Fence: 1,
		Window: "w", Observation: "o", ValidMS: 1000,
	}
	testRoundTrip(t, observation, `"truncated":false`, `"nodes":[]`)
	observation.Nodes = []Node{{Ref: "r", Role: "Text"}}
	testRoundTrip(t, observation, `"name":""`, `"actions":[]`)
	act := Message{
		Type: "act", ID: "m", Conn: "c", Lease: "l", Fence: 1, Seq: 1, ActionID: "a", DeadlineMS: 42,
		Window: "w", Observation: "o", Op: &Operation{Kind: "point", FrameID: "f"},
	}
	testRoundTrip(t, act, `"x":0`, `"y":0`)
}

func TestLeaseControlWire(t *testing.T) {
	for _, kind := range []string{"lease.control", "lease.controlled"} {
		for _, mode := range []string{"pause", "resume"} {
			msg := Message{Type: kind, ID: "m", Conn: "c", Lease: "l", Fence: 7, Window: "w", Mode: mode}
			if kind == "lease.controlled" {
				msg.ReplyTo = "request"
			}
			raw, err := Encode(msg)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			for key := range fields {
				variant := make(map[string]any, len(fields))
				for k, v := range fields {
					if k != key {
						variant[k] = v
					}
				}
				wire, err := json.Marshal(variant)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := Decode(wire); !errors.Is(err, ErrInvalid) {
					t.Fatalf("%s %s accepted without %s", kind, mode, key)
				}
			}
			for _, extra := range []string{"op", "observation", "capabilities", "seq", "text", "server_time_ms"} {
				wire := append(bytes.Clone(raw[:len(raw)-1]), []byte(`,"`+extra+`":null}`)...)
				if _, err := Decode(wire); !errors.Is(err, ErrInvalid) {
					t.Fatalf("%s accepted %s", kind, extra)
				}
			}
			msg.Mode = "stop"
			if _, err := Encode(msg); !errors.Is(err, ErrInvalid) {
				t.Fatalf("%s exposed stop through control", kind)
			}
		}
	}
}

func testRoundTrip(t *testing.T, m Message, fields ...string) {
	t.Helper()
	wire, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fields {
		if !bytes.Contains(wire, []byte(f)) {
			t.Fatalf("%s lost %q", m.Type, f)
		}
	}
	if _, err := Decode(wire); err != nil {
		t.Fatal(err)
	}
}

func TestNewID(t *testing.T) {
	a, b := NewID(), NewID()
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil || len(raw) < 16 || strings.ContainsAny(a, "+/=") || a == b {
		t.Fatal("expected independent URL-safe 128-bit IDs")
	}
}

func TestStrictWire(t *testing.T) {
	const ok = `{"type":"presence","id":"m","conn":"c","state":"ready"}`
	const act = `{"type":"act","id":"A","conn":"c","lease":"l","fence":1,"seq":1,"deadline_ms":1,"window":"w","observation":"o","action_id":"a","op":`
	const op = `{"kind":"invoke","ref":"r"}`
	withOp := func(s string) string { return act + s + "}" }
	replace := func(from, to string) string { return strings.Replace(ok, from, to, 1) }
	atLimit := ok + strings.Repeat(" ", MaxBytes-len(ok))
	if _, err := Decode([]byte(atLimit)); err != nil {
		t.Fatal(err)
	}
	for label, raw := range map[string]string{
		"empty":                "",
		"two objects":          ok + " " + ok,
		"non-object":           "[" + ok + "]",
		"allow null":           "null",
		"trailing garbage":     ok + "#",
		"excess depth":         strings.Repeat("[", 10000) + ok + strings.Repeat("]", 10000),
		"oversized message":    atLimit + " ",
		"wrong case":           replace(`"state"`, `"State"`),
		"case-conflicting key": replace(`"id"`, `"ID":"x","id"`),
		"wrong variant":        replace(`"id"`, `"lease":"l","id"`),
		"unknown null":         replace(`"id"`, `"x":null,"id"`),
		"duplicate":            replace(`"id"`, `"id":"m","id"`),
		"escaped duplicate":    replace(`"id"`, `"\u0069d":"m","id"`),
		"nested duplicate":     withOp(`{"kind":"invoke","ref":"r","r\u0065f":"r"}`),
		"nested wrong case":    withOp(`{"kind":"invoke","Ref":"r"}`),
		"wrong op field":       withOp(`{"kind":"invoke","x":0,"ref":"r"}`),
		"null pointer":         withOp("null"),
		"control in text":      withOp(`{"kind":"set_value","ref":"r","text":"secret\u007f"}`),
		"unpaired surrogate":   withOp(`{"kind":"set_value","ref":"r","text":"\udc80"}`),
		"raw invalid utf8":     withOp(`{"kind":"set_value","ref":"r","text":"` + "\xff" + `"}`),
		"missing x":            withOp(`{"kind":"point","frame_id":"f","y":0}`),
		"out-of-range point":   withOp(`{"kind":"point","frame_id":"f","x":4096,"y":0}`),
		"missing steps":        withOp(`{"kind":"scroll","ref":"r","direction":"down"}`),
		"unexpected op":        withOp(`{"kind":"shell"}`),
		"invalid mode":         replace("ready", "READY"),
		"long id":              replace(`"m"`, `"`+strings.Repeat("m", 97)+`"`),
	} {
		if m, err := Decode([]byte(raw)); err != ErrInvalid || !reflect.DeepEqual(m, Message{}) {
			t.Errorf("did not reject %s", label)
		}
	}
	for _, v := range []string{"1.0", "1e0", "1e1000000", "0", "-1", "9007199254740992", "18446744073709551616", `"1"`, "null"} {
		raw := strings.Replace(withOp(op), `"seq":1`, `"seq":`+v, 1)
		if _, err := Decode([]byte(raw)); err != ErrInvalid {
			t.Errorf("did not reject seq=%s", v)
		}
	}
}

func TestOperationBounds(t *testing.T) {
	const limit = 1<<53 - 1
	m := Message{
		Type: "act", ID: strings.Repeat("x", 96), Conn: "c", Lease: "l", Fence: limit, Seq: limit, DeadlineMS: limit,
		Window: "w", Observation: "o", ActionID: "a", Op: &Operation{Kind: "set_value", Ref: "r", Text: strings.Repeat("😀", 1024)},
	}
	testRoundTrip(t, m, `"fence":9007199254740991`)
	invalid := func(m Message) {
		t.Helper()
		if data, err := Encode(m); err != ErrInvalid || data != nil {
			t.Fatal("encoded invalid operation")
		}
	}
	m.Seq++
	invalid(m)
	m.Seq--
	m.Op.Text += "a"
	invalid(m)
	m.Op.Text = "\xff"
	invalid(m)
	m.Op = &Operation{Kind: "invoke", Ref: "r", Text: "do not log"}
	invalid(m)
	m.Op = &Operation{Kind: "point", FrameID: "f", X: 4095, Y: 4095}
	testRoundTrip(t, m, `"x":4095`, `"y":4095`)
	m.Op.Ref = "r"
	invalid(m)
	m.Op = &Operation{Kind: "scroll", Ref: "r", Direction: "up", Steps: 6}
	invalid(m)
	m.Op.Steps = 5
	testRoundTrip(t, m, `"steps":5`)
}

func TestObservationBounds(t *testing.T) {
	m := Message{
		Type: "observed", ID: "m", Conn: "c", ReplyTo: "r", Lease: "l", Fence: 1,
		Window: "w", Observation: "o", ValidMS: 10000, Truncated: true,
		Frame: &Frame{FrameID: "f", SHA256: strings.Repeat("a", 64), Width: 1440, Height: 900},
	}
	for range 128 {
		m.Nodes = append(m.Nodes, Node{Ref: NewID(), Parent: "p", Role: "Button", Name: strings.Repeat("🦊", 160), Actions: []string{"set_value", "invoke", "scroll"}})
	}
	testRoundTrip(t, m, `"truncated":true`, `"width":1440`)
	m.Nodes = append(m.Nodes, m.Nodes[0])
	if _, err := Encode(m); err == nil {
		t.Fatal("accepted too many nodes")
	}
	m.Nodes = m.Nodes[:1]
	m.Nodes[0].Actions = []string{"invoke", "invoke"}
	if _, err := Encode(m); err == nil {
		t.Fatal("accepted duplicate actions")
	}
	m.Nodes[0].Actions = nil
	m.Nodes[0].Name += "x"
	if _, err := Encode(m); err == nil {
		t.Fatal("accepted long name")
	}
	request := Message{Type: "observe", ID: "m", Conn: "c", Lease: "l", Fence: 1, Window: "w", Mode: "semantic", Expand: &Expand{Observation: "o", Ref: "r"}}
	testRoundTrip(t, request, `"expand":{`, `"ref":"r"`)
	request.UploadTicket = "secret"
	if data, err := Encode(request); err != ErrInvalid || data != nil {
		t.Fatal("semantic observation leaked upload ticket")
	}
}

func TestParallelCodecs(t *testing.T) {
	for range 12 {
		t.Run("device", func(t *testing.T) {
			t.Parallel()
			for range 20 {
				m := Message{Type: "lease.renew", ID: NewID(), Conn: NewID(), Lease: NewID(), Fence: 1, ServerTimeMS: 42}
				data, err := Encode(m)
				if err != nil {
					t.Fatal(err)
				}
				if got, err := Decode(data); err != nil || !reflect.DeepEqual(m, got) {
					t.Fatal("concurrent message corruption")
				}
			}
		})
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte(`{"type":"presence","id":"m","conn":"c","state":"ready"}`))
	f.Add([]byte(`{"type":"observe","id":"A","conn":"c","lease":"l","fence":1,"window":"w","mode":"semantic"}`))
	f.Add([]byte(`{"type":"stop","type":"act"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := Decode(data)
		if err != nil {
			return
		}
		b, err := Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Decode(b)
		if err != nil || !reflect.DeepEqual(m, again) {
			t.Fatal("accepted message cannot round-trip")
		}
	})
}
