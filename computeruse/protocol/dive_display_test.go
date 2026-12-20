package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestDiveDisplayWire(t *testing.T) {
	m := Message{Type: "dive.display", ID: NewID(), Conn: NewID(), Dialogue: NewID(), Sequence: 1}
	for _, phase := range []string{"listening", "speaking", "talking", "muted", "working", "paused", "off"} {
		m.Phase = phase
		testRoundTrip(t, m, `"user_text":""`, `"agent_text":""`)
	}
	m.Phase = "working"
	m.UserText = strings.Repeat("中", 133) + "a"
	m.AgentText = strings.Repeat("🌐", 100)
	testRoundTrip(t, m)
	data, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		delete(fields, k)
		raw, _ := json.Marshal(fields)
		if _, err := Decode(raw); !errors.Is(err, ErrInvalid) {
			t.Errorf("missing %s accepted", k)
		}
		fields[k] = v
	}
	for _, pair := range []struct {
		key   string
		value any
	}{
		{"agent_text", m.AgentText + "a"}, {"user_text", m.UserText + "x"}, {"phase", "off"}, {"phase", "run"},
		{"user_text", nil}, {"agent_text", true}, {"dialogue", "invalid"}, {"dialogue", strings.Repeat("!", 22)},
		{"sequence", 0}, {"sequence", 1 << 53}, {"sequence", 1.5}, {"action_id", NewID()}, {"op", map[string]any{}},
		{"lease", NewID()}, {"ticket", NewID()}, {"reply_to", NewID()},
	} {
		v, ok := fields[pair.key]
		fields[pair.key] = pair.value
		raw, _ := json.Marshal(fields)
		if _, err := Decode(raw); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid %s accepted", pair.key)
		}
		if ok {
			fields[pair.key] = v
		} else {
			delete(fields, pair.key)
		}
	}
	for _, bad := range []string{"a\nb", "a\r", "a\u0085", "a\u2028", "a\u2029", "a\tb", "x\x7f", "a\x00b", strings.Repeat("中", 134), string([]byte{0xff})} {
		m.AgentText = bad
		if _, err := Encode(m); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted invalid display text")
		}
	}
}
