package web

// Saved secrets are write-only.
//
// The two files the settings pages edit can hold a credential in plain text:
// providers.json in a provider's request headers, its extra request
// parameters and the userinfo or query of its address; mcp.json in a server's
// bearer token, its headers, the environment of the command it runs, that
// command's arguments and the server's address, and in the token this machine
// asks of its own callers. (A provider's API key is not in either file — it
// lives in this process's environment — and is simply never sent back.)
//
// Once saved, none of those values is sent to a browser again. What goes out
// in its place is savedSecret, a fixed stand-in. What comes back in a save,
// or in a request to try a connection, is searched for the stand-in, and
// wherever it is found the value already on disk is put back: an edit that
// did not touch a secret keeps it without ever having seen it. Typing a new
// value replaces it, and removing the field removes it.
//
// A stand-in with nothing saved behind it — a header added under a new name,
// an entry whose name changed without the form saying so — is refused rather
// than written to the file as a value: the alternative is a credential that
// reads "********" and fails somewhere far from here.
//
// What counts as a secret is decided by where a value sits and what it is
// called, never by what it looks like: a header, variable or key whose name
// says so (sensitiveName), a bearer token, the password of a URL, a query
// parameter or command flag named for a credential. The rules mirror the
// ones the MCP export already applies in the page (mcpExport.ts), a little
// wider on names: hiding a value that was harmless costs retyping it, showing
// one that was not cannot be undone.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/internal/redact"
	"github.com/yosukeno/pogo/mcpclient"
)

// savedSecret stands in for a saved credential on its way to a browser and
// back: the same mark an error message carries where a credential was taken
// out of it.
const savedSecret = redact.Mark

// ── What is a secret ────────────────────────────────────────────────────────

var sensitiveExact = map[string]bool{
	"authorization": true, "proxy-authorization": true, "cookie": true, "set-cookie": true,
	"sshpass": true,
}

var sensitiveWords = []string{
	"token", "secret", "password", "passwd", "credential", "apikey", "api-key", "api_key",
	"auth", "signature", "session", "key",
}

// sensitiveName reports whether a header or an environment variable is named
// for a credential. Case-insensitive, and deliberately wide: X-Api-Key,
// GITHUB_TOKEN, Authorization, DB_PASSWORD, and also X-Idempotency-Key.
func sensitiveName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if sensitiveExact[lower] {
		return true
	}
	for _, word := range sensitiveWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

// A query parameter, a JSON key or a NAME=value assignment is judged by its
// whole name, not by a word inside it: "keyword" and "max_tokens" are not
// credentials. The list is the page's (mcpExport.ts), plus the usual suffixes.
var sensitiveKeyRE = regexp.MustCompile(`(?i)^(token|api[-_]?key|apikey|key|secret|access[-_]?token|refresh[-_]?token|password|passwd|sig|signature|auth|authorization|credential|private[-_]?key|client[-_]?secret|.*[-_](key|token|secret|password|passwd))$`)

func sensitiveKey(name string) bool {
	name = strings.TrimSpace(name)
	return strings.EqualFold(name, "SSHPASS") || sensitiveKeyRE.MatchString(name)
}

// A command flag named for a credential: --api-key, -token, --auth-token.
var (
	argFlagRE     = regexp.MustCompile(`^(-{1,2})([A-Za-z][\w-]*?)(?:=(.*))?$`)
	argCredNameRE = regexp.MustCompile(`(?i)(token|secret|password|passwd|api[-_]?key|apikey|credential|bearer|access[-_]?key|auth[-_]?token)$`)
	argOptionRE   = regexp.MustCompile(`^(-{1,2}[A-Za-z][\w-]*=)([\s\S]*)$`)
	argHeaderRE   = regexp.MustCompile(`^([A-Za-z0-9_-]+)(\s*:\s*)([\s\S]*)$`)
	argAssignRE   = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)=([\s\S]*)$`)
	varRefRE      = regexp.MustCompile(`\$(?:\{[A-Za-z_][A-Za-z0-9_]*\}|[A-Za-z_][A-Za-z0-9_]*)`)
)

// referenceOnly reports whether a value names variables instead of holding a
// secret: "$GITHUB_TOKEN", "Bearer ${TOKEN}". mcp.json expands such
// references when it connects; the text in the file gives nothing away, and
// showing it is what lets the user see which variable to set.
func referenceOnly(value string) bool {
	if !varRefRE.MatchString(value) {
		return false
	}
	rest := strings.ToLower(strings.TrimSpace(varRefRE.ReplaceAllString(value, "")))
	switch rest {
	case "", "bearer", "basic", "token", "bot":
		return true
	}
	return false
}

// ── An address ──────────────────────────────────────────────────────────────

// urlParts is an http(s) URL cut where credentials can sit, textually: the
// pieces are put back exactly as written, never re-encoded.
type urlParts struct {
	head     string // "https://"
	user     string // before the ':' of the userinfo
	password string
	hasUser  bool
	hasPass  bool
	rest     string // host and path
	query    []string
	hasQuery bool
	tail     string // "#fragment"
}

func cutURL(raw string) (urlParts, bool) {
	var p urlParts
	scheme := strings.Index(raw, "://")
	if scheme <= 0 || strings.ContainsAny(raw[:scheme], " \t\n") {
		return p, false
	}
	p.head = raw[:scheme+3]
	body := raw[scheme+3:]
	if hash := strings.Index(body, "#"); hash >= 0 {
		p.tail = body[hash:]
		body = body[:hash]
	}
	if q := strings.Index(body, "?"); q >= 0 {
		p.hasQuery = true
		p.query = strings.Split(body[q+1:], "&")
		body = body[:q]
	}
	authority := body
	if slash := strings.Index(body, "/"); slash >= 0 {
		authority = body[:slash]
	}
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		p.hasUser = true
		info := authority[:at]
		body = body[at+1:]
		if colon := strings.Index(info, ":"); colon >= 0 {
			p.user, p.password, p.hasPass = info[:colon], info[colon+1:], true
		} else {
			p.user = info
		}
	}
	p.rest = body
	return p, true
}

func (p urlParts) String() string {
	var b strings.Builder
	b.WriteString(p.head)
	if p.hasUser {
		b.WriteString(p.user)
		if p.hasPass {
			b.WriteString(":")
			b.WriteString(p.password)
		}
		b.WriteString("@")
	}
	b.WriteString(p.rest)
	if p.hasQuery {
		b.WriteString("?")
		b.WriteString(strings.Join(p.query, "&"))
	}
	b.WriteString(p.tail)
	return b.String()
}

func queryPair(pair string) (key, value string, hasValue bool) {
	if eq := strings.Index(pair, "="); eq >= 0 {
		key, value, hasValue = pair[:eq], pair[eq+1:], true
	} else {
		key = pair
	}
	if decoded, err := url.QueryUnescape(key); err == nil {
		key = decoded
	}
	return key, value, hasValue
}

// maskURL hides the password of a URL's userinfo and the value of every query
// parameter named for a credential. The host, the path and the names stay.
func maskURL(raw string) (string, bool) { return maskURLInto(raw, nil) }

// maskURLInto is maskURL that also records what it hid — as written and as
// decoded, since a message may quote either.
func maskURLInto(raw string, hidden *redact.Values) (string, bool) {
	p, ok := cutURL(raw)
	if !ok {
		return raw, false
	}
	note := func(value string) {
		if hidden == nil {
			return
		}
		hidden.Add(value)
		if decoded, err := url.QueryUnescape(value); err == nil {
			hidden.Add(decoded)
		}
	}
	changed := false
	if p.hasPass && p.password != "" {
		note(p.password)
		p.password, changed = savedSecret, true
	}
	for i, pair := range p.query {
		key, value, hasValue := queryPair(pair)
		if hasValue && value != "" && sensitiveKey(key) {
			note(value)
			p.query[i] = pair[:strings.Index(pair, "=")+1] + savedSecret
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	return p.String(), true
}

// restoreURL puts back what maskURL hid, from the URL that is saved.
func restoreURL(incoming, stored string) (string, error) {
	if !strings.Contains(incoming, savedSecret) {
		return incoming, nil
	}
	in, ok := cutURL(incoming)
	if !ok {
		return "", fmt.Errorf("it is not an address")
	}
	was, _ := cutURL(stored)
	if in.hasPass && in.password == savedSecret {
		if !was.hasPass || was.password == "" {
			return "", fmt.Errorf("no password is saved for it")
		}
		in.password = was.password
	}
	used := map[int]bool{}
	for i, pair := range in.query {
		key, value, _ := queryPair(pair)
		if value != savedSecret {
			continue
		}
		found := false
		for j, old := range was.query {
			oldKey, oldValue, hasValue := queryPair(old)
			if used[j] || !hasValue || oldKey != key {
				continue
			}
			in.query[i] = pair[:strings.Index(pair, "=")+1] + oldValue
			used[j], found = true, true
			break
		}
		if !found {
			return "", fmt.Errorf("no value is saved for its %q parameter", key)
		}
	}
	out := in.String()
	if strings.Contains(out, savedSecret) {
		return "", fmt.Errorf("nothing is saved in that place")
	}
	return out, nil
}

// ── A command's arguments ───────────────────────────────────────────────────

// maskArg hides the credential an argument carries by itself: an inline flag
// value (--api-key=…), a header written out ("Authorization: Bearer …"), an
// address with credentials in it, a NAME=value assignment. The name stays so
// the argument can still be recognised.
func maskArg(arg string) (string, bool) { return maskArgInto(arg, nil) }

// maskArgInto is maskArg that also records what it hid.
func maskArgInto(arg string, hidden *redact.Values) (string, bool) {
	note := func(value string) {
		if hidden != nil {
			hidden.Add(value)
		}
	}
	if m := argFlagRE.FindStringSubmatch(arg); m != nil && strings.Contains(arg, "=") && argCredNameRE.MatchString(m[2]) {
		if m[3] == "" || referenceOnly(m[3]) {
			return arg, false
		}
		note(m[3])
		return m[1] + m[2] + "=" + savedSecret, true
	}
	prefix, value := "", arg
	if m := argOptionRE.FindStringSubmatch(arg); m != nil {
		prefix, value = m[1], m[2]
	}
	if m := argHeaderRE.FindStringSubmatch(value); m != nil && sensitiveName(m[1]) && !strings.HasPrefix(m[3], "//") {
		if m[3] == "" || referenceOnly(m[3]) {
			return arg, false
		}
		note(m[3])
		return prefix + m[1] + m[2] + savedSecret, true
	}
	if strings.HasPrefix(strings.ToLower(value), "http://") || strings.HasPrefix(strings.ToLower(value), "https://") {
		if masked, ok := maskURLInto(value, hidden); ok {
			return prefix + masked, true
		}
		return arg, false
	}
	if m := argAssignRE.FindStringSubmatch(arg); m != nil && (argCredNameRE.MatchString(m[1]) || sensitiveKey(m[1])) {
		if m[2] == "" || referenceOnly(m[2]) {
			return arg, false
		}
		note(m[2])
		return m[1] + "=" + savedSecret, true
	}
	return arg, false
}

// credentialFlag reports whether an argument is a flag that takes its
// credential as the next argument: "--api-key", with "sk-…" after it.
func credentialFlag(arg string) bool {
	m := argFlagRE.FindStringSubmatch(arg)
	return m != nil && !strings.Contains(arg, "=") && argCredNameRE.MatchString(m[2])
}

func maskArgs(args []string) ([]string, bool) { return maskArgsInto(args, nil) }

// maskArgsInto is maskArgs that also records what it hid.
func maskArgsInto(args []string, hidden *redact.Values) ([]string, bool) {
	if len(args) == 0 {
		return args, false
	}
	out := make([]string, len(args))
	changed := false
	for i, arg := range args {
		out[i] = arg
		if i > 0 && credentialFlag(args[i-1]) && arg != "" && !strings.HasPrefix(arg, "-") && !referenceOnly(arg) {
			if hidden != nil {
				hidden.Add(arg)
			}
			out[i], changed = savedSecret, true
			continue
		}
		if masked, ok := maskArgInto(arg, hidden); ok {
			out[i], changed = masked, true
		}
	}
	return out, changed
}

// restoreArgs puts back what maskArgs hid. An argument is matched to the
// saved one that masks to the same text — at the same position when it is
// still there, else wherever it moved to — so reordering the arguments or
// adding one in front does not lose a secret.
func restoreArgs(incoming, stored []string) ([]string, error) {
	needs := false
	for _, arg := range incoming {
		if strings.Contains(arg, savedSecret) {
			needs = true
			break
		}
	}
	if !needs {
		return incoming, nil
	}
	masked, _ := maskArgs(stored)
	out := append([]string(nil), incoming...)
	used := map[int]bool{}
	matches := func(i, j int) bool {
		if used[j] || masked[j] != incoming[i] || stored[j] == masked[j] {
			return false
		}
		// A bare stand-in is only told apart by the flag before it.
		if incoming[i] == savedSecret {
			return i > 0 && j > 0 && incoming[i-1] == stored[j-1]
		}
		return true
	}
	for i, arg := range incoming {
		if !strings.Contains(arg, savedSecret) {
			continue
		}
		pick := -1
		if i < len(stored) && matches(i, i) {
			pick = i
		} else {
			for j := range stored {
				if matches(i, j) {
					pick = j
					break
				}
			}
		}
		if pick < 0 {
			return nil, fmt.Errorf("argument %d keeps a saved value, but nothing is saved in that place; type it again", i+1)
		}
		out[i], used[pick] = stored[pick], true
	}
	return out, nil
}

// ── Free-form JSON (a provider's extra request parameters) ──────────────────

// maskJSON returns a copy of a decoded JSON value with every string that sits
// under a key named for a credential hidden.
func maskJSON(v any) (any, bool) { return maskJSONInto(v, nil) }

// maskJSONInto is maskJSON that also records what it hid.
func maskJSONInto(v any, hidden *redact.Values) (any, bool) {
	switch node := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		changed := false
		for key, value := range node {
			if text, ok := value.(string); ok && text != "" && sensitiveKey(key) {
				if hidden != nil {
					hidden.Add(text)
				}
				out[key], changed = savedSecret, true
				continue
			}
			masked, c := maskJSONInto(value, hidden)
			out[key] = masked
			changed = changed || c
		}
		return out, changed
	case []any:
		out := make([]any, len(node))
		changed := false
		for i, value := range node {
			masked, c := maskJSONInto(value, hidden)
			out[i] = masked
			changed = changed || c
		}
		return out, changed
	}
	return v, false
}

// restoreJSON puts back what maskJSON hid, from the saved value at the same
// place. where names the place for the error.
func restoreJSON(incoming, stored any, where string) (any, error) {
	switch node := incoming.(type) {
	case string:
		if node != savedSecret {
			return node, nil
		}
		if old, ok := stored.(string); ok && old != "" && old != savedSecret {
			return old, nil
		}
		return nil, fmt.Errorf("%s keeps a saved value, but nothing is saved in that place; type it again", where)
	case map[string]any:
		was, _ := stored.(map[string]any)
		out := make(map[string]any, len(node))
		for key, value := range node {
			restored, err := restoreJSON(value, was[key], where+"."+key)
			if err != nil {
				return nil, err
			}
			out[key] = restored
		}
		return out, nil
	case []any:
		was, _ := stored.([]any)
		out := make([]any, len(node))
		for i, value := range node {
			var old any
			if i < len(was) {
				old = was[i]
			}
			restored, err := restoreJSON(value, old, fmt.Sprintf("%s[%d]", where, i))
			if err != nil {
				return nil, err
			}
			out[i] = restored
		}
		return out, nil
	}
	return incoming, nil
}

// ── A map of named values (headers, environment) ────────────────────────────

// maskNamed hides the values of a headers or environment map whose names say
// they are credentials. With references on, a value that only names
// variables is left as it is (mcp.json expands them; providers.json does not).
func maskNamed(values map[string]string, references bool) (map[string]string, bool) {
	return maskNamedInto(values, references, nil)
}

// maskNamedInto is maskNamed that also records what it hid.
func maskNamedInto(values map[string]string, references bool, hidden *redact.Values) (map[string]string, bool) {
	if len(values) == 0 {
		return values, false
	}
	out := make(map[string]string, len(values))
	changed := false
	for name, value := range values {
		if value != "" && sensitiveName(name) && !(references && referenceOnly(value)) {
			if hidden != nil {
				hidden.Add(value)
			}
			out[name], changed = savedSecret, true
			continue
		}
		out[name] = value
	}
	return out, changed
}

func restoreNamed(incoming, stored map[string]string, what string) (map[string]string, error) {
	var out map[string]string
	for name, value := range incoming {
		if value != savedSecret {
			continue
		}
		old, ok := stored[name]
		if !ok {
			// Header names are case-insensitive on the wire; a retyped
			// capital must not cost the value.
			for candidate, v := range stored {
				if strings.EqualFold(candidate, name) {
					old, ok = v, true
					break
				}
			}
		}
		if !ok || old == "" || old == savedSecret {
			return nil, fmt.Errorf("%s %q keeps a saved value, but none is saved under that name; type it again", what, name)
		}
		if out == nil {
			out = make(map[string]string, len(incoming))
			for k, v := range incoming {
				out[k] = v
			}
		}
		out[name] = old
	}
	if out == nil {
		return incoming, nil
	}
	return out, nil
}

// ── providers.json ──────────────────────────────────────────────────────────

// maskProviders returns a copy of the file safe to send to a browser, and
// whether anything in it was hidden.
func maskProviders(f config.FileShape) (config.FileShape, bool) {
	return maskProvidersInto(f, nil)
}

// maskProvidersInto is maskProviders that also records what it hid.
func maskProvidersInto(f config.FileShape, hidden *redact.Values) (config.FileShape, bool) {
	if len(f.Providers) == 0 {
		return f, false
	}
	out := f
	out.Providers = maps.Clone(f.Providers)
	changed := false
	for name, pf := range f.Providers {
		if masked, ok := maskNamedInto(pf.Headers, false, hidden); ok {
			pf.Headers, changed = masked, true
		}
		if masked, ok := maskURLInto(pf.BaseURL, hidden); ok {
			pf.BaseURL, changed = masked, true
		}
		if pf.ExtraBody != nil {
			if masked, ok := maskJSONInto(map[string]any(pf.ExtraBody), hidden); ok {
				pf.ExtraBody, changed = masked.(map[string]any), true
			}
		}
		out.Providers[name] = pf
	}
	return out, changed
}

// providerSecrets lists every value maskProviders would hide in a file. A
// message about the file — a validation error that quotes an address, a
// warning — is passed through its Apply before it goes to a browser.
func providerSecrets(f config.FileShape) *redact.Values {
	var hidden redact.Values
	maskProvidersInto(f, &hidden)
	return &hidden
}

// restoreProviderFields puts back, into the fields of one provider entry, the
// values that came in as stand-ins, from the saved entry of the given name.
// The fields are passed one by one because a connection test sends them
// without the rest of an entry.
func restoreProviderFields(name string, headers *map[string]string, baseURL *string, extraBody *map[string]any, stored config.FileShape, from string) error {
	was := stored.Providers[from]
	restored, err := restoreNamed(*headers, was.Headers, fmt.Sprintf("provider %q: header", name))
	if err != nil {
		return err
	}
	*headers = restored
	base, err := restoreURL(*baseURL, was.BaseURL)
	if err != nil {
		return fmt.Errorf("provider %q: its address keeps a saved value, but %v; type it again", name, err)
	}
	*baseURL = base
	if *extraBody != nil {
		var old any
		if was.ExtraBody != nil {
			old = map[string]any(was.ExtraBody)
		}
		body, err := restoreJSON(map[string]any(*extraBody), old, fmt.Sprintf("provider %q: extra_body", name))
		if err != nil {
			return err
		}
		*extraBody = body.(map[string]any)
	}
	return nil
}

// restoreProviders does that for every provider of an incoming file. renamed
// maps a provider's new name to the name it is saved under, for a form that
// let the user rename it: without it a renamed provider's secrets would have
// nothing to be restored from.
func restoreProviders(f *config.FileShape, stored config.FileShape, renamed map[string]string) error {
	for name, pf := range f.Providers {
		from := name
		if old, ok := renamed[name]; ok && old != "" {
			from = old
		}
		if err := restoreProviderFields(name, &pf.Headers, &pf.BaseURL, &pf.ExtraBody, stored, from); err != nil {
			return err
		}
		f.Providers[name] = pf
	}
	return nil
}

var rawPairRE = regexp.MustCompile(`("(?:[^"\\]|\\.)*")(\s*:\s*)("(?:[^"\\]|\\.)*")`)

// maskProvidersRaw is the file's text with its secrets hidden, for the raw
// editor. A file with nothing to hide is returned byte for byte. One with
// something to hide is written out again from its masked form — the same
// layout a save produces. A file that is not JSON at all (which is when the
// raw editor is needed most) is masked by name, pair by pair, where it stands.
func maskProvidersRaw(raw []byte) string {
	var f config.FileShape
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err == nil {
		masked, changed := maskProviders(f)
		if !changed {
			return string(raw)
		}
		if out, err := json.MarshalIndent(masked, "", "  "); err == nil {
			return string(out) + "\n"
		}
	}
	// Valid JSON the strict decoder refuses (an unknown field): mask the same
	// places in the generic tree, so the unknown field stays for the user to fix.
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err == nil {
		changed := false
		if providers, ok := tree["providers"].(map[string]any); ok {
			for _, entry := range providers {
				pf, ok := entry.(map[string]any)
				if !ok {
					continue
				}
				if headers, ok := pf["headers"].(map[string]any); ok {
					for name, value := range headers {
						if text, ok := value.(string); ok && text != "" && sensitiveName(name) {
							headers[name], changed = savedSecret, true
						}
					}
				}
				if base, ok := pf["base_url"].(string); ok {
					if masked, ok := maskURL(base); ok {
						pf["base_url"], changed = masked, true
					}
				}
				if body, ok := pf["extra_body"]; ok {
					if masked, ok := maskJSON(body); ok {
						pf["extra_body"], changed = masked, true
					}
				}
			}
		}
		if !changed {
			return string(raw)
		}
		if out, err := json.MarshalIndent(tree, "", "  "); err == nil {
			return string(out) + "\n"
		}
	}
	return rawPairRE.ReplaceAllStringFunc(string(raw), func(pair string) string {
		m := rawPairRE.FindStringSubmatch(pair)
		var key, value string
		if json.Unmarshal([]byte(m[1]), &key) != nil || json.Unmarshal([]byte(m[3]), &value) != nil || value == "" {
			return pair
		}
		if key == "base_url" {
			if masked, ok := maskURL(value); ok {
				encoded, _ := json.Marshal(masked)
				return m[1] + m[2] + string(encoded)
			}
			return pair
		}
		if sensitiveName(key) && key != "key_env" && key != "base_url_env" {
			return m[1] + m[2] + `"` + savedSecret + `"`
		}
		return pair
	})
}

// ── What a connection test says back ────────────────────────────────────────

// probeSecrets lists what a connection test sends as credentials: the key,
// and whatever the masking rules above would hide in its headers, its address
// and its extra request parameters. A test's answer quotes freely — net/http
// writes the address it dialed into every transport error, and a gateway that
// refuses a key may say which key — so the answer is passed through Apply
// before it goes back: what the form could not read, a test must not read
// out either.
func probeSecrets(key string, headers map[string]string, address string, extraBody map[string]any) *redact.Values {
	var hidden redact.Values
	hidden.Add(key)
	maskNamedInto(headers, false, &hidden)
	maskURLInto(address, &hidden)
	if extraBody != nil {
		maskJSONInto(map[string]any(extraBody), &hidden)
	}
	return &hidden
}

// ── mcp.json ────────────────────────────────────────────────────────────────

func maskMCPServer(sc *mcpclient.ServerConfig, hidden *redact.Values) *mcpclient.ServerConfig {
	if sc == nil {
		return nil
	}
	out := *sc
	if out.BearerToken != "" {
		if hidden != nil {
			hidden.Add(out.BearerToken)
		}
		out.BearerToken = savedSecret
	}
	out.Headers, _ = maskNamedInto(sc.Headers, true, hidden)
	out.Env, _ = maskNamedInto(sc.Env, true, hidden)
	out.URL, _ = maskURLInto(sc.URL, hidden)
	out.Args, _ = maskArgsInto(sc.Args, hidden)
	return &out
}

// maskMCP returns a copy of the configuration safe to send to a browser.
func maskMCP(c mcpclient.Config) mcpclient.Config { return maskMCPInto(c, nil) }

// maskMCPInto is maskMCP that also records what it hid.
func maskMCPInto(c mcpclient.Config, hidden *redact.Values) mcpclient.Config {
	out := c
	if c.Servers != nil {
		out.Servers = make(map[string]*mcpclient.ServerConfig, len(c.Servers))
		for name, sc := range c.Servers {
			out.Servers[name] = maskMCPServer(sc, hidden)
		}
	}
	if c.Server != nil && c.Server.Token != "" {
		if hidden != nil {
			hidden.Add(c.Server.Token)
		}
		section := *c.Server
		section.Token = savedSecret
		out.Server = &section
	}
	return out
}

// mcpSecrets lists every value maskMCP would hide in a configuration. A
// message about it — a validation error that quotes an address — is passed
// through its Apply before it goes to a browser.
func mcpSecrets(c mcpclient.Config) *redact.Values {
	var hidden redact.Values
	maskMCPInto(c, &hidden)
	return &hidden
}

// storedMCP is mcp.json as it sits on disk, read leniently: it is only where
// saved secrets are restored from, and what a message about the file is
// cleaned of, so a file that fails validation still gives what it holds.
func storedMCP(path string) mcpclient.Config {
	var c mcpclient.Config
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &c)
	}
	return c
}

// restoreMCPServer puts back, into one server entry, the values that came in
// as stand-ins, from the entry saved under the same name. stored may be nil:
// an entry that is new has nothing to restore, and must carry no stand-in.
func restoreMCPServer(name string, sc, stored *mcpclient.ServerConfig) error {
	if sc == nil {
		return nil
	}
	if stored == nil {
		stored = &mcpclient.ServerConfig{}
	}
	if sc.BearerToken == savedSecret {
		if stored.BearerToken == "" {
			return fmt.Errorf("server %q: its token keeps a saved value, but no token is saved for it; type it again", name)
		}
		sc.BearerToken = stored.BearerToken
	}
	headers, err := restoreNamed(sc.Headers, stored.Headers, fmt.Sprintf("server %q: header", name))
	if err != nil {
		return err
	}
	sc.Headers = headers
	env, err := restoreNamed(sc.Env, stored.Env, fmt.Sprintf("server %q: environment variable", name))
	if err != nil {
		return err
	}
	sc.Env = env
	address, err := restoreURL(sc.URL, stored.URL)
	if err != nil {
		return fmt.Errorf("server %q: its address keeps a saved value, but %v; type it again", name, err)
	}
	sc.URL = address
	args, err := restoreArgs(sc.Args, stored.Args)
	if err != nil {
		return fmt.Errorf("server %q: %w", name, err)
	}
	sc.Args = args
	return nil
}

// restoreMCP does that for every server of an incoming configuration, and for
// the token this machine asks of its own callers.
func restoreMCP(c *mcpclient.Config, stored mcpclient.Config) error {
	for name, sc := range c.Servers {
		if err := restoreMCPServer(name, sc, stored.Servers[name]); err != nil {
			return err
		}
	}
	if c.Server != nil && c.Server.Token == savedSecret {
		if stored.Server == nil || stored.Server.Token == "" {
			return fmt.Errorf("the serving token keeps a saved value, but no token is saved; type it again")
		}
		c.Server.Token = stored.Server.Token
	}
	return nil
}
