package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestComputerCompactDecision(t *testing.T) {
	st := ComputerState{Realtime: true, Visual: true, Remaining: 14, Actions: []string{"act", "switch_app", "finish"}, Operations: []string{"press", "type", "insert", "click", "wheel"}, View: &DecisionView{Observation: "obs", Frame: "frame", Refs: map[string]string{"r1": "edit", "r2": "button"}, Apps: []string{"Second"}}}
	for _, good := range []string{
		`{"action":"act","op":{"kind":"click","x":0,"y":0}}`,
		`{"action":"act","op":{"kind":"wheel","x":0,"y":1,"steps":1,"direction":"up"}}`,
		`{"action":"act","op":{"kind":"press","ref":"r1","key":"end"},"then":[{"kind":"insert","ref":"r1","text":"青山"},{"kind":"click","ref":"r2"}]}`,
		`{"action":"switch_app","app":"Second","text":"value"}`,
	} {
		raw, err := ExpandComputerDecision([]byte(good), st)
		if err != nil {
			t.Fatal(err)
		}
		req, err := ValidateComputerCommand(raw, st)
		if err != nil || req.Observation != "obs" || req.Op != nil && req.Op.Ref == "" && req.Op.FrameID != "frame" {
			t.Fatal("lost binding", err)
		}
		if len(req.Then) > 0 && (req.Op.Ref != "edit" || req.Then[1].Ref != "button") {
			t.Fatal("wrong refs")
		}
		changed := st
		changed.View = &DecisionView{Observation: "next", Frame: "fresh"}
		if _, err := ValidateComputerCommand(raw, changed); err == nil {
			t.Fatal("stale decision accepted")
		}
	}
	for _, bad := range []string{
		`{"action":"act","op":{"kind":"click","x":0}}`,
		`{"action":"act","op":{"kind":"click","x":0,"y":0,"frame_id":"frame"}}`,
		`{"action":"act","op":{"kind":"click","x":0,"x":1,"y":0}}`,
		`{"action":"act","op":{"kind":"press","ref":"old","key":"end"}}`,
		`{"action":"act","op":{"kind":"insert","ref":"r1","text":"a"},"then":[{"kind":"click","ref":"r2"},{"kind":"click","ref":"r2"}]}`,
		`{"action":"act","op":{"kind":"press","ref":"r1","key":"end"},"then":[{"kind":"press","ref":"r1","key":"win+r"}]}`,
		`{"action":"act","op":{"kind":"press","ref":"r1","key":"end"},"then":[{"kind":"switch_app","ref":"r2"}]}`,
		`{"action":"switch_app","app":"Unselected"}`,
		`{"action":"switch_app","app":"Second","observation":"obs"}`,
		`{"action":"switch_app","app":"Second","op":{"kind":"click"}}`,
	} {
		raw, err := ExpandComputerDecision([]byte(bad), st)
		if err == nil {
			if _, err := ValidateComputerCommand(raw, st); err == nil {
				t.Fatal("accepted", bad)
			}
		}
	}
	schema, _ := json.Marshal(ComputerDecisionSchema(st))
	if strings.Contains(string(schema), "frame_id") || strings.Contains(string(schema), "observation") || !strings.Contains(string(schema), "Second") {
		t.Fatal("wrong model view")
	}
}

func TestComputerCompactOperationFields(t *testing.T) {
	st := ComputerState{Realtime: true, Remaining: 6, View: &DecisionView{}, Actions: []string{"act", "finish"}}
	for _, tc := range []struct {
		ops, fields []string
	}{
		{[]string{"check", "uncheck", "focus", "select"}, []string{"kind", "ref"}},
		{[]string{"type", "press", "insert"}, []string{"kind", "ref", "text", "key"}},
		{[]string{"type"}, []string{"kind", "ref", "text"}},
		{[]string{"scroll", "wheel"}, []string{"kind", "ref", "direction", "steps", "x", "y"}},
		{[]string{"drag", "click"}, []string{"kind", "ref", "x", "y", "to_x", "to_y"}},
	} {
		st.Operations = tc.ops
		props := ComputerDecisionSchema(st).InputSchema["properties"].(map[string]any)
		op := props["op"].(map[string]any)["properties"].(map[string]any)
		if len(op) != len(tc.fields) {
			t.Fatalf("unexpected fields for %v: %v", tc.ops, op)
		}
		for _, k := range tc.fields {
			if op[k] == nil {
				t.Fatalf("missing field %s for %v", k, tc.ops)
			}
		}
		if st.HasOperation("type") {
			then := props["then"].(map[string]any)
			fields := then["items"].(map[string]any)["properties"].(map[string]any)
			raw, _ := json.Marshal(fields)
			if then["maxItems"] != 2 || strings.Contains(string(raw), "click") || (fields["key"] != nil) != st.HasOperation("press") {
				t.Fatalf("inapplicable follow-up %s", raw)
			}
		} else if props["then"] != nil {
			t.Fatal("unexpected continuation")
		}
	}
}

func TestComputerOverviewTargetOnly(t *testing.T) {
	st := ComputerState{Realtime: true, Visual: true, Remaining: 8, Actions: []string{"act"}, Operations: []string{"click", "drag"},
		View: &DecisionView{Observation: "obs", Frame: "f", TargetWidth: 13, TargetHeight: 9}}
	validate := func(op string) error {
		raw, err := ExpandComputerDecision([]byte(`{"action":"act","op":`+op+"}"), st)
		if err != nil {
			return err
		}
		_, err = ValidateComputerCommand(raw, st)
		return err
	}
	if err := validate(`{"kind":"click","x":12,"y":8}`); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{
		`{"kind":"click","x":13,"y":0}`,
		`{"kind":"click","x":1,"y":9}`,
		`{"kind":"drag","x":0,"y":0,"to_x":13,"to_y":1}`,
		`{"kind":"drag","x":0,"y":0,"to_x":1,"to_y":9}`,
	} {
		if validate(op) == nil {
			t.Fatalf("overview coordinate accepted: %s", op)
		}
	}
	x := ComputerDecisionSchema(st).InputSchema["properties"].(map[string]any)["op"].(map[string]any)["properties"].(map[string]any)
	for k, want := range map[string]int{"x": 12, "to_x": 12, "y": 8, "to_y": 8} {
		if x[k].(map[string]any)["maximum"] != want {
			t.Errorf("%s out of scope", k)
		}
	}
}
