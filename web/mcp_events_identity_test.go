package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpclient"
)

func TestMCPEventGrantSealsAccountAndEffectiveSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	h := newMultiuserHarness(t, func(int) (llm.Response, error) { return llm.Response{}, nil }, func(c *Config) { c.MCPClientStore = path })
	s := h.psrv
	s.auth.mu.Lock()
	s.auth.path = filepath.Join(t.TempDir(), "users.json")
	alice := s.auth.users["alice"]
	alice.MCPTokens = map[string]string{"tracker": "user-A"}
	s.auth.users["alice"] = alice
	s.auth.mu.Unlock()
	cfg := mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"tracker": {URL: "https://tracker.invalid/mcp", BearerToken: "service"}}}
	if e := mcpclient.Save(path, cfg); e != nil {
		t.Fatal(e)
	}
	g, e := s.newMCPEventGrant("alice", "tracker", "account")
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.grantOwner(g)
	if e != nil {
		t.Fatal(e)
	}
	sc, fp, e := s.resolveEventSource(a, g)
	if e != nil || sc.BearerToken != "user-A" || fp != g.SourceFingerprint {
		t.Fatal("account identity resolution failed")
	}
	if _, e = s.newMCPEventGrant("bob", "tracker", "account"); e == nil {
		t.Fatal("missing account credential used machine bearer")
	}
	shared, e := s.newMCPEventGrant("bob", "tracker", "operator")
	if e != nil || shared.SourceFingerprint == fp {
		t.Fatal("explicit service identity was not isolated")
	}
	cfg.Servers["tracker"].Headers = map[string]string{"Authorization": "Bearer machine"}
	if e = mcpclient.Save(path, cfg); e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.resolveEventSource(a, g); e == nil {
		t.Fatal("machine auth header replaced account credential")
	}
	cfg.Servers["tracker"].Headers = nil
	if e = mcpclient.Save(path, cfg); e != nil {
		t.Fatal(e)
	}
	db, e := s.mgr.taskRuns.database(true)
	if e != nil {
		t.Fatal(e)
	}
	saved, e := db.MCPCreateEventGrant(g, "operator")
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(s.auth.path)
	if e != nil {
		t.Fatal(e)
	}
	var file usersFile
	if json.Unmarshal(b, &file) != nil {
		t.Fatal("account identity was not persisted")
	}
	resp := h.doAs(h.token, http.MethodDelete, "/api/accounts/alice", "")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("account deletion status %d", resp.StatusCode)
	}
	old, e := db.MCPEventGrant(saved.ID)
	if e != nil || !old.Revoked {
		t.Fatal("account deletion left the old authorization active")
	}
	s.auth.mu.Lock()
	s.auth.users["alice"] = userRecord{Username: "alice", Hash: "example"}
	s.auth.mu.Unlock()
	next, e := s.eventOwnerForGrant("alice")
	if e != nil {
		t.Fatal(e)
	}
	if next.AccountID == g.AccountID || next.OwnerID != g.OwnerID {
		t.Fatal("recreated identity was not fenced")
	}
	if _, e = s.grantOwner(g); e == nil {
		t.Fatal("new account accepted old grant")
	}
	prev, e := s.hasOldEventAccount(identity.LocalScope("alice"))
	if e != nil || !prev {
		t.Fatal("old event runs would remain visible")
	}
}

func TestMCPEventSourceKeepsStdioOutOfAccountWorkspace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	h := newMultiuserHarness(t, func(int) (llm.Response, error) { return llm.Response{}, nil }, func(c *Config) { c.MCPClientStore = path })
	s := h.psrv
	s.auth.mu.Lock()
	s.auth.path = filepath.Join(t.TempDir(), "users.json")
	s.auth.mu.Unlock()
	if e := mcpclient.Save(path, mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"local": {Command: "false"}}}); e != nil {
		t.Fatal(e)
	}
	var dirs []string
	for _, name := range []string{"alice", "bob"} {
		g, e := s.newMCPEventGrant(name, "local", "operator")
		if e != nil {
			t.Fatal(e)
		}
		owner, e := s.grantOwner(g)
		if e != nil {
			t.Fatal(e)
		}
		cfg, _, e := s.resolveEventSource(owner, g)
		if e != nil {
			t.Fatal(e)
		}
		rel, e := filepath.Rel(s.mgr.cfg.SessionDir, cfg.Cwd)
		if e != nil || !filepath.IsLocal(rel) {
			t.Fatal("stdio cwd is not supervisor-owned")
		}
		dirs = append(dirs, cfg.Cwd)
		if _, e = s.newMCPEventGrant(name, "local", "account"); e == nil {
			t.Fatal("HTTP bearer accepted as stdio identity")
		}
	}
	if dirs[0] == dirs[1] {
		t.Fatal("stdio accounts shared their directory")
	}
}

func TestMCPEventStdioGrantActualChild(t *testing.T) {
	if os.Getenv("POGO_TEST_EVENT_STDIO") == "1" {
		// This branch runs as the actual bound MCP child. It reports its cwd
		// through the catalog and speaks the same framed push protocol as a peer.
		cwd, e := os.Getwd()
		if e != nil {
			os.Exit(1)
		}
		rd := json.NewDecoder(os.Stdin)
		wr := json.NewEncoder(os.Stdout)
		for {
			var q struct {
				ID     string
				Method string
			}
			if rd.Decode(&q) != nil {
				os.Exit(0)
			}
			var result map[string]any
			switch q.Method {
			case "server/discover":
				result = map[string]any{"resultType": "complete", "supportedVersions": []string{"2026-07-28"}, "capabilities": map[string]any{"extensions": map[string]any{"io.modelcontextprotocol/events": map[string]any{}}}}
			case "events/list":
				schema := map[string]string{"type": "object"}
				result = map[string]any{"resultType": "complete", "events": []any{map[string]any{"name": "notice", "description": cwd, "inputSchema": schema, "payloadSchema": schema, "delivery": []string{"push"}}}}
			case "events/stream":
				wr.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/events/active", "params": map[string]any{"cursor": "startup", "heartbeatMs": 3000, "_meta": map[string]any{"io.modelcontextprotocol/subscriptionId": q.ID}}})
				continue
			case "notifications/cancelled":
				os.Exit(0)
			default:
				os.Exit(2)
			}
			if wr.Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": result}) != nil {
				os.Exit(3)
			}
		}
	}
	path := filepath.Join(t.TempDir(), "mcp.json")
	h := newMultiuserHarness(t, func(int) (llm.Response, error) { return llm.Response{}, nil }, func(c *Config) { c.MCPClientStore = path })
	s := h.psrv
	s.auth.mu.Lock()
	s.auth.path = filepath.Join(t.TempDir(), "users.json")
	s.auth.mu.Unlock()
	binary, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cfg := mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"child": {Command: "./" + filepath.Base(binary), Cwd: filepath.Dir(binary), Args: []string{"-test.run=^TestMCPEventStdioGrantActualChild$"}, Env: map[string]string{"POGO_TEST_EVENT_STDIO": "1"}}}}
	if e = mcpclient.Save(path, cfg); e != nil {
		t.Fatal(e)
	}
	g, e := s.newMCPEventGrant("alice", "child", "operator")
	if e != nil {
		t.Fatal(e)
	}
	db, e := s.mgr.taskRuns.database(true)
	if e != nil {
		t.Fatal(e)
	}
	g, e = db.MCPCreateEventGrant(g, "operator")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.MCPSetEventEnabled(true, "operator"); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	c, owner, e := s.events.open(ctx, g)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if e = c.Discover(ctx); e != nil {
		t.Fatal(e)
	}
	list, e := c.List(ctx)
	if e != nil || len(list) != 1 {
		t.Fatalf("catalog=%v err=%v", list, e)
	}
	selected, _, e := s.resolveEventSource(owner, g)
	if e != nil {
		t.Fatal(e)
	}
	expected, e := filepath.EvalSymlinks(selected.Cwd)
	if e != nil {
		t.Fatal(e)
	}
	actual, e := filepath.EvalSymlinks(list[0].Description)
	if e != nil || expected != actual {
		t.Fatalf("child cwd %q expected %q", actual, expected)
	}
	gotActive := errors.New("test received correlated active")
	e = c.Stream(ctx, list[0], nil, nil, func(f mcpclient.EventFrame) error {
		if f.Kind == "active" && f.Cursor != nil && *f.Cursor == "startup" {
			return gotActive
		}
		return errors.New("unexpected frame")
	})
	if !errors.Is(e, gotActive) {
		t.Fatalf("push stream: %v", e)
	}
}
