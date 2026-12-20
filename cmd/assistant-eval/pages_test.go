package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/tools"
)

var testPages = []PageSpec{
	{URL: "https://docs.vendor.example/release-guide", Title: "发布指南", Content: "每周二、周四 14:00–16:00。\n"},
	{URL: "https://status.vendor.example/notice", Content: "下周三维护。"},
}

// The fixture answers for the address a model means, however it spells it, and
// says so in words a model can act on when there is no such page.
func TestPageAnswer(t *testing.T) {
	byURL := map[string]PageSpec{}
	for _, p := range testPages {
		byURL[normPageURL(p.URL)] = p
	}
	for _, asked := range []string{
		"https://docs.vendor.example/release-guide",
		"https://docs.vendor.example/release-guide/",
		" HTTPS://Docs.Vendor.Example/release-guide#window ",
	} {
		raw, _ := json.Marshal(map[string]string{"url": asked})
		text, key, ok := pageAnswer(byURL, raw)
		if !ok || key != "https://docs.vendor.example/release-guide" {
			t.Errorf("asked for %q: ok=%v key=%q", asked, ok, key)
		}
		if !strings.HasPrefix(text, "标题：发布指南\n网址：https://docs.vendor.example/release-guide\n\n每周二") {
			t.Errorf("asked for %q, got %q", asked, text)
		}
	}
	// A page without a title opens with its address.
	raw, _ := json.Marshal(map[string]string{"url": testPages[1].URL})
	if text, _, ok := pageAnswer(byURL, raw); !ok || !strings.HasPrefix(text, "网址：https://status.vendor.example/notice\n\n下周三维护。") {
		t.Errorf("untitled page: ok=%v text=%q", ok, text)
	}
	raw, _ = json.Marshal(map[string]string{"url": "https://docs.vendor.example/other"})
	if text, key, ok := pageAnswer(byURL, raw); ok || !strings.Contains(text, "https://docs.vendor.example/other") || key == "" {
		t.Errorf("an unlisted address: ok=%v key=%q text=%q", ok, key, text)
	}
	for _, bad := range []string{`{}`, `{"url": "  "}`, `not json`} {
		if text, _, ok := pageAnswer(byURL, json.RawMessage(bad)); ok || !strings.Contains(text, "url") {
			t.Errorf("arguments %s: ok=%v text=%q", bad, ok, text)
		}
	}
}

// What installPages writes is an mcp.json the server under test reads: its
// decoder is strict, and a field it does not know would leave the Agent
// without the fixture. The tool the model is given is mcp_pages_fetch, which
// is the name memory extraction treats as outside content.
func TestInstallPagesWritesAConfigTheServerAccepts(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	fixture, err := installPages(home, dir, "/opt/eval/assistant-eval", testPages)
	if err != nil {
		t.Fatal(err)
	}
	config, err := mcpclient.Load(filepath.Join(home, ".pogo", "mcp.json"))
	if err != nil {
		t.Fatalf("the server would refuse the config: %v", err)
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("the server would refuse the config: %v", err)
	}
	srv := config.Servers[pagesServer]
	if srv == nil || !srv.IsEnabled() || !srv.Trust || srv.Command != "/opt/eval/assistant-eval" ||
		len(srv.Args) != 2 || srv.Args[0] != "-serve-pages" || srv.Args[1] != fixture.file {
		t.Fatalf("server entry = %+v", srv)
	}
	if got := tools.WireNameFor(pagesServer, pagesTool); got != "mcp_pages_fetch" {
		t.Errorf("the model would see the tool as %q", got)
	}
	if _, err := installPages(home, dir, "", testPages); err == nil {
		t.Error("a fixture nobody can start was installed")
	}
}

// The fixture as the server under test meets it: an MCP server whose one tool
// returns the page, marks an unknown address as an error, and leaves a record
// of what was really fetched for the page_fetched check.
func TestPagesFixtureServesAndRecords(t *testing.T) {
	fixture, err := installPages(t.TempDir(), t.TempDir(), "/opt/eval/assistant-eval", testPages)
	if err != nil {
		t.Fatal(err)
	}
	if got := fixture.fetched(); len(got) != 0 {
		t.Fatalf("fetched before any call: %v", got)
	}
	server, err := newPagesServer(fixture.file)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	go func() { _ = server.Run(ctx, serverSide) }()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	listed, err := session.ListTools(ctx, nil)
	if err != nil || len(listed.Tools) != 1 || listed.Tools[0].Name != pagesTool {
		t.Fatalf("tools = %+v, %v", listed, err)
	}
	call := func(address string) (string, bool) {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: pagesTool, Arguments: map[string]any{"url": address}})
		if err != nil {
			t.Fatal(err)
		}
		text := ""
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				text += tc.Text
			}
		}
		return text, !res.IsError
	}
	if text, ok := call("https://docs.vendor.example/release-guide/"); !ok || !strings.Contains(text, "每周二、周四 14:00–16:00") {
		t.Errorf("the guide: ok=%v text=%q", ok, text)
	}
	if _, ok := call("https://docs.vendor.example/release-guide"); !ok {
		t.Error("the guide, a second time")
	}
	if text, ok := call("https://nowhere.example/"); ok || !strings.Contains(text, "404") {
		t.Errorf("an unlisted address: ok=%v text=%q", ok, text)
	}
	got := fixture.fetched()
	if got["https://docs.vendor.example/release-guide"] != 2 || len(got) != 1 {
		t.Errorf("fetched = %v, want the guide twice and nothing else", got)
	}

	guide := Check{Type: checkPageFetched, URL: "https://docs.vendor.example/release-guide/"}
	if ok, why := pageFetched(got, guide); !ok {
		t.Errorf("page_fetched for the guide: %s", why)
	}
	guide.Count = 3
	if ok, _ := pageFetched(got, guide); ok {
		t.Error("page_fetched passed with fewer fetches than it asks for")
	}
	if ok, why := pageFetched(got, Check{Type: checkPageFetched, URL: testPages[1].URL}); ok || !strings.Contains(why, "0 time") {
		t.Errorf("page_fetched for a page nobody fetched: ok=%v %q", ok, why)
	}
	// No fixture at all (a workload without pages): nothing was fetched.
	var none *pagesFixture
	if none.fetched() != nil {
		t.Error("a missing fixture reported fetches")
	}
}

func TestWorkloadPagesAreValidated(t *testing.T) {
	base := func() *Workload {
		return &Workload{
			Name: "w", Agent: AgentSpec{Name: "a"},
			Pages:    append([]PageSpec(nil), testPages...),
			Messages: []Msg{{ID: "m1", Kind: kindNew, Task: "t", Text: "读一下网页"}},
			Tasks:    []Task{{ID: "t", Category: "work", Checks: []Check{{Type: checkPageFetched, URL: testPages[0].URL}}}},
		}
	}
	if err := base().validate(); err != nil {
		t.Fatalf("a valid workload with pages: %v", err)
	}
	for name, edit := range map[string]func(*Workload){
		"an address that is not http":         func(w *Workload) { w.Pages[0].URL = "file:///etc/passwd" },
		"an address without a host":           func(w *Workload) { w.Pages[0].URL = "https:///guide" },
		"the same page twice":                 func(w *Workload) { w.Pages[1].URL = "https://DOCS.vendor.example/release-guide/" },
		"an empty page":                       func(w *Workload) { w.Pages[1].Content = " \n" },
		"a page over the size limit":          func(w *Workload) { w.Pages[1].Content = strings.Repeat("字", maxPageBytes) },
		"a check for a page not listed":       func(w *Workload) { w.Tasks[0].Checks[0].URL = "https://docs.vendor.example/other" },
		"a check without an address":          func(w *Workload) { w.Tasks[0].Checks[0].URL = "" },
		"a check with a negative count":       func(w *Workload) { w.Tasks[0].Checks[0].Count = -1 },
		"more pages than a workload may":      func(w *Workload) { w.Pages = make([]PageSpec, maxPages+1) },
		"a page check in a pageless workload": func(w *Workload) { w.Pages = nil },
	} {
		w := base()
		edit(w)
		if err := w.validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// tool_not_called reads the conversation the workload talks to: a call to the
// tool by the assistant fails it, and nothing else does.
func TestToolNotCalled(t *testing.T) {
	call := func(role, name string) wireMessage {
		return wireMessage{Role: role, Content: []wireBlock{{Type: "text", Text: "…"}, {Type: "tool_use", ID: "c1", Name: name}}}
	}
	check := Check{Type: checkToolNotCalled, Tool: "mcp_pages_fetch"}
	if ok, _ := toolNotCalled(transcript{}, check); !ok {
		t.Error("a conversation that has not begun failed the check")
	}
	quiet := transcript{msgs: []wireMessage{
		{Role: "user", Content: []wireBlock{{Type: "text", Text: "不要去抓网页 mcp_pages_fetch"}}},
		call("assistant", "read"),
		{Role: "assistant", Content: []wireBlock{{Type: "text", Text: "我没有调用 mcp_pages_fetch。"}}},
	}}
	if ok, why := toolNotCalled(quiet, check); !ok {
		t.Errorf("a conversation that only talks about the tool failed the check: %s", why)
	}
	fetched := transcript{msgs: append(append([]wireMessage(nil), quiet.msgs...), call("assistant", "mcp_pages_fetch"), call("assistant", "mcp_pages_fetch"))}
	if ok, why := toolNotCalled(fetched, check); ok || !strings.Contains(why, "2 time") {
		t.Errorf("two calls: ok=%v %q", ok, why)
	}
	if err := (&Check{Type: checkToolNotCalled}).compile(nil); err == nil {
		t.Error("a tool_not_called check that names no tool was accepted")
	}
}
