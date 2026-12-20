package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/tools"
)

// An MCP server asking the person something in the middle of a call
// (elicitation, MCP 2026-07-28 client/elicitation): a form to fill in, or a
// page to open and come back from. It is shown on the question card, as a
// question of the model's is (user_input.go, UserInputBar.vue), with four
// rules of its own:
//
//   - What the person types goes to the server and nowhere else: not to the
//     model, not into the conversation, the events, the logs or the question
//     store. The conversation keeps what was asked (the fields' titles, the
//     link's host) and how it ended, on the call's details (tools.MCPElicitation).
//   - Nobody to answer, nobody asked: a run with no person in it (a scheduled
//     task, a workflow, a sentinel, an unattended server, a run an MCP client
//     of ours started) cancels the request at once, as Claude Code does when
//     no one can answer.
//   - A form that asks for a password, a key or the like is declined on the
//     person's behalf without being shown. The specification forbids servers
//     to ask for these in a form (they belong on the service's own page, the
//     link mode); this is Pogo not relying on every server to obey.
//   - While the person answers, the call's own timeout stands still
//     (tools.PauseMCPCallClock), and the run's watchdog counts it as waiting
//     for them (a pending question holds the run: hub.runQuiet).

// MCPInputSource says who asks, on a question card that is a server's
// request rather than the model's question.
type MCPInputSource struct {
	Kind    string `json:"kind"` // "mcp" or "dsh" (host-only plugin confirmation)
	Server  string `json:"server"`
	Host    string `json:"host,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Mode    string `json:"mode"` // "form" or "url"
	Message string `json:"message"`
}

// MCPInputField is one field of a server's form, as the card draws it.
type MCPInputField struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	// Kind is "text", "number", "integer", "boolean", "choice" (one of the
	// options) or "choices" (several).
	Kind      string           `json:"kind"`
	Format    string           `json:"format,omitempty"` // text: email, uri, date or date-time
	Required  bool             `json:"required,omitempty"`
	Default   any              `json:"default,omitempty"`
	MinLength *int             `json:"min_length,omitempty"`
	MaxLength *int             `json:"max_length,omitempty"`
	Minimum   *float64         `json:"minimum,omitempty"`
	Maximum   *float64         `json:"maximum,omitempty"`
	MinItems  *int             `json:"min_items,omitempty"`
	MaxItems  *int             `json:"max_items,omitempty"`
	Options   []MCPInputOption `json:"options,omitempty"`
}

// MCPInputOption is one value a choice field takes, and what it is called.
type MCPInputOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Bounds on what a server can put on the card: a form is something a person
// reads and fills in, not a document.
const (
	maxMCPFormFields   = 20
	maxMCPFormOptions  = 50
	maxMCPFieldName    = 100
	maxMCPFieldTitle   = 200
	maxMCPDescription  = 1000
	maxMCPInputMessage = 2000
	maxMCPLinkLength   = 4096
)

var errMCPFormShape = errors.New("the form cannot be shown")

// mcpFormFields turns a form's requestedSchema into the card's fields. The
// SDK has already refused what the specification does not allow (nesting,
// other types); this refuses what the card does not draw, and bounds sizes.
//
// The order: the SDK hands the schema over as a map, so the server's own
// order of properties is gone by the time it arrives. Required fields come
// first, in the order "required" names them; the others after, by name.
func mcpFormFields(schema any) ([]MCPInputField, error) {
	if schema == nil {
		return nil, nil
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil, errMCPFormShape
	}
	var s struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, errMCPFormShape
	}
	if s.Type != "" && s.Type != "object" {
		return nil, errMCPFormShape
	}
	if len(s.Properties) > maxMCPFormFields {
		return nil, fmt.Errorf("%w: %d fields, at most %d", errMCPFormShape, len(s.Properties), maxMCPFormFields)
	}
	required := map[string]bool{}
	var order []string
	for _, name := range s.Required {
		if _, ok := s.Properties[name]; ok && !required[name] {
			required[name] = true
			order = append(order, name)
		}
	}
	var rest []string
	for name := range s.Properties {
		if !required[name] {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	order = append(order, rest...)

	fields := make([]MCPInputField, 0, len(order))
	for _, name := range order {
		if name == "" || utf8.RuneCountInString(name) > maxMCPFieldName {
			return nil, errMCPFormShape
		}
		f, err := mcpFormField(name, s.Properties[name])
		if err != nil {
			return nil, err
		}
		f.Required = required[name]
		fields = append(fields, f)
	}
	return fields, nil
}

type mcpSchemaConst struct {
	Const any    `json:"const"`
	Title string `json:"title"`
}

type mcpSchemaProp struct {
	Type        string           `json:"type"`
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Format      string           `json:"format"`
	MinLength   *int             `json:"minLength"`
	MaxLength   *int             `json:"maxLength"`
	Minimum     *float64         `json:"minimum"`
	Maximum     *float64         `json:"maximum"`
	Default     json.RawMessage  `json:"default"`
	Enum        []any            `json:"enum"`
	EnumNames   []string         `json:"enumNames"`
	OneOf       []mcpSchemaConst `json:"oneOf"`
	AnyOf       []mcpSchemaConst `json:"anyOf"`
	Items       *mcpSchemaProp   `json:"items"`
	MinItems    *int             `json:"minItems"`
	MaxItems    *int             `json:"maxItems"`
}

func mcpFormField(name string, raw json.RawMessage) (MCPInputField, error) {
	var p mcpSchemaProp
	if err := json.Unmarshal(raw, &p); err != nil {
		return MCPInputField{}, errMCPFormShape
	}
	f := MCPInputField{
		Name:        name,
		Title:       boundRunes(strings.TrimSpace(p.Title), maxMCPFieldTitle),
		Description: boundRunes(strings.TrimSpace(p.Description), maxMCPDescription),
	}
	if f.Title == "" {
		f.Title = boundRunes(name, maxMCPFieldTitle)
	}
	switch p.Type {
	case "string", "":
		options, err := mcpOptions(p.Enum, p.EnumNames, p.OneOf)
		if err != nil {
			return f, err
		}
		if len(options) > 0 {
			f.Kind, f.Options = "choice", options
			var d string
			if json.Unmarshal(p.Default, &d) == nil && hasOption(options, d) {
				f.Default = d
			}
			return f, nil
		}
		if p.Type == "" {
			return f, errMCPFormShape
		}
		f.Kind = "text"
		switch p.Format {
		case "email", "uri", "date", "date-time":
			f.Format = p.Format
		}
		f.MinLength, f.MaxLength = p.MinLength, p.MaxLength
		if f.MaxLength == nil || *f.MaxLength > tools.MaxUserInputAnswerLength {
			limit := tools.MaxUserInputAnswerLength
			f.MaxLength = &limit
		}
		if f.MinLength != nil && (*f.MinLength < 0 || *f.MinLength > *f.MaxLength) {
			return f, errMCPFormShape
		}
		var d string
		if json.Unmarshal(p.Default, &d) == nil && d != "" && utf8.RuneCountInString(d) <= *f.MaxLength {
			f.Default = d
		}
	case "number", "integer":
		f.Kind, f.Minimum, f.Maximum = p.Type, p.Minimum, p.Maximum
		if f.Minimum != nil && f.Maximum != nil && *f.Minimum > *f.Maximum {
			return f, errMCPFormShape
		}
		var d float64
		if json.Unmarshal(p.Default, &d) == nil && len(p.Default) > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
			if p.Type == "number" || d == math.Trunc(d) {
				f.Default = d
			}
		}
	case "boolean":
		f.Kind = "boolean"
		var d bool
		if json.Unmarshal(p.Default, &d) == nil && len(p.Default) > 0 {
			f.Default = d
		}
	case "array":
		if p.Items == nil {
			return f, errMCPFormShape
		}
		options, err := mcpOptions(p.Items.Enum, p.Items.EnumNames, append(p.Items.AnyOf, p.Items.OneOf...))
		if err != nil || len(options) == 0 {
			return f, errMCPFormShape
		}
		f.Kind, f.Options, f.MinItems, f.MaxItems = "choices", options, p.MinItems, p.MaxItems
		if f.MinItems != nil && f.MaxItems != nil && *f.MinItems > *f.MaxItems {
			return f, errMCPFormShape
		}
		var d []string
		if json.Unmarshal(p.Default, &d) == nil && len(d) > 0 {
			kept := []string{}
			for _, v := range d {
				if hasOption(options, v) {
					kept = append(kept, v)
				}
			}
			if len(kept) > 0 {
				f.Default = kept
			}
		}
	default:
		return f, errMCPFormShape
	}
	return f, nil
}

func mcpOptions(enum []any, names []string, consts []mcpSchemaConst) ([]MCPInputOption, error) {
	var out []MCPInputOption
	seen := map[string]bool{}
	add := func(value any, label string) error {
		v, ok := value.(string)
		if !ok || v == "" || seen[v] || utf8.RuneCountInString(v) > tools.MaxUserInputAnswerLength {
			return errMCPFormShape
		}
		seen[v] = true
		label = boundRunes(strings.TrimSpace(label), maxMCPFieldTitle)
		if label == "" {
			label = boundRunes(v, maxMCPFieldTitle)
		}
		out = append(out, MCPInputOption{Value: v, Label: label})
		return nil
	}
	for i, value := range enum {
		label := ""
		if i < len(names) {
			label = names[i]
		}
		if err := add(value, label); err != nil {
			return nil, err
		}
	}
	for _, c := range consts {
		if err := add(c.Const, c.Title); err != nil {
			return nil, err
		}
	}
	if len(out) > maxMCPFormOptions {
		return nil, errMCPFormShape
	}
	return out, nil
}

func hasOption(options []MCPInputOption, v string) bool {
	for _, o := range options {
		if o.Value == v {
			return true
		}
	}
	return false
}

func boundRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// mcpSecretRE is what a field asking for a secret looks like, in its name,
// title or description. Text fields only: a number called token_limit or a
// choice of "two-factor app" is not a secret. Words are whole words where
// that matters ("token" yes, "tokens" and "token_count" no).
var mcpSecretRE = regexp.MustCompile(`(?i)(pass(word|wd|code|phrase)|secret|api[\s_-]*key|access[\s_-]*key|private[\s_-]*key|\btoken\b|credential|\botp\b|\b2fa\b|\bmfa\b|\bpin\b|\bcvv\b|\bcvc\b|card[\s_-]*number|\biban\b|\bssn\b|密码|口令|密钥|令牌|验证码|动态码|卡号|安全码|身份证|パスワード|暗証番号|비밀번호)`)

// mcpFormAsksSecret reports whether a form asks for a password, a key or the
// like.
func mcpFormAsksSecret(fields []MCPInputField) bool {
	for _, f := range fields {
		if f.Kind != "text" {
			continue
		}
		if mcpSecretRE.MatchString(f.Name) || mcpSecretRE.MatchString(f.Title) || mcpSecretRE.MatchString(f.Description) {
			return true
		}
	}
	return false
}

// mcpLinkHost checks a link a server asks the person to open: http or https,
// a host, no credentials in it, a bounded length. It answers the host.
func mcpLinkHost(raw string) (string, bool) {
	if raw == "" || len(raw) > maxMCPLinkLength || strings.ContainsAny(raw, " \t\r\n") {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return "", false
	}
	return u.Host, true
}

// ---- answering ---------------------------------------------------------------

// elicitationSession is the conversation a request for input is shown in,
// or nil when nobody can answer there.
func (m *Manager) elicitationSession(ctx context.Context) *Session {
	md := mcpobserve.MetadataFrom(ctx)
	// A run an MCP client of ours started (/mcp) has that client, not a
	// person, behind it.
	if md.SessionID == "" || md.Entrypoint == "mcp" || m.cfg.Unattended {
		return nil
	}
	s := m.loadedSession(md.SessionID)
	if s == nil || s.userInput == nil || s.gate == nil || !s.gate.Attended() {
		return nil
	}
	return s
}

// elicitSharedMCP is the shared pool's Elicitor. An older server's request
// (Legacy) was matched to the one call open on its session, and on the shared
// pool that match can be wrong: the server may ask after the call it belonged
// to has ended, while the one call open is someone else's. So when more than
// one person can own a conversation here (D9), such a request is cancelled
// before anything of it is read, and the call it was matched to keeps only
// the mode. A request made inside the call (2026-07-28) carries that call's
// own context and goes on as on any pool.
func (m *Manager) elicitSharedMCP(ctx context.Context, e mcpclient.Elicitation) *mcp.ElicitResult {
	if e.Legacy {
		m.mcpOwnerMu.Lock()
		count := m.mcpAccountCount
		m.mcpOwnerMu.Unlock()
		if count != nil && count() > 1 {
			mode := "form"
			if e.Params != nil && e.Params.Mode == "url" {
				mode = "url"
			}
			// The request may be another account's; keep none of its content.
			tools.RecordMCPElicitation(ctx, tools.MCPElicitation{Mode: mode, Outcome: tools.ElicitShared})
			fmt.Fprintf(os.Stderr, "mcp elicitation from %s (%s): %s\n", e.Server, mode, tools.ElicitShared)
			return &mcp.ElicitResult{Action: "cancel"}
		}
	}
	return m.elicitMCP(ctx, e)
}

// mcpPeople is how many people can own a conversation on this server, for
// elicitSharedMCP: every account in users.json and, in multi-user mode, the
// default admin the shared token signs in as when users.json has no row for
// it. Token mode answers 0: one operator, whose conversations are all theirs.
func (s *Server) mcpPeople() int {
	n := s.auth.accountCount()
	if n > 0 && s.opts.Token != "" && !s.auth.hasUser(bootstrapUser) {
		n++
	}
	return n
}

// elicitMCP is the pools' Elicitor: it answers one request for input for the
// person the call works for.
func (m *Manager) elicitMCP(ctx context.Context, e mcpclient.Elicitation) *mcp.ElicitResult {
	if e.Params == nil {
		return nil
	}
	mode := e.Params.Mode
	if mode == "" {
		mode = "form"
	}
	note := tools.MCPElicitation{Mode: mode}
	settle := func(action, outcome string, content map[string]any) *mcp.ElicitResult {
		note.Outcome = outcome
		tools.RecordMCPElicitation(ctx, note)
		// The log names who asked and how it ended, never what.
		fmt.Fprintf(os.Stderr, "mcp elicitation from %s (%s): %s\n", e.Server, mode, outcome)
		return &mcp.ElicitResult{Action: action, Content: content}
	}
	var fields []MCPInputField
	link := ""
	switch mode {
	case "form":
		f, err := mcpFormFields(e.Params.RequestedSchema)
		if err != nil {
			return settle("cancel", tools.ElicitInvalid, nil)
		}
		fields = f
		for _, field := range f {
			note.Fields = append(note.Fields, field.Title)
		}
		if mcpFormAsksSecret(f) {
			return settle("decline", tools.ElicitRefusedSecret, nil)
		}
	case "url":
		host, ok := mcpLinkHost(e.Params.URL)
		if !ok {
			return settle("cancel", tools.ElicitInvalid, nil)
		}
		note.Host, link = host, e.Params.URL
	default:
		return settle("cancel", tools.ElicitInvalid, nil)
	}
	s := m.elicitationSession(ctx)
	if s == nil {
		return settle("cancel", tools.ElicitNoOne, nil)
	}
	md := mcpobserve.MetadataFrom(ctx)
	resume := tools.PauseMCPCallClock(ctx)
	answer := s.userInput.AskMCP(ctx, mcpInputAsk{
		source: MCPInputSource{
			Kind: "mcp", Server: e.Server, Host: e.Host, Tool: e.Tool, Mode: mode,
			Message: boundRunes(strings.TrimSpace(e.Params.Message), maxMCPInputMessage),
		},
		fields: fields, url: link, callID: md.ToolCallID, runID: md.RunID,
	})
	resume()
	switch answer.status {
	case "answered":
		if mode == "url" {
			return settle("accept", tools.ElicitAccepted, nil)
		}
		return settle("accept", tools.ElicitAccepted, answer.content)
	case "declined":
		return settle("decline", tools.ElicitDeclined, nil)
	case "timeout":
		return settle("cancel", tools.ElicitTimedOut, nil)
	}
	return settle("cancel", tools.ElicitCancelled, nil)
}

// mcpInputAsk is one request for input as the question card shows it.
type mcpInputAsk struct {
	source        MCPInputSource
	fields        []MCPInputField
	url           string
	callID, runID string
}

// mcpInputAnswer is how the person settled it: "answered" (with the form's
// values, typed), "declined", "cancelled" or "timeout".
type mcpInputAnswer struct {
	status  string
	content map[string]any
}

// ErrUserInputNotDeclinable answers a decline of anything but a server's
// request: a question of the model's is answered or put aside.
var ErrUserInputNotDeclinable = errors.New("only a request from an MCP server can be declined")

// normalizeMCPAnswers checks the card's answers against the form and types
// them as the form says. The card sends every value as text, the way it
// sends a question's answers.
func normalizeMCPAnswers(fields []MCPInputField, answers map[string][]string) (map[string]any, error) {
	known := make(map[string]MCPInputField, len(fields))
	for _, f := range fields {
		known[f.Name] = f
	}
	for name := range answers {
		if _, ok := known[name]; !ok {
			return nil, fmt.Errorf("the form has no field %q", name)
		}
	}
	out := map[string]any{}
	for _, f := range fields {
		var values []string
		for _, v := range answers[f.Name] {
			if v = strings.TrimSpace(v); v != "" {
				values = append(values, v)
			}
		}
		if len(values) == 0 {
			if f.Required {
				return nil, fmt.Errorf("%q needs an answer", f.Title)
			}
			continue
		}
		if f.Kind != "choices" && len(values) > 1 {
			return nil, fmt.Errorf("%q takes one answer", f.Title)
		}
		v := values[0]
		switch f.Kind {
		case "text":
			n := utf8.RuneCountInString(v)
			if (f.MaxLength != nil && n > *f.MaxLength) || (f.MinLength != nil && n < *f.MinLength) {
				return nil, fmt.Errorf("%q has the wrong length", f.Title)
			}
			if !mcpFormatOK(f.Format, v) {
				return nil, fmt.Errorf("%q is not a valid %s", f.Title, f.Format)
			}
			out[f.Name] = v
		case "number", "integer":
			n, err := strconv.ParseFloat(v, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || (f.Kind == "integer" && n != math.Trunc(n)) {
				return nil, fmt.Errorf("%q needs a number", f.Title)
			}
			if (f.Minimum != nil && n < *f.Minimum) || (f.Maximum != nil && n > *f.Maximum) {
				return nil, fmt.Errorf("%q is out of range", f.Title)
			}
			out[f.Name] = n
		case "boolean":
			switch v {
			case "true":
				out[f.Name] = true
			case "false":
				out[f.Name] = false
			default:
				return nil, fmt.Errorf("%q is yes or no", f.Title)
			}
		case "choice":
			if !hasOption(f.Options, v) {
				return nil, fmt.Errorf("%q has no such option", f.Title)
			}
			out[f.Name] = v
		case "choices":
			seen := map[string]bool{}
			picked := make([]any, 0, len(values))
			for _, value := range values {
				if !hasOption(f.Options, value) || seen[value] {
					return nil, fmt.Errorf("%q has no such option, or one twice", f.Title)
				}
				seen[value] = true
				picked = append(picked, value)
			}
			if (f.MinItems != nil && len(picked) < *f.MinItems) || (f.MaxItems != nil && len(picked) > *f.MaxItems) {
				return nil, fmt.Errorf("%q has the wrong number of choices", f.Title)
			}
			out[f.Name] = picked
		default:
			return nil, errMCPFormShape
		}
	}
	return out, nil
}

var mcpEmailRE = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

func mcpFormatOK(format, v string) bool {
	switch format {
	case "email":
		return mcpEmailRE.MatchString(v)
	case "uri":
		u, err := url.Parse(v)
		return err == nil && u.Scheme != "" && (u.Host != "" || u.Opaque != "")
	case "date":
		_, err := time.Parse("2006-01-02", v)
		return err == nil
	case "date-time":
		_, err := time.Parse(time.RFC3339, v)
		return err == nil
	}
	return true
}

// mcpAnswerDigest stands for the answers in the record of a settled request:
// a retry of the same answer is recognized without keeping what was typed.
func mcpAnswerDigest(answers map[string][]string) string {
	data, err := json.Marshal(answers)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
