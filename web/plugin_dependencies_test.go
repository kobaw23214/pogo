package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestPluginDependencyWorkflow(t *testing.T) {
	// A package large enough to exercise the separate export response budget.
	zip := strings.Repeat("YWJj", 600<<10)
	e := testPluginEntry()
	dep := []pluginDependency{{Name: "lib", Kind: "npm", Range: "^1", Version: "1.0.0", Status: "bundled"}}
	testPluginSocket(t, func(w http.ResponseWriter, r *http.Request) {
		var q map[string]any
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&q) != nil {
			t.Error("expected runtime POST")
			return
		}
		require := func(want map[string]any) {
			if !reflect.DeepEqual(q, want) {
				t.Errorf("unexpected request fields to %s", r.URL.Path)
			}
		}
		switch r.URL.Path {
		case "/inspect":
			require(map[string]any{"source": "zip", "zip": zip})
			writeJSON(w, 200, map[string]any{"id": e.ID, "version": e.Version, "offline": true, "dependencies": dep, "ref": e.Ref})
		case "/install":
			require(map[string]any{"source": "zip", "zip": zip, "registry": "offline", "install_system": true})
			writeJSON(w, 200, e)
		case "/dependencies":
			require(map[string]any{"plugins": []any{map[string]any{"id": e.ID, "version": e.Version, "ref": e.Ref}}})
			writeJSON(w, 200, map[string]any{
				"plugins": []any{map[string]any{"id": e.ID, "version": e.Version, "dependencies": dep, "ref": e.Ref}},
				"system":  []pluginDependency{{Name: "node", Kind: "system", Version: "24", Status: "ready"}},
			})
		case "/export":
			require(map[string]any{"ref": e.Ref})
			writeJSON(w, 200, map[string]any{"zip": zip, "ref": e.Ref, "config": "private"})
		default:
			t.Errorf("unexpected runtime call to %s", r.URL.Path)
		}
	})
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	read := func(method, action, body string) string {
		t.Helper()
		res := h.do(method, "/api/plugins/"+action, body)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: HTTP %d, read error %v", action, res.StatusCode, err)
		}
		result := string(data)
		if strings.Contains(result, e.Ref) || strings.Contains(result, "private") {
			t.Fatalf("%s leaked private metadata", action)
		}
		return result
	}
	inspection := read("POST", "inspect", `{"source":"zip","zip":"`+zip+`"}`)
	if !strings.Contains(inspection, `"offline":true`) || !strings.Contains(inspection, `"status":"bundled"`) || h.mgr.plugins.currentRevision() != 0 {
		t.Fatal("inspection lost metadata or changed the registry")
	}
	h.post("/api/plugins/install", `{"source":"zip","zip":"`+zip+`","registry":"offline","install_system":true}`, 200)
	h.post("/api/plugins/configure", `{"id":"sample","revision":1,"config":{"key":"private"}}`, 200)
	inventory := read("GET", "dependencies", "")
	if !strings.Contains(inventory, `"name":"node"`) || !strings.Contains(inventory, `"name":"lib"`) {
		t.Fatal("incomplete dependency inventory")
	}
	h.post("/api/plugins/export", `{"id":"sample","revision":1}`, 409)
	h.post("/api/plugins/export", `{"id":"other","revision":2}`, 409)
	if export := read("POST", "export", `{"id":"sample","revision":2}`); strings.TrimSpace(export) != `{"zip":"`+zip+`"}` {
		t.Fatal("expected an archive with no extra fields")
	}
	if h.mgr.plugins.currentRevision() != 2 {
		t.Fatal("listing or exporting modified the plugin")
	}
}

func TestPluginDependencyInvalidInput(t *testing.T) {
	testPluginSocket(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected call to %s", r.URL.Path)
	})
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	for _, body := range []string{
		`{"source":"npm","zip":"YWJj"}`, `{"source":"zip","zip":""}`,
		`{"source":"zip","zip":"YWJj","install_system":true}`,
		`{"source":"zip","zip":"YWJj"} {}`,
	} {
		h.post("/api/plugins/inspect", body, 400)
	}
	for _, body := range []string{
		`{"source":"zip","zip":"YWJj","registry":"https://example.org"}`,
		`{"source":"npm","spec":"sample","registry":"offline"}`,
		`{"source":"github","spec":"sample","registry":"offline"}`,
		`{"source":"zip","zip":"YWJj","install_system":"true"}`,
	} {
		h.post("/api/plugins/install", body, 400)
	}
	h.post("/api/plugins/export", `{"id":"sample","revision":1,"ref":"abc"}`, 400)
	req := httptest.NewRequest("POST", "/api/plugins/install", strings.NewReader(`{"source":"zip","zip":"YWJj"}`))
	req.ContentLength = pluginZipBodyLimit + 1
	if readPluginRequest(httptest.NewRecorder(), req, &pluginInstall{}, pluginZipBodyLimit) {
		t.Fatal("accepted oversized upload")
	}
	for _, bad := range []string{"!", "====", "YWJj\n", "YX==", "YQ==YQ==", "////!"} {
		if validPluginZip(bad) {
			t.Errorf("invalid archive encoding %q accepted", bad)
		}
	}
}

func TestPluginDependencyBadRuntimeResult(t *testing.T) {
	testPluginSocket(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/install":
			var q pluginInstall
			if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.Registry != "npmmirror" {
				t.Error("registry choice not forwarded")
			}
			writeJSON(w, 200, testPluginEntry())
		case "/export":
			writeJSON(w, 200, map[string]string{"zip": "invalid"})
		default:
			writeJSON(w, 200, map[string]any{"info": "missing inventory"})
		}
	})
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	h.post("/api/plugins/install", `{"source":"zip","zip":"YWJj","registry":"npmmirror"}`, 200)
	h.post("/api/plugins/inspect", `{"source":"zip","zip":"YWJj"}`, 502)
	h.post("/api/plugins/export", `{"id":"sample","revision":1}`, 502)
	res := h.do("GET", "/api/plugins/dependencies", "")
	res.Body.Close()
	if res.StatusCode != 502 {
		t.Fatalf("invalid inventory returned %d", res.StatusCode)
	}
}

func TestPluginDependencyUnavailable(t *testing.T) {
	t.Setenv("POGO_PLUGIN_SOCKET", "")
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	h.post("/api/plugins/inspect", `{"source":"zip","zip":"YWJj"}`, 503)
	h.post("/api/plugins/export", `{"id":"sample","revision":1}`, 503)
	res := h.do("GET", "/api/plugins/dependencies", "")
	res.Body.Close()
	if res.StatusCode != 503 {
		t.Fatalf("dependencies without runtime returned %d", res.StatusCode)
	}
}
