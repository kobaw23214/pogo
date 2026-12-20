package tools

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/yosukeno/pogo/computeruse/protocol"
)

func TestComputerDesktopSchemaMatchesNegotiatedOperations(t *testing.T) {
	s := desktopState()
	for _, version := range []int{10, 11, 14, 15} {
		extended := version >= 11
		s.ExtendedKeyboard, s.SystemShortcuts = extended, version >= 15
		wire, err := json.Marshal(ComputerDecisionSchema(s).InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		compiler := jsonschema.NewCompiler()
		const url = "urn:pogo:test:desktop"
		if err = compiler.AddResource(url, doc); err != nil {
			t.Fatal(err)
		}
		schema := compiler.MustCompile(url)
		check := func(op string, want bool) {
			t.Helper()
			raw := []byte(`{"action":"act","op":` + op + "}")
			v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			ok := schema.Validate(v) == nil
			bound, err := ExpandComputerDecision(raw, s)
			if err == nil {
				_, err = ValidateComputerCommand(bound, s)
			}
			if ok != want || (err == nil) != want {
				t.Fatalf("extended=%v op=%s schema=%v validate=%v want=%v", extended, op, ok, err, want)
			}
		}
		for _, kind := range []string{"press", "hotkey"} {
			for _, key := range protocol.KeysForGrant(kind, true, true, true) {
				for _, tag := range []string{"press", "hotkey"} {
					op, _ := json.Marshal(map[string]string{"kind": tag, "key": key})
					check(string(op), tag == kind && (extended || !protocol.IsExtendedDesktopKey(kind, key)) && (version >= 15 || !protocol.IsSystemKey(kind, key)))
				}
			}
		}
		check(`{"kind":"click","x":0,"y":0}`, true)
		check(`{"kind":"click","x":0}`, false)
		check(`{"kind":"click","x":0,"y":0,"text":"bad"}`, false)
		check(`{"kind":"wheel","x":1,"y":2,"steps":6,"direction":"up"}`, false)
		check(`{"kind":"type","text":"测试"}`, true)
		check(`{"kind":"type","key":"enter"}`, false)
		check(`{"kind":"hotkey","key":"win+r"}`, false)
	}
}

func TestComputerDesktopExactNormalization(t *testing.T) {
	s := desktopState()
	s.ExtendedKeyboard = true
	for _, tt := range []struct{ raw, kind, key, text string }{
		{`{"action":"act","op":{"kind":"press","key":" Ctrl + L "}}`, "hotkey", "ctrl+l", ""},
		{`{"action":"act","op":{"kind":"hotkey","key":"Enter"}}`, "press", "enter", ""},
		{`{"action":"act","op":{"kind":"hotkey","key":"F11"}}`, "press", "f11", ""},
		{`{"action":"act","op":{"kind":"type"},"text":"  001测试<>& "}`, "type", "", "  001测试<>& "},
		{`{"action":"act","op":{"kind":"click","x":"0","y":12.00}}`, "click", "", ""},
	} {
		norm, changed := CanonicalDesktopProposal([]byte(tt.raw), s)
		if !changed {
			t.Fatalf("unchanged %s", tt.raw)
		}
		bound, err := ExpandComputerDecision(norm, s)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ValidateComputerCommand(bound, s)
		if err != nil || got.Op.Kind != tt.kind || got.Op.Key != tt.key || got.Op.Text != tt.text ||
			tt.kind == "click" && (got.Op.X != 0 || got.Op.Y != 12) {
			t.Fatal("normalization changed meaning", tt.raw, err)
		}
	}
	for _, invalid := range []string{
		`{"action":"act","op":{"kind":"hotkey","key":"win+r"}}`,
		`{"action":"act","op":{"kind":"press","key":"Ctrl+L","key":"F11"}}`,
		`{"action":"act","op":{"kind":"press","key":"Ctrl+L"},"then":[]}`,
		`{"action":"act","op":{"kind":"click","x":"0.7","y":1}}`,
		`{"action":"act","op":{"kind":"click","x":"1e2","y":2}}`,
		`{"action":"act","op":{"kind":"click","x":"5px","y":2}}`,
		`{"action":"act","op":{"kind":"type","text":"A"},"text":"B"}`,
		`{"action":"act","op":{"kind":"type"},"text":1234}`,
	} {
		if _, changed := CanonicalDesktopProposal([]byte(invalid), s); changed {
			t.Fatal("unsafe normalization", invalid)
		}
	}
	s.ExtendedKeyboard = false
	if _, changed := CanonicalDesktopProposal([]byte(`{"action":"act","op":{"kind":"hotkey","key":"F11"}}`), s); changed {
		t.Fatal("v11 key exposed to an older client")
	}
	s.FullDesktop = false
	if _, changed := CanonicalDesktopProposal([]byte(`{"action":"act","op":{"kind":"press","key":"Ctrl+L"}}`), s); changed {
		t.Fatal("desktop correction exposed in a scoped window")
	}
}

func TestComputerSystemKeySpellings(t *testing.T) {
	st := desktopState()
	st.ExtendedKeyboard = true
	for spelling, want := range map[string]string{
		"Control + Shift + Esc": "ctrl+shift+escape", "shift+ctrl+ESC": "ctrl+shift+escape",
		"Windows+ArrowUp": "win+up", "WinKey + E": "win+e", "Ctrl++": "ctrl+plus", "CTRL+-": "ctrl+minus",
	} {
		arg, _ := json.Marshal(map[string]any{"action": "act", "op": map[string]string{"kind": "press", "key": spelling}})
		st.SystemShortcuts = false
		if _, ok := CanonicalDesktopProposal(arg, st); ok {
			t.Fatalf("exposed %s to legacy keyboard", want)
		}
		st.SystemShortcuts = true
		canon, ok := CanonicalDesktopProposal(arg, st)
		if !ok {
			t.Fatal("not normalized", spelling)
		}
		bound, err := ExpandComputerDecision(canon, st)
		if err != nil {
			t.Fatal(err)
		}
		req, err := ValidateComputerCommand(bound, st)
		if err != nil || req.Op.Kind != "hotkey" || req.Op.Key != want {
			t.Fatal("incorrect dispatch", spelling, err)
		}
	}
	for _, bad := range []string{"ctrl+shift+esc+", "ctrl+alt+del", "win+r", "ctrl+ctrl+esc", "ctrl+shift+escape\n", "ctrl+shift+e", "ctrl+", "ctrl+shift++esc"} {
		arg, _ := json.Marshal(map[string]any{"action": "act", "op": map[string]string{"kind": "hotkey", "key": bad}})
		if _, ok := CanonicalDesktopProposal(arg, st); ok {
			t.Fatal("accepted unsafe or malformed key", bad)
		}
	}
}
