package tools

import (
	"encoding/json"
	"testing"
)

const transferTestGoal = "从 Panel 读取四位数字，切换到 Editor，在「名称」里输入「客户」，按 End 键，再插入刚才读到的四位数字，单击一次「预览」。只回复结果。"

func TestComputerStructuredValues(t *testing.T) {
	st := literalState(transferTestGoal, "Panel", "Editor")
	schema := ComputerDecisionSchema(st).InputSchema
	fields := schema["properties"].(map[string]any)
	if len(fields) != 2 || fields["action"] == nil || fields["text"] == nil || schema["additionalProperties"] != false {
		t.Fatalf("wide schema: %v", fields)
	}
	for _, tt := range []struct {
		msg, value string
		fix        bool
	}{
		{`{"action":"transfer","text":"0027"}`, "0027", false},
		{`{"action":"transfer","text":3456}`, "3456", true},
	} {
		b, f, r := PrepareLiteralDecision([]byte(tt.msg), st)
		if r != "" || f != tt.fix {
			t.Fatal("unexpected normalization", r)
		}
		b, e := ExpandComputerDecision(b, st)
		if e != nil {
			t.Fatal(e)
		}
		x, e := ValidateComputerCommand(b, st)
		if e != nil || x.Action != "switch_app" || x.App != "Editor" || x.Transfer == nil || x.Transfer.Prefix != "客户" || x.Transfer.Button != "预览" || x.Text != tt.value {
			t.Fatal("bad target/value", e)
		}
		x.Transfer.Button = "Not requested"
		b, _ = json.Marshal(x)
		if _, e := ValidateComputerCommand(b, st); e == nil {
			t.Fatal("accepted a substituted target")
		}
	}
	for _, bad := range []string{
		`{"action":"transfer","text":"4321","app":"other"}`,
		`{"action":"transfer","action":"finish","text":"1234"}`,
		`{"action":"transfer","text":"1234","text":"0123"}`,
		`{"action":"transfer","text":123}`, `{"action":"transfer","text":1.2e3}`,
		`{"action":"transfer","text":" 0234"}`, `{"action":"transfer","text":"next 1234"}`,
		`{"action":"transfer","text":"1234","ref":"old"}`, `{"action":"transfer","text":null}`,
		`{"action":"transfer","text":["5678"]}`, `{"text":"1234"}`,
	} {
		if v, _, why := PrepareLiteralDecision([]byte(bad), st); v != nil || why == "" {
			t.Error("accepted", bad)
		}
	}
	if TransferDigits("14位数字") == 4 || TransferDigits("十四位数字") == 4 {
		t.Fatal("matched a suffix")
	}
	if _, _, code := PrepareLiteralDecision([]byte(`{"action":"finish","text":"blocked"}`), st); code != "" {
		t.Fatal("finish unavailable")
	}
}

func TestComputerCanonicalKey(t *testing.T) {
	s := ComputerState{Realtime: true, Remaining: 12, Actions: []string{"act"}, Operations: []string{"type", "press"}, View: &DecisionView{Observation: "o", Refs: map[string]string{"r": "e"}}}
	data := json.RawMessage(`{"action":"act","op":{"kind":"type","ref":"r","text":"END"},"then":[{"kind":"press","ref":"r","key":"End"}]}`)
	raw, changed := CanonicalComputerKey(data, s)
	if !changed {
		t.Fatal("missed spelling")
	}
	raw, err := ExpandComputerDecision(raw, s)
	if err != nil {
		t.Fatal(err)
	}
	x, err := ValidateComputerCommand(raw, s)
	if err != nil || x.Op.Text != "END" || x.Then[0].Key != "end" {
		t.Fatal("modified text", err)
	}
	for _, v := range []string{`{"action":"act","op":{"kind":"press","key":"Alt+F4"}}`, `{"action":"act","op":{"key":"End","key":"Home","kind":"press"}}`} {
		if _, changed := CanonicalComputerKey([]byte(v), s); changed {
			t.Fatal("repaired unsafe shape")
		}
	}
}
