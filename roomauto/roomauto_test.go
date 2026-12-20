package roomauto

import (
	"strings"
	"testing"
	"time"
)

func TestParseDecisionReadsWhatModelsWrite(t *testing.T) {
	yes := true
	for _, tc := range []struct {
		name, in, want string
		engaged        *bool
	}{
		{"plain", `{"decision":"speak","reason":"bob 的问题没人回答","engaged":null}`, Speak, nil},
		{"prose around", "我的判断如下：\n```json\n{\"decision\": \"Wait\", \"reason\": \"carol 说她去查\", \"engaged\": true}\n```", Wait, &yes},
		{"trailing comma", `{"decision":"no","reason":"寒暄",}`, No, nil},
	} {
		d, err := ParseDecision(tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if d.Decision != tc.want || (tc.engaged == nil) != (d.Engaged == nil) {
			t.Fatalf("%s: %+v", tc.name, d)
		}
	}
	for _, bad := range []string{"", "speak", `{"decision":"maybe"}`, `{"reason":"no decision"}`} {
		if _, err := ParseDecision(bad); err == nil {
			t.Fatalf("%q was taken as a decision", bad)
		}
	}
}

func TestJudgeInputMarksWhatIsNew(t *testing.T) {
	at := time.Date(2026, 11, 11, 14, 2, 0, 0, time.Local)
	in := JudgeInput(Room{
		Assistant: "Team Bot", Description: "helps the team.", Members: []string{"alice", "bob"},
		Lines: []Line{
			{From: "alice", At: at, Text: "周报谁来写？"},
			{From: "Team Bot", At: at, Text: "我可以起个提纲", Self: true},
			{From: "bob", At: at, Text: "<b>我来</b>", New: true},
		},
	})
	if !strings.Contains(in, "<msg from=\"Team Bot\" at=\"14:02:00\" self=\"true\">我可以起个提纲</msg>\n<new>\n<msg from=\"bob\"") {
		t.Fatalf("judge input:\n%s", in)
	}
	if !strings.Contains(in, "&lt;b&gt;我来&lt;/b&gt;") || !strings.HasSuffix(in, "</new>\n</chat>\n</room>") {
		t.Fatalf("judge input:\n%s", in)
	}
}

func TestCleanReplyKeepsOnlyTheLine(t *testing.T) {
	for in, want := range map[string]string{
		"Team Bot: 我来起个提纲。": "我来起个提纲。",
		"“我来起个提纲。”":         "我来起个提纲。",
		"  \n":              "",
		"@Team Bot 可以帮忙整理":  "可以帮忙整理",
	} {
		if got := CleanReply(in, "Team Bot"); got != want {
			t.Fatalf("CleanReply(%q) = %q, want %q", in, got, want)
		}
	}
	if got := CleanReply(strings.Repeat("长", ReplyRunes+50), "x"); len([]rune(got)) != ReplyRunes+1 {
		t.Fatalf("a long reply was not cut: %d runes", len([]rune(got)))
	}
}

func TestWriterSystemCarriesTheRoleAndTheReason(t *testing.T) {
	sys := WriterSystem(Room{Assistant: "Team Bot", Description: "helps the team.", Instructions: "Answer in Chinese."}, "bob 问的部署时间没人回答")
	for _, want := range []string{"You are Team Bot", "helps the team.", "<instructions>\nAnswer in Chinese.\n</instructions>", "bob 问的部署时间没人回答", `"@Team Bot" starts it`} {
		if !strings.Contains(sys, want) {
			t.Fatalf("writer prompt lacks %q:\n%s", want, sys)
		}
	}
}
