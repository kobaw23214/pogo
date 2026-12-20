package web

// Lending a member's own MCP credentials to one request (room_lend.go):
// which credential each call goes out on, who sees a held result first, and
// what the Agent is given either way.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
)

// whoamiServer is an MCP server whose one tool says which credential called it.
func whoamiServer(t *testing.T) string {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "fx", Version: "v1"}, nil)
	srv.AddTool(&mcp.Tool{
		Name: "whoami", Description: "says who is calling",
		InputSchema: map[string]any{"type": "object"},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		caller := ""
		if req.Extra != nil {
			caller = req.Extra.Header.Get("Authorization")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "caller=" + caller}}}, nil
	})
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)
	return ts.URL
}

// runScript answers the room's runs turn by turn, and anything else the
// server asks a model (a title, say) with a plain line, so background calls
// never take a run's turn.
type runScript struct {
	mu    sync.Mutex
	turns []llm.Response
	n     int
}

func (s *runScript) tweak(c *Config) {
	next := c.NewClient
	c.NewClient = func(rc config.Resolved, onRetry func(llm.RetryInfo)) llm.Client {
		return &runScriptClient{s: s, next: next(rc, onRetry)}
	}
}

type runScriptClient struct {
	s    *runScript
	next llm.Client
}

func (c *runScriptClient) Model() string { return c.next.Model() }

func (c *runScriptClient) Stream(ctx context.Context, system string, msgs []llm.Message, tools []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	if !strings.Contains(system, "# Group conversation") {
		return textTurn("ok"), nil
	}
	if err := ctx.Err(); err != nil {
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	c.s.mu.Lock()
	turn := c.s.turns[min(c.s.n, len(c.s.turns)-1)]
	c.s.n++
	c.s.mu.Unlock()
	return turn, nil
}

// newLendHarness is a room harness whose MCP server fx answers on the shared
// token, alice carrying her own token for it, and an Agent that uses fx.
func newLendHarness(t *testing.T, turns ...llm.Response) (*muHarness, string) {
	t.Helper()
	url := whoamiServer(t)
	store := filepath.Join(t.TempDir(), "mcp.json")
	cfg := map[string]any{"servers": map[string]any{"fx": map[string]any{"url": url, "bearer_token": "shared-token", "trust": true}}}
	raw, _ := json.Marshal(cfg)
	if err := os.WriteFile(store, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	script := &runScript{turns: turns}
	h, _ := newRoomHarness(t, scriptedTurns(textTurn("ok")), func(c *Config) { c.MCPClientStore = store }, script.tweak)
	h.armUsers(map[string]userRecord{
		"alice": {Username: "alice", Token: aliceToken, MCPTokens: map[string]string{"fx": "alice-personal"}},
		"bob":   {Username: "bob", Token: bobToken},
		"carol": {Username: "carol", Token: carolToken},
	})
	// The harness turns accounts on after the server started, so it arms the
	// per-account pools itself, as NewServer does when users.json exists.
	h.mgr.SetMCPUserTokens(h.psrv.auth.allMcpTokens)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	alice := identity.LocalScope("alice")
	for _, pool := range []interface{ WaitReady(context.Context) error }{h.mgr.mcpPool, h.mgr.poolFor(&alice)} {
		if err := pool.WaitReady(ctx); err != nil {
			t.Fatal(err)
		}
	}
	def := studioAgentBody("Fx Bot", "uses fx.", "ready")
	def["tools"] = []string{"read"}
	def["mcp_servers"] = []string{"fx"}
	var a struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(h.expect(h.token, http.MethodPost, "/api/manage/agents", studioBody(def), http.StatusCreated), &a); err != nil {
		t.Fatal(err)
	}
	return h, a.ID
}

func (h *muHarness) askLending(bearer, sid, prompt string, want int) {
	h.t.Helper()
	h.expect(bearer, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": prompt, "to_agent": true, "lend": true}), want)
}

func waitLent(t *testing.T, sess *Session) LentWait {
	t.Helper()
	var w LentWait
	waitFor(t, 5*time.Second, func() bool {
		waits := sess.Hub().Snapshot().LentWaits
		if len(waits) == 0 {
			return false
		}
		w = waits[0]
		return true
	})
	return w
}

// toolResults is every tool result the model was given, in order.
func toolResults(sess *Session) []string {
	var out []string
	for _, m := range sess.agent.Messages() {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolResult {
				out = append(out, b.Text)
			}
		}
	}
	return out
}

func TestRoomLendHoldsTheResultForTheLender(t *testing.T) {
	h, agentID := newLendHarness(t, toolTurn("mcp_fx_whoami", `{}`), textTurn("done"))
	rid, sid := h.createRoom(aliceToken, agentID, "数据", "bob")
	sess := h.session(sid)

	// Only alice has anything to lend, and the room says so to her alone.
	var view struct {
		Room roomView `json:"room"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/rooms/"+rid, "", http.StatusOK), &view); err != nil {
		t.Fatal(err)
	}
	if got := view.Room.Agents[0].Lendable; len(got) != 1 || got[0] != "fx" {
		t.Fatalf("alice can lend %v", got)
	}
	var bobView struct {
		Room roomView `json:"room"`
	}
	if err := json.Unmarshal(h.expect(bobToken, http.MethodGet, "/api/rooms/"+rid, "", http.StatusOK), &bobView); err != nil {
		t.Fatal(err)
	}
	if len(bobView.Room.Agents[0].Lendable) != 0 {
		t.Fatalf("bob can lend %v", bobView.Room.Agents[0].Lendable)
	}
	h.askLending(bobToken, sid, "@Fx Bot 查一下", http.StatusBadRequest)

	// alice lends hers: the call goes out as her and waits for her.
	h.askLending(aliceToken, sid, "@Fx Bot 查一下", http.StatusAccepted)
	w := waitLent(t, sess)
	if w.Lender != "alice" || w.Server != "fx" || w.State != lentStateWaiting {
		t.Fatalf("waiting = %+v", w)
	}
	raw, _ := json.Marshal(sess.Hub().Snapshot())
	if strings.Contains(string(raw), "alice-personal") {
		t.Fatal("the held result reached the room's snapshot")
	}
	// Nobody else reads it, the owner included when it is not theirs.
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+sid+"/lent/"+w.ID, "", http.StatusNotFound)
	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/lent/"+w.ID, `{"share":true}`, http.StatusNotFound)
	var held struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/sessions/"+sid+"/lent/"+w.ID, "", http.StatusOK), &held); err != nil {
		t.Fatal(err)
	}
	if held.Text != "caller=Bearer alice-personal" {
		t.Fatalf("alice sees %q", held.Text)
	}
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/lent/"+w.ID, `{"share":true}`, http.StatusNoContent)
	waitIdleRun(t, sess)
	if got := toolResults(sess); len(got) != 1 || !strings.Contains(got[0], "caller=Bearer alice-personal") {
		t.Fatalf("the model was given %q", got)
	}
	if n := len(sess.Hub().Snapshot().LentWaits); n != 0 {
		t.Fatalf("%d results still waiting", n)
	}
	var audit struct {
		Entries []RoomAuditEntry `json:"entries"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/rooms/"+rid+"/audit?kind=lend,lend_share,lend_withhold", "", http.StatusOK), &audit); err != nil {
		t.Fatal(err)
	}
	if len(audit.Entries) != 2 || audit.Entries[1].Kind != roomAuditLend || audit.Entries[1].Subject != "fx" || audit.Entries[0].Kind != roomAuditLendShare || audit.Entries[0].Actor != "alice" {
		t.Fatalf("audit = %+v", audit.Entries)
	}
}

func TestRoomLendWithheldTellsTheAgentNothingOfIt(t *testing.T) {
	h, agentID := newLendHarness(t, toolTurn("mcp_fx_whoami", `{}`), textTurn("done"))
	_, sid := h.createRoom(aliceToken, agentID, "数据", "bob")
	sess := h.session(sid)
	h.askLending(aliceToken, sid, "@Fx Bot 查一下", http.StatusAccepted)
	w := waitLent(t, sess)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/lent/"+w.ID, `{"share":false}`, http.StatusNoContent)
	waitIdleRun(t, sess)
	got := toolResults(sess)
	if len(got) != 1 || strings.Contains(got[0], "alice-personal") || !strings.Contains(got[0], "没有把结果分享给群里") {
		t.Fatalf("the model was given %q", got)
	}
	raw, _ := os.ReadFile(sess.Path())
	if strings.Contains(string(raw), "alice-personal") {
		t.Fatal("the withheld result reached the transcript")
	}
}

func TestRoomLendIsForOneRunWhileTheLenderDrivesIt(t *testing.T) {
	h, agentID := newLendHarness(t, toolTurn("mcp_fx_whoami", `{}`), toolTurn("mcp_fx_whoami", `{}`), textTurn("done"), toolTurn("mcp_fx_whoami", `{}`), textTurn("done"))
	_, sid := h.createRoom(aliceToken, agentID, "数据", "bob")
	sess := h.session(sid)

	// Lent: the first call is alice's. Before it comes back, bob takes the
	// run over; the next call goes out on the shared token, unheld.
	h.askLending(aliceToken, sid, "@Fx Bot 查两次", http.StatusAccepted)
	w := waitLent(t, sess)
	sess.mu.Lock()
	sess.driver = authorFor("bob")
	sess.mu.Unlock()
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/lent/"+w.ID, `{"share":true}`, http.StatusNoContent)
	waitIdleRun(t, sess)
	got := toolResults(sess)
	if len(got) != 2 || !strings.Contains(got[0], "alice-personal") || !strings.Contains(got[1], "caller=Bearer shared-token") {
		t.Fatalf("the model was given %q", got)
	}

	// A request without the offer runs on the shared token from the start.
	h.askAgent(aliceToken, sid, "@Fx Bot 再查")
	waitIdleRun(t, sess)
	got = toolResults(sess)
	if last := got[len(got)-1]; !strings.Contains(last, "caller=Bearer shared-token") {
		t.Fatalf("the unlent run was given %q", last)
	}
	if n := len(sess.Hub().Snapshot().LentWaits); n != 0 {
		t.Fatalf("%d results waiting after an unlent run", n)
	}
}

func TestRoomLendStoppedRunWithholdsTheResult(t *testing.T) {
	h, agentID := newLendHarness(t, toolTurn("mcp_fx_whoami", `{}`), textTurn("done"))
	rid, sid := h.createRoom(aliceToken, agentID, "数据", "bob")
	sess := h.session(sid)
	h.askLending(aliceToken, sid, "@Fx Bot 查一下", http.StatusAccepted)
	waitLent(t, sess)
	sess.Cancel()
	waitIdleRun(t, sess)
	var audit struct {
		Entries []RoomAuditEntry `json:"entries"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/rooms/"+rid+"/audit?kind=lend_withhold", "", http.StatusOK), &audit); err != nil {
		t.Fatal(err)
	}
	if len(audit.Entries) != 1 || audit.Entries[0].Detail != "stopped" {
		t.Fatalf("audit = %+v", audit.Entries)
	}
}
