package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// The request a round is built from, and the one-change variants of it.
//
// It is pogo's own request: the system prompt agent.SystemPrompt writes, the
// thirteen tool declarations a session's registry starts with, and a history of
// file reads, sent through pogo's own client so the bytes are the ones a
// conversation sends. Nothing in it comes from the machine it runs on — the
// working directory is a fixed name that does not exist, so no instruction file
// is read and no real path leaves — and the history is generated from a fixed
// seed, so every line and every run probes the same request.
//
// Each round opens with a nonce written at the front of the system prompt and
// of the first tool's description. Whichever layer a provider puts first, the
// round's prefix is then its own: nothing a previous run, another round or
// anyone else sent can be a hit for it, so the first request is cold for
// certain and every hit after it is this round's own doing.

// workdir is the working directory the request names: fixed, and not a place
// on the machine running the probe.
const workdir = "/workspace"

// request is one model call: the three layers a provider's cache keys on.
type request struct {
	system  string
	tools   []llm.ToolSchema
	history []llm.Message
}

func (r request) clone() request {
	out := request{system: r.system}
	out.tools = append([]llm.ToolSchema(nil), r.tools...)
	out.history = make([]llm.Message, len(r.history))
	for i, m := range r.history {
		out.history[i] = m
		out.history[i].Content = append([]llm.Block(nil), m.Content...)
	}
	return out
}

// fileBytes is the size of each generated file the history reads.
const fileBytes = 4096

// baseRequest is the request a round starts from. historyBytes is roughly how
// much the tool results of its history hold.
func baseRequest(nonce string, historyBytes int) request {
	marker := "[cache-probe " + nonce + "]"
	r := request{
		system: marker + "\n" + agent.SystemPrompt(workdir, agent.CitationSection()),
		tools:  sessionTools(),
	}
	r.tools[0].Description = marker + " " + r.tools[0].Description

	files := max(1, historyBytes/fileBytes)
	rng := rand.New(rand.NewPCG(20261113, 1))
	r.history = append(r.history, llm.UserText("请读一下 src 下面这几个文件，然后告诉我它们之间是什么关系。"))
	for i := range files {
		id := fmt.Sprintf("call_%d", i)
		path := fmt.Sprintf("src/module%02d.go", i)
		r.history = append(r.history,
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{
				Type: llm.BlockToolUse, ID: id, Name: "read", Input: json.RawMessage(fmt.Sprintf(`{"path":%q}`, path)),
			}}},
			llm.Message{Role: llm.RoleUser, Content: []llm.Block{{
				Type: llm.BlockToolResult, ToolUseID: id, Text: sourceFile(rng, i, fileBytes),
			}}},
		)
	}
	r.history = append(r.history,
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "这几个文件我都读完了。"}}},
		llm.UserText(lastQuestion),
	)
	return r
}

const lastQuestion = "请用一句话总结它们之间的关系。"

// sourceFile writes about size bytes of plausible Go: a provider's tokenizer
// should meet text shaped like what an agent reads, not a run of one letter.
func sourceFile(rng *rand.Rand, index, size int) string {
	words := []string{"request", "session", "buffer", "cache", "result", "config", "handler", "record",
		"window", "prefix", "budget", "report", "reader", "writer", "index", "token"}
	pick := func() string { return words[rng.IntN(len(words))] }
	var b strings.Builder
	fmt.Fprintf(&b, "package module%02d\n\nimport \"strings\"\n\n", index)
	for n := 0; b.Len() < size; n++ {
		a, c := pick(), pick()
		fmt.Fprintf(&b, "// %s%d joins the %s and the %s it was given.\n", a, n, a, c)
		fmt.Fprintf(&b, "func %s%d(%s, %s string) string {\n\treturn strings.Join([]string{%s, %s}, %q)\n}\n\n",
			a, n, a, c, a, c, "/"+pick())
	}
	return b.String()
}

// sessionTools is the declaration set a session's registry starts with, the
// shape cmd/measure-schema measures.
func sessionTools() []llm.ToolSchema {
	registry := tools.New(tools.Options{
		Cwd:         workdir,
		Todo:        true,
		Information: &tools.Information{},
		Browser:     schemaOnlyBrowser{},
		Subagent:    &tools.Subagent{Cwd: workdir, Bg: &tools.BgRunner{}, Browser: schemaOnlyBrowser{}},
	})
	all := registry.All()
	out := make([]llm.ToolSchema, 0, len(all))
	for _, t := range all {
		out = append(out, llm.ToolSchema{Name: t.Name(), Description: t.Description(), InputSchema: t.InputSchema()})
	}
	return out
}

// schemaOnlyBrowser lets the browser tool be declared without a browser.
type schemaOnlyBrowser struct{}

func (schemaOnlyBrowser) BrowserBackend() string { return tools.BrowserBackendNative }
func (schemaOnlyBrowser) Execute(context.Context, json.RawMessage) (tools.BrowserReply, error) {
	return tools.BrowserReply{}, fmt.Errorf("the cache probe does not execute browser actions")
}

// The steps of a round, in the order they are sent. The first two set the
// scale: cold is the first sight of the round's prefix, repeat shows how much
// of an identical request this provider serves from cache at all. Each one
// after that changes one thing against the base; base_again checks at the end
// that the base was still cached throughout.
const (
	stepCold          = "cold"
	stepRepeat        = "repeat"
	stepNewTurn       = "new_turn"
	stepUserEdited    = "user_edited"
	stepSystemSuffix  = "system_suffix"
	stepSystemPrefix  = "system_prefix"
	stepToolAppended  = "tool_appended"
	stepToolEdited    = "tool_edited"
	stepHistoryClear  = "history_cleared"
	stepBaseAgain     = "base_again"
	clearedResultText = "[Old tool result content cleared]"
)

type step struct {
	name, label string
	build       func(base request) request
}

var steps = []step{
	{stepCold, "第一次发这一轮的请求（什么都不该命中）", func(b request) request { return b }},
	{stepRepeat, "原样再发一次", func(b request) request { return b }},
	{stepNewTurn, "对话往下走一轮（末尾加一条回复和一条新消息）", func(b request) request {
		r := b.clone()
		r.history = append(r.history,
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "它们一起组成一个缓存层。"}}},
			llm.UserText("再说说第一个文件。"))
		return r
	}},
	{stepUserEdited, "只改最后一条用户消息", func(b request) request {
		r := b.clone()
		r.history[len(r.history)-1] = llm.UserText("请用两句话总结它们之间的关系。")
		return r
	}},
	{stepSystemSuffix, "系统提示末尾加一行", func(b request) request {
		r := b.clone()
		r.system += "\n\nOne more line at the end of the system prompt."
		return r
	}},
	{stepSystemPrefix, "系统提示开头不同（工具不变，像另一个会话）", func(b request) request {
		r := b.clone()
		r.system = "[another conversation]\n" + r.system
		return r
	}},
	{stepToolAppended, "工具列表末尾加一个工具", func(b request) request {
		r := b.clone()
		r.tools = append(r.tools, llm.ToolSchema{
			Name:        "probe_note",
			Description: "Write a short note for the user. Declared by the cache probe to see what appending a tool costs.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"text": map[string]any{"type": "string", "description": "The note."}},
				"required":   []string{"text"},
			},
		})
		return r
	}},
	{stepToolEdited, "第一个工具的说明改一个词", func(b request) request {
		r := b.clone()
		marker, rest, _ := strings.Cut(r.tools[0].Description, "] ")
		r.tools[0].Description = marker + "] (edited) " + rest
		return r
	}},
	{stepHistoryClear, "清理最早的一个工具结果（像上下文清理那样换成占位文字）", func(b request) request {
		r := b.clone()
		for i, m := range r.history {
			if len(m.Content) > 0 && m.Content[0].Type == llm.BlockToolResult {
				r.history[i].Content[0].Text = clearedResultText
				break
			}
		}
		return r
	}},
	{stepBaseAgain, "最后再原样发一次（中途缓存有没有被挤掉）", func(b request) request { return b }},
}

// layerBytes is the size of each layer of a request as it is serialised: the
// tool declarations, the system prompt, the messages; plus two parts of the
// messages the fit needs — the last user message, and everything in front of
// the first tool result.
type layerBytes struct {
	Tools, System, Messages, Last, Head int
}

func measureLayers(r request) layerBytes {
	var lb layerBytes
	if wire, err := llm.ToolsWireJSON(r.tools); err == nil {
		lb.Tools = len(wire)
	}
	lb.System = len(r.system)
	lb.Messages = int(llm.EstimateTokens(r.history)) * llm.BytesPerToken
	if n := len(r.history); n > 0 {
		lb.Last = int(llm.EstimateTokens(r.history[n-1:])) * llm.BytesPerToken
	}
	for i, m := range r.history {
		if len(m.Content) > 0 && m.Content[0].Type == llm.BlockToolResult {
			lb.Head = int(llm.EstimateTokens(r.history[:i])) * llm.BytesPerToken
			break
		}
	}
	return lb
}
