package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// The service notes a run reads in these tests (the case of the 12-04
// screenshot: an answer that only suggested next steps carried the note).
const serviceNotes = "# expand-mcp 服务说明\n\n- 运行时：Java 17\n- 当前版本：v26.12.3-rc.1\n" +
	"- /api/world 大约 5700 条记录；/api/logs 一次最多取 300 条\n- 上周五升级过一次，工具数从 41 个变成 44 个\n"

func notesReadTool(text string) *fakeTool {
	return &fakeTool{name: "read", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: text, Details: tools.ReadDetails{Path: "service-notes.md", FirstLine: 1, ShownLines: 6}}, nil
	}}
}

// noteRun reads once with tool, answers, and returns the note on the answer
// (nil when there is none), the answer as recorded, and the run's events.
func noteRun(t *testing.T, tool *fakeTool, input, asked, answer string) (*AnswerReviewStatus, string, []Event) {
	t.Helper()
	call := toolCalls(tool.name)
	if input != "" {
		call.Message.Content[0].Input = json.RawMessage(input)
	}
	c := &fakeClient{responses: []llm.Response{call, citationAnswer(answer)}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(tool), Citations: true})
	events := citeRun(t, a, asked)
	final := a.Messages()[len(a.Messages())-1]
	if final.AnswerReview != nil && final.AnswerReview.State != AnswerReviewMissing {
		return nil, final.Text(), events
	}
	return final.AnswerReview, final.Text(), events
}

// An answer that suggests, reports or says what the material lacks takes
// nothing from it and carries no note; one that restates it does, and says in
// how many places. The citation contract says the same to the model.
func TestCitationNoteIsForAnswersThatRestateWhatWasRead(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		places       int
	}{
		{"next steps only", "可选下一步：在浏览器里打开服务卡，依次访问 `/api/overview`、`/api/tools`，把 JSON 存成文件放进工作区，我来解析成对照报告。", 0},
		{"an operation report", "已把 config.yaml 里的端口从 8080 改成 9090，服务已经重启。", 0},
		{"what the material lacks", "资料里没有提到部署端口，这一点无法确认。", 0},
		{"a sentence and a question", "说明我看过了。要我接着把运行步骤补上吗？", 0},
		{"a short confirmation", "改好了。", 0},
		// The screenshot's answer: next steps, with one count from the notes in them.
		{"next steps with one restated count", "服务卡已经在面板里了。\n\n可选下一步：在浏览器里打开服务卡（`web_service open` 返回的 service_url），依次访问 `/api/overview`、`/api/tools`、`/api/sources`、`/api/world`、`/api/logs?limit=300`，把 JSON 存成文件放进工作区（`/api/world` 约 5700 条，不要贴进聊天），我来解析成对照报告。", 1},
		{"three restated facts", "这个服务的情况：\n\n- 用 Java 17 运行，当前版本 v26.12.3-rc.1\n- `/api/world` 大约有 5700 条记录，日志接口一次最多取 300 条\n- 上周五升级过一次，升级后工具数从 41 个变成 44 个\n\n要对照新旧两版的工具清单的话，我可以接着做。", 3},
		{"a restated table row", "| 项目 | 值 |\n|---|---|\n| 版本 | v26.12.3-rc.1 |\n| 说明 | 见服务卡 |", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			note, text, events := noteRun(t, notesReadTool(serviceNotes), "", "看看 expand-mcp 服务", tc.answer)
			if text != tc.answer || len(eventsOf(events, EventSteer)) != 0 {
				t.Fatalf("the answer was changed or sent back: %q", text)
			}
			got := 0
			if note != nil {
				got = note.Places
			}
			if got != tc.places || (tc.places > 0) != (note != nil) {
				t.Fatalf("note = %+v, want %d places", note, tc.places)
			}
		})
	}
}

// What the person said and the names of what was read are not taken from a
// source's content: repeating them is not restating the material.
func TestCitationNoteLeavesOutWhatThePersonSaidAndWhatWasNamed(t *testing.T) {
	config := &fakeTool{name: "read", run: func(context.Context, json.RawMessage) (tools.Result, error) {
		return tools.Result{Text: "server:\n  port: 8080\n  workers: 4\n", Details: tools.ReadDetails{Path: "deploy/config.yaml", FirstLine: 1, ShownLines: 3}}, nil
	}}
	answer := "已把 config.yaml 里的端口从 8080 改成 9090。"
	if note, _, _ := noteRun(t, config, "", "把 config.yaml 的端口 8080 改成 9090", answer); note != nil {
		t.Fatalf("an answer repeating the request was noted: %+v", note)
	}
	// Asked without the port, the old port in the answer came from the file.
	if note, _, _ := noteRun(t, config, "", "把端口改成 9090", answer); note == nil || note.Places != 1 {
		t.Fatalf("the port read from the file = %+v, want one place", note)
	}
	if note, _, _ := noteRun(t, config, "", "改一下端口", "已改好 deploy/config.yaml。"); note != nil {
		t.Fatalf("naming the file that was read was noted: %+v", note)
	}
}

// A listing or a file search says where material is, and counts as no read;
// grep's matched lines, a fetched page, a search's results and a library entry
// are material, like a file or a page in the browser.
func TestCitationMaterialIsWhatWasReadNotWhereItIs(t *testing.T) {
	const fact = "版本 v2.3.1 共有 1,024 个提交。"
	const answer = "当前是 v2.3.1，共 1,024 个提交。"
	for _, tc := range []struct {
		name, tool, input string
		details           any
		read              bool
	}{
		{"read", "read", "", tools.ReadDetails{Path: "notes.md", FirstLine: 1, ShownLines: 1}, true},
		{"grep with matches", "grep", "", tools.GrepDetails{Pattern: "v2", Matches: 1, Files: 1, Scanned: 3}, true},
		{"grep without matches", "grep", "", tools.GrepDetails{Pattern: "v9", Scanned: 3}, false},
		{"ls", "ls", "", tools.LsDetails{Path: ".", Entries: 5}, false},
		{"find", "find", "", tools.FindDetails{Pattern: "*.md", Matches: 2, Scanned: 12}, false},
		{"web_fetch", tools.WebFetchName, "", tools.WebFetchDetails{URL: "https://example.com/a", Status: 200, Bytes: 120}, true},
		{"web_fetch not found", tools.WebFetchName, "", tools.WebFetchDetails{URL: "https://example.com/a", Status: 404, Bytes: 120}, false},
		{"web_search", tools.WebSearchName, "", tools.WebSearchDetails{Query: "q", Results: []tools.WebSearchHit{{Title: "A", URL: "https://example.com/a"}}}, true},
		{"web_search without results", tools.WebSearchName, "", tools.WebSearchDetails{Query: "q"}, false},
		{"information", tools.InformationToolName, "", tools.InformationDetails{Action: "read", Title: "手册", Information: &tools.InformationCitation{EntryID: "e1", Version: 1, SnapshotSHA256: "abc"}}, true},
		{"browser", "browser", `{"action":"snapshot"}`, map[string]any{"url": "https://example.com/a", "title": "A", "ok": true, "has_readable_content": true}, true},
		{"bash", "bash", "", tools.BashDetails{Command: "cat notes.md"}, false},
		{"web_service", "web_service", "", map[string]any{"service_id": "ws_1", "status": "running"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := &fakeTool{name: tc.tool, run: func(context.Context, json.RawMessage) (tools.Result, error) {
				return tools.Result{Text: fact, Details: tc.details}, nil
			}}
			note, _, _ := noteRun(t, tool, tc.input, "看看", answer)
			if (note != nil) != tc.read {
				t.Fatalf("noted = %v, want %v", note != nil, tc.read)
			}
		})
	}
}

// A model that names its source in a near miss of the anchor format named it:
// the answer is recorded with the anchor, carries no note and is not sent
// back. Only for labels the session produced, and never inside code.
func TestNearMissAnchorsAreRecordedAsAnchors(t *testing.T) {
	const fact = "项目有 1,024 个提交。"
	for _, tc := range []struct{ wrote, recorded string }{
		{fact + "[cite:S1]", fact + "[1](#cite:S1)"},
		{fact + "[cite:s1 | read | notes.md:1-6]", fact + "[1](#cite:S1)"},
		{fact + "[S1]", fact + "[1](#cite:S1)"},
		{"项目有 1,024 个提交（来源：S1）。", "项目有 1,024 个提交[1](#cite:S1)。"},
		{"项目有 1,024 个提交 (source: S1).", "项目有 1,024 个提交 [1](#cite:S1)."},
		{fact + " [1](cite:S1)", fact + " [1](#cite:S1)"},
		{fact + " [1](#S1)", fact + " [1](#cite:S1)"},
		{fact + " [1](#cite: S1)", fact + " [1](#cite:S1)"},
		{fact + " [1]（#cite:S1）", fact + " [1](#cite:S1)"},
		{fact + " 【1】(#cite:S1)", fact + " [1](#cite:S1)"},
		{fact + " [1](#cite:S1)", fact + " [1](#cite:S1)"},
	} {
		t.Run(tc.wrote, func(t *testing.T) {
			note, text, events := noteRun(t, notesReadTool("The project has 1,024 commits."), "", "看看", tc.wrote)
			if text != tc.recorded || note != nil || len(eventsOf(events, EventSteer)) != 0 {
				t.Fatalf("recorded %q (note %+v, steers %d), want %q", text, note, len(eventsOf(events, EventSteer)), tc.recorded)
			}
			messages := eventsOf(events, EventMessage)
			if got := messages[len(messages)-1].Message.Text(); got != tc.recorded {
				t.Fatalf("the message event carries %q", got)
			}
		})
	}
	// A label this session never produced, and an anchor shown as code, stay
	// as written: the answer then cites nothing and says what it read.
	for _, wrote := range []string{fact + "[cite:S9]", fact + " `[1](#cite:S1)`"} {
		note, text, _ := noteRun(t, notesReadTool("The project has 1,024 commits."), "", "看看", wrote)
		if text != wrote || note == nil || note.Places != 1 {
			t.Fatalf("%q recorded as %q with note %+v", wrote, text, note)
		}
	}
	// A display that is not a number still gets its one rewrite.
	c := &fakeClient{responses: []llm.Response{toolCalls("read"), citationAnswer(fact + " [S1](#cite:S1)"), citationAnswer(fact + " [1](#cite:S1)")}}
	a := newWithEvidence(Config{Client: c, Registry: tools.NewRegistry(notesReadTool("The project has 1,024 commits.")), Citations: true})
	if steers := eventsOf(citeRun(t, a, "看看"), EventSteer); len(steers) != 1 || !strings.Contains(steers[0].Text, "malformed citation anchors") {
		t.Fatalf("a non-numeric display was not sent back: %+v", steers)
	}
}

func TestNormalizeCitationsKeepsWhatIsNotANearMiss(t *testing.T) {
	store := citedStore(t, "S1", "S2", "S3")
	for _, tc := range []struct{ in, out string }{
		{"甲（来源：S1、S2）。", "甲[1](#cite:S1) [1](#cite:S2)。"},
		{"甲 [1](#cite:S1,S2)", "甲 [1](#cite:S1) [1](#cite:S2)"},
		{"甲 [S1, S3]", "甲 [1](#cite:S1) [1](#cite:S3)"},
		{"甲 [1](#cite:S1,S9)", "甲 [1](#cite:S1,S9)"},
		{"甲 [2](#cite:S1)", "甲 [2](#cite:S1)"},
		{"见 [文档][S1]。", "见 [文档][S1]。"},
		{"[S1]: https://example.com", "[S1]: https://example.com"},
		{"格式是 `[cite:S1]`。", "格式是 `[cite:S1]`。"},
		{"```\n甲[cite:S1]\n```\n乙[cite:S1]", "```\n甲[cite:S1]\n```\n乙[1](#cite:S1)"},
		{"用的是 AWS S3。", "用的是 AWS S3。"},
		{"对象存储 (S3)。", "对象存储 (S3)。"},
		// An answer that is JSON is data, and a declared sources array has its own check.
		{`{"sources": ["[cite:S1]"]}`, `{"sources": ["[cite:S1]"]}`},
		{`[{"id": "[S1]"}]`, `[{"id": "[S1]"}]`},
		{"```json\n{\"sources\": [\"[S1]\"]}\n```", "```json\n{\"sources\": [\"[S1]\"]}\n```"},
	} {
		if got := normalizeCitations(tc.in, store); got != tc.out {
			t.Errorf("normalizeCitations(%q) = %q, want %q", tc.in, got, tc.out)
		}
	}
}

func TestCitationRestatedPlacesSignals(t *testing.T) {
	long := strings.Repeat("filler line without anything specific in it\n", 80)
	material := func(texts ...string) citationMaterial { return citationMaterial{texts: texts} }
	for _, tc := range []struct {
		name, answer string
		material     citationMaterial
		want         int
	}{
		{"a two-digit number in a short result", "共 12 个文件。", material("共有 12 个文件"), 1},
		{"one two-digit number in a long result is chance", "共 12 个文件。", material(long + "line 12\n"), 0},
		{"two of them in one place are not", "共 12 个文件，34 个目录。", material(long + "12 files, 34 directories\n"), 1},
		{"a year in a long result is chance", "2026 年的计划。", material(long + "(c) 2026\n"), 0},
		{"a quotation", "文档说“只读不写”。", material(long + "规则：只读不写，其他照旧\n"), 1},
		{"six Han characters in a row", "迁移要在周五之前完成。", material(long + "数据迁移要在周五之前完成，否则推迟\n"), 1},
		{"five are not enough", "迁移在周五。", material(long + "数据迁移在周五做\n"), 0},
		{"fenced code is not a place", "```\nport: 8080\n```", material("port: 8080"), 0},
		{"a long camelCase name is specific", "看 citationReadLabels。", material(long + "func citationReadLabels()\n"), 1},
		{"a short camelCase name alone is chance", "用 TypeScript 写。", material(long + "TypeScript\n"), 0},
	} {
		if got := citationRestatedPlaces(tc.answer, tc.material, nil); got != tc.want {
			t.Errorf("%s: places = %d, want %d", tc.name, got, tc.want)
		}
	}
}
