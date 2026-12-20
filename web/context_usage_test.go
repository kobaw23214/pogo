package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
)

// The context endpoint answers with the breakdown of the session's next
// request: it matches the request the conversation actually sent, its
// categories add up, and while the conversation is busy it gives the last
// breakdown marked stale (409 when there is none yet).
func TestSessionContextEndpoint(t *testing.T) {
	h, cap := newStudioHarness(t, []llm.Response{textTurn("好的。")}, func(cfg *Config) {
		cfg.Cwd, cfg.SessionDir = realTempDir(t), realTempDir(t)
	})
	a := createStudioAgent(t, h, "上下文", "", "ready")
	sid := startStudioConversation(t, h, a.ID)
	sess := h.session(sid)

	get := func(want int) (ContextUsage, string) {
		t.Helper()
		resp := h.do(http.MethodGet, "/api/sessions/"+sid+"/context", "")
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("GET context: %d, want %d (%s)", resp.StatusCode, want, raw)
		}
		var c ContextUsage
		if want == http.StatusOK {
			if err := json.Unmarshal(raw, &c); err != nil {
				t.Fatal(err)
			}
		}
		return c, string(raw)
	}

	// Busy before any breakdown was taken: nothing to show yet.
	sess.mu.Lock()
	sess.compacting = true
	sess.mu.Unlock()
	get(http.StatusConflict)
	sess.mu.Lock()
	sess.compacting = false
	sess.mu.Unlock()

	h.start(sid, "你好，先介绍一下你能做什么").wait(t, EvRunEnd)
	waitFor(t, 5*time.Second, func() bool { return !sess.Active() })
	c, raw := get(http.StatusOK)

	systems, _, _, _ := cap.snapshot()
	declared := cap.toolSchemas()
	if len(systems) == 0 || len(declared) == 0 {
		t.Fatal("no request was recorded")
	}
	if c.SystemBytes != len(systems[len(systems)-1]) {
		t.Errorf("system prompt: %d bytes in the breakdown, %d in the request", c.SystemBytes, len(systems[len(systems)-1]))
	}
	var used, all int64
	count := 0
	for _, s := range c.Categories {
		all += s.Tokens
		if s.Key != agent.ContextCompactReserve && s.Key != agent.ContextFree {
			used += s.Tokens
		}
		if s.Key == agent.ContextBuiltinTools || s.Key == agent.ContextMCPTools || s.Key == agent.ContextSkills {
			count += s.Count
		}
	}
	if count != len(declared[len(declared)-1]) {
		t.Errorf("%d declarations counted, the request carried %d", count, len(declared[len(declared)-1]))
	}
	if used != c.Used || c.Used <= 0 {
		t.Errorf("used categories %d, Used %d", used, c.Used)
	}
	if c.WorkingWindow > 0 && all != max(c.WorkingWindow, c.Used) {
		t.Errorf("the bar adds up to %d, the working window is %d", all, c.WorkingWindow)
	}
	sess.mu.Lock()
	threshold := sess.agent.PromptTokens()
	sess.mu.Unlock()
	if c.CompactAt > 0 && c.Used != threshold {
		t.Errorf("Used %d, the threshold's figure %d", c.Used, threshold)
	}
	if c.Model == "" || c.At.IsZero() || c.Stale {
		t.Errorf("model %q at %v stale %v", c.Model, c.At, c.Stale)
	}
	for _, key := range []string{`"categories"`, `"used"`, `"working_window"`, `"system_bytes"`, `"tool_bytes"`} {
		if !json.Valid([]byte(raw)) || !strings.Contains(raw, key) {
			t.Errorf("the answer lacks %s: %s", key, raw)
		}
	}

	// Busy after one: the last breakdown, marked stale.
	sess.mu.Lock()
	sess.compacting = true
	sess.mu.Unlock()
	stale, _ := get(http.StatusOK)
	if !stale.Stale || stale.Used != c.Used || !stale.At.Equal(c.At) {
		t.Errorf("busy: %+v", stale)
	}
	sess.mu.Lock()
	sess.compacting = false
	sess.mu.Unlock()
}
