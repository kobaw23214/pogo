package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
)

func TestMCPEventAPIErrorsAndSourceImpact(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "mcp.json")
	t.Setenv(mcpclient.EnvFile, path)
	var unavailable atomic.Int32
	source := &eventDiskSource{path: filepath.Join(root, "upstream-log.jsonl")}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status := unavailable.Load(); status != 0 {
			http.Error(w, "DO_NOT_ECHO", int(status))
			return
		}
		source.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg := mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"incidents": {URL: srv.URL}}}
	eventProcessJSON(t, path, cfg)
	eventProcessJSON(t, filepath.Join(root, "users.json"), usersFile{Users: []userRecord{{Username: "alice", Hash: "unused", Token: aliceToken, MCPTokens: map[string]string{"incidents": "upstream-for-alice"}}}})
	p := startEventPogo(t, root)
	addr := p.endpoint
	admin := func(method, path string, body, out any) {
		eventProcessRequest(t, addr.URL, eventProcessAdmin, method, eventAdminPath+path, body, out)
	}
	call := func(method, path string, body, out any) {
		eventProcessRequest(t, addr.URL, aliceToken, method, eventAccountPath+path, body, out)
	}
	checkError := func(t *testing.T, path, method string, body any, status int, code, field string) {
		t.Helper()
		raw, e := json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
		req, e := http.NewRequestWithContext(t.Context(), method, addr.URL+path, bytes.NewReader(raw))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		req.Header.Set("Content-Type", "application/json")
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		b, e := io.ReadAll(resp.Body)
		if e != nil {
			t.Fatal(e)
		}
		var got struct{ Error, Code, Field string }
		if resp.StatusCode != status || json.Unmarshal(b, &got) != nil || got.Code != "mcp_event_"+code || got.Field != field || got.Error == "" || strings.Contains(string(b), "DO_NOT_ECHO") {
			t.Errorf("%s %s returned %d %s, want %d %s field %q without raw data", method, path, resp.StatusCode, b, status, code, field)
		}
	}
	checkError(t, eventAdminPath+"/settings", "GET", nil, 403, "forbidden", "")
	checkError(t, eventAccountPath+"/subscriptions/missing/history", "GET", nil, 404, "unavailable", "")
	admin("PUT", "/settings", map[string]bool{"enabled": true}, nil)
	var grant struct{ ID string }
	admin("POST", "/grants", map[string]string{"username": "alice", "source_name": "incidents", "identity_mode": "account"}, &grant)
	form := func() map[string]any {
		return map[string]any{"request_id": "api-contract", "grant_id": grant.ID, "agent_id": addr.AgentID, "workflow_id": addr.WorkflowID, "version_id": addr.VersionID, "event_name": eventProcessName, "arguments": map[string]string{"team": "finance"}, "mapping": map[string]string{"topic": "/data/ticket/title", "paging": "/data/paging"}}
	}
	for _, tc := range []struct {
		name        string
		update      func(map[string]any)
		status      int
		code, field string
	}{
		{"argument schema", func(q map[string]any) { q["arguments"] = map[string]any{"team": []string{"DO_NOT_ECHO"}} }, 400, "arguments", ""},
		{"argument JSON", func(q map[string]any) { delete(q, "arguments"); q["arguments_text"] = "DO_NOT_ECHO" }, 400, "arguments", ""},
		{"unknown raw field", func(q map[string]any) { q["DO_NOT_ECHO"] = true }, 400, "invalid", ""},
		{"unpublished version", func(q map[string]any) { q["version_id"] = "DO_NOT_ECHO" }, 409, "version", ""},
		{"stale event name", func(q map[string]any) { q["event_name"] = "DO_NOT_ECHO" }, 400, "unavailable", ""},
		{"missing mapping", func(q map[string]any) { q["mapping"] = map[string]string{"topic": "/data/ticket/title"} }, 400, "mapping", "paging"},
		{"pointer invalid", func(q map[string]any) { q["mapping"].(map[string]string)["topic"] = "/DO_NOT_ECHO" }, 400, "mapping", "topic"},
		{"untrusted target key", func(q map[string]any) { q["mapping"].(map[string]string)["DO_NOT_ECHO"] = "/data" }, 400, "mapping", ""},
		{"sample schema", func(q map[string]any) {
			q["sample"] = map[string]any{"name": eventProcessName, "eventId": "preview", "data": map[string]any{"ticket": "DO_NOT_ECHO"}}
		}, 400, "payload", ""},
		{"sample field type", func(q map[string]any) {
			q["sample"] = map[string]any{"name": eventProcessName, "eventId": "preview", "data": map[string]any{"paging": false, "ticket": map[string]any{"title": map[string]any{"DO_NOT_ECHO": true}}}}
		}, 400, "mapping", "topic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := form()
			tc.update(q)
			checkError(t, eventAccountPath+"/preview", "POST", q, tc.status, tc.code, tc.field)
		})
	}
	unavailable.Store(503)
	checkError(t, eventAccountPath+"/sources/"+grant.ID+"/types", "GET", nil, 502, "network", "")
	unavailable.Store(403)
	checkError(t, eventAccountPath+"/sources/"+grant.ID+"/types", "GET", nil, 502, "forbidden", "")
	unavailable.Store(0)
	var sub taskqueue.MCPEventSubscription
	call("POST", "/subscriptions", form(), &sub)
	checkError(t, eventAccountPath+"/subscriptions/"+sub.ID+"/pause", "POST", map[string]int64{"expected_revision": sub.Revision + 10}, 409, "conflict", "")
	var settings struct {
		SourceBindings map[string]int `json:"source_bindings"`
		Grants         []struct {
			Disabled *bool `json:"source_disabled"`
		}
	}
	admin("GET", "/settings", nil, &settings)
	if settings.SourceBindings["incidents"] != 1 || len(settings.Grants) != 1 || settings.Grants[0].Disabled == nil || *settings.Grants[0].Disabled {
		t.Errorf("initial settings: %+v", settings)
	}
	enabled := false
	cfg.Servers["incidents"].Enabled = &enabled
	eventProcessRequest(t, addr.URL, eventProcessAdmin, "PUT", "/api/mcp", cfg, nil)
	admin("GET", "/settings", nil, &settings)
	var mine struct {
		Sources []struct {
			Disabled bool `json:"source_disabled"`
		}
		SourceBindings map[string]int `json:"source_bindings"`
	}
	call("GET", "/sources", nil, &mine)
	if settings.SourceBindings["incidents"] != 1 || len(settings.Grants) != 1 || settings.Grants[0].Disabled == nil || !*settings.Grants[0].Disabled || len(mine.Sources) != 1 || !mine.Sources[0].Disabled || mine.SourceBindings != nil {
		t.Errorf("disabled source settings %+v account %+v", settings, mine)
	}
}
