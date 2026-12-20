package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestComputerTransferScope(t *testing.T) {
	s := ComputerState{Remaining: 12, Realtime: true, View: &DecisionView{Observation: "o", Apps: []string{"Dest"}}, AllowTransfer: true, Actions: []string{"switch_app", "finish"}, Goal: "从Board读取编号，切换到Dest，在「工号」中输入「员工」，按 End，再插入编号，单击一次「换色」。"}
	if !TransferCandidate(s.Goal, "Board", "Dest") {
		t.Fatal("not a transfer")
	}
	good := `{"action":"switch_app","app":"Dest","text":"3054","transfer":{"field":"工号","prefix":"员工","key":"end","button":"换色"}}`
	accept := func(raw string, state ComputerState) bool {
		args, err := ExpandComputerDecision(json.RawMessage(raw), state)
		if err != nil {
			return false
		}
		_, err = ValidateComputerCommand(args, state)
		return err == nil
	}
	if !accept(good, s) {
		t.Fatal("rejected literal plan")
	}
	for _, bad := range []string{
		strings.Replace(good, "换色", "未知", 1), strings.Replace(good, "员工", "123", 1),
		strings.Replace(good, "工号", "其他字段", 1), strings.Replace(good, "3054", "=F()", 1),
		strings.Replace(good, "end", "home", 1), strings.Replace(good, "end", "ctrl+a", 1),
		strings.Replace(good, `"prefix":"员工","key":"end",`, "", 1),
		strings.Replace(good, `"field":`, `"x":3,"field":`, 1), strings.Replace(good, "Dest", "Other", 1),
	} {
		if accept(bad, s) {
			t.Fatal("accepted invalid proposal", bad)
		}
	}
	a := s
	a.AllowTransfer = false
	b := s
	b.Goal = strings.Replace(s.Goal, "单击", "不要单击", 1)
	c := s
	c.Corrections = []string{"stop"}
	d := s
	d.Remaining = 8
	for _, candidate := range []ComputerState{a, b, c, d} {
		if accept(good, candidate) {
			t.Fatal("out of scope")
		}
	}
	if accept(`{"action":"switch_app","app":"Dest","text":"literal","transfer":null}`, s) {
		t.Fatal("null plan")
	}
	if !accept(`{"action":"switch_app","app":"Dest","text":"literal"}`, a) {
		t.Fatal("ordinary switch should remain available")
	}
}

func TestComputerTransferNoPrefix(t *testing.T) {
	p := ComputerTransfer{Field: "Label", Button: "Paint"}
	if !p.Matches(`Read from One, in Two fill "Label" with the result, then click "Paint".`, "42") {
		t.Fatal("plain fill")
	}
	if p.Matches(`Read from One, in Two fill "Label", then do not click "Paint".`, "42") {
		t.Fatal("negation")
	}
}
