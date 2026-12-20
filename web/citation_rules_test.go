package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

// The citation rules about page numbers and browser download receipts are
// sent with the tools they concern: a conversation that cannot use the
// browser or docs_read does not carry them, one that can carries each once.
func TestCitationRulesFollowTheConversationsTools(t *testing.T) {
	for _, tc := range []struct {
		name    string
		browser bool
	}{{"without the browser", false}, {"with the browser", true}} {
		t.Run(tc.name, func(t *testing.T) {
			capture := &declarationCapture{}
			h := newHarness(t, func(int) (llm.Response, error) { return plainTurn() }, func(c *Config) {
				c.Citations = true
				if tc.browser {
					c.BrowserURL, c.BrowserToken = "http://127.0.0.1:9", "test-only-token"
				}
				c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return capture }
			})
			var sid string
			if tc.browser {
				sid = h.createSession()
			} else {
				def := postStudioAgent(t, h, studioAgentCapsBody("plain", "ready", nil), http.StatusCreated)
				sid = startStudioConversation(t, h, def.ID)
			}
			s := h.session(sid)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			for range s.agent.Run(ctx, "hello") {
			}
			capture.mu.Lock()
			system := capture.system
			capture.mu.Unlock()
			if !strings.Contains(system, "## Citations") {
				t.Fatalf("the conversation has no citation rules at all:\n%.300s", system)
			}
			full := agent.CitationSection()
			for _, rule := range []struct {
				marker string
				want   int
			}{
				{"Page numbers are prose", map[bool]int{true: 1}[tc.browser]},
				// Carried by each download receipt, not by the prompt.
				{"Browser download receipts are host metadata", 0},
				{"page-number pseudo-anchor", map[bool]int{true: 1}[tc.browser]},
			} {
				if !strings.Contains(full, rule.marker) {
					t.Fatalf("the full section lost %q", rule.marker)
				}
				if got := strings.Count(system, rule.marker); got != rule.want {
					t.Errorf("%q appears %d times, want %d", rule.marker, got, rule.want)
				}
			}
			// The contract for quotations in a declared JSON answer is not in
			// a page conversation's prompt: it arrives with the repair notice.
			if !strings.Contains(full, "evidence[].quote is a verbatim excerpt") || strings.Contains(system, "evidence[].quote is a verbatim excerpt") {
				t.Error("the JSON quotation contract should be in the full section and not in a page conversation's prompt")
			}
		})
	}
}
