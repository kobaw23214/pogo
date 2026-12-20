package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const runtimeEnvironmentPath = "/api/runtime/environment"

func readRuntimeEnvironment(t *testing.T, res *http.Response, wantStatus string) runtimeEnvironment {
	t.Helper()
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("inventory HTTP %d, cache policy %q", res.StatusCode, res.Header.Get("Cache-Control"))
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private-fixture", testPluginEntry().Ref, "/opt/venv/", "/usr/bin/"} {
		if strings.Contains(string(body), forbidden) {
			t.Fatal("inventory exposed private metadata")
		}
	}
	var result runtimeEnvironment
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if result.PluginStatus != wantStatus || result.CheckedAt.IsZero() {
		t.Fatalf("expected %s with a check time, got %s at %v", wantStatus, result.PluginStatus, result.CheckedAt)
	}
	var command, library bool
	for _, item := range result.Entries {
		switch item.Container {
		case "pogo-base":
			command = command || item.Kind == "command" && item.Name == "clickhouse-client" && strings.Contains(item.Keywords, "ck")
			library = library || item.Kind == "python" && item.Name == "python-docx"
		case "pogo-plugin-runtime":
			if wantStatus == "offline" || wantStatus == "disabled" || item.Kind != "command" {
				t.Fatalf("unexpected plugin tool in %s inventory", wantStatus)
			}
		default:
			t.Errorf("unrecognized container %q", item.Container)
		}
	}
	if !command || !library {
		t.Fatal("missing local commands or Python libraries")
	}
	return result
}

func TestRuntimeEnvironmentAdminAndRefresh(t *testing.T) {
	t.Setenv("POGO_PLUGIN_SOCKET", "")
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")))
	h.armUsers(map[string]userRecord{
		"alice": {Username: "alice", Token: aliceToken, Admin: true},
		"bob":   {Username: "bob", Token: bobToken},
	})
	for _, route := range []struct{ method, path string }{
		{"GET", runtimeEnvironmentPath}, {"POST", runtimeEnvironmentPath + "/refresh"},
	} {
		res := h.doAs(bobToken, route.method, route.path, "")
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s as non-admin returned HTTP %d", route.path, res.StatusCode)
		}
	}
	get := func() runtimeEnvironment {
		return readRuntimeEnvironment(t, h.doAs(aliceToken, "GET", runtimeEnvironmentPath, ""), "disabled")
	}
	before := get()
	if !get().CheckedAt.Equal(before.CheckedAt) {
		t.Fatal("ordinary GET forced a new scan")
	}
	fresh := readRuntimeEnvironment(t, h.doAs(aliceToken, "POST", runtimeEnvironmentPath+"/refresh", ""), "disabled")
	if !fresh.CheckedAt.After(before.CheckedAt) || !get().CheckedAt.Equal(fresh.CheckedAt) {
		t.Fatal("refresh did not replace the cached snapshot")
	}
}

func TestRuntimeEnvironmentPluginTools(t *testing.T) {
	testPluginSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dependencies" || r.Method != "POST" {
			t.Errorf("unexpected runtime request %s %s", r.Method, r.URL.Path)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(body), testPluginEntry().Ref) || strings.Contains(string(body), "private-fixture-key") {
			t.Error("inventory should send installed references without credentials")
		}
		writeJSON(w, 200, map[string]any{
			"system": []pluginDependency{
				{Name: "node", Kind: "system", Version: "24.0.1", Status: "ready", Detail: "/private-fixture/path"},
				{Name: "jq", Kind: "system", Version: "1.7.1", Status: "install"},
				{Name: "rg", Kind: "system", Version: "14.1.1", Status: "install"},
				{Name: "ffmpeg", Kind: "system", Status: "missing"},
				{Name: "/private-fixture/tool", Kind: "system", Status: "ready"},
				{Name: "private-fixture-sdk", Kind: "sdk", Status: "ready"},
			},
			"plugins": []any{
				map[string]any{"id": "private-fixture-id", "dependencies": []pluginDependency{
					{Name: "node", Kind: "system", Version: "24.0.1", Status: "ready"},
					{Name: "rg", Kind: "system", Version: "14.1.0", Status: "ready"},
					{Name: "rg", Kind: "system", Version: "/private-fixture/version", Status: "ready"},
					{Name: "jq", Kind: "npm", Version: "2.0.0", Status: "ready"},
					{Name: "private-fixture-tool", Kind: "system", Version: "42", Status: "ready"},
				}},
			},
		})
	})
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	e := testPluginEntry()
	e.Config = map[string]any{"key": "private-fixture-key"}
	if err := h.mgr.plugins.commit(e.ID, &e); err != nil {
		t.Fatal(err)
	}
	result := readRuntimeEnvironment(t, h.do("GET", runtimeEnvironmentPath, ""), "ready")
	rows := map[string]runtimeItem{}
	for _, row := range result.Entries {
		if row.Container == pluginContainer {
			if _, seen := rows[row.Name]; seen {
				t.Fatalf("duplicate plugin row %q", row.Name)
			}
			rows[row.Name] = row
		}
	}
	if got := rows["node"]; len(rows) != 4 || !got.Installed || got.Private || got.Version != "24.0.1" {
		t.Fatalf("unexpected built-in tools: %+v", rows)
	}
	if got := rows["jq"]; got.Installed || got.Private || got.Version != "" || got.AvailableVersion != "1.7.1" {
		t.Fatalf("installable tool reported as installed: %+v", got)
	}
	if got := rows["rg"]; !got.Installed || !got.Private || got.Version != "14.1.0" {
		t.Fatalf("missing private version: %+v", got)
	}
	if got := rows["ffmpeg"]; got.Name == "" || got.Installed || got.AvailableVersion != "" {
		t.Fatalf("wrong missing-tool state: %+v", got)
	}
}

func TestRuntimeEnvironmentPluginFailures(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		code         int
		body         string
	}{
		{"unavailable", "offline", 503, `{"error":"private-fixture-rpc"}`},
		{"incomplete", "offline", 200, `{"system":[]}`},
		{"partial", "partial", 200, `{"system":[{"name":"jq","kind":"system","status":"install","version":"1.7.1"}],"plugins":[{"error":"private-fixture-plugin","dependencies":[{"name":"jq","kind":"system","status":"ready","version":"1.7.1"}]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testPluginSocket(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			})
			h := newHarness(t, scriptedTurns(textTurn("unused")))
			result := readRuntimeEnvironment(t, h.do("GET", runtimeEnvironmentPath, ""), tc.status)
			if tc.status == "partial" {
				var found bool
				for _, row := range result.Entries {
					if row.Container == pluginContainer && row.Name == "jq" {
						found = !row.Installed && row.AvailableVersion == "1.7.1"
					}
				}
				if !found {
					t.Fatal("one failed plugin must not suppress system tools or claim a private install")
				}
			}
		})
	}
}
