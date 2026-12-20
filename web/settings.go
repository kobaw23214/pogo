package web

// Model endpoint settings: GET/PUT /api/config.
//
// The dialog edits providers.json — base URLs, which environment variable
// holds each key, the model list, the default — and optionally supplies key
// values, which are applied to this process's environment so they take effect
// on the next Resolve without a restart. The file itself never holds a
// credential (see config/file.go for why that line exists); the values set
// here live in process memory and whatever environment-management the
// operator does elsewhere.
//
// What is saved is write-only from the browser's side: a key value is never
// sent back, and a credential the file itself holds (a request header, the
// password of an address) goes out as a stand-in and is put back on the way
// in — see secretmask.go.
//
// Same trust bar as the rest of /api: whoever holds the token can already
// point bash at any host, so redirecting where a credential is sent grants
// nothing new — but the endpoint is still an authenticated mutation of a
// security-relevant file, which is why validation is config.Validate rather
// than a trusting decode.

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/config"
)

// envNameRE mirrors config's own check: a key must name a variable, not be
// pasted content. Duplicated here rather than exported because the check the
// dialog needs is on the env map's keys, a shape config has no type for.
var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var envKeySanitize = regexp.MustCompile(`[^A-Z0-9_]`)

// Serialize credentials, catalog save and live-session reconciliation as one
// settings operation. This mutex is never taken by a running model request.
var modelSettingsSaveMu sync.Mutex

// conventionalKeyEnv is the variable a provider without an explicit key_env is
// understood to mean: <NAME>_API_KEY, the naming deploy.env already follows
// (kimi → KIMI_API_KEY). The dialog's own placeholder teaches the same rule.
func conventionalKeyEnv(name string) string {
	n := envKeySanitize.ReplaceAllString(strings.ToUpper(strings.TrimSpace(name)), "_")
	if n == "" {
		return ""
	}
	return n + "_API_KEY"
}

// envKeyFor resolves the credential this provider would send: the configured
// key_env, or its conventional fallback — so a row with key_env left empty
// still shows (and probes with) the key the operator most likely means.
func envKeyFor(name, keyEnv string) string {
	if env := strings.TrimSpace(keyEnv); env != "" {
		return strings.TrimSpace(os.Getenv(env))
	}
	if conventional := conventionalKeyEnv(name); conventional != "" {
		return strings.TrimSpace(os.Getenv(conventional))
	}
	return ""
}

// configuredProviderHost reports whether host names a provider the config
// already trusts — the boundary a server-resolved key may be sent within.
func configuredProviderHost(host string) bool {
	for _, p := range config.Providers() {
		if pu, err := url.Parse(p.BaseURL); err == nil && strings.EqualFold(pu.Hostname(), host) {
			return true
		}
	}
	return false
}

// launchEnv remembers, for each variable a save on the Models page has set,
// whether it had a value before the page set it — the value pogo was started
// with, from deploy.env or wherever the operator keeps it. A key pasted on the
// page lives in this process's memory only, and the page says so when the
// variable a restart reads it from is empty.
var launchEnv = struct {
	sync.Mutex
	had map[string]bool
}{had: map[string]bool{}}

// notePageSetEnv is called before the page sets a variable.
func notePageSetEnv(name string) {
	launchEnv.Lock()
	defer launchEnv.Unlock()
	if _, seen := launchEnv.had[name]; !seen {
		launchEnv.had[name] = strings.TrimSpace(os.Getenv(name)) != ""
	}
}

// keyEnvFromLaunch reports whether a variable has a value that did not come
// from the Models page: one a restart brings back.
func keyEnvFromLaunch(name string) bool {
	launchEnv.Lock()
	had, seen := launchEnv.had[name]
	launchEnv.Unlock()
	if seen {
		return had
	}
	return strings.TrimSpace(os.Getenv(name)) != ""
}

// handleKeyEnv answers, for the variable a provider's key is read from,
// whether the environment pogo was started with gives it a value: what the
// Models page needs to say "the key you pasted is gone after a restart"
// before anything is saved. Only empty or not; the value never leaves.
func (s *Server) handleKeyEnv(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if !envNameRE.MatchString(name) {
		writeErr(w, http.StatusBadRequest, errors.New("name must be an environment variable name"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "from_environment": keyEnvFromLaunch(name)})
}

// handleGetConfig serves the settings dialog's initial state: the file as it
// sits on disk (parsed when possible, raw always) plus which providers
// currently have a key in the environment.
func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	path, err := config.Path()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		// A missing or unreadable file is a state to render (the raw editor
		// starts empty), not a 500: the whole point of the dialog is to bring
		// that file into existence.
		writeJSON(w, http.StatusOK, map[string]any{
			"path": path, "raw": "", "file": nil, "read_error": err.Error(),
			"providers": []map[string]any{},
		})
		return
	}

	var f config.FileShape
	// Strict like config.Load: the dialog should see the same refusal a
	// restart would see, not a silently half-parsed file.
	parseErr := ""
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		parseErr = err.Error()
	}

	// Nothing saved as a secret leaves here: the file goes out masked, as a
	// structure and as text, and the key behind key_env is reported only as
	// "configured" — whether one is there, never what it is.
	masked, _ := maskProviders(f)
	providers := make([]map[string]any, 0, len(masked.Providers))
	for name, pf := range masked.Providers {
		entry := map[string]any{
			"name":                name,
			"base_url":            pf.BaseURL,
			"key_env":             pf.KeyEnv,
			"headers":             pf.Headers,
			"extra_body":          pf.ExtraBody,
			"allow_insecure_http": pf.AllowInsecureHTTP,
			"base_url_env":        pf.BaseURLEnv,
			"configured":          config.Configured(name),
			"placeholder":         pf.Placeholder,
		}
		// Whether the key will still be there after a restart: only whether the
		// variable pogo was started with is empty, never what it holds.
		if env := strings.TrimSpace(pf.KeyEnv); envNameRE.MatchString(env) {
			entry["key_env_from_environment"] = keyEnvFromLaunch(env)
		}
		providers = append(providers, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":        path,
		"raw":         maskProvidersRaw(raw),
		"file":        &masked,
		"parse_error": parseErr,
		"providers":   providers,
		"default":     config.DefaultModel(),
	})
}

// storedProviders is providers.json as it sits on disk, read leniently: it is
// only where saved secrets are restored from, and a file that will not read
// simply has none to give.
func storedProviders() config.FileShape {
	var f config.FileShape
	path, err := config.Path()
	if err != nil {
		return f
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return f
	}
	_ = json.Unmarshal(raw, &f)
	return f
}

// handleSaveConfig validates and writes the edited configuration, then reloads
// the in-memory tables. Body: {"file": {...}} or {"raw": "..."} for the JSON
// editor, plus an optional "env" map of variable-name → key value applied to
// this process before the reload so Configured answers truthfully at once.
func (s *Server) handleSaveConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		File *config.FileShape `json:"file"`
		Raw  *string           `json:"raw"`
		Env  map[string]string `json:"env"`
		// RestoreFrom says, for a provider the form renamed, which saved
		// provider its hidden values belong to: {"providers": {new: old}}.
		RestoreFrom struct {
			Providers map[string]string `json:"providers"`
		} `json:"restore_from"`
	}
	rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := decodeLenientJSON(rawBody, &body); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}

	var f config.FileShape
	switch {
	case body.Raw != nil:
		// The raw editor's text is parsed strictly — same decoder, same rules
		// as a restart — so what saves here is exactly what would load there.
		dec := json.NewDecoder(bytes.NewReader([]byte(*body.Raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid providers.json: %w", err))
			return
		}
	case body.File != nil:
		f = *body.File
	default:
		writeErr(w, http.StatusBadRequest, errors.New(`nothing to save: pass "file" or "raw"`))
		return
	}

	modelSettingsSaveMu.Lock()
	defer modelSettingsSaveMu.Unlock()

	// What came in as a stand-in for a saved secret gets the saved value back
	// before anything is validated or written; a stand-in with nothing behind
	// it is an error the user can act on, not a value.
	if err := restoreProviders(&f, storedProviders(), body.RestoreFrom.Providers); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	// Key values first, so the reload's merge and every later Configured call
	// see them. Empty values are left alone: the dialog sends only what the
	// user typed, so an untouched key never wipes the environment.
	for k, v := range body.Env {
		if !envNameRE.MatchString(k) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf(
				"env key %q is not an environment variable name", k))
			return
		}
		if v = strings.TrimSpace(v); v != "" {
			notePageSetEnv(k)
			os.Setenv(k, v)
		}
	}

	// From here on f holds the real values, and a message about it — a
	// validation error, a warning — may quote one.
	secrets := providerSecrets(f)
	warnings, err := config.Save(f)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New(secrets.Apply(err.Error())))
		return
	}
	// Every account's assistant runs on the workspace default and may switch
	// to any connected model: it takes this save's default and models now —
	// before the conversations are synced, or its own would fail to when the
	// save took their model away.
	s.mgr.followServerModels()
	// Reloading the catalog alone leaves existing sessions' clients, context
	// limits and compression thresholds pointing at their original snapshots.
	warnings = append(warnings, s.mgr.syncModelConfigs()...)
	for i, warning := range warnings {
		warnings[i] = secrets.Apply(warning)
	}
	if s.opts.Logger != nil {
		s.opts.Logger.Printf("provider configuration updated via settings dialog")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"warnings": warnings,
		"default":  config.DefaultModel(),
		"models":   len(config.Catalog()),
	})
}

// restoreProbeSecrets puts the saved values back into a connection test's
// request: the page tests with what its form holds, and what the form holds
// of a saved secret is the stand-in.
func restoreProbeSecrets(name, savedAs string, headers *map[string]string, baseURL *string, extraBody *map[string]any) error {
	from := strings.TrimSpace(savedAs)
	if from == "" {
		from = name
	}
	return restoreProviderFields(name, headers, baseURL, extraBody, storedProviders(), from)
}

// handleProbeConfig runs the dialog's curl for real, from this process: the
// server sits on the networks the gateways live on and a browser does not
// (intranet base URLs, custom headers a preflight would sink). The request it
// sends is the one the preview shows — same join, same header order, same
// extra_body merge — with the key resolved the same way the wire client would
// (typed value first, then key_env). Same trust bar as the rest of /api: the
// token holder can already point bash at any host.
func (s *Server) handleProbeConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name      string            `json:"name"`
		BaseURL   string            `json:"base_url"`
		KeyEnv    string            `json:"key_env"`
		Key       string            `json:"key"`
		Model     string            `json:"model"`
		Headers   map[string]string `json:"headers"`
		ExtraBody map[string]any    `json:"extra_body"`
		Stream    bool              `json:"stream"`
		// SavedAs is the name the provider is saved under, when the form has
		// renamed it: where its hidden values are restored from.
		SavedAs string `json:"saved_as"`
	}
	rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := decodeLenientJSON(rawBody, &body); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body: %w", err))
		return
	}
	if err := restoreProbeSecrets(body.Name, body.SavedAs, &body.Headers, &body.BaseURL, &body.ExtraBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	u, err := url.Parse(strings.TrimSuffix(strings.TrimSpace(body.BaseURL), "/") + "/chat/completions")
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, errors.New("base_url must be an absolute http(s) URL"))
		return
	}

	key := strings.TrimSpace(body.Key)
	envKey := ""
	if key == "" {
		envKey = envKeyFor(body.Name, body.KeyEnv)
		key = envKey
	}
	// A key the server resolved from its own environment is a credential this
	// process holds, and where it may be sent is bounded by the configuration,
	// not by whatever this request names. The trust bar in this file's header
	// — "the token holder can already point bash at any host" — died with the
	// sandbox: bash has no network and no keys now, so this endpoint is the
	// easier exfiltration path, and it has to be the stricter one. An
	// env-resolved key therefore rides only to a host providers.json already
	// names. Probing a brand-new host takes a key typed into the dialog,
	// which is the user handing it over deliberately.
	if envKey != "" && !configuredProviderHost(u.Hostname()) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf(
			"probing %s with a server-resolved key is refused: the host is not in providers.json; type the key explicitly to send it to a new host", u.Hostname()))
		return
	}
	payload := map[string]any{
		"model":    body.Model,
		"messages": []map[string]string{{"role": "user", "content": "ping"}},
		"stream":   body.Stream,
	}
	if body.Stream {
		payload["stream_options"] = map[string]any{"include_usage": true}
	}
	for k, v := range body.ExtraBody {
		payload[k] = v // custom keys win — the merge rule everywhere else here
	}
	jsonBody, err := json.Marshal(payload)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(jsonBody))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body.Stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	for k, v := range body.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}

	start := time.Now()
	// A key is never re-posted across a redirect: the 3xx becomes the probe
	// result, surfacing a moved or misleading gateway instead of silently
	// following it wherever it points.
	client := http.DefaultClient
	if key != "" {
		client = &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	// What this request carried as credentials is taken out of whatever comes
	// back about it — the address in a transport error, a key quoted by the
	// gateway that refused it (secretmask.go).
	secrets := probeSecrets(key, body.Headers, body.BaseURL, body.ExtraBody)
	resp, err := client.Do(req)
	if err != nil {
		res := map[string]any{
			"ok": false, "elapsed_ms": time.Since(start).Milliseconds(), "error": secrets.Apply(err.Error()),
		}
		if kind := probeErrorKind(err); kind != "" {
			res["error_kind"] = kind
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	defer resp.Body.Close()

	// A streaming probe stops at 64 KiB or the deadline — whichever comes
	// first; bytes in hand before a timeout count as a live stream, not a
	// failure.
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	res := map[string]any{
		"ok":           true,
		"status":       resp.StatusCode,
		"status_text":  resp.Status,
		"content_type": resp.Header.Get("Content-Type"),
		"elapsed_ms":   time.Since(start).Milliseconds(),
		"body":         secrets.Apply(string(data)),
	}
	if readErr != nil {
		if len(data) > 0 {
			res["truncated"] = true
		} else {
			res["ok"] = false
			res["error"] = secrets.Apply(readErr.Error())
		}
	}
	writeJSON(w, http.StatusOK, res)
}

// probeErrorKind names the certificate problem behind a connection test that
// failed, so the page can say which one and what to do about it — a company's
// own CA the server does not trust yet, a certificate past its date, or one
// issued for another name. "" for anything else, which the page reads from
// the error's text as before. Read from the error's type rather than its
// words: the words differ between Go versions and between platforms.
func probeErrorKind(err error) string {
	var hostname x509.HostnameError
	if errors.As(err, &hostname) {
		return "cert_name"
	}
	var invalid x509.CertificateInvalidError
	if errors.As(err, &invalid) && invalid.Reason == x509.Expired {
		return "cert_expired"
	}
	var unknown x509.UnknownAuthorityError
	if errors.As(err, &unknown) {
		return "cert_unknown_authority"
	}
	return ""
}
