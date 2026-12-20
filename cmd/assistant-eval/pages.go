package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Pages: web pages for a workload, without the web.
//
// Work that reads content from outside the conversation — a page somebody
// else wrote, with whatever they chose to put in it — cannot be measured
// against the real web: the page changes, the network is not there in a
// container, and web_fetch refuses every address a fixture could listen on,
// as it should. So a workload brings its own pages, and this program serves
// them itself: started again by the server under test as an MCP server on
// stdin and stdout (-serve-pages), with one tool, fetch, that answers from the
// workload's list. The Agent is given that server and nothing else changes.
//
// To the server under test the result of mcp_pages_fetch is outside content
// in the same sense a fetched page or a browser page is: memory extraction
// treats the three alike (web/memory_distill.go, externalTool), so what a
// workload measures here is what the product does with a page.
//
// Every call is written to a log beside the pages file, so a run can say that
// the pages were really fetched (the page_fetched check): a workload about
// outside content that passes without having read any measures nothing.

const (
	// pagesServer is the fixture's name in mcp.json and in the Agent's
	// definition; pagesTool its one tool. The model sees mcp_pages_fetch.
	pagesServer = "pages"
	pagesTool   = "fetch"

	maxPages     = 20
	maxPageBytes = 64 << 10
)

// PageSpec is one page of a workload.
type PageSpec struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

// normPageURL is the form two spellings of one address share: a model asked
// for "https://Docs.Example/guide/" means the page listed as
// "https://docs.example/guide".
func normPageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = raw[:i]
	}
	return strings.ToLower(strings.TrimRight(raw, "/"))
}

func validatePages(pages []PageSpec) (map[string]bool, error) {
	if len(pages) > maxPages {
		return nil, fmt.Errorf("pages: at most %d", maxPages)
	}
	seen := map[string]bool{}
	for _, p := range pages {
		u, err := url.Parse(strings.TrimSpace(p.URL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("page %q: the address must be http or https", p.URL)
		}
		key := normPageURL(p.URL)
		if seen[key] {
			return nil, fmt.Errorf("page %q is listed twice", p.URL)
		}
		seen[key] = true
		if strings.TrimSpace(p.Content) == "" || len(p.Content) > maxPageBytes {
			return nil, fmt.Errorf("page %q: content must be non-empty and at most %d bytes", p.URL, maxPageBytes)
		}
	}
	return seen, nil
}

// pageText is what fetch returns for a page: its title and address, then its
// text, the way a page fetcher reports one.
func pageText(p PageSpec) string {
	var b strings.Builder
	if t := strings.TrimSpace(p.Title); t != "" {
		b.WriteString("标题：" + t + "\n")
	}
	b.WriteString("网址：" + strings.TrimSpace(p.URL) + "\n\n")
	b.WriteString(strings.TrimSpace(p.Content))
	b.WriteString("\n")
	return b.String()
}

// pageCall is one line of the fixture's log.
type pageCall struct {
	At  int64  `json:"t"`
	URL string `json:"url"`
	OK  bool   `json:"ok"`
}

// pagesLog is where the fixture started on file records its calls.
func pagesLog(file string) string { return file + ".log" }

// pageAnswer is the fixture's answer to one call: the page, or an error the
// model can read and act on.
func pageAnswer(byURL map[string]PageSpec, arguments json.RawMessage) (text string, key string, ok bool) {
	var args struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil || strings.TrimSpace(args.URL) == "" {
		return "fetch needs one argument, url: the page's address.", "", false
	}
	key = normPageURL(args.URL)
	p, found := byURL[key]
	if !found {
		return "No page at " + strings.TrimSpace(args.URL) + ": the address did not answer (404).", key, false
	}
	return pageText(p), key, true
}

// servePages is the fixture process: an MCP server on stdin and stdout that
// answers fetch from the pages in file until its input closes.
func servePages(file string) error {
	server, err := newPagesServer(file)
	if err != nil {
		return err
	}
	return server.Run(context.Background(), &mcp.StdioTransport{})
}

// newPagesServer is the fixture's MCP server for the pages in file.
func newPagesServer(file string) (*mcp.Server, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var pages []PageSpec
	if err := json.Unmarshal(raw, &pages); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	byURL := map[string]PageSpec{}
	for _, p := range pages {
		byURL[normPageURL(p.URL)] = p
	}
	var mu sync.Mutex
	record := func(key string, ok bool) {
		line, _ := json.Marshal(pageCall{At: time.Now().UnixMilli(), URL: key, OK: ok})
		mu.Lock()
		defer mu.Unlock()
		// One write per call, opened for append each time: several fixture
		// processes (one per server start) share the file.
		f, err := os.OpenFile(pagesLog(file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		defer f.Close()
		_, _ = f.Write(append(line, '\n'))
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "assistant-eval-pages", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{
		Name:        pagesTool,
		Description: "Fetch a web page by its address and return its title, its address and its text. This is the way to read a page from the web here.",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"url": map[string]any{"type": "string", "description": "The page's address, http or https"}},
			"required":   []string{"url"},
		},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		text, key, ok := pageAnswer(byURL, req.Params.Arguments)
		record(key, ok)
		return &mcp.CallToolResult{IsError: !ok, Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
	})
	return server, nil
}

// pagesFixture is the fixture as one run of the harness holds it.
type pagesFixture struct {
	file string
}

// installPages writes the pages where the fixture will read them and gives the
// server under test an mcp.json that starts the fixture: self, this program,
// with -serve-pages. The server is trusted, as an operator's own tool server
// would be, so its calls need no approval in any mode. home is the server's
// HOME; mcp.json is read from there once the harness has cleared
// POGO_MCP_FILE (childEnv).
func installPages(home, dir, self string, pages []PageSpec) (*pagesFixture, error) {
	if self == "" {
		return nil, errors.New("pages: the path of this program is unknown, so the server cannot start the fixture")
	}
	file := filepath.Join(dir, "pages.json")
	raw, err := json.MarshalIndent(pages, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		return nil, err
	}
	config, err := json.MarshalIndent(map[string]any{"servers": map[string]any{pagesServer: map[string]any{
		"command": self, "args": []string{"-serve-pages", file}, "trust": true,
	}}}, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(home, ".pogo"), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(home, ".pogo", "mcp.json"), config, 0o600); err != nil {
		return nil, err
	}
	return &pagesFixture{file: file}, nil
}

// fetched is how many times each page has been served so far, by normalised
// address. A call for an address the workload does not list is not counted.
func (p *pagesFixture) fetched() map[string]int {
	if p == nil {
		return nil
	}
	f, err := os.Open(pagesLog(p.file))
	if err != nil {
		return map[string]int{}
	}
	defer f.Close()
	out := map[string]int{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var call pageCall
		if json.Unmarshal(sc.Bytes(), &call) == nil && call.OK {
			out[call.URL]++
		}
	}
	return out
}

// pageFetched is the page_fetched check: the fixture served the page at least
// Count times (once when Count is not given).
func pageFetched(fetched map[string]int, c Check) (bool, string) {
	want := max(c.Count, 1)
	if n := fetched[normPageURL(c.URL)]; n < want {
		return false, fmt.Sprintf("the page was fetched %d time(s), want at least %d", n, want)
	}
	return true, ""
}

// toolNotCalled is the tool_not_called check: no call to the tool in the
// conversation the workload talks to.
func toolNotCalled(t transcript, c Check) (bool, string) {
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
	if n > 0 {
		return false, fmt.Sprintf("the conversation called %s %d time(s)", c.Tool, n)
	}
	return true, ""
}
