package web

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// web_search reaches a conversation only when the server has a search source
// and the conversation's Agent selected the tool. Without a source, an Agent
// that selected it sees exactly the tools it would have seen before the tool
// existed; with one, an Agent that did not select it sees them too.
func TestWebSearchReachesOnlyConfiguredSelectingAgents(t *testing.T) {
	source := &tools.WebSearchConfig{Backend: tools.SearchSearXNG, BaseURL: "http://searxng.invalid/search", Count: 5}
	for _, c := range []struct {
		name     string
		source   *tools.WebSearchConfig
		selected bool
		want     bool
	}{
		{"configured and selected", source, true, true},
		{"selected, nothing configured", nil, true, false},
		{"configured, not selected", source, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, cap := newStudioHarness(t, []llm.Response{textTurn("好的。")}, func(cfg *Config) {
				cfg.Cwd, cfg.SessionDir = realTempDir(t), realTempDir(t)
				cfg.WebSearch = c.source
			})
			body := studioAgentBody("搜索员", "", "ready")
			selection := []string{"read", "write"}
			if c.selected {
				selection = append(selection, tools.WebSearchName)
			}
			body["tools"] = selection
			a := postStudioAgent(t, h, body, http.StatusCreated)
			sid := startStudioConversation(t, h, a.ID)
			h.start(sid, "你好").wait(t, EvRunEnd)
			var declared [][]string
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if declared = cap.toolSchemas(); len(declared) > 0 {
					break
				}
			}
			if len(declared) == 0 {
				t.Fatal("no model call was recorded")
			}
			if got := slices.Contains(declared[0], tools.WebSearchName); got != c.want {
				t.Errorf("web_search declared = %v, want %v: %v", got, c.want, declared[0])
			}
			if !slices.Contains(declared[0], "read") {
				t.Errorf("the selection did not reach the conversation: %v", declared[0])
			}
		})
	}
}
