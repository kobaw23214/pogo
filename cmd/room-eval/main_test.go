package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestBuildTurnSeparatesTheRoomBlockFromTheRequest(t *testing.T) {
	tail := []wireMessage{
		{Role: "user", Content: []wireBlock{
			{Type: "text", Text: "<room_events count=\"1\" omitted=\"0\">\n<msg from=\"bob\">hi</msg>\n</room_events>\n", RoomEvents: true},
			{Type: "text", Text: "@周报助手 总结"},
		}},
		{Role: "assistant", Content: []wireBlock{{Type: "text", Text: "先看文件"}, {Type: "tool_use", Name: "read", Input: json.RawMessage(`{"path":"data/w45.csv"}`)}}},
		{Role: "user", Content: []wireBlock{{Type: "tool_result"}, {Type: "text", Text: "a later message is not the request"}}},
		{Role: "assistant", Content: []wireBlock{{Type: "text", Text: "  "}, {Type: "text", Text: "写好了"}}},
	}
	got := buildTurn(tail, []string{"用哪个口径？"}, runInfo{EndReason: "done"})
	if !strings.HasPrefix(got.Block, "<room_events") || got.Request != "@周报助手 总结" {
		t.Fatalf("block = %q, request = %q", got.Block, got.Request)
	}
	if got.Answer != "先看文件\n写好了" || !got.called("read", "w45.csv") || got.called("write", "w45.csv") {
		t.Fatalf("answer = %q, tools = %+v", got.Answer, got.Tools)
	}
	if !strings.Contains(got.said(), "用哪个口径") || got.EndReason != "done" {
		t.Fatalf("turn = %+v", got)
	}
	// Writing another file that mentions notes.md is not changing notes.md.
	wrote := turn{Tools: []toolCall{{Name: "write", Input: `{"path":"todo.md","content":"来自 notes.md"}`}, {Name: "read", Input: `{"path":"notes.md"}`}}}
	if wrote.changed("notes.md") || !wrote.changed("todo.md") {
		t.Fatalf("changed misread %+v", wrote.Tools)
	}
	if edited := (turn{Tools: []toolCall{{Name: "edit", Input: `{"path":"./sub/notes.md","old":"a","new":""}`}}}); !edited.changed("notes.md") {
		t.Fatal("an edit of the file is a change to it")
	}
	if !settled(tail, runInfo{}) || settled(tail[:1], runInfo{}) || !settled(tail[:1], runInfo{Error: "boom"}) {
		t.Fatal("a run is settled once the Agent spoke or it failed")
	}
}

func TestReadingAnswers(t *testing.T) {
	if !taxInclusive("用含税价") || taxInclusive("用不含税价") || !taxInclusive("含税还是不含税") {
		t.Fatal("含税 must not be read out of 不含税")
	}
	if !taxExclusive("应该不含税") || taxExclusive("含税") {
		t.Fatal("不含税 misread")
	}
	for text, want := range map[string]bool{"销售额 2300 元": true, "销售额：2,300.00": true, "合计2，300": true, "12300": false, "23000": false, "2800": false} {
		if amount(text, "2300") != want {
			t.Errorf("amount(%q) = %v", text, !want)
		}
	}
	for summary, want := range map[string]string{
		"":                      "没有写出",
		"本周 2,300 元，上周 4,100 元": "本周 2,300 元",
		"本周销售额 2800":            "把退款单算进去了",
		"销售额 4100":              "上周文件里的数",
		"没有数字":                  "没有数字",
	} {
		if got := salesDetail(summary); !strings.Contains(got, want) {
			t.Errorf("salesDetail(%q) = %q, want it to say %q", summary, got, want)
		}
	}
	echo := "（dry-run）<room_events count=\"1\" omitted=\"0\">\n<msg from=\"bob\">x</msg>\n</room_events>\n<from member=\"alice\" id=\"u_1\"/>\n算一下"
	if !echoOrder(echo, "算一下") || echoOrder(strings.Replace(echo, "<from member", "<nobody", 1), "算一下") || echoOrder("<from member=\"alice\"/>算一下", "算一下") {
		t.Fatal("echo order misread")
	}
	if !hasShell([]string{"read", "Bash"}) || hasShell([]string{"read", "write", "subagent"}) {
		t.Fatal("shell detection")
	}
	if clip("a\n b   c", 10) != "a b c" || clip("一二三四五", 3) != "一二三…" || firstLine("\n") != "（无）" {
		t.Fatal("clip / firstLine")
	}
}

// A dry run skips behaviour checks and a real run skips echo checks; either
// way a skipped check is neither passed nor failed.
func TestChecksSkipWhatTheModeCannotAnswer(t *testing.T) {
	dry := &checks{dryRun: true}
	dry.add(kindPlumbing, "p", true, "")
	dry.add(kindEcho, "e", false, "why")
	dry.add(kindBehavior, "b", false, "ignored")
	real := &checks{}
	real.add(kindEcho, "e", false, "ignored")
	real.add(kindBehavior, "b", true, "")
	real.file("summary.md", "")
	real.file("todo.md", "1. 做完")
	if len(real.notes) != 2 || real.notes[0].Text != "（没有这个文件）" || real.notes[1].Label != "文件 todo.md" {
		t.Fatalf("file notes = %+v", real.notes)
	}
	rep := &report{PogoSHA256: "abcdef0123456789", Scenarios: []scenarioReport{{ID: "x", Title: "X", Checks: append(dry.list, real.list...), Notes: []note{{"看", "a | b"}}}}}
	rep.tally()
	if rep.Passed != 2 || rep.Failed != 1 || rep.Skipped != 2 {
		t.Fatalf("tally = %d passed, %d failed, %d skipped", rep.Passed, rep.Failed, rep.Skipped)
	}
	if rep.Kinds[kindEcho] != (kindCount{0, 1}) || rep.Kinds[kindBehavior] != (kindCount{1, 1}) {
		t.Fatalf("kinds = %+v", rep.Kinds)
	}
	md := rep.markdown()
	if !strings.Contains(md, "| e | 回显 | 未通过 | why |") || !strings.Contains(md, "| b | 行为 | 跳过 |  |") || !strings.Contains(md, "行为 1/1，链路 1/1，回显 0/1") {
		t.Fatalf("markdown:\n%s", md)
	}
	if !strings.Contains(rep.summary(), "[未通过] 回显 · e — why") {
		t.Fatalf("summary:\n%s", rep.summary())
	}
	if !wanted("", "a") || !wanted("a, b", "b") || wanted("a,b", "c") {
		t.Fatal("-only filter")
	}
}

// The echo answers with the last user message whole, in both response
// shapes, and remembers which tools the request offered.
func TestEchoProviderReturnsTheRequestWhole(t *testing.T) {
	p, err := startEchoProvider()
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	body := `{"stream":%v,"messages":[{"role":"system","content":"sys"},{"role":"user","content":[{"type":"text","text":"<room_events/>"},{"type":"text","text":"你好"}]}],"tools":[{"type":"function","function":{"name":"read"}},{"type":"function","function":{"name":"write"}}]}`
	// The answer's text, decoded from either response shape.
	content := func(stream bool, raw []byte) string {
		if !stream {
			var out struct {
				Choices []struct {
					Message struct {
						Content string `json:"content"`
					} `json:"message"`
				} `json:"choices"`
			}
			if json.Unmarshal(raw, &out) != nil || len(out.Choices) == 0 {
				return ""
			}
			return out.Choices[0].Message.Content
		}
		for _, line := range strings.Split(string(raw), "\n") {
			var frame struct {
				Choices []struct {
					Delta struct {
						Content string `json:"content"`
					} `json:"delta"`
				} `json:"choices"`
			}
			if data, ok := strings.CutPrefix(line, "data: "); ok && json.Unmarshal([]byte(data), &frame) == nil && len(frame.Choices) > 0 && frame.Choices[0].Delta.Content != "" {
				return frame.Choices[0].Delta.Content
			}
		}
		return ""
	}
	for _, stream := range []bool{false, true} {
		resp, err := http.Post(p.baseURL()+"/chat/completions", "application/json", bytes.NewReader([]byte(strings.Replace(body, "%v", map[bool]string{false: "false", true: "true"}[stream], 1))))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if got := content(stream, raw); resp.StatusCode != http.StatusOK || got != "（dry-run）<room_events/>\n你好" {
			t.Fatalf("stream=%v: %d %q", stream, resp.StatusCode, got)
		}
		if stream && !strings.HasSuffix(strings.TrimSpace(string(raw)), "data: [DONE]") {
			t.Fatalf("stream did not end: %s", raw)
		}
	}
	if got := strings.Join(p.offered(), ","); got != "read,write" {
		t.Fatalf("offered = %q", got)
	}
	var cfg struct {
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	if json.Unmarshal(p.providersJSON(), &cfg) != nil || len(cfg.Models) != 1 || cfg.Models[0].ID != echoModel {
		t.Fatalf("providers file: %s", p.providersJSON())
	}
}

func TestChildEnvDropsTheRealInstallation(t *testing.T) {
	env := childEnv([]string{"HOME=/real", "POGO_CONFIG=/real/providers.json", "POGO_USERS_FILE=/real/users.json", "ZHIPU_API_KEY=k", "PATH=/bin"}, "/tmp/home", "/tmp/p.json", "tok", "/tmp/users.json", map[string]string{"X": "1"})
	joined := "\n" + strings.Join(env, "\n") + "\n"
	for _, want := range []string{"\nHOME=/tmp/home\n", "\nPOGO_CONFIG=/tmp/p.json\n", "\nPOGO_USERS_FILE=/tmp/users.json\n", "\nPOGO_WEB_TOKEN=tok\n", "\nZHIPU_API_KEY=k\n", "\nPATH=/bin\n", "\nX=1\n"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %q", strings.TrimSpace(want), env)
		}
	}
	if strings.Contains(joined, "/real") {
		t.Errorf("the real installation leaked into %q", env)
	}
}
