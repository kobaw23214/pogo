package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func elicitTestTool(t *testing.T, timeout time.Duration, caller MCPCaller) *MCPTool {
	t.Helper()
	tool, err := NewMCPTool("forms", &mcp.Tool{Name: "ask", InputSchema: map[string]any{"type": "object"}}, timeout, caller)
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func elicitText(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// While the person answers, the server's timeout stands still: a call whose
// own work fits in its timeout does not time out because the person took
// longer than that to answer.
func TestMCPCallClockStandsStillWhileThePersonAnswers(t *testing.T) {
	tool := elicitTestTool(t, 80*time.Millisecond, func(ctx context.Context, _ string, _ json.RawMessage) (*mcp.CallToolResult, error) {
		time.Sleep(20 * time.Millisecond) // the server's own work
		resume := PauseMCPCallClock(ctx)
		time.Sleep(250 * time.Millisecond) // the person, three timeouts long
		resume()
		resume() // counts once
		time.Sleep(20 * time.Millisecond)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return elicitText("answered"), nil
	})
	res, err := tool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil || !strings.Contains(res.Text, "answered") {
		t.Fatalf("Execute = %q, %v; want the answer, the person's time not counted", res.Text, err)
	}
}

// The clock still runs for the server's own work, before and after a pause.
func TestMCPCallClockStillTimesOutTheServer(t *testing.T) {
	tool := elicitTestTool(t, 60*time.Millisecond, func(ctx context.Context, _ string, _ json.RawMessage) (*mcp.CallToolResult, error) {
		resume := PauseMCPCallClock(ctx)
		time.Sleep(100 * time.Millisecond)
		resume()
		<-ctx.Done() // the server never answers
		return nil, ctx.Err()
	})
	res, err := tool.Execute(context.Background(), json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Execute error = %v; want a timeout", err)
	}
	if d, ok := res.Details.(MCPDetails); !ok || !d.TimedOut {
		t.Fatalf("details = %#v, want TimedOut", res.Details)
	}
}

// Outside a call, pausing does nothing and does not panic.
func TestPauseMCPCallClockOutsideACall(t *testing.T) {
	PauseMCPCallClock(context.Background())()
	RecordMCPElicitation(context.Background(), MCPElicitation{Mode: "form", Outcome: ElicitAccepted})
}

// What was asked and how it ended rides on the call's details; the model is
// told only when the host settled it without the person.
func TestMCPElicitationsOnTheCallsDetails(t *testing.T) {
	tool := elicitTestTool(t, time.Second, func(ctx context.Context, _ string, _ json.RawMessage) (*mcp.CallToolResult, error) {
		RecordMCPElicitation(ctx, MCPElicitation{Mode: "form", Outcome: ElicitAccepted, Fields: []string{"姓名", "邮箱"}})
		RecordMCPElicitation(ctx, MCPElicitation{Mode: "form", Outcome: ElicitRefusedSecret, Fields: []string{"API 密钥"}})
		return elicitText("done"), nil
	})
	res, err := tool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	d := res.Details.(MCPDetails)
	if len(d.Elicitations) != 2 || d.Elicitations[0].Outcome != ElicitAccepted || d.Elicitations[1].Fields[0] != "API 密钥" {
		t.Fatalf("elicitations = %#v", d.Elicitations)
	}
	if !strings.Contains(res.Text, "declined it on the person's behalf") {
		t.Fatalf("text = %q, want the note on the refused form", res.Text)
	}
	if strings.Count(res.Text, "[This server") != 1 {
		t.Fatalf("text = %q, want one note: the accepted form needs none", res.Text)
	}
	data, _ := json.Marshal(d)
	if !strings.Contains(string(data), `"elicitations":[{"mode":"form","outcome":"accepted","fields":["姓名","邮箱"]}`) {
		t.Fatalf("details JSON = %s", data)
	}
}

// A call that asks again and again keeps a bounded record.
func TestMCPElicitationsAreBounded(t *testing.T) {
	tool := elicitTestTool(t, time.Second, func(ctx context.Context, _ string, _ json.RawMessage) (*mcp.CallToolResult, error) {
		for i := 0; i < maxMCPElicitations+5; i++ {
			RecordMCPElicitation(ctx, MCPElicitation{Mode: "url", Outcome: ElicitNoOne, Host: "example.com"})
		}
		return elicitText("done"), nil
	})
	res, _ := tool.Execute(context.Background(), json.RawMessage(`{}`))
	if n := len(res.Details.(MCPDetails).Elicitations); n != maxMCPElicitations {
		t.Fatalf("kept %d, want %d", n, maxMCPElicitations)
	}
	if strings.Count(res.Text, "nobody could answer") != 1 {
		t.Fatalf("text = %q, want the note once", res.Text)
	}
}
