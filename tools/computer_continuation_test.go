package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestComputerDesktopTextContinuation(t *testing.T) {
	const valid = `{"action":"act","op":{"kind":"type","text":"示例"},"then":[{"kind":"press","key":"enter"}]}`
	s := desktopState()
	s.ExtendedKeyboard = true
	s.View.DesktopField = true
	if !s.CanFollowText() {
		t.Fatal("missing supported continuation")
	}
	if _, advertised := ComputerDecisionSchema(s).InputSchema["properties"].(map[string]any)["then"]; !advertised {
		t.Fatal("schema did not advertise continuation")
	}
	bind := func(raw string, state ComputerState) bool {
		b, err := ExpandComputerDecision(json.RawMessage(raw), state)
		if err != nil {
			return false
		}
		cmd, err := ValidateComputerCommand(b, state)
		return err == nil && cmd.IsTextFollowup()
	}
	if !bind(valid, s) || !bind(strings.Replace(valid, "enter", "Tab", 1), s) {
		t.Fatal("failed to bind")
	}
	for _, wrong := range []string{
		strings.Replace(valid, "type", "insert", 1),
		strings.Replace(valid, "enter", "f11", 1),
		strings.Replace(valid, "enter", "delete", 1),
		strings.Replace(valid, `"key"`, `"ref":"r5x2","key"`, 1),
		strings.Replace(valid, `"key"`, `"key":"tab","key"`, 1),
		strings.Replace(valid, `"key"`, `"text":"","key"`, 1),
		strings.Replace(valid, `"then"`, `"report_after":true,"then"`, 1),
		strings.Replace(valid, `"then":[`, `"then":[{"kind":"press","key":"enter"},`, 1),
	} {
		if bind(wrong, s) {
			t.Fatal("unsafe continuation accepted", wrong)
		}
	}
	for _, change := range []func(*ComputerState){
		func(s *ComputerState) { s.Goal = "仅填写标题" },
		func(s *ComputerState) { s.Goal = "输入查询词，但不要按回车" },
		func(s *ComputerState) { s.Corrections = []string{"Don't submit the form."} },
		func(s *ComputerState) { s.FullDesktop = false },
		func(s *ComputerState) { s.ExtendedKeyboard = false },
		func(s *ComputerState) { s.View.DesktopField = false },
		func(s *ComputerState) { s.Remaining = 3 },
		func(s *ComputerState) { s.Phase = "review" },
		func(s *ComputerState) { s.Actions = []string{"observe"} },
	} {
		other := s
		v := *s.View
		other.View = &v
		change(&other)
		if bind(valid, other) {
			t.Fatal("continuation escaped state")
		}
	}
}

func TestComputerDesktopReadOnlyNormalization(t *testing.T) {
	for _, v := range []struct {
		raw string
		ok  bool
	}{
		{`{"action":"watch","op":{}}`, true},
		{`{"action":"watch","text":""}`, true},
		{`{"action":"watch","op":{"kind":"press"}}`, false},
		{`{"action":"watch","op":{},"text":""}`, false},
	} {
		r, changed := CanonicalDesktopProposal([]byte(v.raw), desktopState())
		if changed != v.ok || changed && string(r) != `{"action":"watch"}` {
			t.Fatal(v)
		}
	}
}
