package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// ctxClient records what each request carried and reports a prompt count.
type ctxClient struct {
	mu       sync.Mutex
	systems  []string
	declared [][]llm.ToolSchema
	input    int64
}

func (c *ctxClient) Model() string { return "fake" }

func (c *ctxClient) Stream(_ context.Context, system string, _ []llm.Message, schemas []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.systems = append(c.systems, system)
	c.declared = append(c.declared, append([]llm.ToolSchema(nil), schemas...))
	return llm.Response{
		Message:    llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "好的，已经看过了。"}}},
		StopReason: llm.StopEndTurn, Usage: llm.Usage{Input: c.input, Output: 8},
	}, nil
}

const breakdownMemory = `<memory>
  <directory path="/w/.pogo/memory" scope="agent">
    <note path="deploy.md" about="部署目录和端口" size="1.2 KB" modified="2 days ago"/>
    <note path="style &amp; tone.md" size="300 B" modified="today"/>
  </directory>
</memory>`

func breakdownAgent(t *testing.T, c llm.Client, mcpTools []tools.Tool) *Agent {
	t.Helper()
	compact, err := ParseCompactSpec("auto:150000", 1_000_000, 200_000)
	if err != nil {
		t.Fatal(err)
	}
	parts := []PromptPart{
		{Key: PromptPartBase, Text: SystemPrompt("/w")},
		{Key: PromptPartProject, Text: "\n<project_instructions file=\"AGENTS.md\">\n" + strings.Repeat("Run go test before you commit.\n", 40) + "</project_instructions>\n"},
		{Key: PromptPartSkills, Text: "\n<skills>\n  <skill name=\"pdf\" description=\"Read and fill PDF forms\"/>\n</skills>\n"},
		{Key: PromptPartMemory, Text: "\n" + breakdownMemory + "\n"},
	}
	return newWithEvidence(Config{
		Client:            c,
		Registry:          tools.New(tools.Options{Cwd: t.TempDir(), MCP: mcpTools}),
		SystemPrompt:      JoinPromptParts(parts),
		SystemPromptParts: parts,
		Compact:           compact,
	})
}

func fixtureMCP(t *testing.T, server string, n int, description string) []tools.Tool {
	t.Helper()
	var out []tools.Tool
	for i := 0; i < n; i++ {
		tool, err := tools.NewMCPTool(server, &mcp.Tool{Name: fmt.Sprintf("op_%02d", i), Description: description, InputSchema: map[string]any{"type": "object"}}, 0,
			func(context.Context, string, json.RawMessage) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{}, nil
			})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, tool)
	}
	return out
}

func shares(b ContextBreakdown) map[string]ContextShare {
	out := map[string]ContextShare{}
	for _, s := range b.Categories {
		out[s.Key] = s
	}
	return out
}

// checkSums holds the arithmetic every breakdown keeps: the used categories
// add up to Used, and with the reserve and the free space to the working
// window; the request's own system prompt and declarations are what the
// breakdown measured; and Used is the threshold's own figure.
func checkSums(t *testing.T, a *Agent, c *ctxClient, b ContextBreakdown) {
	t.Helper()
	var used, all int64
	for _, s := range b.Categories {
		if s.Tokens < 0 {
			t.Errorf("%s is negative: %d", s.Key, s.Tokens)
		}
		all += s.Tokens
		if s.Key != ContextCompactReserve && s.Key != ContextFree {
			used += s.Tokens
		}
	}
	if used != b.Used {
		t.Errorf("the used categories add up to %d, Used is %d: %+v", used, b.Used, b.Categories)
	}
	if want := max(b.WorkingWindow, b.Used); all != want {
		t.Errorf("all categories add up to %d, want %d", all, want)
	}
	if b.Used != a.PromptTokens() {
		t.Errorf("Used = %d, the threshold's figure is %d", b.Used, a.PromptTokens())
	}
	s := shares(b)
	if s[ContextCompactReserve].Tokens != b.WorkingWindow-b.CompactAt || s[ContextFree].Tokens != b.CompactAt-b.Used || b.ToCompact != b.CompactAt-b.Used {
		t.Errorf("reserve %d, free %d, to compact %d for used %d below %d of %d", s[ContextCompactReserve].Tokens, s[ContextFree].Tokens, b.ToCompact, b.Used, b.CompactAt, b.WorkingWindow)
	}
	c.mu.Lock()
	system, declared := c.systems[len(c.systems)-1], c.declared[len(c.declared)-1]
	c.mu.Unlock()
	wire, err := llm.ToolsWireJSON(declared)
	if err != nil {
		t.Fatal(err)
	}
	if b.SystemBytes != len(system) || b.ToolBytes != len(wire) {
		t.Errorf("measured %d system and %d declaration bytes; the request carried %d and %d", b.SystemBytes, b.ToolBytes, len(system), len(wire))
	}
	// And core-ruler's fingerprints of the last call say the same.
	var last *llm.CallStats
	for _, m := range a.Messages() {
		if m.Call != nil {
			last = m.Call
		}
	}
	if last == nil || last.SystemFP == "" || last.SystemFP != b.SystemFP || last.ToolsFP != b.ToolsFP {
		t.Errorf("fingerprints: breakdown %s/%s, last call %+v", b.SystemFP, b.ToolsFP, last)
	}
	var count int
	for _, k := range []string{ContextBuiltinTools, ContextMCPTools, ContextSkills} {
		count += s[k].Count
	}
	if count != len(declared) {
		t.Errorf("the categories count %d declarations; the request carried %d", count, len(declared))
	}
}

// Without MCP: every category is where it belongs, the details name the
// memory notes and the loaded Skill, and the sums hold before and after the
// provider has counted a prompt.
func TestContextBreakdownWithoutMCP(t *testing.T) {
	c := &ctxClient{}
	a := breakdownAgent(t, c, nil)
	drain(a.Run(context.Background(), "先看一下这个技能：<skill name=\"pdf\">\n"+strings.Repeat("Fill the form field by field. ", 60)+"\n</skill>\n然后告诉我怎么用。"))
	b := a.ContextBreakdown(1_000_000, 200_000)
	if b.Measured {
		t.Fatal("measured without a count from the provider")
	}
	checkSums(t, a, c, b)
	s := shares(b)
	for _, k := range []string{ContextMessages, ContextSystemPrompt, ContextInstructions, ContextMemory, ContextSkills, ContextBuiltinTools} {
		if s[k].Tokens <= 0 {
			t.Errorf("%s is empty: %+v", k, b.Categories)
		}
	}
	if s[ContextMCPTools].Tokens != 0 || s[ContextMCPInstructions].Tokens != 0 || len(b.MCPServers) != 0 || len(b.OnDemand) != 0 && b.OnDemand[0].Key == ContextMCPTools {
		t.Errorf("MCP without MCP: %+v %+v %+v", b.Categories, b.MCPServers, b.OnDemand)
	}
	if len(b.Memory) != 2 || b.Memory[0].Name != "deploy.md" || b.Memory[0].Scope != "agent" || b.Memory[0].Size != "1.2 KB" || b.Memory[1].Name != "style & tone.md" || s[ContextMemory].Count != 2 {
		t.Errorf("memory = %+v", b.Memory)
	}
	if len(b.Skills) != 1 || b.Skills[0].Name != "pdf" || b.Skills[0].Tokens < 300 {
		t.Errorf("skills = %+v", b.Skills)
	}
	if b.ModelWindow != 1_000_000 || b.WorkingWindow != 200_000 || b.CompactAt != 150_000 {
		t.Errorf("windows = %d / %d, threshold %d", b.ModelWindow, b.WorkingWindow, b.CompactAt)
	}

	// The provider counts the next prompt: Used is that count plus the change
	// since, and the categories are scaled to it — they still add up.
	c.input = 9000
	drain(a.Run(context.Background(), "好。"))
	m := a.ContextBreakdown(1_000_000, 200_000)
	if !m.Measured || m.Used == m.Estimate {
		t.Fatalf("measured=%v used=%d estimate=%d", m.Measured, m.Used, m.Estimate)
	}
	checkSums(t, a, c, m)
}

// The panel and meters use the same full default budget and automatic stages.
func TestContextBreakdownUsesTheFullWorkingWindow(t *testing.T) {
	c := &ctxClient{}
	a := breakdownAgent(t, c, nil)
	compact, err := ParseCompactSpec("auto", 1_048_576, 0)
	if err != nil {
		t.Fatal(err)
	}
	edit, err := ParseContextEdit("auto", 1_048_576, 0)
	if err != nil {
		t.Fatal(err)
	}
	a.SetCompact(compact)
	a.SetContextEdit(edit)
	drain(a.Run(context.Background(), "hello"))
	b := a.ContextBreakdown(1_048_576, int64(WorkingWindow(1_048_576, 0)))
	checkSums(t, a, c, b)
	if b.WorkingWindow != 1_048_576 || b.CompactAt != 983_040 || b.ClearAt != 851_968 || shares(b)[ContextCompactReserve].Tokens != 65_536 {
		t.Errorf("full-window breakdown: %+v", b)
	}
}

// With MCP: a few tools are declared and counted under their server; many
// are deferred, and then they are on demand — named per server, not counted
// in Used — while the guide to reaching them is the MCP instructions.
func TestContextBreakdownWithMCP(t *testing.T) {
	c := &ctxClient{}
	a := breakdownAgent(t, c, fixtureMCP(t, "tickets", 3, "Look a ticket up by its id"))
	drain(a.Run(context.Background(), "查一下工单。"))
	b := a.ContextBreakdown(1_000_000, 200_000)
	checkSums(t, a, c, b)
	s := shares(b)
	if s[ContextMCPTools].Count != 3 || s[ContextMCPTools].Tokens <= 0 || len(b.MCPServers) != 1 || b.MCPServers[0].Name != "tickets" || b.MCPServers[0].Count != 3 || b.MCPServers[0].OnDemandCount != 0 {
		t.Errorf("declared MCP: %+v %+v", s[ContextMCPTools], b.MCPServers)
	}

	c = &ctxClient{}
	a = breakdownAgent(t, c, fixtureMCP(t, "warehouse", 40, strings.Repeat("Move stock between bins. ", 4)))
	drain(a.Run(context.Background(), "看看库存。"))
	b = a.ContextBreakdown(1_000_000, 200_000)
	checkSums(t, a, c, b)
	s = shares(b)
	var onDemand ContextShare
	for _, o := range b.OnDemand {
		if o.Key == ContextMCPTools {
			onDemand = o
		}
	}
	if onDemand.Count != 40-s[ContextMCPTools].Count || onDemand.Tokens <= 0 || s[ContextMCPInstructions].Tokens <= 0 {
		t.Errorf("deferred MCP: declared %+v, on demand %+v, instructions %+v", s[ContextMCPTools], onDemand, s[ContextMCPInstructions])
	}
	if len(b.MCPServers) != 1 || b.MCPServers[0].Count+b.MCPServers[0].OnDemandCount != 40 || b.MCPServers[0].OnDemandTokens != onDemand.Tokens {
		t.Errorf("the server's detail: %+v", b.MCPServers)
	}
}
