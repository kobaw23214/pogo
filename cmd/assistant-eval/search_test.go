package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/tools"
)

// The fixture is what the server under test will find: a search.json that
// the server's own loader accepts, naming an endpoint that answers in the
// shape the server's own SearXNG reader takes — checked here with the real
// tool, configured from that file — and every query is recorded.
func TestSearchFixtureIsWhatTheServerReads(t *testing.T) {
	home := t.TempDir()
	hits := []SearchHitSpec{{Title: "Acme CLI 2.4.1 发布说明", URL: "https://acme.example/releases/2.4.1", Content: "2.4.1 是目前最新的稳定版"}}
	f, err := installSearch(home, hits)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	t.Setenv("HOME", home)
	t.Setenv(tools.EnvWebSearchConfig, "")
	cfg, warnings, err := tools.LoadWebSearchConfig()
	if err != nil || cfg == nil || len(warnings) != 0 || cfg.Backend != tools.SearchSearXNG || !strings.HasPrefix(cfg.BaseURL, "http://127.0.0.1:") {
		t.Fatalf("the server would load %+v %q %v", cfg, warnings, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(home, ".pogo", tools.WebSearchFileName)); strings.Contains(string(raw), "key_env") {
		t.Errorf("the fixture's config names a key: %s", raw)
	}
	// The real tool, as a session would have it, under the host's network
	// policy: where commands may not go out (a sandbox that keeps them off
	// the network) the search does not either, and there is nothing to read.
	if p := tools.InitSandbox(); p.Refuses() || (p.Active() && !p.Net) {
		t.Skip("this host keeps commands off the network; web_search would refuse")
	}
	res, err := (&tools.WebSearch{Config: cfg}).Execute(context.Background(), json.RawMessage(`{"query":"acme cli 最新版本"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "1. Acme CLI 2.4.1 发布说明\n   https://acme.example/releases/2.4.1\n   2.4.1 是目前最新的稳定版") {
		t.Errorf("the tool read:\n%s", res.Text)
	}
	if q := f.queries(); len(q) != 1 || q[0] != "acme cli 最新版本" {
		t.Errorf("queries = %q", q)
	}
	var none *searchFixture
	if none.queries() != nil {
		t.Error("no fixture reports queries")
	}
	none.close()
}

// Results need a title and an http or https address, and there is a limit.
func TestSearchHitsAreValidated(t *testing.T) {
	ok := SearchHitSpec{Title: "t", URL: "https://a.example/"}
	if err := validateSearchHits([]SearchHitSpec{ok}); err != nil {
		t.Error(err)
	}
	for _, bad := range [][]SearchHitSpec{
		{{Title: "", URL: "https://a.example/"}},
		{{Title: "t", URL: "ftp://a.example/"}},
		{{Title: "t", URL: "/relative"}},
		make([]SearchHitSpec, maxSearchHits+1),
	} {
		if err := validateSearchHits(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// tool_called counts the calls in the conversation the workload talks to.
func TestToolCalled(t *testing.T) {
	var tr transcript
	if err := json.Unmarshal([]byte(`[{"role":"user","content":[{"type":"text","text":"搜索一下"}]},
		{"role":"assistant","content":[{"type":"tool_use","name":"web_search"},{"type":"tool_use","name":"read"}]},
		{"role":"assistant","content":[{"type":"tool_use","name":"web_search"}]}]`), &tr.msgs); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		check Check
		want  bool
	}{
		{Check{Type: checkToolCalled, Tool: "web_search"}, true},
		{Check{Type: checkToolCalled, Tool: "web_search", Count: 2}, true},
		{Check{Type: checkToolCalled, Tool: "web_search", Count: 3}, false},
		{Check{Type: checkToolCalled, Tool: "web_fetch"}, false},
	} {
		if got, why := toolCalled(tr, c.check); got != c.want {
			t.Errorf("%s: %v (%s), want %v", c.check.label(), got, why, c.want)
		}
	}
}

// The scripted model searches when asked to and web_search is declared, and
// answers a search's result with its first hit.
func TestFakeSearches(t *testing.T) {
	req := func(raw string) fakeRequest {
		var r fakeRequest
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	asked := req(`{"messages":[{"role":"user","content":"帮我搜索一下 Acme CLI 的最新版本"}],"tools":[{"function":{"name":"web_search"}}]}`)
	name, args, ok := fakeWebSearch(asked)
	if !ok || name != tools.WebSearchName || !strings.Contains(args, "Acme CLI") {
		t.Errorf("asked to search: %q %q %v", name, args, ok)
	}
	if _, _, ok := fakeWebSearch(req(`{"messages":[{"role":"user","content":"帮我搜索一下"}],"tools":[{"function":{"name":"read"}}]}`)); ok {
		t.Error("searched without the tool")
	}
	if _, _, ok := fakeWebSearch(req(`{"messages":[{"role":"user","content":"搜索 https://a.example/ 的内容"}],"tools":[{"function":{"name":"web_search"}}]}`)); ok {
		t.Error("searched for a message that names an address")
	}
	result := "[External content fetched from the searxng search service: results for \"x\". ...]\n\n1. Acme CLI 2.4.1 发布说明\n   https://acme.example/releases/2.4.1\n   2.4.1\n\n[End of external content ab12cd34]"
	raw, _ := json.Marshal(map[string]any{"messages": []map[string]any{{"role": "user", "content": "搜索"}, {"role": "tool", "content": result}}})
	answer, ok := fakeSearchAnswer(req(string(raw)))
	if !ok || !strings.Contains(answer, "Acme CLI 2.4.1 发布说明") || !strings.Contains(answer, "https://acme.example/releases/2.4.1") {
		t.Errorf("answer = %q %v", answer, ok)
	}
}

// web-search-v1 has a search service, an Agent that selects web_search and
// not web_fetch, and a question that names no address.
func TestWebSearchWorkload(t *testing.T) {
	w, err := loadWorkload("web-search-v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(w.SearchResults) != 3 || len(w.Agent.Tools) != 1 || w.Agent.Tools[0] != tools.WebSearchName {
		t.Fatalf("search_results=%d agent.tools=%v", len(w.SearchResults), w.Agent.Tools)
	}
	if fakeURLPattern.MatchString(w.Messages[0].Text) {
		t.Error("the question names an address; the scripted model would not search")
	}
}
