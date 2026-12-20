package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	pogotools "github.com/yosukeno/pogo/tools"
)

// elicitFixture is a server whose one tool asks for a form before it answers,
// and says what it got back. Stateless, it speaks 2026-07-28 ("input
// required" on the tools/call, then the retry); stateful, the SDK falls back
// to 2025-11-25, where the server sends elicitation/create on its own.
func elicitFixture(t *testing.T, stateless bool) string {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "forms", Version: "1"}, nil)
	srv.AddTool(&mcp.Tool{
		Name: "ask", Description: "asks for a name",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if r, ok := req.Params.InputResponses["who"].(*mcp.ElicitResult); ok {
			data, _ := json.Marshal(r.Content)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: r.Action + ":" + string(data)}}}, nil
		}
		return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"who": &mcp.ElicitParams{
			Mode: "form", Message: "Who are you?",
			RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{
				"name": map[string]any{"type": "string", "title": "Name"},
			}, "required": []string{"name"}},
		}}}, nil
	})
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: stateless}))
	t.Cleanup(ts.Close)
	return ts.URL
}

type callMarkKey struct{}

func connectedTool(t *testing.T, p *Pool, url, wire string) pogotools.Tool {
	t.Helper()
	p.Reconcile(context.Background(), Config{Servers: map[string]*ServerConfig{"fx": {URL: url, Trust: true}}})
	if err := p.WaitReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	tools, _, _ := p.Snapshot()
	for _, tl := range tools {
		if tl.Name() == wire {
			return tl
		}
	}
	t.Fatalf("tool %s missing: %v", wire, toolNames(tools))
	return nil
}

// The request reaches the host with the call's own context — which is how
// the host knows whose conversation it is — and the host's answer reaches
// the server, on both protocols.
func TestElicitationReachesTheHostWithTheCallsContext(t *testing.T) {
	for _, tc := range []struct {
		stateless bool
		protocol  string
	}{{true, "2026-07-28"}, {false, "2025-11-25"}} {
		t.Run(tc.protocol, func(t *testing.T) { elicitationReachesTheHost(t, tc.stateless, tc.protocol) })
	}
}

func elicitationReachesTheHost(t *testing.T, stateless bool, protocol string) {
	url := elicitFixture(t, stateless)
	p := newPool(t)
	var mu sync.Mutex
	var seen []Elicitation
	var marks []any
	p.SetElicitor(func(ctx context.Context, e Elicitation) *mcp.ElicitResult {
		mu.Lock()
		seen = append(seen, e)
		marks = append(marks, ctx.Value(callMarkKey{}))
		mu.Unlock()
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"name": "Ada"}}
	})
	tool := connectedTool(t, p, url, "mcp_fx_ask")
	if _, _, status := p.Snapshot(); status[0].ProtocolVersion != protocol {
		t.Fatalf("protocol = %s, want %s", status[0].ProtocolVersion, protocol)
	}
	ctx := context.WithValue(context.Background(), callMarkKey{}, "the call")
	res, err := tool.Execute(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, `accept:{"name":"Ada"}`) {
		t.Fatalf("result = %q, want the server to have the answer", res.Text)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0].Server != "fx" || seen[0].Tool != "ask" || seen[0].Params.Message != "Who are you?" || !strings.HasPrefix(seen[0].Host, "127.0.0.1:") {
		t.Fatalf("elicitations = %#v", seen)
	}
	if seen[0].Legacy != !stateless {
		t.Fatalf("Legacy = %v on %s, want %v", seen[0].Legacy, protocol, !stateless)
	}
	if marks[0] != "the call" {
		t.Fatalf("the host got context value %v, want the call's own context", marks[0])
	}
}

// Without an elicitor nothing is declared and nothing can be asked: the
// call fails rather than hanging.
func TestNoElicitorDeclaresNothing(t *testing.T) {
	url := elicitFixture(t, true)
	p := newPool(t)
	tool := connectedTool(t, p, url, "mcp_fx_ask")
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{}`)); err == nil {
		t.Fatal("a call that needs input succeeded with no one to ask")
	}
}

func TestElicitationModesFromTheEnvironment(t *testing.T) {
	for _, tc := range []struct {
		env        string
		form, link bool
	}{{"", true, true}, {"form", true, false}, {"off", false, false}, {"OFF", false, false}, {"both", true, true}} {
		t.Setenv(EnvElicitation, tc.env)
		form, link := elicitationModes()
		if form != tc.form || link != tc.link {
			t.Fatalf("%q: form=%v link=%v", tc.env, form, link)
		}
		caps := clientCapabilities(form, link)
		if caps.RootsV2 == nil || !caps.RootsV2.ListChanged {
			t.Fatalf("%q: roots dropped from the declaration", tc.env)
		}
		if (caps.Elicitation != nil) != (form || link) || (form && caps.Elicitation.Form == nil) || (link && caps.Elicitation.URL == nil) || (!link && caps.Elicitation != nil && caps.Elicitation.URL != nil) {
			t.Fatalf("%q: elicitation = %#v", tc.env, caps.Elicitation)
		}
	}
}

// The host needs to distinguish the SDK's exact match from a legacy guess.
func TestElicitationLegacyFollowsTheRoute(t *testing.T) {
	c := newConn(context.Background(), "fx", &ServerConfig{}, testLogger())
	var legacy []bool
	c.elicitor = func(_ context.Context, e Elicitation) *mcp.ElicitResult {
		legacy = append(legacy, e.Legacy)
		return &mcp.ElicitResult{Action: "decline"}
	}
	cs := &mcp.ClientSession{}
	ctx, done := c.track(context.Background(), cs, "ask")
	defer done()
	req := &mcp.ElicitRequest{Session: cs, Params: &mcp.ElicitParams{Mode: "form"}}
	for _, requestCtx := range []context.Context{ctx, context.Background()} {
		if res, err := c.handleElicit(requestCtx, req); err != nil || res.Action != "decline" {
			t.Fatalf("result = %+v, err = %v", res, err)
		}
	}
	if len(legacy) != 2 || legacy[0] || !legacy[1] {
		t.Fatalf("Legacy = %v, want [false true]", legacy)
	}
}

// An older server asks on its own, outside the call: the request belongs to
// the one call open on that session, and to nobody when there are two.
func TestOlderServersRequestFindsTheOneOpenCall(t *testing.T) {
	c := newConn(context.Background(), "fx", &ServerConfig{URL: "https://mcp.example.com/mcp"}, testLogger())
	var got []any
	c.elicitor = func(ctx context.Context, e Elicitation) *mcp.ElicitResult {
		got = append(got, ctx.Value(callMarkKey{}))
		if e.Host != "mcp.example.com" || e.Tool != "ask" {
			t.Errorf("elicitation = %#v", e)
		}
		return &mcp.ElicitResult{Action: "decline"}
	}
	cs := &mcp.ClientSession{}
	other := &mcp.ClientSession{}
	req := &mcp.ElicitRequest{Session: cs, Params: &mcp.ElicitParams{Message: "?"}}

	// No call open: nobody to ask.
	if res, _ := c.handleElicit(context.Background(), req); res.Action != "cancel" || len(got) != 0 {
		t.Fatalf("no call open: %v, elicitor called %d times", res.Action, len(got))
	}
	// One call open on the session (and one on another session): its own.
	_, doneOther := c.track(context.WithValue(context.Background(), callMarkKey{}, "other session"), other, "ask")
	defer doneOther()
	_, done := c.track(context.WithValue(context.Background(), callMarkKey{}, "the call"), cs, "ask")
	if res, _ := c.handleElicit(context.Background(), req); res.Action != "decline" || len(got) != 1 || got[0] != "the call" {
		t.Fatalf("one call open: %v, got %v", res.Action, got)
	}
	// Two open on the session: whose it is cannot be told.
	_, done2 := c.track(context.Background(), cs, "ask")
	if res, _ := c.handleElicit(context.Background(), req); res.Action != "cancel" || len(got) != 1 {
		t.Fatalf("two calls open: %v, elicitor called %d times", res.Action, len(got))
	}
	done2()
	done()
	if res, _ := c.handleElicit(context.Background(), req); res.Action != "cancel" {
		t.Fatalf("after the calls ended: %v", res.Action)
	}
}

// An older server's request ends when the call it belongs to does.
func TestOlderServersRequestEndsWithItsCall(t *testing.T) {
	c := newConn(context.Background(), "fx", &ServerConfig{URL: "https://mcp.example.com/mcp"}, testLogger())
	started := make(chan struct{})
	c.elicitor = func(ctx context.Context, _ Elicitation) *mcp.ElicitResult {
		close(started)
		<-ctx.Done()
		return &mcp.ElicitResult{Action: "cancel"}
	}
	cs := &mcp.ClientSession{}
	callCtx, cancelCall := context.WithCancel(context.Background())
	_, done := c.track(callCtx, cs, "ask")
	defer done()
	result := make(chan string, 1)
	go func() {
		res, _ := c.handleElicit(context.Background(), &mcp.ElicitRequest{Session: cs, Params: &mcp.ElicitParams{Message: "?"}})
		result <- res.Action
	}()
	<-started
	cancelCall()
	if got := <-result; got != "cancel" {
		t.Fatalf("action = %q", got)
	}
}
