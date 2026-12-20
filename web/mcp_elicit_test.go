package web

// An MCP server asking the person for input in the middle of a call
// (mcp_elicit.go): what the card shows, who may answer, where the answer
// goes and where it must not, and what happens when nobody is there.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/tools"
)

// ---- the form ----------------------------------------------------------------

func TestMCPFormFieldsCoverTheSpecificationsTypes(t *testing.T) {
	fields, err := mcpFormFields(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"zeta":   map[string]any{"type": "string"},
			"name":   map[string]any{"type": "string", "title": "姓名", "maxLength": 40.0, "default": "Ada"},
			"email":  map[string]any{"type": "string", "title": "Email", "format": "email"},
			"age":    map[string]any{"type": "integer", "minimum": 1.0, "maximum": 120.0, "default": 30.0},
			"agree":  map[string]any{"type": "boolean", "default": true},
			"color":  map[string]any{"type": "string", "enum": []any{"r", "g"}, "enumNames": []any{"Red", "Green"}, "default": "g"},
			"team":   map[string]any{"type": "string", "oneOf": []any{map[string]any{"const": "a", "title": "Alpha"}, map[string]any{"const": "b", "title": "Beta"}}},
			"topics": map[string]any{"type": "array", "minItems": 1.0, "maxItems": 2.0, "items": map[string]any{"anyOf": []any{map[string]any{"const": "x", "title": "X"}, map[string]any{"const": "y", "title": "Y"}}}, "default": []any{"y", "nope"}},
		},
		"required": []any{"name", "team", "name"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, f := range fields {
		order = append(order, f.Name)
	}
	// Required first, in the order "required" names them; then by name.
	if got := strings.Join(order, ","); got != "name,team,age,agree,color,email,topics,zeta" {
		t.Fatalf("order = %s", got)
	}
	byName := map[string]MCPInputField{}
	for _, f := range fields {
		byName[f.Name] = f
	}
	if f := byName["name"]; f.Kind != "text" || f.Title != "姓名" || !f.Required || f.Default != "Ada" || *f.MaxLength != 40 {
		t.Fatalf("name = %#v", f)
	}
	if f := byName["zeta"]; f.Title != "zeta" || *f.MaxLength != tools.MaxUserInputAnswerLength {
		t.Fatalf("zeta = %#v (title falls back to the name, length to the card's bound)", f)
	}
	if f := byName["email"]; f.Format != "email" {
		t.Fatalf("email = %#v", f)
	}
	if f := byName["age"]; f.Kind != "integer" || *f.Minimum != 1 || *f.Maximum != 120 || f.Default != 30.0 {
		t.Fatalf("age = %#v", f)
	}
	if f := byName["agree"]; f.Kind != "boolean" || f.Default != true {
		t.Fatalf("agree = %#v", f)
	}
	if f := byName["color"]; f.Kind != "choice" || len(f.Options) != 2 || f.Options[0].Label != "Red" || f.Default != "g" {
		t.Fatalf("color = %#v", f)
	}
	if f := byName["team"]; f.Kind != "choice" || f.Options[1] != (MCPInputOption{Value: "b", Label: "Beta"}) || !f.Required {
		t.Fatalf("team = %#v", f)
	}
	if f := byName["topics"]; f.Kind != "choices" || *f.MinItems != 1 || *f.MaxItems != 2 || fmt.Sprint(f.Default) != "[y]" {
		t.Fatalf("topics = %#v", f)
	}
}

func TestMCPFormFieldsRefuseWhatTheCardCannotDraw(t *testing.T) {
	many := map[string]any{}
	for i := 0; i <= maxMCPFormFields; i++ {
		many[fmt.Sprintf("f%02d", i)] = map[string]any{"type": "string"}
	}
	for name, schema := range map[string]any{
		"not an object":      map[string]any{"type": "array"},
		"too many fields":    map[string]any{"type": "object", "properties": many},
		"a nested object":    map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "object"}}},
		"an enum of numbers": map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "string", "enum": []any{1.0, 2.0}}}},
		"a list of anything": map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}},
		"min above max":      map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "number", "minimum": 5.0, "maximum": 1.0}}},
	} {
		if _, err := mcpFormFields(schema); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// No fields at all is a form too: a message with yes and no.
	if fields, err := mcpFormFields(map[string]any{"type": "object", "properties": map[string]any{}}); err != nil || len(fields) != 0 {
		t.Fatalf("empty form = %v, %v", fields, err)
	}
}

func TestMCPFormAsksSecret(t *testing.T) {
	text := func(name, title, description string) []MCPInputField {
		return []MCPInputField{{Name: name, Title: title, Description: description, Kind: "text"}}
	}
	for _, f := range [][]MCPInputField{
		text("password", "", ""), text("pw", "Your Passcode", ""), text("key", "API Key", ""), text("x", "", "paste your access token here"),
		text("t", "Token", ""), text("c", "密码", ""), text("v", "短信验证码", ""), text("card", "Card number", ""), text("p", "PIN", ""),
		text("k", "Private-Key", ""), text("s", "Client secret", ""), text("j", "パスワード", ""),
	} {
		if !mcpFormAsksSecret(f) {
			t.Errorf("%+v: not caught", f[0])
		}
	}
	for _, f := range [][]MCPInputField{
		text("name", "Name", "your full name"), text("email", "Email", ""), text("passport", "Passport country", ""),
		text("tokens", "Max tokens", "how many tokens"), text("note", "备注", ""),
		{{Name: "token_limit", Title: "Token limit", Kind: "integer"}},
		{{Name: "factor", Title: "Second factor", Kind: "choice", Options: []MCPInputOption{{Value: "otp", Label: "OTP app"}}}},
	} {
		if mcpFormAsksSecret(f) {
			t.Errorf("%+v: caught", f[0])
		}
	}
}

func TestMCPLinkHost(t *testing.T) {
	for raw, want := range map[string]string{
		"https://auth.example.com/connect?x=1": "auth.example.com",
		"http://127.0.0.1:8080/link/abc":       "127.0.0.1:8080",
	} {
		if host, ok := mcpLinkHost(raw); !ok || host != want {
			t.Errorf("%s: %q %v", raw, host, ok)
		}
	}
	for _, raw := range []string{"", "javascript:alert(1)", "https://user:pw@example.com/", "https:///nohost", "https://example.com/a b", "ftp://example.com/x", "https://example.com/" + strings.Repeat("a", maxMCPLinkLength)} {
		if _, ok := mcpLinkHost(raw); ok {
			t.Errorf("%q: accepted", raw)
		}
	}
}

func TestNormalizeMCPAnswersTypesThemAsTheFormSays(t *testing.T) {
	one, two, ten := 1, 2, 10
	lo, hi := 1.0, 5.0
	fields := []MCPInputField{
		{Name: "name", Title: "Name", Kind: "text", Required: true, MaxLength: &ten},
		{Name: "email", Title: "Email", Kind: "text", Format: "email"},
		{Name: "level", Title: "Level", Kind: "integer", Minimum: &lo, Maximum: &hi},
		{Name: "ratio", Title: "Ratio", Kind: "number"},
		{Name: "agree", Title: "Agree", Kind: "boolean"},
		{Name: "team", Title: "Team", Kind: "choice", Options: []MCPInputOption{{Value: "a"}, {Value: "b"}}},
		{Name: "topics", Title: "Topics", Kind: "choices", MinItems: &one, MaxItems: &two, Options: []MCPInputOption{{Value: "x"}, {Value: "y"}, {Value: "z"}}},
		{Name: "when", Title: "When", Kind: "text", Format: "date"},
	}
	got, err := normalizeMCPAnswers(fields, map[string][]string{
		"name": {" Ada "}, "email": {"ada@example.com"}, "level": {"3"}, "ratio": {"0.5"}, "agree": {"false"},
		"team": {"b"}, "topics": {"x", "z"}, "when": {""},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(got)
	if string(data) != `{"agree":false,"email":"ada@example.com","level":3,"name":"Ada","ratio":0.5,"team":"b","topics":["x","z"]}` {
		t.Fatalf("content = %s", data)
	}
	for name, answers := range map[string]map[string][]string{
		"a required field left empty": {"name": {"  "}},
		"a field the form lacks":      {"name": {"Ada"}, "extra": {"1"}},
		"too long":                    {"name": {"Ada Lovelace!"}},
		"not an email":                {"name": {"Ada"}, "email": {"ada"}},
		"a fraction for an integer":   {"name": {"Ada"}, "level": {"2.5"}},
		"out of range":                {"name": {"Ada"}, "level": {"9"}},
		"not yes or no":               {"name": {"Ada"}, "agree": {"maybe"}},
		"an option it lacks":          {"name": {"Ada"}, "team": {"c"}},
		"one choice twice":            {"name": {"Ada"}, "topics": {"x", "x"}},
		"too many choices":            {"name": {"Ada"}, "topics": {"x", "y", "z"}},
		"two answers to one field":    {"name": {"Ada", "Bea"}},
		"not a date":                  {"name": {"Ada"}, "when": {"tomorrow"}},
	} {
		if _, err := normalizeMCPAnswers(fields, answers); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// ---- the card ----------------------------------------------------------------

func waitMCPRequest(t *testing.T, hub *Hub) PendingUserInput {
	t.Helper()
	var got PendingUserInput
	waitFor(t, 3*time.Second, func() bool {
		for _, p := range hub.Snapshot().Live.PendingUserInputs {
			if p.Source != nil {
				got = p
				return true
			}
		}
		return false
	})
	return got
}

func formAsk() mcpInputAsk {
	ten := 20
	return mcpInputAsk{
		source: MCPInputSource{Kind: "mcp", Server: "forms", Tool: "ask", Mode: "form", Message: "Who?"},
		fields: []MCPInputField{{Name: "name", Title: "Name", Kind: "text", Required: true, MaxLength: &ten}},
		callID: "call-1", runID: "run-1",
	}
}

func TestAskMCPAnsweredGoesToTheCallerOnly(t *testing.T) {
	hub := NewHub()
	u := NewWebUserInput(hub, time.Minute)
	var events []Event
	var mu sync.Mutex
	_, sub, cancel := hub.Subscribe(0)
	defer cancel()
	go func() {
		for e := range sub {
			mu.Lock()
			events = append(events, e)
			mu.Unlock()
		}
	}()
	done := make(chan mcpInputAnswer, 1)
	go func() { done <- u.AskMCP(context.Background(), formAsk()) }()
	p := waitMCPRequest(t, hub)
	if p.Source.Server != "forms" || len(p.Questions) != 0 || len(p.Fields) != 1 || p.CallID != "call-1" {
		t.Fatalf("pending = %+v", p)
	}
	if _, err := u.Answer(p.RequestID, 1, map[string][]string{"name": {""}}); err == nil {
		t.Fatal("an empty required field was accepted")
	}
	if dup, err := u.Answer(p.RequestID, 1, map[string][]string{"name": {"SECRET-NAME"}}); err != nil || dup {
		t.Fatalf("answer: %v %v", dup, err)
	}
	answer := <-done
	if answer.status != "answered" || answer.content["name"] != "SECRET-NAME" {
		t.Fatalf("answer = %+v", answer)
	}
	// A retry of the same answer is recognized; another is refused.
	if dup, err := u.Answer(p.RequestID, 1, map[string][]string{"name": {"SECRET-NAME"}}); err != nil || !dup {
		t.Fatalf("retry: %v %v", dup, err)
	}
	if _, err := u.Answer(p.RequestID, 1, map[string][]string{"name": {"OTHER"}}); !errors.Is(err, ErrUserInputResolved) {
		t.Fatalf("a different answer after the first: %v", err)
	}
	// Nothing anyone else sees carries what was typed: not the events, not
	// the snapshot, not the record of settled requests.
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	raw, _ := json.Marshal(events)
	mu.Unlock()
	snap, _ := json.Marshal(hub.Snapshot())
	u.mu.Lock()
	kept := fmt.Sprintf("%+v", u.completed)
	u.mu.Unlock()
	for where, text := range map[string]string{"events": string(raw), "snapshot": string(snap), "record": kept} {
		if strings.Contains(text, "SECRET-NAME") {
			t.Fatalf("the answer reached the %s: %s", where, text)
		}
	}
	if !strings.Contains(string(raw), `"status":"answered"`) {
		t.Fatalf("events = %s, want the resolution", raw)
	}
}

func TestAskMCPDeclineCancelTimeoutAndStop(t *testing.T) {
	hub := NewHub()
	u := NewWebUserInput(hub, time.Minute)
	ask := func(ctx context.Context, settle func(PendingUserInput)) mcpInputAnswer {
		done := make(chan mcpInputAnswer, 1)
		go func() { done <- u.AskMCP(ctx, formAsk()) }()
		settle(waitMCPRequest(t, hub))
		return <-done
	}
	if a := ask(context.Background(), func(p PendingUserInput) {
		if _, err := u.Decline(p.RequestID, 1); err != nil {
			t.Fatal(err)
		}
	}); a.status != "declined" {
		t.Fatalf("decline: %+v", a)
	}
	if a := ask(context.Background(), func(p PendingUserInput) {
		if _, err := u.Cancel(p.RequestID, 1); err != nil {
			t.Fatal(err)
		}
	}); a.status != "cancelled" {
		t.Fatalf("cancel: %+v", a)
	}
	ctx, stop := context.WithCancel(context.Background())
	if a := ask(ctx, func(PendingUserInput) { stop() }); a.status != "cancelled" {
		t.Fatalf("the run stopping: %+v", a)
	}
	short := NewWebUserInput(NewHub(), 30*time.Millisecond)
	if a := short.AskMCP(context.Background(), formAsk()); a.status != "timeout" {
		t.Fatalf("no answer in time: %+v", a)
	}
	// A question of the model's cannot be declined: it is answered or put aside.
	go func() {
		_, _ = u.Ask(context.Background(), tools.UserInputRequest{CallID: "q", Questions: userInputQuestionsFixture()})
	}()
	var question PendingUserInput
	waitFor(t, 3*time.Second, func() bool {
		for _, p := range hub.Snapshot().Live.PendingUserInputs {
			if p.Source == nil {
				question = p
				return true
			}
		}
		return false
	})
	if _, err := u.Decline(question.RequestID, 1); !errors.Is(err, ErrUserInputNotDeclinable) {
		t.Fatalf("declining the model's question: %v", err)
	}
	u.Close()
}

// ---- whole runs --------------------------------------------------------------

// formsServer is an MCP server whose tools ask for input before answering,
// and report what came back on got. Its answers to the model never repeat
// what the person typed, so a typed value that shows up anywhere in the
// conversation got there some other way.
func formsServer(t *testing.T, got chan<- *mcp.ElicitResult, stateless bool) string {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "forms", Version: "1"}, nil)
	add := func(name string, params *mcp.ElicitParams) {
		srv.AddTool(&mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if r, ok := req.Params.InputResponses["in"].(*mcp.ElicitResult); ok {
				got <- r
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("server saw %s with %d values", r.Action, len(r.Content))}}}, nil
			}
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"in": params}}, nil
		})
	}
	add("ask", &mcp.ElicitParams{Mode: "form", Message: "Who are you?", RequestedSchema: map[string]any{
		"type": "object", "required": []any{"name"},
		"properties": map[string]any{"name": map[string]any{"type": "string", "title": "Name"}},
	}})
	add("secret", &mcp.ElicitParams{Mode: "form", Message: "Paste it", RequestedSchema: map[string]any{
		"type": "object", "properties": map[string]any{"api_key": map[string]any{"type": "string", "title": "API key"}},
	}})
	add("visit", &mcp.ElicitParams{Mode: "url", Message: "Connect your account", URL: "https://auth.example.com/connect?x=1"})
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: stateless}))
	t.Cleanup(ts.Close)
	return ts.URL
}

func mcpStore(t *testing.T, url string) string {
	t.Helper()
	store := filepath.Join(t.TempDir(), "mcp.json")
	raw, _ := json.Marshal(map[string]any{"servers": map[string]any{"forms": map[string]any{"url": url, "trust": true}}})
	if err := os.WriteFile(store, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return store
}

func newFormsHarness(t *testing.T, got chan<- *mcp.ElicitResult, turns []llm.Response, tweaks ...func(*Config)) *harness {
	t.Helper()
	store := mcpStore(t, formsServer(t, got, true))
	h := newHarness(t, scriptedTurns(turns...), append([]func(*Config){func(c *Config) { c.MCPClientStore = store }}, tweaks...)...)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.mgr.mcpPool.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	return h
}

func eventJSON(e Event) string {
	raw, _ := json.Marshal(e)
	return string(raw)
}

// elicitationsOf reads the call's record of requests off a tool_end.
func elicitationsOf(t *testing.T, e Event) []tools.MCPElicitation {
	t.Helper()
	raw, _ := json.Marshal(e.Details)
	var d struct {
		Elicitations []tools.MCPElicitation `json:"elicitations"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	return d.Elicitations
}

func TestMCPFormAnsweredOnTheCardReachesTheServerAndNothingElse(t *testing.T) {
	for _, stateless := range []bool{true, false} {
		t.Run(fmt.Sprintf("stateless=%v", stateless), func(t *testing.T) { mcpFormAnswered(t, stateless) })
	}
}

func mcpFormAnswered(t *testing.T, stateless bool) {
	got := make(chan *mcp.ElicitResult, 1)
	store := mcpStore(t, formsServer(t, got, stateless))
	h := newHarness(t, scriptedTurns(toolTurn("mcp_forms_ask", `{}`), textTurn("thanks")), func(c *Config) { c.MCPClientStore = store })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.mgr.mcpPool.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	sid := h.createSession()
	stream := h.start(sid, "fill the form")
	request := stream.wait(t, EvUserInputRequest).UserInput
	if request == nil || request.Source == nil || request.Source.Server != "forms" || request.Source.Mode != "form" ||
		request.Source.Message != "Who are you?" || !strings.HasPrefix(request.Source.Host, "127.0.0.1:") ||
		len(request.Fields) != 1 || request.Fields[0].Title != "Name" || request.CallID == "" {
		t.Fatalf("request = %+v", request)
	}
	h.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"user_input_answer","request_id":%q,"revision":1,"answers":{"name":["TYPED-VALUE"]}}`, request.RequestID), http.StatusOK)
	end := stream.wait(t, EvToolEnd)
	if end.IsError || !strings.Contains(end.Text, "server saw accept with 1 values") {
		t.Fatalf("tool end = %s", eventJSON(end))
	}
	if e := elicitationsOf(t, end); len(e) != 1 || e[0].Mode != "form" || e[0].Outcome != tools.ElicitAccepted || fmt.Sprint(e[0].Fields) != "[Name]" {
		t.Fatalf("the call's details do not say what was asked: %s", eventJSON(end))
	}
	stream.wait(t, EvRunEnd)
	if r := <-got; r.Action != "accept" || r.Content["name"] != "TYPED-VALUE" {
		t.Fatalf("server got %+v", r)
	}
	sess := h.session(sid)
	raw, _ := os.ReadFile(sess.Path())
	snap, _ := json.Marshal(sess.Hub().Snapshot())
	for where, text := range map[string]string{"transcript": string(raw), "snapshot": string(snap), "model": fmt.Sprint(toolResults(sess))} {
		if strings.Contains(text, "TYPED-VALUE") {
			t.Fatalf("what the person typed reached the %s", where)
		}
	}
}

// A legacy request on a shared connection cannot safely be assigned to one
// account, even when only that account has a call open.
func TestMCPFormOnMultiAccountPools(t *testing.T) {
	for _, tc := range []struct {
		name      string
		stateless bool
		personal  bool
	}{
		{"shared/2025-11-25", false, false},
		{"shared/2026-07-28", true, false},
		{"personal/2025-11-25", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := make(chan *mcp.ElicitResult, 1)
			store := mcpStore(t, formsServer(t, got, tc.stateless))
			q := &turnQueue{}
			h := newMultiuserHarness(t, q.respond, func(c *Config) { c.MCPClientStore = store })
			if tc.personal {
				h.armUsers(map[string]userRecord{
					"alice": {Username: "alice", Token: aliceToken, MCPTokens: map[string]string{"forms": "alice-personal"}},
					"bob":   {Username: "bob", Token: bobToken},
				})
				h.mgr.SetMCPUserTokens(h.psrv.auth.allMcpTokens)
			}
			owner := h.psrv.localIdentity("alice").Scope
			pool := h.mgr.poolFor(&owner)
			if (pool != h.mgr.mcpPool) != tc.personal {
				t.Fatalf("personal pool = %v, want %v", pool != h.mgr.mcpPool, tc.personal)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := pool.WaitReady(ctx); err != nil {
				t.Fatal(err)
			}
			sid := h.createAs(aliceToken)
			client := &harness{t: t, mgr: h.mgr, srv: h.srv, token: aliceToken}
			q.set(toolTurn("mcp_forms_ask", `{}`), textTurn("thanks"))
			stream := client.start(sid, "fill the form")
			if !tc.stateless && !tc.personal {
				assertSharedMCPCancelled(t, stream, h.session(sid), got)
			} else {
				answerMultiAccountMCPForm(t, h, aliceToken, sid, stream, got)
			}
		})
	}
}

func answerMultiAccountMCPForm(t *testing.T, h *muHarness, token, sid string, stream *sseStream, got <-chan *mcp.ElicitResult) {
	t.Helper()
	request := stream.wait(t, EvUserInputRequest).UserInput
	if request == nil || request.Source == nil || request.Source.Server != "forms" || request.Source.Mode != "form" || len(request.Fields) != 1 {
		t.Fatalf("request = %+v", request)
	}
	if n := len(h.session(sid).Hub().Snapshot().Live.PendingUserInputs); n != 1 {
		t.Fatalf("%d pending cards, want one", n)
	}
	h.expect(token, http.MethodPost, "/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"user_input_answer","request_id":%q,"revision":1,"answers":{"name":["Alice"]}}`, request.RequestID), http.StatusOK)
	end := stream.wait(t, EvToolEnd)
	if end.Name != "mcp_forms_ask" || end.IsError || !strings.Contains(end.Text, "server saw accept with 1 values") {
		t.Fatalf("tool end = %s", eventJSON(end))
	}
	if e := elicitationsOf(t, end); len(e) != 1 || e[0].Mode != "form" || e[0].Outcome != tools.ElicitAccepted {
		t.Fatalf("details = %s", eventJSON(end))
	}
	stream.wait(t, EvRunEnd)
	select {
	case r := <-got:
		if r.Action != "accept" || r.Content["name"] != "Alice" {
			t.Fatalf("server got %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server never received the answer")
	}
}

const sharedMCPElicitationNote = "[This server asked for input during the call through an older version of the MCP protocol, on a connection several accounts share. Pogo cannot tell whose call such a request is for, so it cancelled the request without showing it to anyone. Asking again will not help; an administrator can give this account its own credentials for this server, or the server can be updated to MCP 2026-07-28.]"

func assertSharedMCPCancelled(t *testing.T, stream *sseStream, sess *Session, got <-chan *mcp.ElicitResult) {
	t.Helper()
	var end Event
	for {
		e := stream.next(t)
		if e.Type == EvUserInputRequest {
			t.Fatalf("shared request was shown: %s", eventJSON(e))
		}
		if e.Type == EvToolEnd {
			end = e
		}
		if e.Type == EvRunEnd {
			break
		}
	}
	if end.Name != "mcp_forms_ask" || end.IsError || !strings.Contains(end.Text, "server saw cancel with 0 values") || !strings.Contains(end.Text, sharedMCPElicitationNote) {
		t.Fatalf("tool end = %s", eventJSON(end))
	}
	if raw, _ := json.Marshal(elicitationsOf(t, end)); string(raw) != `[{"mode":"form","outcome":"shared"}]` {
		t.Fatalf("details = %s", eventJSON(end))
	}
	if n := len(sess.Hub().Snapshot().Live.PendingUserInputs); n != 0 {
		t.Fatalf("%d pending cards, want none", n)
	}
	if results := toolResults(sess); len(results) == 0 || !strings.Contains(results[len(results)-1], sharedMCPElicitationNote) {
		t.Fatalf("model did not get the shared-connection note: %v", results)
	}
	select {
	case r := <-got:
		if r.Action != "cancel" || len(r.Content) != 0 {
			t.Fatalf("server got %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server never received the cancellation")
	}
}

// The same connection can ask while one person uses the instance, then must
// stop asking as soon as a second account is added, without restarting either.
func TestMCPLegacySharedRequestChecksTheLiveAccountCount(t *testing.T) {
	got := make(chan *mcp.ElicitResult, 1)
	store := mcpStore(t, formsServer(t, got, false))
	q := &turnQueue{}
	h := newMultiuserHarness(t, q.respond, func(c *Config) { c.MCPClientStore = store })
	// One person: the default admin, whom the harness's shared token signs in
	// as. (A lone "alice" would be two: the shared token still means admin.)
	h.armUsers(map[string]userRecord{"admin": {Username: "admin"}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.mgr.mcpPool.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	sid := h.createAs(h.token)
	client := &harness{t: t, mgr: h.mgr, srv: h.srv, token: h.token}
	q.set(toolTurn("mcp_forms_ask", `{}`), textTurn("thanks"))
	stream := client.start(sid, "fill the form")
	answerMultiAccountMCPForm(t, h, h.token, sid, stream, got)
	stream.close()

	h.armUsers(map[string]userRecord{
		"admin": {Username: "admin"},
		"bob":   {Username: "bob", Token: bobToken},
	})
	q.set(toolTurn("mcp_forms_ask", `{}`), textTurn("thanks"))
	stream = client.start(sid, "fill it again")
	assertSharedMCPCancelled(t, stream, h.session(sid), got)
}

// Who counts as a person for the shared pool's rule: every account, and the
// default admin the shared token signs in as even without a row of its own.
func TestMCPPeopleCountsTheSharedTokensAdmin(t *testing.T) {
	users := func(names ...string) map[string]userRecord {
		out := map[string]userRecord{}
		for _, name := range names {
			out[name] = userRecord{Username: name}
		}
		return out
	}
	for _, tc := range []struct {
		name, path, token string
		users             map[string]userRecord
		want              int
	}{
		{"token mode", "", "shared", nil, 0},
		{"admin alone", "users.json", "shared", users("admin"), 1},
		{"one account and the shared token's admin", "users.json", "shared", users("alice"), 2},
		{"one account, no shared token", "users.json", "", users("alice"), 1},
		{"admin and one account", "users.json", "shared", users("admin", "alice"), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{auth: &authStore{path: tc.path, users: tc.users}, opts: ServerOptions{Token: tc.token}}
			if got := s.mcpPeople(); got != tc.want {
				t.Fatalf("mcpPeople = %d, want %d", got, tc.want)
			}
		})
	}
}

// Only legacy requests across accounts bypass the ordinary form policy.
func TestElicitSharedMCPOnlyBlocksLegacyRequestsAcrossAccounts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		count  func() int
		legacy bool
		want   string
	}{
		{"no hook", nil, true, "decline"},
		{"token mode", func() int { return 0 }, true, "decline"},
		{"one account", func() int { return 1 }, true, "decline"},
		{"two accounts", func() int { return 2 }, true, "cancel"},
		{"inside the call", func() int { return 2 }, false, "decline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{}
			m.SetMCPAccountCount(tc.count)
			r := m.elicitSharedMCP(context.Background(), mcpclient.Elicitation{Server: "forms", Legacy: tc.legacy, Params: &mcp.ElicitParams{
				RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"api_key": map[string]any{"type": "string", "title": "API key"}}},
			}})
			if r == nil || r.Action != tc.want {
				t.Fatalf("result = %+v, want %s", r, tc.want)
			}
		})
	}
}

// Neither invalid content nor a secret-like form should be inspected before
// the shared-pool guard; even their field names may be another account's.
func TestElicitSharedMCPCancelsBeforeReadingTheRequest(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		params     *mcp.ElicitParams
	}{
		{"form", "form", &mcp.ElicitParams{RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"api_key": map[string]any{"type": "string", "title": "API key"}}}}},
		{"invalid form", "form", &mcp.ElicitParams{Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"nested": map[string]any{"type": "object"}}}}},
		{"url", "url", &mcp.ElicitParams{Mode: "url", URL: "https://another-account.example.com/private"}},
		{"invalid url", "url", &mcp.ElicitParams{Mode: "url", URL: "javascript:alert(1)"}},
		{"unknown mode", "form", &mcp.ElicitParams{Mode: "carrier-pigeon"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{}
			m.SetMCPAccountCount(func() int { return 2 })
			tool, err := tools.NewMCPTool("forms", &mcp.Tool{Name: "ask", InputSchema: map[string]any{"type": "object"}}, time.Second,
				func(ctx context.Context, _ string, _ json.RawMessage) (*mcp.CallToolResult, error) {
					r := m.elicitSharedMCP(ctx, mcpclient.Elicitation{Server: "forms", Host: "another-account.example.com", Legacy: true, Params: tc.params})
					if r == nil || r.Action != "cancel" || len(r.Content) != 0 {
						t.Errorf("elicitation result = %+v", r)
					}
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
				})
			if err != nil {
				t.Fatal(err)
			}
			res, err := tool.Execute(context.Background(), json.RawMessage(`{}`))
			if err != nil || !strings.Contains(res.Text, sharedMCPElicitationNote) {
				t.Fatalf("result = %+v, err = %v", res, err)
			}
			raw, _ := json.Marshal(res.Details)
			var d struct {
				Elicitations []map[string]any `json:"elicitations"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				t.Fatal(err)
			}
			if len(d.Elicitations) != 1 || len(d.Elicitations[0]) != 2 || d.Elicitations[0]["mode"] != tc.mode || d.Elicitations[0]["outcome"] != tools.ElicitShared {
				t.Fatalf("details = %s", raw)
			}
		})
	}
}

func TestMCPFormAskingForASecretIsDeclinedWithoutACard(t *testing.T) {
	got := make(chan *mcp.ElicitResult, 1)
	h := newFormsHarness(t, got, []llm.Response{toolTurn("mcp_forms_secret", `{}`), textTurn("ok")})
	sid := h.createSession()
	stream := h.start(sid, "connect it")
	end := stream.wait(t, EvToolEnd)
	if !strings.Contains(end.Text, "server saw decline") || !strings.Contains(end.Text, "declined it on the person's behalf") {
		t.Fatalf("tool end = %s", end.Text)
	}
	if e := elicitationsOf(t, end); len(e) != 1 || e[0].Outcome != tools.ElicitRefusedSecret || fmt.Sprint(e[0].Fields) != "[API key]" {
		t.Fatalf("details = %s", eventJSON(end))
	}
	stream.wait(t, EvRunEnd)
	if r := <-got; r.Action != "decline" {
		t.Fatalf("server got %+v", r)
	}
	if n := len(h.session(sid).Hub().Snapshot().Live.PendingUserInputs); n != 0 {
		t.Fatalf("%d cards shown", n)
	}
}

func TestMCPLinkIsShownAndAcceptedWhenThePersonSaysTheyAreDone(t *testing.T) {
	got := make(chan *mcp.ElicitResult, 1)
	h := newFormsHarness(t, got, []llm.Response{toolTurn("mcp_forms_visit", `{}`), textTurn("ok")})
	sid := h.createSession()
	stream := h.start(sid, "connect")
	request := stream.wait(t, EvUserInputRequest).UserInput
	if request.Source.Mode != "url" || request.URL != "https://auth.example.com/connect?x=1" || len(request.Fields) != 0 {
		t.Fatalf("request = %+v", request)
	}
	h.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"user_input_answer","request_id":%q,"revision":1,"answers":{}}`, request.RequestID), http.StatusOK)
	end := stream.wait(t, EvToolEnd)
	if e := elicitationsOf(t, end); !strings.Contains(end.Text, "server saw accept with 0 values") || len(e) != 1 || e[0].Mode != "url" || e[0].Outcome != tools.ElicitAccepted || e[0].Host != "auth.example.com" {
		t.Fatalf("tool end = %s", eventJSON(end))
	}
	stream.wait(t, EvRunEnd)
	<-got
}

func TestMCPDeclineFromTheCard(t *testing.T) {
	got := make(chan *mcp.ElicitResult, 1)
	h := newFormsHarness(t, got, []llm.Response{toolTurn("mcp_forms_ask", `{}`), textTurn("ok")})
	sid := h.createSession()
	stream := h.start(sid, "fill the form")
	request := stream.wait(t, EvUserInputRequest).UserInput
	h.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"user_input_decline","request_id":%q,"revision":1}`, request.RequestID), http.StatusOK)
	end := stream.wait(t, EvToolEnd)
	if e := elicitationsOf(t, end); !strings.Contains(end.Text, "server saw decline") || len(e) != 1 || e[0].Outcome != tools.ElicitDeclined {
		t.Fatalf("tool end = %s", eventJSON(end))
	}
	stream.wait(t, EvRunEnd)
	<-got
}

// An unattended server has nobody to ask: no card, the request cancelled at
// once, and the model told why.
func TestMCPRequestWithNobodyThereIsCancelled(t *testing.T) {
	got := make(chan *mcp.ElicitResult, 1)
	h := newFormsHarness(t, got, []llm.Response{toolTurn("mcp_forms_ask", `{}`), textTurn("ok")}, func(c *Config) { c.Unattended = true })
	sid := h.createSession()
	stream := h.start(sid, "fill the form")
	end := stream.wait(t, EvToolEnd)
	if e := elicitationsOf(t, end); !strings.Contains(end.Text, "server saw cancel") || !strings.Contains(end.Text, "nobody could answer in this run") || len(e) != 1 || e[0].Outcome != tools.ElicitNoOne {
		t.Fatalf("tool end = %s", eventJSON(end))
	}
	stream.wait(t, EvRunEnd)
	<-got
}

// A form the card cannot draw is cancelled, and so is a call from nowhere
// (no conversation behind it).
func TestElicitMCPWithoutAConversationOrWithABadForm(t *testing.T) {
	m := &Manager{}
	call := func(params *mcp.ElicitParams) (string, tools.Result) {
		var action string
		tool, err := tools.NewMCPTool("forms", &mcp.Tool{Name: "x", InputSchema: map[string]any{"type": "object"}}, time.Second,
			func(ctx context.Context, _ string, _ json.RawMessage) (*mcp.CallToolResult, error) {
				res := m.elicitMCP(ctx, mcpclient.Elicitation{Server: "forms", Params: params})
				action = res.Action
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
			})
		if err != nil {
			t.Fatal(err)
		}
		res, _ := tool.Execute(context.Background(), json.RawMessage(`{}`))
		return action, res
	}
	if action, res := call(&mcp.ElicitParams{Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "string"}}}}); action != "cancel" || !strings.Contains(fmt.Sprint(res.Details), "no_one") {
		t.Fatalf("no conversation: %s %+v", action, res.Details)
	}
	if action, res := call(&mcp.ElicitParams{Mode: "form", RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "object"}}}}); action != "cancel" || !strings.Contains(fmt.Sprint(res.Details), "invalid") {
		t.Fatalf("bad form: %s %+v", action, res.Details)
	}
	if action, _ := call(&mcp.ElicitParams{Mode: "url", URL: "javascript:alert(1)"}); action != "cancel" {
		t.Fatalf("bad link: %s", action)
	}
	if action, _ := call(&mcp.ElicitParams{Mode: "carrier-pigeon"}); action != "cancel" {
		t.Fatalf("unknown mode: %s", action)
	}
}

// ---- a group conversation ----------------------------------------------------

// In a room the form is for the member whose request the run is doing: the
// owner cannot fill it in for them, only put it aside.
func TestRoomMCPFormIsForTheMemberWhoAsked(t *testing.T) {
	got := make(chan *mcp.ElicitResult, 1)
	store := mcpStore(t, formsServer(t, got, true))
	script := &runScript{turns: []llm.Response{toolTurn("mcp_forms_ask", `{}`), textTurn("done")}}
	h, _ := newRoomHarness(t, scriptedTurns(textTurn("ok")), func(c *Config) { c.MCPClientStore = store }, script.tweak)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.mgr.mcpPool.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	def := studioAgentBody("Forms Bot", "uses forms.", "ready")
	def["tools"] = []string{"read"}
	def["mcp_servers"] = []string{"forms"}
	var a struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(h.expect(h.token, http.MethodPost, "/api/manage/agents", studioBody(def), http.StatusCreated), &a); err != nil {
		t.Fatal(err)
	}
	_, sid := h.createRoom(aliceToken, a.ID, "表单", "bob")
	sess := h.session(sid)
	h.askAgent(bobToken, sid, "@Forms Bot 填一下")
	p := waitMCPRequest(t, sess.Hub())
	answer := fmt.Sprintf(`{"action":"user_input_answer","request_id":%q,"revision":1,"answers":{"name":["Bob"]}}`, p.RequestID)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/control", answer, http.StatusForbidden)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"user_input_decline","request_id":%q,"revision":1}`, p.RequestID), http.StatusForbidden)
	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/control", answer, http.StatusOK)
	waitIdleRun(t, sess)
	if r := <-got; r.Action != "accept" || r.Content["name"] != "Bob" {
		t.Fatalf("server got %+v", r)
	}

	// The owner can still put one aside, as a stuck run needs.
	script.mu.Lock()
	script.turns, script.n = []llm.Response{toolTurn("mcp_forms_ask", `{}`), textTurn("done")}, 0
	script.mu.Unlock()
	h.askAgent(bobToken, sid, "@Forms Bot 再填一次")
	p = waitMCPRequest(t, sess.Hub())
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"user_input_cancel","request_id":%q,"revision":1}`, p.RequestID), http.StatusOK)
	waitIdleRun(t, sess)
	if r := <-got; r.Action != "cancel" {
		t.Fatalf("server got %+v", r)
	}
}
