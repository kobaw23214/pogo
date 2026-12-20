package web

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/config"
)

// An installation without keys ships a stand-in provider so that pogo starts
// (docs/design/offline-readiness.md, 4.5). Its model is listed as not
// connected — with the reason, so a page says "no model yet" and not "a key
// is missing" — and a message on it is refused at once, before anything is
// sent to an address that answers nothing.
func TestPlaceholderModelIsListedAsNotConnectedAndRefusesARun(t *testing.T) {
	h := newHarness(t, idleRespond)
	sid := h.createSession()
	config.SetProvidersForTest(map[string]config.Provider{
		"kimi": {Name: "kimi", BaseURL: "http://10.0.0.1:8080/v1", Placeholder: true},
	})

	var listed struct {
		Models []struct {
			ID          string `json:"id"`
			Configured  bool   `json:"configured"`
			Placeholder bool   `json:"placeholder"`
			KeyEnv      string `json:"key_env"`
		} `json:"models"`
	}
	if err := decodeJSONBody(h.do(http.MethodGet, "/api/models", ""), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Models) != 1 || listed.Models[0].ID != "k3" || listed.Models[0].Configured || !listed.Models[0].Placeholder || listed.Models[0].KeyEnv != "" {
		t.Fatalf("/api/models = %+v, want k3 not configured, a placeholder, naming no variable", listed.Models)
	}

	res := h.do(http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"你好"}`)
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusConflict || !strings.Contains(string(body), "no model is connected yet") {
		t.Fatalf("message on the placeholder: %d %s, want 409 saying no model is connected", res.StatusCode, body)
	}
	if n := h.calls(); n != 0 {
		t.Fatalf("the model was asked %d times; a placeholder must never be called", n)
	}
}

// The Models page asks whether the variable a provider's key is read from has
// a value in the environment pogo was started with — the one a restart reads
// again. A key pasted on the page lives in memory only, so pasting one does
// not make the answer yes. Only empty or not ever leaves the server.
func TestKeyVariableIsReportedFromTheEnvironmentNotThePage(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "providers.json")
	t.Setenv("POGO_CONFIG", cfgPath)
	savedM, savedP := config.Catalog(), config.Providers()
	file := `{"default":"company-model","providers":{"company":{"base_url":"http://10.0.0.1:8080/v1","placeholder":true},"corp":{"base_url":"https://llm.corp.example/v1","key_env":"POGO_L5_CORP_KEY"}},"models":[{"id":"company-model","provider":"company"},{"id":"qwen","provider":"corp"}]}`
	if err := os.WriteFile(cfgPath, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, idleRespond)
	if _, err := config.Reload(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		config.SetCatalogForTest(savedM)
		config.SetProvidersForTest(savedP)
	})
	os.Unsetenv("POGO_L5_CORP_KEY")
	t.Cleanup(func() { os.Unsetenv("POGO_L5_CORP_KEY") })

	type provider struct {
		Name            string `json:"name"`
		Configured      bool   `json:"configured"`
		Placeholder     bool   `json:"placeholder"`
		FromEnvironment *bool  `json:"key_env_from_environment"`
	}
	read := func() map[string]provider {
		var got struct {
			Providers []provider `json:"providers"`
		}
		if err := decodeJSONBody(h.do(http.MethodGet, "/api/config", ""), &got); err != nil {
			t.Fatal(err)
		}
		out := map[string]provider{}
		for _, p := range got.Providers {
			out[p.Name] = p
		}
		return out
	}
	keyEnv := func(name string) (int, bool) {
		res := h.do(http.MethodGet, "/api/config/key-env?name="+url.QueryEscape(name), "")
		defer res.Body.Close()
		var got struct {
			FromEnvironment bool `json:"from_environment"`
		}
		_ = json.NewDecoder(res.Body).Decode(&got)
		return res.StatusCode, got.FromEnvironment
	}

	got := read()
	if p := got["company"]; !p.Placeholder || p.Configured || p.FromEnvironment != nil {
		t.Errorf("company = %+v, want a placeholder, not configured, with no variable to report", p)
	}
	if p := got["corp"]; p.Placeholder || p.Configured || p.FromEnvironment == nil || *p.FromEnvironment {
		t.Errorf("corp = %+v, want an ordinary provider whose variable is empty", p)
	}
	if status, from := keyEnv("POGO_L5_CORP_KEY"); status != http.StatusOK || from {
		t.Errorf("key-env before the paste = %d %v, want 200 false", status, from)
	}
	if status, from := keyEnv("KIMI_API_KEY"); status != http.StatusOK || !from {
		t.Errorf("key-env of a variable set at start = %d %v, want 200 true", status, from)
	}
	if status, _ := keyEnv("not a name"); status != http.StatusBadRequest {
		t.Errorf("key-env with a bad name = %d, want 400", status)
	}

	// The page saves the file as it loaded it, with a key pasted for corp.
	var loaded struct {
		File json.RawMessage `json:"file"`
	}
	if err := decodeJSONBody(h.do(http.MethodGet, "/api/config", ""), &loaded); err != nil {
		t.Fatal(err)
	}
	put, _ := json.Marshal(map[string]any{"file": loaded.File, "env": map[string]string{"POGO_L5_CORP_KEY": "pasted-on-the-page"}})
	h.do(http.MethodPut, "/api/config", string(put)).Body.Close()
	if onDisk, _ := os.ReadFile(cfgPath); !strings.Contains(string(onDisk), `"placeholder": true`) || strings.Contains(string(onDisk), "pasted-on-the-page") {
		t.Fatalf("after the save the file is %s; want the placeholder kept and no key in it", onDisk)
	}
	got = read()
	if p := got["corp"]; !p.Configured || p.FromEnvironment == nil || *p.FromEnvironment {
		t.Errorf("corp after the paste = %+v, want configured for this run and still empty in the environment", p)
	}
	if status, from := keyEnv("POGO_L5_CORP_KEY"); status != http.StatusOK || from {
		t.Errorf("key-env after the paste = %d %v, want 200 false: a restart would lose it", status, from)
	}
}

// The connection test says which certificate problem it met: the page tells
// someone with a company CA where to put it, and someone with an expired or
// misnamed certificate whom to ask. Read from the error's type.
func TestProbeErrorKindNamesTheCertificateProblem(t *testing.T) {
	wrap := func(err error) error {
		return &url.Error{Op: "Post", URL: "https://llm.corp.internal/v1/models", Err: &tls.CertificateVerificationError{Err: err}}
	}
	for _, c := range []struct {
		err  error
		want string
	}{
		{wrap(x509.UnknownAuthorityError{}), "cert_unknown_authority"},
		{wrap(x509.CertificateInvalidError{Reason: x509.Expired}), "cert_expired"},
		{wrap(x509.HostnameError{Host: "10.0.0.5"}), "cert_name"},
		{wrap(x509.CertificateInvalidError{Reason: x509.NotAuthorizedToSign}), ""},
		{&url.Error{Op: "Post", URL: "http://10.0.0.1:8080/v1", Err: errors.New("dial tcp 10.0.0.1:8080: connect: connection refused")}, ""},
	} {
		if got := probeErrorKind(c.err); got != c.want {
			t.Errorf("probeErrorKind(%v) = %q, want %q", c.err, got, c.want)
		}
	}

	// And through the real chain: a server whose certificate this process
	// has no root for, as a company's own CA is before it is installed.
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[]}`))
	}))
	defer gateway.Close()
	h := newHarness(t, idleRespond)
	for _, path := range []string{"/api/config/probe", "/api/config/probe-metadata"} {
		body, _ := json.Marshal(map[string]any{"name": "corp", "base_url": gateway.URL + "/v1", "key": "typed", "model": "m", "preset": "vllm"})
		var got struct {
			OK        bool   `json:"ok"`
			ErrorKind string `json:"error_kind"`
		}
		if err := decodeJSONBody(h.do(http.MethodPost, path, string(body)), &got); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if got.OK || got.ErrorKind != "cert_unknown_authority" {
			t.Errorf("%s = %+v, want a failure of kind cert_unknown_authority", path, got)
		}
	}
}

// An account's assistant first opened while the installation's placeholder
// was the default (board 65 draws exactly that: the amber line above "发消息
// 给我的助理…") is not left behind on it. Once the administrator connects the
// company's model, makes it the default and deletes the placeholder — the
// board's last step — the assistant answers on the company's model.
func TestAssistantOpenedOnThePlaceholderFollowsTheConnectedModel(t *testing.T) {
	h, fake := newSuperHarness(t)
	cfgPath := filepath.Join(t.TempDir(), "providers.json")
	t.Setenv("POGO_CONFIG", cfgPath)
	placeholder := `{"default":"k3","providers":{"kimi":{"base_url":"http://10.0.0.1:8080/v1","placeholder":true}},"models":[{"id":"k3","provider":"kimi","context_window":200000}]}`
	if err := os.WriteFile(cfgPath, []byte(placeholder), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Reload(); err != nil {
		t.Fatal(err)
	}

	got := ensureSuper(t, h)
	res := h.do(http.MethodPost, "/api/sessions/"+got.SessionID+"/messages", `{"prompt":"你好"}`)
	res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("a message to the assistant on the placeholder: %d, want 409", res.StatusCode)
	}

	connected := `{"default":"qwen","providers":{"corp":{"base_url":"https://llm.corp.example/v1"}},"models":[{"id":"qwen","provider":"corp","context_window":131072}]}`
	put, _ := json.Marshal(map[string]any{"raw": connected})
	var saved struct {
		OK       bool     `json:"ok"`
		Warnings []string `json:"warnings"`
	}
	if err := decodeJSONBody(h.do(http.MethodPut, "/api/config", string(put)), &saved); err != nil || !saved.OK {
		t.Fatalf("saving the connected model: %v %+v", err, saved)
	}
	// The assistant's open conversation moved with it, so nothing is left behind unsynced.
	if len(saved.Warnings) != 0 {
		t.Fatalf("the save warned %q; the assistant's conversation should have followed", saved.Warnings)
	}
	if a, _ := h.mgr.studio.get(got.AgentID); a.Model != "qwen" {
		t.Fatalf("the assistant's model after the save = %q, want qwen", a.Model)
	}

	studioAsk(t, h, got.SessionID, "你好")
	if fake.model != "qwen" {
		t.Fatalf("the assistant answered on %q, want qwen", fake.model)
	}
	// Opening it again changes nothing more.
	if again := ensureSuper(t, h); again != got {
		t.Fatalf("ensure after the switch made another assistant: %+v vs %+v", again, got)
	}
}
