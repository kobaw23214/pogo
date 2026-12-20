package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The Agent MCP endpoint serves published Agents, and an account's own
// assistant is not one: its id is answered as an id that is no Agent.
//
// /mcp/agents/{id} is the machine channel, on the operator's MCP credential.
// It asked only that the Agent be published, and an account's assistant
// definition is published, as every one is: a conversation could be made on
// it there, with no account, and its tools listed and called. The definition
// is the host's (super_assistant.go): in no Agents list, its page no editor,
// reached by its account and the rooms it is in, not by its id alone.
func TestTheAgentMCPEndpointDoesNotServeAnAccountsAssistant(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("done")))
	srv, err := NewServer(h.mgr, ServerOptions{Token: h.token, MCP: &MCPOptions{Token: h.token}})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(srv.Handler())
	t.Cleanup(endpoint.Close)
	assistant := ensureSuper(t, h)
	published := postStudioAgent(t, h, studioAgentCapsBody("Published", "ready", map[string]any{"skills": []string{}, "tools": []string{"read"}, "mcp_servers": []string{}}), 201)
	draft := postStudioAgent(t, h, studioAgentCapsBody("Draft", "draft", map[string]any{"skills": []string{}, "tools": []string{"read"}, "mcp_servers": []string{}}), 201)

	// initialize opens the endpoint for id as an MCP client's first request
	// does, and returns the answer with the id taken out.
	initialize := func(id string) (int, string) {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"reach-probe","version":"1"}}}`
		req, err := http.NewRequest(http.MethodPost, endpoint.URL+"/mcp/agents/"+id, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+h.token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return resp.StatusCode, strings.ReplaceAll(string(raw), id, "{id}")
	}
	missingStatus, missingBody := initialize("ag_" + randomID(16))
	if missingStatus != http.StatusNotFound {
		t.Fatalf("an id that is no Agent: %d (%s)", missingStatus, missingBody)
	}
	for _, other := range []struct{ what, id string }{{"a draft", draft.ID}, {"the operator's own assistant", assistant.AgentID}} {
		if status, body := initialize(other.id); status != missingStatus || body != missingBody {
			t.Errorf("%s: %d (%s), want what an id that is no Agent gets: %d (%s)", other.what, status, body, missingStatus, missingBody)
		}
	}
	// A published Agent is served, and its conversations are made there.
	if status, body := initialize(published.ID); status != http.StatusOK {
		t.Fatalf("a published Agent: %d (%s)", status, body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	open := func(id string) (*mcp.ClientSession, error) {
		return mcp.NewClient(&mcp.Implementation{Name: "reach-client"}, nil).Connect(ctx,
			&mcp.StreamableClientTransport{Endpoint: endpoint.URL + "/mcp/agents/" + id, HTTPClient: &http.Client{Transport: bearerRT{h.token}}}, nil)
	}
	cs, err := open(published.ID)
	if err != nil {
		t.Fatalf("connect to a published Agent: %v", err)
	}
	defer cs.Close()
	created, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "agent_create_session", Arguments: map[string]any{}})
	if err != nil || created.IsError {
		t.Fatalf("a conversation with a published Agent: %v %+v", err, created)
	}
	var made struct {
		AgentID string `json:"agent_id"`
	}
	raw, _ := json.Marshal(created.StructuredContent)
	if json.Unmarshal(raw, &made) != nil || made.AgentID != published.ID {
		t.Errorf("the conversation made on a published Agent: %s", raw)
	}
	// And no conversation is made on the assistant's definition.
	if cs, err := open(assistant.AgentID); err == nil {
		defer cs.Close()
		if res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "agent_create_session", Arguments: map[string]any{}}); err == nil && !res.IsError {
			t.Errorf("a conversation was made on the operator's assistant definition over the machine channel: %+v", res)
		}
	}
}
