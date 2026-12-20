package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/yosukeno/pogo/tools"
)

// Search: a search service for a workload, without the web.
//
// web_search asks the endpoint the server's search.json names; the operator
// chooses it, so loopback is as good an address as any. A workload that has
// search_results gets one here: a SearXNG-shaped endpoint the harness serves
// itself on 127.0.0.1, answering every query with the workload's results, and
// a search.json in the server's HOME that points at it. Each query is
// recorded for the report (web_searches).
//
// The Agent still has to select web_search, which is opt-in like web_fetch:
// a workload names it in agent.tools.

// SearchHitSpec is one result the fixture returns.
type SearchHitSpec struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Content string `json:"content"`
}

const maxSearchHits = 20

func validateSearchHits(hits []SearchHitSpec) error {
	if len(hits) > maxSearchHits {
		return fmt.Errorf("search_results: at most %d", maxSearchHits)
	}
	for _, h := range hits {
		u, err := url.Parse(h.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.TrimSpace(h.Title) == "" {
			return fmt.Errorf("search result %q: a title and an http or https address are required", h.URL)
		}
	}
	return nil
}

type searchFixture struct {
	srv *http.Server
	ln  net.Listener

	mu   sync.Mutex
	asks []string
}

// installSearch starts the endpoint and writes the server's search.json.
// home is the server's HOME; POGO_SEARCH_CONFIG is kept from it (childEnv).
func installSearch(home string, hits []SearchHitSpec) (*searchFixture, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f := &searchFixture{ln: ln}
	results := make([]map[string]string, 0, len(hits))
	for _, h := range hits {
		results = append(results, map[string]string{"title": h.Title, "url": h.URL, "content": h.Content, "engine": "assistant-eval"})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		f.mu.Lock()
		f.asks = append(f.asks, q)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"query": q, "results": results})
	})
	f.srv = &http.Server{Handler: mux}
	go func() { _ = f.srv.Serve(ln) }()
	config, err := json.MarshalIndent(tools.WebSearchConfig{Backend: tools.SearchSearXNG, BaseURL: "http://" + ln.Addr().String() + "/search"}, "", "  ")
	if err == nil {
		if err = os.MkdirAll(filepath.Join(home, ".pogo"), 0o700); err == nil {
			err = os.WriteFile(filepath.Join(home, ".pogo", tools.WebSearchFileName), config, 0o600)
		}
	}
	if err != nil {
		f.close()
		return nil, err
	}
	return f, nil
}

func (f *searchFixture) close() {
	if f != nil {
		_ = f.srv.Close()
	}
}

// queries are the searches made so far, in order; nil without a fixture.
func (f *searchFixture) queries() []string {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.asks...)
}

// agentTools is the selection an Agent is created with when its workload
// names opt-in tools: everything a new Agent gets by default — every
// current built-in that is not opt-in — and the named ones. A build that
// does not know a named tool says so.
func agentTools(ctx context.Context, c *client, extra []string) ([]string, error) {
	type entry struct {
		Name        string `json:"name"`
		OptIn       bool   `json:"opt_in"`
		Legacy      bool   `json:"legacy"`
		ContextOnly bool   `json:"context_only"`
	}
	var catalog struct {
		Builtin []entry `json:"builtin"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/tools", nil, &catalog); err != nil {
		return nil, fmt.Errorf("tool catalog: %w", err)
	}
	var out []string
	for _, b := range catalog.Builtin {
		if !b.OptIn && !b.Legacy && !b.ContextOnly {
			out = append(out, b.Name)
		}
	}
	for _, name := range extra {
		if !slices.ContainsFunc(catalog.Builtin, func(b entry) bool { return b.Name == name }) {
			return nil, fmt.Errorf("the server has no built-in tool %q", name)
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

// toolCalled is the tool_called check: the conversation the workload talks to
// called the tool at least Count times (once when Count is not given).
func toolCalled(t transcript, c Check) (bool, string) {
	n := 0
	for _, m := range t.msgs {
		if m.Role != "assistant" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "tool_use" && b.Name == c.Tool {
				n++
			}
		}
	}
	if want := max(c.Count, 1); n < want {
		return false, fmt.Sprintf("the conversation called %s %d time(s), want at least %d", c.Tool, n, want)
	}
	return true, ""
}
