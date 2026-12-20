package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
)

func TestMCPEventSourceConfigLifecycle(t *testing.T) {
	for _, tc := range []string{"disabled", "default_transport", "legacy_default_transport"} {
		t.Run(tc, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mcp.json")
			h := newMultiuserHarness(t, func(int) (llm.Response, error) { return llm.Response{}, nil }, func(c *Config) { c.MCPClientStore = path })
			s := h.psrv
			s.auth.mu.Lock()
			s.auth.path = filepath.Join(t.TempDir(), "users.json")
			s.auth.mu.Unlock()
			cfg := mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"a": {URL: "https://a.invalid/mcp", Transport: "streamable"}, "b": {URL: "https://b.invalid/mcp"}}}
			if tc == "legacy_default_transport" {
				cfg.Servers["a"].Headers = map[string]string{"Accept-Language": "en", "X-Tenant": "finance"}
			}
			save := func() {
				t.Helper()
				if err := mcpclient.Save(path, cfg); err != nil {
					t.Fatal(err)
				}
			}
			save()
			grant, err := s.newMCPEventGrant("alice", "a", "operator")
			if err != nil {
				t.Fatal(err)
			}
			if tc == "legacy_default_transport" {
				// This is the exact pre-normalization representation of this config.
				key, err := s.events.identityKey()
				if err != nil {
					t.Fatal(err)
				}
				h := hmac.New(sha256.New, key)
				_ = json.NewEncoder(h).Encode([]any{"a", "operator", grant.AccountID, "", []string(nil), "https://a.invalid/mcp", "streamable", "", "", cfg.Servers["a"].Headers, map[string]string(nil), ""})
				grant.SourceFingerprint = hex.EncodeToString(h.Sum(nil))
			}
			db, err := s.mgr.taskRuns.database(true)
			if err != nil {
				t.Fatal(err)
			}
			grant, err = db.MCPCreateEventGrant(grant, "admin")
			if err != nil {
				t.Fatal(err)
			}
			disabled := false
			if tc == "legacy_default_transport" {
				if err = s.events.prepareSourceEdit(); err != nil {
					t.Fatal(err)
				}
				cfg.Servers["a"].Headers = map[string]string{"accept-language": "zh", "x-tenant": "finance"}
			}
			if tc == "disabled" {
				cfg.Servers["a"].Enabled = &disabled
			} else {
				cfg.Servers["b"].Enabled = &disabled
				cfg.Servers["a"].Transport = ""
			}
			save()
			if err = s.events.reconcileSources(); err != nil {
				t.Fatal(err)
			}
			current, err := db.MCPEventGrant(grant.ID)
			if err != nil || current.Revoked {
				t.Fatalf("%s revoked existing authority (revoked=%v, err=%v)", tc, current.Revoked, err)
			}
			if tc == "legacy_default_transport" {
				renewed, err := s.newMCPEventGrant("alice", "a", "operator")
				if err != nil {
					t.Fatal(err)
				}
				renewed, err = db.MCPCreateEventGrant(renewed, "admin")
				if err != nil || renewed.ID != grant.ID {
					t.Fatalf("normalizing an old grant split its identity: %v", err)
				}
			}
		})
	}
}

// Exercise the operator's config endpoint and the account's real waiting Run.
// Both upstream addresses serve the same durable sequence for reauthorization.
func TestMCPEventSourceToggleAndResumeHTTP(t *testing.T) {
	root := t.TempDir()
	t.Setenv(mcpclient.EnvFile, filepath.Join(root, "mcp.json"))
	source := &eventDiskSource{path: filepath.Join(root, "events.jsonl")}
	source.append(t, eventDiskEntry{"historical", "unsubscribed", false})
	one := httptest.NewServer(source)
	t.Cleanup(one.Close)
	two := httptest.NewServer(source)
	t.Cleanup(two.Close)
	enabled := false
	cfg := mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"incidents": {URL: one.URL, Transport: "streamable"}, "other": {URL: one.URL, Enabled: &enabled}}}
	eventProcessJSON(t, filepath.Join(root, "mcp.json"), cfg)
	eventProcessJSON(t, filepath.Join(root, "users.json"), usersFile{Users: []userRecord{{Username: "alice", Hash: "unused", Token: aliceToken, MCPTokens: map[string]string{"incidents": "upstream-for-alice"}}}})
	p := startEventPogo(t, root)
	addr := p.endpoint
	call := func(bearer, method, path string, body, out any) {
		t.Helper()
		eventProcessRequest(t, addr.URL, bearer, method, path, body, out)
	}
	save := func() { t.Helper(); call(eventProcessAdmin, "PUT", "/api/mcp", cfg, nil) }
	call(eventProcessAdmin, "PUT", eventAdminPath+"/settings", map[string]bool{"enabled": true}, nil)
	grantForm := map[string]string{"username": "alice", "source_name": "incidents", "identity_mode": "account"}
	var grant struct{ ID string }
	call(eventProcessAdmin, "POST", eventAdminPath+"/grants", grantForm, &grant)
	var sub taskqueue.MCPEventSubscription
	call(aliceToken, "POST", eventAccountPath+"/subscriptions", map[string]any{"request_id": "bind", "grant_id": grant.ID, "agent_id": addr.AgentID, "workflow_id": addr.WorkflowID, "version_id": addr.VersionID, "event_name": eventProcessName, "arguments": map[string]string{"team": "finance"}, "mapping": map[string]string{"topic": "/data/ticket/title", "paging": "/data/paging"}}, &sub)
	id := sub.ID
	path := eventAccountPath + "/subscriptions/" + id
	call(aliceToken, "POST", path+"/enable", map[string]int64{"expected_revision": sub.Revision}, nil)
	waitState := func(want string) {
		t.Helper()
		var list struct {
			Subscriptions []taskqueue.MCPEventSubscription
		}
		eventProcessWait(t, func() bool {
			call(aliceToken, "GET", eventAccountPath+"/subscriptions", nil, &list)
			return len(list.Subscriptions) == 1 && list.Subscriptions[0].ID == id && list.Subscriptions[0].State == want
		}, func() any { return list })
	}
	waitEvent := func(event, status string) taskqueue.MCPEventLog {
		t.Helper()
		var hist struct{ History []taskqueue.MCPEventLog }
		var entry taskqueue.MCPEventLog
		eventProcessWait(t, func() bool {
			call(aliceToken, "GET", path+"/history", nil, &hist)
			for _, row := range hist.History {
				if row.EventID == event && row.Kind == "admitted" && row.RunStatus == status {
					entry = row
					return true
				}
			}
			return false
		}, func() any { return hist })
		return entry
	}
	waitState("active")
	a := eventDiskEntry{"A", "first", false}
	source.append(t, a)
	active := waitEvent("A", "waiting_confirmation")
	cfg.Servers["other"].Enabled = nil
	cfg.Servers["incidents"].Transport = ""
	cfg.Servers["incidents"].Headers = map[string]string{"Accept-Language": "zh", "User-Agent": "Pogo modified UI"}
	save()
	waitState("active")
	if n := len(source.streams(t)); n != 1 {
		t.Fatalf("editing unrelated source reopened stream: %d", n)
	}
	cfg.Servers["incidents"].Enabled = &enabled
	save()
	waitState("source_disabled")
	call(aliceToken, "POST", "/api/apps/"+addr.AgentID+"/agent-workflows/confirm", map[string]string{"action": "confirm", "step_id": "review", "workflow_id": addr.WorkflowID, "run_id": active.RunID, "request_id": "approve-during-source-pause"}, nil)
	waitEvent("A", "completed")
	b := eventDiskEntry{"B", "during pause", false}
	source.append(t, a, b)
	cfg.Servers["incidents"].Enabled = nil
	save()
	waitEvent("B", "waiting_confirmation")
	retained := waitEvent("A", "completed")
	if retained.RunID != active.RunID || retained.Duplicates != 1 {
		t.Fatalf("re-enable lost receipt: %+v", retained)
	}
	cfg.Servers["incidents"].URL = two.URL
	save()
	waitState("requires_auth")
	source.append(t, eventDiskEntry{"C", "requires explicit grant", false})
	var replacement struct{ ID string }
	call(eventProcessAdmin, "POST", eventAdminPath+"/grants", grantForm, &replacement)
	if replacement.ID == grant.ID {
		t.Fatal("new upstream reused invalidated grant")
	}
	waitEvent("C", "waiting_confirmation")
	// Account-specific tokens are loaded from users.json when Pogo starts.
	// Preserve the existing account incarnation and rotate only its credential.
	p.kill()
	usersPath := filepath.Join(root, "users.json")
	busers, err := os.ReadFile(usersPath)
	if err != nil {
		t.Fatal(err)
	}
	var uf usersFile
	if err = json.Unmarshal(busers, &uf); err != nil {
		t.Fatal(err)
	}
	for i := range uf.Users {
		if uf.Users[i].Username == "alice" {
			uf.Users[i].MCPTokens["incidents"] = "upstream-rotated"
		}
	}
	eventProcessJSON(t, usersPath, uf)
	source.mu.Lock()
	source.expectedBearer = "upstream-rotated"
	source.mu.Unlock()
	p = startEventPogo(t, root)
	addr = p.endpoint
	waitState("requires_auth")
	source.append(t, eventDiskEntry{"D", "credential rotated", false})
	call(eventProcessAdmin, "POST", eventAdminPath+"/grants", grantForm, nil)
	waitEvent("D", "waiting_confirmation")
	pos := source.streams(t)
	if !slices.Equal(pos, []string{"<initial>", "2", "4", "5"}) {
		t.Fatalf("source cursor history %v", pos)
	}
	t.Logf("source toggle/reauthorize reused subscription %s with stream cursors %v; A confirmed during pause and duplicated once", id, pos)
}

func TestMCPEventHTTPFingerprintTracksEffectiveEndpointAndCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	t.Setenv(mcpclient.EnvFile, path)
	h := newMultiuserHarness(t, func(int) (llm.Response, error) { return llm.Response{}, nil }, func(c *Config) { c.MCPClientStore = path })
	s := h.psrv
	s.auth.mu.Lock()
	s.auth.path = filepath.Join(t.TempDir(), "users.json")
	s.auth.mu.Unlock()
	c := &mcpclient.ServerConfig{URL: "https://EXAMPLE.invalid:443", Transport: "streamable", Headers: map[string]string{"Accept-Language": "en", "User-Agent": "client one", "X-Tenant": "finance", "X-Secret": "key-A"}, BearerToken: "identity-A"}
	save := func() {
		t.Helper()
		if err := mcpclient.Save(path, mcpclient.Config{Servers: map[string]*mcpclient.ServerConfig{"src": c}}); err != nil {
			t.Fatal(err)
		}
	}
	save()
	g, e := s.newMCPEventGrant("alice", "src", "operator")
	if e != nil {
		t.Fatal(e)
	}
	db, e := s.mgr.taskRuns.database(true)
	if e != nil {
		t.Fatal(e)
	}
	g, e = db.MCPCreateEventGrant(g, "admin")
	if e != nil {
		t.Fatal(e)
	}
	c.URL = "https://example.invalid/"
	c.Transport = ""
	c.Headers = map[string]string{"accept-language": "zh", "user-agent": "client two", "x-tenant": "finance", "X-Secret": "key-A"}
	save()
	if e = s.events.reconcileSources(); e != nil {
		t.Fatal(e)
	}
	row, e := db.MCPEventGrant(g.ID)
	if e != nil || row.Revoked {
		t.Fatalf("cosmetic HTTP settings revoked an active grant: %v", e)
	}
	for _, field := range []string{"x-tenant", "X-Secret", "bearer"} {
		t.Run(field, func(t *testing.T) {
			original := c.Headers[field]
			if field == "bearer" {
				c.BearerToken = "identity-B"
			} else {
				c.Headers[field] = "changed"
			}
			save()
			owner, e := s.grantOwner(g)
			if e != nil {
				t.Fatal(e)
			}
			_, fp, e := s.resolveEventSource(owner, g)
			if e != nil || fp == row.SourceFingerprint {
				t.Fatalf("changed upstream identity %q not fenced: %v", field, e)
			}
			if field == "bearer" {
				c.BearerToken = "identity-A"
			} else {
				c.Headers[field] = original
			}
			save()
		})
	}
}
