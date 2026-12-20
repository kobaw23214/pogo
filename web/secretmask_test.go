package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpclient"
)

// ── The rules ───────────────────────────────────────────────────────────────

func TestSensitiveNames(t *testing.T) {
	for _, name := range []string{
		"Authorization", "authorization", "Proxy-Authorization", "Cookie", "X-Api-Key", "x-api_key",
		"GITHUB_TOKEN", "OPENAI_API_KEY", "DB_PASSWORD", "AWS_SECRET_ACCESS_KEY", "X-Auth-Token", "Session-Id",
	} {
		if !sensitiveName(name) {
			t.Errorf("sensitiveName(%q) = false", name)
		}
	}
	for _, name := range []string{"X-DashScope-SSE", "Content-Type", "X-Request-Id", "DEBUG", "PORT", "NODE_ENV", "Accept"} {
		if sensitiveName(name) {
			t.Errorf("sensitiveName(%q) = true", name)
		}
	}
	// A whole-name rule for query parameters, JSON keys and assignments: a
	// word inside another word is not a credential.
	for _, name := range []string{"token", "api_key", "apikey", "key", "access_token", "client_secret", "sig", "X_API_KEY", "db-password"} {
		if !sensitiveKey(name) {
			t.Errorf("sensitiveKey(%q) = false", name)
		}
	}
	for _, name := range []string{"keyword", "max_tokens", "tokenizer", "monkey", "author", "page", "q"} {
		if sensitiveKey(name) {
			t.Errorf("sensitiveKey(%q) = true", name)
		}
	}
}

func TestReferenceOnly(t *testing.T) {
	for value, want := range map[string]bool{
		"$GITHUB_TOKEN":         true,
		"${GITHUB_TOKEN}":       true,
		"Bearer $TOKEN":         true,
		"Bearer ${TOKEN}":       true,
		"Bearer sk-live-123":    false,
		"sk-live-123":           false,
		"":                      false,
		"prefix-$TOKEN-suffix":  false,
		"Bearer $TOKEN and sk1": false,
	} {
		if got := referenceOnly(value); got != want {
			t.Errorf("referenceOnly(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestMaskAndRestoreURL(t *testing.T) {
	cases := []struct{ raw, masked string }{
		{"https://mcp.example.com/mcp", "https://mcp.example.com/mcp"},
		{"https://user:hunter2@gw.example/v1", "https://user:********@gw.example/v1"},
		{"https://gw.example/sse?token=abc123&page=2", "https://gw.example/sse?token=********&page=2"},
		{"https://u:p%40ss@h.example:8443/a/b?x=1&api_key=k%2F1&sig=zz#frag", "https://u:********@h.example:8443/a/b?x=1&api_key=********&sig=********#frag"},
		// Not credentials: a user with no password, a parameter merely containing a word.
		{"https://user@h.example/?keyword=abc", "https://user@h.example/?keyword=abc"},
		{"not a url", "not a url"},
		{"", ""},
	}
	for _, tc := range cases {
		masked, changed := maskURL(tc.raw)
		if masked != tc.masked || changed != (tc.raw != tc.masked) {
			t.Errorf("maskURL(%q) = %q, %v; want %q", tc.raw, masked, changed, tc.masked)
		}
		// What was hidden comes back exactly as it was written.
		restored, err := restoreURL(masked, tc.raw)
		if err != nil || restored != tc.raw {
			t.Errorf("restoreURL(%q) = %q, %v; want %q", masked, restored, err, tc.raw)
		}
	}

	// The rest of the address can change around a secret that is kept.
	got, err := restoreURL("https://new.example/v2?token=********&mode=fast", "https://old.example/v1?token=abc123")
	if err != nil || got != "https://new.example/v2?token=abc123&mode=fast" {
		t.Errorf("restore around an edit = %q, %v", got, err)
	}
	// A stand-in with nothing behind it is refused, never kept as a value.
	for _, tc := range []struct{ incoming, stored string }{
		{"https://h.example/?token=********", "https://h.example/"},
		{"https://h.example/?token=********", ""},
		{"https://u:********@h.example/", "https://u@h.example/"},
		{"https://h.example/?api_key=********", "https://h.example/?token=abc"},
	} {
		if got, err := restoreURL(tc.incoming, tc.stored); err == nil {
			t.Errorf("restoreURL(%q, %q) = %q, want an error", tc.incoming, tc.stored, got)
		}
	}
}

func TestMaskAndRestoreArgs(t *testing.T) {
	stored := []string{
		"-y", "some-mcp-server",
		"--api-key", "sk-arg-1",
		"--token=tok-2",
		"--header", "Authorization: Bearer hdr-3",
		"https://u:pw4@h.example/sse?key=k5",
		"API_SECRET=s6",
		"--api-key", "$FROM_ENV",
		"--verbose",
	}
	want := []string{
		"-y", "some-mcp-server",
		"--api-key", "********",
		"--token=********",
		"--header", "Authorization: ********",
		"https://u:********@h.example/sse?key=********",
		"API_SECRET=********",
		"--api-key", "$FROM_ENV",
		"--verbose",
	}
	masked, changed := maskArgs(stored)
	if !changed || !reflect.DeepEqual(masked, want) {
		t.Fatalf("maskArgs = %q", masked)
	}
	for _, secret := range []string{"sk-arg-1", "tok-2", "hdr-3", "pw4", "k5", "s6"} {
		if strings.Contains(strings.Join(masked, " "), secret) {
			t.Errorf("masked args still carry %q", secret)
		}
	}
	restored, err := restoreArgs(masked, stored)
	if err != nil || !reflect.DeepEqual(restored, stored) {
		t.Fatalf("restoreArgs = %q, %v", restored, err)
	}

	// An argument added in front moves every secret one place along.
	shifted := append([]string{"--debug"}, masked...)
	restored, err = restoreArgs(shifted, stored)
	if err != nil || !reflect.DeepEqual(restored, append([]string{"--debug"}, stored...)) {
		t.Fatalf("restoreArgs after an insert = %q, %v", restored, err)
	}
	// Retyping one leaves the others to be restored.
	edited := append([]string(nil), masked...)
	edited[3] = "sk-new"
	restored, err = restoreArgs(edited, stored)
	if err != nil || restored[3] != "sk-new" || restored[4] != "--token=tok-2" {
		t.Fatalf("restoreArgs after a retype = %q, %v", restored, err)
	}
	// A stand-in under a flag nothing was saved for is refused.
	if got, err := restoreArgs([]string{"--password", "********"}, stored); err == nil {
		t.Errorf("restoreArgs under a new flag = %q, want an error", got)
	}
	if got, err := restoreArgs([]string{"--token=********"}, nil); err == nil {
		t.Errorf("restoreArgs with nothing saved = %q, want an error", got)
	}
	// Nothing to hide: the slice comes back as it went in.
	if masked, changed := maskArgs([]string{"-y", "pkg", "--port", "8080"}); changed || len(masked) != 4 {
		t.Errorf("maskArgs on plain arguments = %q, %v", masked, changed)
	}
}

func TestMaskAndRestoreNamedValues(t *testing.T) {
	stored := map[string]string{"Authorization": "Bearer sk-1", "X-DashScope-SSE": "enable", "X-Api-Key": "$GATEWAY_KEY"}
	masked, changed := maskNamed(stored, true)
	want := map[string]string{"Authorization": "********", "X-DashScope-SSE": "enable", "X-Api-Key": "$GATEWAY_KEY"}
	if !changed || !reflect.DeepEqual(masked, want) {
		t.Fatalf("maskNamed with references = %v", masked)
	}
	// providers.json expands nothing, so a "$NAME" there is a value like any other.
	if literal, _ := maskNamed(stored, false); literal["X-Api-Key"] != savedSecret {
		t.Errorf("maskNamed without references left %q", literal["X-Api-Key"])
	}
	if stored["Authorization"] != "Bearer sk-1" {
		t.Error("maskNamed wrote into the map it was given")
	}

	restored, err := restoreNamed(masked, stored, "header")
	if err != nil || !reflect.DeepEqual(restored, stored) {
		t.Fatalf("restoreNamed = %v, %v", restored, err)
	}
	// Header names are case-insensitive on the wire.
	restored, err = restoreNamed(map[string]string{"authorization": savedSecret}, stored, "header")
	if err != nil || restored["authorization"] != "Bearer sk-1" {
		t.Fatalf("restoreNamed under another capitalisation = %v, %v", restored, err)
	}
	// A new value replaces, a missing name removes, a stand-in under a new name is refused.
	restored, _ = restoreNamed(map[string]string{"Authorization": "Bearer sk-2"}, stored, "header")
	if restored["Authorization"] != "Bearer sk-2" {
		t.Errorf("a typed value was not kept: %v", restored)
	}
	if _, err := restoreNamed(map[string]string{"X-New-Token": savedSecret}, stored, "header"); err == nil || !strings.Contains(err.Error(), "X-New-Token") {
		t.Errorf("a stand-in under a new name: %v", err)
	}
}

func TestMaskAndRestoreJSON(t *testing.T) {
	var stored any
	if err := json.Unmarshal([]byte(`{"parameters":{"api_key":"body-1","max_tokens":64,"tokenizer":"cl100k"},"tools":[{"secret":"body-2"}],"token":""}`), &stored); err != nil {
		t.Fatal(err)
	}
	masked, changed := maskJSON(stored)
	out, _ := json.Marshal(masked)
	if !changed || string(out) != `{"parameters":{"api_key":"********","max_tokens":64,"tokenizer":"cl100k"},"token":"","tools":[{"secret":"********"}]}` {
		t.Fatalf("maskJSON = %s", out)
	}
	restored, err := restoreJSON(masked, stored, "extra_body")
	if err != nil || !reflect.DeepEqual(restored, stored) {
		t.Fatalf("restoreJSON = %v, %v", restored, err)
	}
	if _, err := restoreJSON(map[string]any{"other": map[string]any{"api_key": savedSecret}}, stored, "extra_body"); err == nil || !strings.Contains(err.Error(), "extra_body.other.api_key") {
		t.Errorf("a stand-in in a new place: %v", err)
	}
}

func TestMaskProvidersRaw(t *testing.T) {
	// Nothing to hide: byte for byte, odd layout included.
	plain := "{ \"providers\": {\"a\": {\"base_url\": \"https://a.example/v1\", \"key_env\": \"A_KEY\"}},\n\n \"models\": [] }"
	if got := maskProvidersRaw([]byte(plain)); got != plain {
		t.Errorf("a file with no secrets was rewritten:\n%s", got)
	}

	secret := `{"providers":{"a":{"base_url":"https://u:pw-1@a.example/v1?key=q-2","key_env":"A_KEY","headers":{"Authorization":"Bearer h-3","X-Mode":"fast"},"extra_body":{"api_key":"b-4"}}},"models":[{"id":"m","provider":"a"}]}`
	got := maskProvidersRaw([]byte(secret))
	for _, leak := range []string{"pw-1", "q-2", "h-3", "b-4"} {
		if strings.Contains(got, leak) {
			t.Errorf("masked text still carries %q:\n%s", leak, got)
		}
	}
	for _, kept := range []string{`"key_env": "A_KEY"`, `"X-Mode": "fast"`, `https://u:********@a.example/v1?key=********`, `"Authorization": "********"`} {
		if !strings.Contains(got, kept) {
			t.Errorf("masked text lacks %s:\n%s", kept, got)
		}
	}
	// It is still the file: it decodes the way a save would decode it.
	var back config.FileShape
	if err := json.Unmarshal([]byte(got), &back); err != nil || len(back.Models) != 1 {
		t.Errorf("masked text does not decode: %v", err)
	}

	// A field the strict decoder refuses stays, for the user to fix.
	unknown := `{"providers":{"a":{"base_url":"https://a.example/v1","key_env":"A_KEY","headers":{"X-Api-Key":"h-5"},"colour":"blue"}}}`
	got = maskProvidersRaw([]byte(unknown))
	if strings.Contains(got, "h-5") || !strings.Contains(got, `"colour": "blue"`) {
		t.Errorf("a file with an unknown field:\n%s", got)
	}

	// Not JSON at all: masked by name where it stands, the breakage left alone.
	broken := "{\n  \"providers\": {\"a\": {\"base_url\": \"https://u:pw-6@a.example/v1\", \"key_env\": \"A_KEY\",\n    \"headers\": {\"Authorization\": \"Bearer h-7\", \"X-Mode\": \"fast\",}\n"
	got = maskProvidersRaw([]byte(broken))
	if strings.Contains(got, "pw-6") || strings.Contains(got, "h-7") {
		t.Errorf("a broken file still carries a secret:\n%s", got)
	}
	if !strings.Contains(got, `"key_env": "A_KEY"`) || !strings.Contains(got, `"X-Mode": "fast",}`) {
		t.Errorf("a broken file lost what was not a secret:\n%s", got)
	}
}

// ── providers.json over HTTP ────────────────────────────────────────────────

// secretProviders is a providers.json holding a credential in every place the
// file can hold one, each with a value no other text in the file contains.
// The kimi entry and its model are the harness's own (the manager was started
// on k3): a save that dropped them would be testing something else.
const secretProviders = `{
  "providers": {
    "kimi": {"base_url": "https://kimi.example/v1", "key_env": "KIMI_API_KEY"},
    "gw": {
      "base_url": "https://user:url-pass-1@gw.example/v1?api_key=query-key-2",
      "key_env": "GW_API_KEY",
      "headers": {"Authorization": "Bearer header-secret-3", "X-DashScope-SSE": "enable"},
      "extra_body": {"parameters": {}, "api_key": "body-secret-4"},
      "timeout_seconds": 120
    }
  },
  "models": [{"id": "k3", "provider": "kimi", "context_window": 200000}, {"id": "m1", "provider": "gw", "context_window": 200000}]
}`

// "test-key" is what newHarness puts behind KIMI_API_KEY.
var savedProviderSecrets = []string{"url-pass-1", "query-key-2", "header-secret-3", "body-secret-4", "env-key-5", "test-key"}

// configHarness is a server over a real providers.json. The harness comes
// first: it installs its own catalogue, and the file loaded after it is what
// the handlers then see (the harness's cleanup puts the original back).
func configHarness(t *testing.T, file string) (*harness, string) {
	t.Helper()
	h := newHarness(t, idleRespond)
	cfgPath := filepath.Join(t.TempDir(), "providers.json")
	t.Setenv("POGO_CONFIG", cfgPath)
	t.Setenv("GW_API_KEY", "env-key-5")
	if err := os.WriteFile(cfgPath, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Reload(); err != nil {
		t.Fatal(err)
	}
	return h, cfgPath
}

func assertNoSecrets(t *testing.T, what, text string, secrets []string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(text, secret) {
			t.Errorf("%s carries the saved secret %q:\n%s", what, secret, text)
		}
	}
}

// onDiskProviders decodes the file as the settings handlers would.
func onDiskProviders(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("file on disk does not decode: %v\n%s", err, raw)
	}
	return doc
}

func providerOnDisk(t *testing.T, path, name string) map[string]any {
	t.Helper()
	providers, _ := onDiskProviders(t, path)["providers"].(map[string]any)
	entry, _ := providers[name].(map[string]any)
	if entry == nil {
		t.Fatalf("no provider %q on disk", name)
	}
	return entry
}

type configView struct {
	Raw       string          `json:"raw"`
	File      json.RawMessage `json:"file"`
	Providers []struct {
		Name       string `json:"name"`
		Configured bool   `json:"configured"`
	} `json:"providers"`
}

func getConfig(t *testing.T, h *harness) (configView, string) {
	t.Helper()
	res := h.do(http.MethodGet, "/api/config", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/config: %d", res.StatusCode)
	}
	text := bodyOf(t, res)
	var view configView
	if err := json.Unmarshal([]byte(text), &view); err != nil {
		t.Fatal(err)
	}
	return view, text
}

func putConfig(t *testing.T, h *harness, body map[string]any) (int, string) {
	t.Helper()
	payload, _ := json.Marshal(body)
	res := h.do(http.MethodPut, "/api/config", string(payload))
	return res.StatusCode, bodyOf(t, res)
}

// What GET /api/config answers contains no saved secret — not the key behind
// key_env, not a header, not the password or the key in the address, not a
// key in the extra request parameters — and still says a key is configured.
func TestConfigResponseCarriesNoSavedSecret(t *testing.T) {
	h, _ := configHarness(t, secretProviders)
	view, text := getConfig(t, h)
	assertNoSecrets(t, "GET /api/config", text, savedProviderSecrets)
	if len(view.Providers) != 2 {
		t.Fatalf("providers = %+v, want two", view.Providers)
	}
	for _, p := range view.Providers {
		if !p.Configured {
			t.Errorf("provider %q is not reported as configured", p.Name)
		}
	}
	if strings.Contains(text, "key_value") {
		t.Error("the response still has a key_value field")
	}
	// What is not a secret is still there to be read and edited.
	for _, kept := range []string{"X-DashScope-SSE", "enable", "gw.example", "GW_API_KEY", "timeout_seconds"} {
		if !strings.Contains(text, kept) {
			t.Errorf("GET /api/config lost %q", kept)
		}
	}
	if !strings.Contains(view.Raw, savedSecret) || !strings.Contains(string(view.File), savedSecret) {
		t.Error("the stand-in is missing from the raw text or from the structure")
	}
}

// Saving back exactly what was received — as the form does, and as the raw
// editor does — leaves every secret on disk as it was: not lost, and not
// overwritten by the stand-in.
func TestConfigRoundTripKeepsSavedSecrets(t *testing.T) {
	for _, mode := range []string{"file", "raw"} {
		t.Run(mode, func(t *testing.T) {
			h, cfgPath := configHarness(t, secretProviders)
			view, _ := getConfig(t, h)
			body := map[string]any{"raw": view.Raw}
			if mode == "file" {
				body = map[string]any{"file": view.File}
			}
			if code, text := putConfig(t, h, body); code != http.StatusOK {
				t.Fatalf("PUT: %d %s", code, text)
			} else {
				assertNoSecrets(t, "PUT /api/config", text, savedProviderSecrets)
			}
			gw := providerOnDisk(t, cfgPath, "gw")
			if gw["base_url"] != "https://user:url-pass-1@gw.example/v1?api_key=query-key-2" {
				t.Errorf("address on disk = %v", gw["base_url"])
			}
			if headers, _ := gw["headers"].(map[string]any); headers["Authorization"] != "Bearer header-secret-3" || headers["X-DashScope-SSE"] != "enable" {
				t.Errorf("headers on disk = %v", gw["headers"])
			}
			if extra, _ := gw["extra_body"].(map[string]any); extra["api_key"] != "body-secret-4" {
				t.Errorf("extra_body on disk = %v", gw["extra_body"])
			}
			if gw["timeout_seconds"] != float64(120) {
				t.Errorf("timeout_seconds on disk = %v", gw["timeout_seconds"])
			}
			if os.Getenv("GW_API_KEY") != "env-key-5" {
				t.Errorf("the key in the environment = %q", os.Getenv("GW_API_KEY"))
			}
			if raw, _ := os.ReadFile(cfgPath); strings.Contains(string(raw), savedSecret) {
				t.Errorf("the stand-in was written to disk:\n%s", raw)
			}
		})
	}
}

// Typing a new value replaces the saved one, and only that one.
func TestConfigReplacesASavedSecret(t *testing.T) {
	h, cfgPath := configHarness(t, secretProviders)
	view, _ := getConfig(t, h)
	var file map[string]any
	if err := json.Unmarshal(view.File, &file); err != nil {
		t.Fatal(err)
	}
	gw := file["providers"].(map[string]any)["gw"].(map[string]any)
	gw["headers"].(map[string]any)["Authorization"] = "Bearer header-secret-new"
	code, text := putConfig(t, h, map[string]any{"file": file, "env": map[string]string{"GW_API_KEY": "env-key-new"}})
	if code != http.StatusOK {
		t.Fatalf("PUT: %d %s", code, text)
	}
	onDisk := providerOnDisk(t, cfgPath, "gw")
	if headers, _ := onDisk["headers"].(map[string]any); headers["Authorization"] != "Bearer header-secret-new" {
		t.Errorf("header on disk = %v", onDisk["headers"])
	}
	if onDisk["base_url"] != "https://user:url-pass-1@gw.example/v1?api_key=query-key-2" {
		t.Errorf("the secret that was not retyped changed: %v", onDisk["base_url"])
	}
	if os.Getenv("GW_API_KEY") != "env-key-new" {
		t.Errorf("the key in the environment = %q", os.Getenv("GW_API_KEY"))
	}
	// And the new values are as write-only as the old ones.
	_, after := getConfig(t, h)
	assertNoSecrets(t, "GET after a replace", after, []string{"header-secret-new", "env-key-new", "url-pass-1", "query-key-2"})
}

// Removing the field removes the saved value: nothing is restored for a
// place that no longer asks for it.
func TestConfigClearsASavedSecret(t *testing.T) {
	h, cfgPath := configHarness(t, secretProviders)
	view, _ := getConfig(t, h)
	var file map[string]any
	if err := json.Unmarshal(view.File, &file); err != nil {
		t.Fatal(err)
	}
	gw := file["providers"].(map[string]any)["gw"].(map[string]any)
	delete(gw["headers"].(map[string]any), "Authorization")
	gw["base_url"] = "https://gw.example/v1"
	delete(gw["extra_body"].(map[string]any), "api_key")
	if code, text := putConfig(t, h, map[string]any{"file": file}); code != http.StatusOK {
		t.Fatalf("PUT: %d %s", code, text)
	}
	raw, _ := os.ReadFile(cfgPath)
	assertNoSecrets(t, "the file after clearing", string(raw), []string{"header-secret-3", "url-pass-1", "query-key-2", "body-secret-4"})
	onDisk := providerOnDisk(t, cfgPath, "gw")
	if headers, _ := onDisk["headers"].(map[string]any); headers["X-DashScope-SSE"] != "enable" {
		t.Errorf("the header that was kept is gone: %v", onDisk["headers"])
	}
}

// A provider the form renamed carries its hidden values along when the save
// says where they came from; without that, the stand-in is refused with a
// message that names the place, and the file is not touched.
func TestConfigRenameCarriesSavedSecrets(t *testing.T) {
	h, cfgPath := configHarness(t, secretProviders)
	view, _ := getConfig(t, h)
	var file map[string]any
	if err := json.Unmarshal(view.File, &file); err != nil {
		t.Fatal(err)
	}
	providers := file["providers"].(map[string]any)
	providers["gateway"] = providers["gw"]
	delete(providers, "gw")
	file["models"].([]any)[1].(map[string]any)["provider"] = "gateway"

	code, text := putConfig(t, h, map[string]any{"file": file})
	if code != http.StatusBadRequest || !strings.Contains(text, "gateway") {
		t.Fatalf("a rename the save did not explain: %d %s", code, text)
	}
	assertNoSecrets(t, "the refusal", text, savedProviderSecrets)
	if raw, _ := os.ReadFile(cfgPath); !strings.Contains(string(raw), `"gw"`) || strings.Contains(string(raw), savedSecret) {
		t.Fatalf("a refused save changed the file:\n%s", raw)
	}

	code, text = putConfig(t, h, map[string]any{"file": file, "restore_from": map[string]any{"providers": map[string]string{"gateway": "gw"}}})
	if code != http.StatusOK {
		t.Fatalf("PUT with restore_from: %d %s", code, text)
	}
	onDisk := providerOnDisk(t, cfgPath, "gateway")
	if headers, _ := onDisk["headers"].(map[string]any); headers["Authorization"] != "Bearer header-secret-3" {
		t.Errorf("the renamed provider's header = %v", onDisk["headers"])
	}
}

// A connection test sends what the form holds, stand-ins included; the request
// that leaves the server carries the saved values — and the answer that comes
// back to the browser quotes none of them, even from a gateway that echoes
// every credential it was sent.
func TestConfigProbeRestoresSavedSecrets(t *testing.T) {
	var gotAuth, gotCustom, gotURI string
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotCustom, gotURI = r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"), r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		echo, _ := json.Marshal(map[string]any{
			"data":    []map[string]string{{"id": "m1"}},
			"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": "pong"}}},
			"saw":     gotAuth + " | " + gotCustom + " | " + gotURI,
		})
		_, _ = w.Write(echo)
	}))
	defer gw.Close()
	file := `{"providers":{"kimi":{"base_url":"https://kimi.example/v1","key_env":"KIMI_API_KEY"},` +
		`"gw":{"base_url":"` + gw.URL + `/v1?api_key=query-key-2","key_env":"GW_API_KEY","headers":{"X-Api-Key":"header-secret-3"}}},` +
		`"models":[{"id":"k3","provider":"kimi","context_window":200000},{"id":"m1","provider":"gw"}]}`
	h, _ := configHarness(t, file)
	secrets := []string{"query-key-2", "header-secret-3", "env-key-5"}

	// The form has renamed the provider; saved_as says where its values are.
	form := func(baseURL string) string {
		payload, _ := json.Marshal(map[string]any{
			"name": "renamed", "saved_as": "gw", "base_url": baseURL, "key_env": "GW_API_KEY",
			"model": "m1", "headers": map[string]string{"X-Api-Key": savedSecret}, "preset": "vllm",
		})
		return string(payload)
	}
	for _, tc := range []struct{ path, baseURL, wantURI string }{
		{"/api/config/probe", gw.URL + "/v1?api_key=" + savedSecret, "api_key=query-key-2"},
		// Listing models takes an address with no query; the header is still restored.
		{"/api/config/probe-metadata", gw.URL + "/v1", "/v1/models"},
	} {
		gotAuth, gotCustom, gotURI = "", "", ""
		res := h.do(http.MethodPost, tc.path, form(tc.baseURL))
		text := bodyOf(t, res)
		if res.StatusCode != http.StatusOK || !strings.Contains(text, `"ok":true`) {
			t.Fatalf("%s: %d %s", tc.path, res.StatusCode, text)
		}
		if gotCustom != "header-secret-3" || gotAuth != "Bearer env-key-5" || !strings.Contains(gotURI, tc.wantURI) {
			t.Errorf("%s sent header %q, key %q, to %q", tc.path, gotCustom, gotAuth, gotURI)
		}
		assertNoSecrets(t, "the answer of "+tc.path, text, secrets)
		if !strings.Contains(text, savedSecret) || !strings.Contains(text, "m1") {
			t.Errorf("%s: the echoed credentials are not marked, or the rest is gone: %s", tc.path, text)
		}
	}

	// With nothing saved to restore from, the stand-in is refused, not sent.
	gotCustom = ""
	unnamed, _ := json.Marshal(map[string]any{
		"name": "renamed", "base_url": gw.URL + "/v1", "key_env": "GW_API_KEY", "model": "m1",
		"headers": map[string]string{"X-Api-Key": savedSecret},
	})
	res := h.do(http.MethodPost, "/api/config/probe", string(unnamed))
	if text := bodyOf(t, res); res.StatusCode != http.StatusBadRequest || gotCustom != "" {
		t.Errorf("a probe with an unrestorable stand-in: %d %s (sent %q)", res.StatusCode, text, gotCustom)
	}
}

// A gateway that cannot be reached: the error quotes the address that was
// dialed, and the address is quoted without the key in its query.
func TestConfigProbeErrorCarriesNoSavedSecret(t *testing.T) {
	file := `{"providers":{"kimi":{"base_url":"https://kimi.example/v1","key_env":"KIMI_API_KEY"},` +
		`"gw":{"base_url":"http://127.0.0.1:1/v1?api_key=query-key-2","key_env":"GW_API_KEY"}},` +
		`"models":[{"id":"k3","provider":"kimi","context_window":200000},{"id":"m1","provider":"gw"}]}`
	h, _ := configHarness(t, file)
	payload, _ := json.Marshal(map[string]any{
		"name": "gw", "base_url": "http://127.0.0.1:1/v1?api_key=" + savedSecret, "key_env": "GW_API_KEY", "model": "m1",
	})
	for _, path := range []string{"/api/config/probe", "/api/config/vision-probe"} {
		res := h.do(http.MethodPost, path, string(payload))
		text := bodyOf(t, res)
		if res.StatusCode != http.StatusOK || !strings.Contains(text, `"ok":false`) || !strings.Contains(text, "127.0.0.1:1") {
			t.Fatalf("%s against a closed port: %d %s", path, res.StatusCode, text)
		}
		assertNoSecrets(t, "the error of "+path, text, []string{"query-key-2", "env-key-5"})
	}
}

// ── mcp.json over HTTP ──────────────────────────────────────────────────────

var savedMCPSecrets = []string{"bearer-secret-1", "header-secret-2", "env-secret-3", "query-secret-4", "arg-secret-5", "arg-secret-6", "serve-secret-7"}

// secretMCP holds a credential in every place mcp.json can hold one. Both
// entries are switched off: the test is about the file, not about dialing.
func secretMCP() string {
	return `{"servers":{` +
		`"remote":{"enabled":false,"url":"https://mcp.example.invalid/sse?token=query-secret-4","bearer_token":"bearer-secret-1",` +
		`"headers":{"X-Api-Key":"header-secret-2","X-Team":"ops","X-Auth":"Bearer $TEAM_TOKEN"}},` +
		`"local":{"enabled":false,"command":"some-mcp","args":["--api-key","arg-secret-5","--header","Authorization: Bearer arg-secret-6","--port","8080"],` +
		`"env":{"API_KEY":"env-secret-3","DEBUG":"1","GITHUB_TOKEN":"$GITHUB_TOKEN"}}},` +
		`"server":{"enabled":true,"token":"serve-secret-7","policy":"strict"}}`
}

// putMCPText is a PUT whose answer the test reads as text: the status, and
// every byte that would reach a browser.
func putMCPText(t *testing.T, a *mcpClientAPI, body string) (int, string) {
	t.Helper()
	res := a.do(http.MethodPut, "/api/mcp", body)
	return res.StatusCode, bodyOf(t, res)
}

func TestMCPResponseCarriesNoSavedSecret(t *testing.T) {
	a := newMCPClientAPI(t)
	code, put := putMCPText(t, a, secretMCP())
	if code != http.StatusOK {
		t.Fatalf("PUT /api/mcp: %d %s", code, put)
	}
	res := a.do(http.MethodGet, "/api/mcp", "")
	get := bodyOf(t, res)
	for what, text := range map[string]string{"PUT /api/mcp": put, "GET /api/mcp": get} {
		assertNoSecrets(t, what, text, savedMCPSecrets)
		// What only names a variable, and what is not a secret, is still shown.
		for _, kept := range []string{"$GITHUB_TOKEN", "Bearer $TEAM_TOKEN", "X-Team", "ops", "mcp.example.invalid", "--api-key", "--port", "8080", `"DEBUG":"1"`} {
			if !strings.Contains(text, kept) {
				t.Errorf("%s lost %q:\n%s", what, kept, text)
			}
		}
	}
	// The file itself holds what was sent.
	saved, err := mcpclient.Load(a.store)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Servers["remote"].BearerToken != "bearer-secret-1" || saved.Server.Token != "serve-secret-7" {
		t.Errorf("the file lost a secret: %+v / %+v", saved.Servers["remote"], saved.Server)
	}
}

// Saving back the configuration exactly as it was received — which is what a
// switch flipped on the page does, for every entry it did not touch — keeps
// every secret; so does a save that edits something else.
func TestMCPRoundTripKeepsSavedSecrets(t *testing.T) {
	a := newMCPClientAPI(t)
	if code, text := putMCPText(t, a, secretMCP()); code != http.StatusOK {
		t.Fatalf("PUT /api/mcp: %d %s", code, text)
	}
	before, err := mcpclient.Load(a.store)
	if err != nil {
		t.Fatal(err)
	}
	view := a.getMCP(t)
	echoed, _ := json.Marshal(view.Config)
	assertNoSecrets(t, "the configuration about to be saved back", string(echoed), savedMCPSecrets)
	if code, text := putMCPText(t, a, string(echoed)); code != http.StatusOK {
		t.Fatalf("saving the view back: %d %s", code, text)
	}
	after, err := mcpclient.Load(a.store)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		was, _ := json.Marshal(before)
		is, _ := json.Marshal(after)
		t.Fatalf("a round trip changed the file:\n before %s\n after  %s", was, is)
	}
	if raw, _ := os.ReadFile(a.store); strings.Contains(string(raw), savedSecret) {
		t.Errorf("the stand-in was written to disk:\n%s", raw)
	}

	// An edit beside the secrets: a new argument in front, another host.
	view.Config.Servers["local"].Args = append([]string{"-y"}, view.Config.Servers["local"].Args...)
	view.Config.Servers["remote"].URL = "https://mcp2.example.invalid/sse?token=" + savedSecret
	edited, _ := json.Marshal(view.Config)
	if code, text := putMCPText(t, a, string(edited)); code != http.StatusOK {
		t.Fatalf("saving an edit: %d %s", code, text)
	}
	after, _ = mcpclient.Load(a.store)
	if got := after.Servers["local"].Args; len(got) != 7 || got[0] != "-y" || got[2] != "arg-secret-5" || got[4] != "Authorization: Bearer arg-secret-6" {
		t.Errorf("arguments after an edit = %q", got)
	}
	if got := after.Servers["remote"].URL; got != "https://mcp2.example.invalid/sse?token=query-secret-4" {
		t.Errorf("address after an edit = %q", got)
	}
}

func TestMCPReplacesAndClearsSavedSecrets(t *testing.T) {
	a := newMCPClientAPI(t)
	if code, text := putMCPText(t, a, secretMCP()); code != http.StatusOK {
		t.Fatalf("PUT /api/mcp: %d %s", code, text)
	}

	// Replace: a new token typed over the stand-in, the rest left as received.
	view := a.getMCP(t)
	view.Config.Servers["remote"].BearerToken = "bearer-secret-new"
	view.Config.Server.Token = "serve-secret-new"
	replaced, _ := json.Marshal(view.Config)
	code, text := putMCPText(t, a, string(replaced))
	if code != http.StatusOK {
		t.Fatalf("replace: %d %s", code, text)
	}
	assertNoSecrets(t, "the answer to a replace", text, []string{"bearer-secret-new", "serve-secret-new"})
	saved, _ := mcpclient.Load(a.store)
	if saved.Servers["remote"].BearerToken != "bearer-secret-new" || saved.Server.Token != "serve-secret-new" {
		t.Errorf("after a replace: token %q, serving token %q", saved.Servers["remote"].BearerToken, saved.Server.Token)
	}
	if saved.Servers["remote"].Headers["X-Api-Key"] != "header-secret-2" || saved.Servers["local"].Env["API_KEY"] != "env-secret-3" {
		t.Errorf("a replace disturbed the secrets beside it: %+v", saved.Servers)
	}

	// Clear: the fields removed, as the form does for "no sign-in".
	view = a.getMCP(t)
	view.Config.Servers["remote"].BearerToken = ""
	delete(view.Config.Servers["remote"].Headers, "X-Api-Key")
	delete(view.Config.Servers["local"].Env, "API_KEY")
	view.Config.Server.Token = ""
	cleared, _ := json.Marshal(view.Config)
	if code, text := putMCPText(t, a, string(cleared)); code != http.StatusOK {
		t.Fatalf("clear: %d %s", code, text)
	}
	saved, _ = mcpclient.Load(a.store)
	remote, local := saved.Servers["remote"], saved.Servers["local"]
	if remote.BearerToken != "" || remote.Headers["X-Api-Key"] != "" || local.Env["API_KEY"] != "" || saved.Server.Token != "" {
		t.Errorf("after a clear: %+v / %+v / %+v", remote, local, saved.Server)
	}
	if remote.Headers["X-Team"] != "ops" || local.Env["DEBUG"] != "1" {
		t.Errorf("a clear took what was not cleared: %+v / %+v", remote.Headers, local.Env)
	}
}

// A stand-in under a name nothing is saved for — a new entry, a new header —
// is refused with a message that names the place, and nothing is written.
func TestMCPRefusesAStandInWithNothingBehindIt(t *testing.T) {
	a := newMCPClientAPI(t)
	if code, text := putMCPText(t, a, secretMCP()); code != http.StatusOK {
		t.Fatalf("PUT /api/mcp: %d %s", code, text)
	}
	before, _ := os.ReadFile(a.store)
	// In order: a refused save must leave the file as it was, so the one save
	// that is accepted (and rewrites it) comes after them.
	for _, tc := range []struct{ name, body string }{
		{"a new entry", `{"servers":{"fresh":{"enabled":false,"url":"https://x.example.invalid/mcp","bearer_token":"********"}}}`},
		{"a new header", `{"servers":{"remote":{"enabled":false,"url":"https://mcp.example.invalid/sse","headers":{"X-Other-Token":"********"}}}}`},
	} {
		code, text := putMCPText(t, a, tc.body)
		if code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want a 400", tc.name, code, text)
		}
		assertNoSecrets(t, "the refusal of "+tc.name, text, savedMCPSecrets)
		if after, _ := os.ReadFile(a.store); string(after) != string(before) {
			t.Fatalf("%s: a refused save changed the file", tc.name)
		}
	}

	// The serving token is saved, so its stand-in is accepted — and the token
	// on disk is still the real one.
	if code, text := putMCPText(t, a, `{"servers":{},"server":{"enabled":true,"token":"********"}}`); code != http.StatusOK {
		t.Fatalf("serving token: %d %s", code, text)
	}
	saved, err := mcpclient.Load(a.store)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Server == nil || saved.Server.Token != "serve-secret-7" {
		t.Errorf("serving token after the save: %+v", saved.Server)
	}
}

// Testing an entry that is already saved restores its secrets from the entry
// the request names, and the bearer token that reaches the other side is the
// saved one.
func TestMCPProbeRestoresSavedSecrets(t *testing.T) {
	loopback := newMCPServer(t, func(int) (llm.Response, error) { return textTurn("ok"), nil }, "probe-token-8")
	a := newMCPClientAPI(t)
	entry := `{"enabled":false,"url":"` + loopback.URL + `/mcp","bearer_token":"probe-token-8"}`
	if code, text := putMCPText(t, a, `{"servers":{"remote":`+entry+`}}`); code != http.StatusOK {
		t.Fatalf("PUT /api/mcp: %d %s", code, text)
	}
	masked := `{"url":"` + loopback.URL + `/mcp","bearer_token":"********"}`

	res := a.do(http.MethodPost, "/api/mcp/probe?name=remote", masked)
	text := bodyOf(t, res)
	var result mcpclient.ProbeResult
	if err := json.Unmarshal([]byte(text), &result); err != nil || res.StatusCode != http.StatusOK || !result.OK {
		t.Fatalf("probe of a saved entry: %d %s", res.StatusCode, text)
	}
	assertNoSecrets(t, "the probe's answer", text, []string{"probe-token-8"})

	// Without a name there is nothing to restore from: refused, not dialed.
	res = a.do(http.MethodPost, "/api/mcp/probe", masked)
	if text := bodyOf(t, res); res.StatusCode != http.StatusBadRequest {
		t.Errorf("probe with an unrestorable stand-in: %d %s", res.StatusCode, text)
	}
}

// ── Messages about a configuration ──────────────────────────────────────────

// A save that is refused says why by quoting the entry at fault, and the
// quote is of the restored value: the address comes back without what it
// hides, and the file is left as it was.
func TestConfigSaveErrorCarriesNoSavedSecret(t *testing.T) {
	h, cfgPath := configHarness(t, secretProviders)
	before, _ := os.ReadFile(cfgPath)
	view, _ := getConfig(t, h)
	var file map[string]any
	if err := json.Unmarshal(view.File, &file); err != nil {
		t.Fatal(err)
	}
	gw := file["providers"].(map[string]any)["gw"].(map[string]any)
	gw["base_url"] = strings.Replace(gw["base_url"].(string), "https://", "ftp://", 1)
	code, text := putConfig(t, h, map[string]any{"file": file})
	if code != http.StatusBadRequest || !strings.Contains(text, "gw.example") {
		t.Fatalf("a save with an address that cannot be used: %d %s", code, text)
	}
	assertNoSecrets(t, "the refusal", text, savedProviderSecrets)
	if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
		t.Error("a refused save changed the file")
	}
}

func TestMCPMessagesCarryNoSavedSecret(t *testing.T) {
	a := newMCPClientAPI(t)
	if code, text := putMCPText(t, a, secretMCP()); code != http.StatusOK {
		t.Fatalf("PUT /api/mcp: %d %s", code, text)
	}

	// A refused save: the address is quoted whole by the validation.
	view := a.getMCP(t)
	view.Config.Servers["remote"].URL = strings.Replace(view.Config.Servers["remote"].URL, "https://", "ftp://", 1)
	edited, _ := json.Marshal(view.Config)
	code, text := putMCPText(t, a, string(edited))
	if code != http.StatusBadRequest || !strings.Contains(text, "mcp.example.invalid") {
		t.Fatalf("a save with an address that cannot be used: %d %s", code, text)
	}
	assertNoSecrets(t, "the refusal", text, savedMCPSecrets)

	// The same for a test of that entry.
	entry, _ := json.Marshal(view.Config.Servers["remote"])
	res := a.do(http.MethodPost, "/api/mcp/probe?name=remote", string(entry))
	if text := bodyOf(t, res); res.StatusCode != http.StatusBadRequest || !strings.Contains(text, "mcp.example.invalid") {
		t.Fatalf("a test of an address that cannot be used: %d %s", res.StatusCode, text)
	} else {
		assertNoSecrets(t, "the refusal of the test", text, savedMCPSecrets)
	}

	// A file edited by hand into one that fails validation: the view reports
	// why it will not load, without the token in the address it quotes.
	broken := `{"servers":{"remote":{"url":"ftp://mcp.example.invalid/sse?token=query-secret-4","bearer_token":"bearer-secret-1"}}}`
	if err := os.WriteFile(a.store, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	got := a.getMCP(t)
	if !strings.Contains(got.LoadError, "mcp.example.invalid") {
		t.Fatalf("load_error = %q", got.LoadError)
	}
	assertNoSecrets(t, "load_error", got.LoadError, savedMCPSecrets)
}

// A server that cannot be reached: the status every page reads says why, and
// the address it quotes carries no token.
func TestMCPStatusErrorCarriesNoSavedSecret(t *testing.T) {
	a := newMCPClientAPI(t)
	body := `{"servers":{"down":{"url":"http://127.0.0.1:1/mcp?token=query-secret-4","bearer_token":"bearer-secret-1","startup_timeout_ms":1000}}}`
	if code, text := putMCPText(t, a, body); code != http.StatusOK {
		t.Fatalf("PUT /api/mcp: %d %s", code, text)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		text := bodyOf(t, a.do(http.MethodGet, "/api/mcp", ""))
		assertNoSecrets(t, "GET /api/mcp", text, savedMCPSecrets)
		var view mcpView
		if err := json.Unmarshal([]byte(text), &view); err != nil {
			t.Fatal(err)
		}
		if len(view.Status) == 1 && view.Status[0].State == mcpclient.StateDisconnected {
			if !strings.Contains(view.Status[0].LastError, "127.0.0.1:1") {
				t.Errorf("the status no longer says what was dialed: %q", view.Status[0].LastError)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server never reported as disconnected: %s", text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
