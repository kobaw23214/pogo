package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/mcpclient"
)

const mcpToolsPath = "/api/mcp/tools"

func TestMCPClientToolsAccess(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")))
	h.armUsers(map[string]userRecord{
		"alice": {Username: "alice", Token: aliceToken, Admin: true},
		"bob":   {Username: "bob", Token: bobToken},
	})
	h.expect(bobToken, http.MethodGet, mcpToolsPath+"?name=remote", "", http.StatusForbidden)
	for _, q := range []string{"", "?name=", "?name=%20", "?name=a&name=b", "?name=a&owner_id=b", "?name=a&owner=b"} {
		h.expect(aliceToken, http.MethodGet, mcpToolsPath+q, "", http.StatusBadRequest)
	}
	// No pool and an unknown connection both give the same generic response.
	b := h.expect(aliceToken, http.MethodGet, mcpToolsPath+"?name=unknown-private-name", "", http.StatusNotFound)
	if strings.Contains(string(b), "unknown-private-name") {
		t.Fatal("missing connection echoed arbitrary input")
	}
}

func TestMCPClientToolsSharedCatalog(t *testing.T) {
	shared := newWebCatalogFixture(t, false, true)
	personal := newWebCatalogFixture(t, false, true)
	personal.put("echo", "account-only", "text", false)
	empty := newWebCatalogFixture(t, false, true)
	empty.srv.RemoveTools("echo")
	destructive := true
	shared.srv.AddTool(&mcp.Tool{
		Name: "rename", Description: "Rename a record",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
		InputSchema: map[string]any{
			"type": "object", "examples": []any{"private-example"},
			"properties": map[string]any{
				"label":   map[string]any{"type": []string{"string", "null"}, "description": "New label", "default": "private-default", "enum": []string{"private-value"}},
				"options": map[string]any{"type": "object", "properties": map[string]any{"hidden": map[string]any{"const": "private-const"}}},
			},
			"required": []string{"label"},
		},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		shared.calls.Add(1)
		return &mcp.CallToolResult{}, nil
	})
	shared.put("echo", "shared tool", "text", true)
	endpoint := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		if r.Header.Get("Authorization") == "Bearer private-owner" {
			return personal.srv
		}
		return shared.srv
	}, nil))
	t.Cleanup(endpoint.Close)
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		c.MCPClientStore = filepath.Join(t.TempDir(), "mcp.json")
	})
	h.armUsers(map[string]userRecord{"alice": {Username: "alice", Token: aliceToken, Admin: true}})
	h.mgr.ReconcileMCP(context.Background(), mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{
		"remote": {URL: endpoint.URL, BearerToken: "private-main"},
		"empty":  {URL: empty.url},
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.mgr.mcpPool.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	alice := identity.LocalScope("alice")
	h.mgr.SetMCPUserTokens(func() map[identity.Scope]map[string]string {
		return map[identity.Scope]map[string]string{alice: {"remote": "private-owner"}}
	})
	ownerPool := h.mgr.poolFor(&alice)
	if err := ownerPool.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	waitCatalog(t, ownerPool, catalogHas("mcp_remote_echo", "account-only"))
	lists := func() int64 { return shared.lists.Load() + personal.lists.Load() + empty.lists.Load() }
	before := lists()
	get := func(name string) mcpServerEntry {
		t.Helper()
		resp := h.doAs(aliceToken, http.MethodGet, mcpToolsPath+"?name="+name, "")
		defer resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected response status=%d cache=%s", resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"account-only", "private-", endpoint.URL, empty.url, "last_error", "instructions", "default", "examples", "const", "enum"} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("unexpected field in %q response: %s", name, forbidden)
			}
		}
		var entry mcpServerEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Name != name || entry.State != mcpclient.StateConnected || entry.Tools == nil || !strings.Contains(string(raw), `"catalog_stale":false`) {
			t.Fatalf("unexpected catalog %s", raw)
		}
		return entry
	}
	if got := get("empty"); len(got.Tools) != 0 {
		t.Fatal("empty server received another server's tools")
	}
	tools := get("remote").Tools
	if len(tools) != 2 {
		t.Fatalf("wrong server catalog: %+v", tools)
	}
	byName := map[string]mcpToolEntry{}
	for _, tool := range tools {
		if tool.Server != "remote" || tool.WireName != "mcp_remote_"+tool.Name {
			t.Fatal("wrong wire name or origin")
		}
		byName[tool.Name] = tool
	}
	expected := map[string]any{
		"type": "object", "required": []any{"label"},
		"properties": map[string]any{
			"label":   map[string]any{"type": []any{"string", "null"}, "description": "New label"},
			"options": map[string]any{"type": "object"},
		},
	}
	if !byName["echo"].ReadOnly || !byName["rename"].Destructive || !reflect.DeepEqual(byName["rename"].InputSchema, expected) {
		t.Fatalf("wrong tool projection: %+v", tools)
	}
	h.expect(aliceToken, http.MethodGet, mcpToolsPath+"?name=missing", "", http.StatusNotFound)
	h.expect(aliceToken, http.MethodGet, mcpToolsPath+"?name=owner:"+subjectShort(alice.SubjectID)+":remote", "", http.StatusNotFound)
	if lists() != before || shared.calls.Load()+personal.calls.Load()+empty.calls.Load() != 0 {
		t.Fatal("catalog inspection contacted the upstream MCP service")
	}
	// The regular pool projection must still expose its original schema.
	catalogs := h.mgr.mcpPool.Catalogs(map[string]bool{"remote": true})
	raw, _ := json.Marshal(mcpServerEntryOf(catalogs[0]))
	if !strings.Contains(string(raw), "private-default") {
		t.Fatal("inspection changed the canonical tool schema")
	}
}

func TestMCPClientToolsStaleProjection(t *testing.T) {
	c := mcpclient.ServerCatalog{Status: mcpclient.Status{Name: "down", State: mcpclient.StateDisconnected, CatalogStale: true, LastError: "internal details", Instructions: "private instructions"}}
	c.Tools = append(c.Tools, mcpToolForTest(t, "down", "cached"))
	e := mcpServerEntryOf(c)
	if e.LastError != "" || !e.CatalogStale || e.State != mcpclient.StateDisconnected || len(e.Tools) != 1 {
		t.Fatalf("stale snapshot not projected safely: %+v", e)
	}
}
