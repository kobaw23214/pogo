package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/computeruse/protocol"
)

func desktopState() ComputerState {
	return ComputerState{
		FullDesktop: true, Realtime: true, Visual: true, Continuous: true, Remaining: 32, Phase: "react",
		Actions:    []string{"act", "watch", "observe", "finish"},
		Operations: []string{"click", "double_click", "right_click", "drag", "move", "wheel", "type", "insert", "press", "hotkey", "invoke"},
		View: &DecisionView{Observation: "private-observation", Frame: "private-frame", TargetWidth: 1440, TargetHeight: 810,
			Refs: map[string]string{"r5x1": protocol.KeyboardRef, "r5x2": "private-app"}},
	}
}

func TestComputerFullDesktopSchemaAndBinding(t *testing.T) {
	st := desktopState()
	schema := ComputerDecisionSchema(st)
	raw, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []string{"private-", "frame_id", "observation", "then", "report_after", "transfer", "fill_cells", "launch_app", "switch_app", "win+r"} {
		if strings.Contains(string(raw), x) {
			t.Errorf("%s should not be present in %s", x, raw)
		}
	}
	props := schema.InputSchema["properties"].(map[string]any)["op"].(map[string]any)["properties"].(map[string]any)
	keys := props["key"].(map[string]any)["enum"].([]string)
	for _, kind := range []string{"press", "hotkey"} {
		for _, key := range protocol.AllowedKeys(kind, true) {
			if !slices.Contains(keys, key) {
				t.Fatal("key omitted", kind, key)
			}
			arg := `{"action":"act","op":{"kind":"` + kind + `","key":"` + strings.ToUpper(key) + `"}}`
			c, changed := CanonicalComputerKey(json.RawMessage(arg), st)
			if !changed {
				t.Fatal("case normalization", arg)
			}
			c, err := ExpandComputerDecision(c, st)
			if err != nil {
				t.Fatal(err)
			}
			cmd, err := ValidateComputerCommand(c, st)
			if err != nil || cmd.Op.Ref != protocol.KeyboardRef || cmd.Observation != st.View.Observation || cmd.Op.Key != key {
				t.Fatal(arg, err)
			}
			ordinary := st
			ordinary.FullDesktop = false
			if _, err = ValidateComputerCommand(c, ordinary); protocol.IsDesktopOnlyKey(kind, key) && err == nil {
				t.Fatal("desktop key leaked into a window", key)
			}
		}
	}
	for _, op := range []string{
		`{"kind":"invoke","ref":"r5x2"}`,
		`{"kind":"click","x":1439,"y":809}`,
		`{"kind":"drag","x":0,"y":0,"to_x":1439,"to_y":809}`,
		`{"kind":"wheel","x":800,"y":1,"steps":3,"direction":"down"}`,
		`{"kind":"type","text":"测试文字"}`,
		`{"kind":"insert","ref":"r5x1","text":"hello"}`,
		`{"kind":"press","key":"enter","ref":"keyboard"}`,
	} {
		b, err := ExpandComputerDecision([]byte(`{"action":"act","op":`+op+"}"), st)
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := ValidateComputerCommand(b, st)
		if err != nil || cmd.Observation != st.View.Observation {
			t.Fatal(op, err)
		}
		switch cmd.Op.Kind {
		case "invoke":
			if cmd.Op.Ref != "private-app" {
				t.Fatal("lost launch ref")
			}
		case "type", "insert", "press":
			if cmd.Op.Ref != protocol.KeyboardRef {
				t.Fatal("wrong keyboard")
			}
		default:
			if cmd.Op.FrameID != st.View.Frame {
				t.Fatal("wrong screen")
			}
		}
		newer := *st.View
		newer.Observation = "new"
		state := st
		state.View = &newer
		if _, err = ValidateComputerCommand(b, state); err == nil {
			t.Fatal("accepted stale action", op)
		}
	}
}

func TestComputerFullDesktopRejectsForeignAndIncompleteOperations(t *testing.T) {
	st := desktopState()
	for _, arg := range []string{
		`{"action":"act","op":{"kind":"invoke","ref":"r5x1"}}`,
		`{"action":"act","op":{"kind":"invoke","ref":"r4x2"}}`,
		`{"action":"act","op":{"kind":"type","ref":"r5x2","text":"bad"}}`,
		`{"action":"act","op":{"kind":"type","text":"hi"},"then":[{"kind":"press","ref":"r5x1","key":"end"}]}`,
		`{"action":"act","op":{"kind":"press","key":"enter","ref":"r1x1"}}`,
		`{"action":"act","op":{"kind":"press","key":"ctrl+l"}}`,
		`{"action":"act","op":{"kind":"hotkey","key":"win+r"}}`,
		`{"action":"act","op":{"kind":"drag","x":0,"y":0,"to_x":1440,"to_y":1}}`,
		`{"action":"act","op":{"kind":"click","x":1,"y":810}}`,
		`{"action":"act","op":{"kind":"click","x":1,"y":0,"frame_id":"private-frame"}}`,
		`{"action":"act","op":{"kind":"click","x":1}}`,
		`{"action":"act","op":{"kind":"click","x":1,"x":2,"y":3}}`,
		`{"action":"act","op":{"kind":"type","text":"x"},"observation":"private-observation"}`,
	} {
		if b, err := ExpandComputerDecision([]byte(arg), st); err == nil {
			if _, err = ValidateComputerCommand(b, st); err == nil {
				t.Error("allowed", arg)
			}
		}
	}
	b, err := ExpandComputerDecision([]byte(`{"action":"act","op":{"kind":"press","key":"enter"}}`), st)
	if err != nil {
		t.Fatal(err)
	}
	delete(st.View.Refs, "r5x1")
	if _, err := ValidateComputerCommand(b, st); err == nil {
		t.Fatal("unadvertised keyboard")
	}
}
