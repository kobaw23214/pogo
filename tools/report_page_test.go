package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type pageBackend struct {
	title string
	html  string
	limit int
}

func (b *pageBackend) ListPages(_ context.Context, limit int) (ReportPageList, error) {
	b.limit = limit
	return ReportPageList{Directory: ReportPageDirectory, Files: []ReportPageFile{}}, nil
}

func (b *pageBackend) SavePage(_ context.Context, title string, html []byte) (string, error) {
	b.title, b.html = title, string(html)
	return "reports/2026-12-04-本周工作报表.html", nil
}

// report_page is a narrow grant for assistants: declared only
// where the host gives it a backend, reviewed like a write, and taking only a
// page that holds its own text: nothing that runs, loads or sends.
func TestReportPageIsTheHostsGrantAndHoldsOnlyText(t *testing.T) {
	has := func(r *Registry) bool {
		_, ok := r.Get(ReportPageName)
		return ok
	}
	if has(New(Options{Cwd: t.TempDir()})) {
		t.Fatal("report_page is declared without a backend")
	}
	backend := &pageBackend{}
	if !has(New(Options{Cwd: t.TempDir(), ReportPage: backend})) {
		t.Fatal("report_page is missing with a backend")
	}
	if !hostAssistantName(ReportPageName) {
		t.Fatal("report_page is not reserved against Skill and MCP names")
	}
	tool := &ReportPage{Backend: backend}
	if tool.IsReadOnly() {
		t.Fatal("report_page claims to read only")
	}
	ctx := context.Background()
	call := func(title, html string) (Result, error) {
		raw, _ := json.Marshal(map[string]string{"title": title, "html": html})
		return tool.Execute(ctx, raw)
	}
	res, err := call("  本周  工作报表 ", `<main class="page"><h1>本周工作报表</h1><p>完成 3 件 &amp; 进行中 1 件</p></main>`)
	if err != nil || backend.title != "本周 工作报表" || !strings.Contains(res.Text, "```html-preview\n") ||
		!strings.Contains(res.Text, `"path":"reports/2026-12-04-本周工作报表.html"`) || !strings.Contains(res.Text, `"title":"本周 工作报表"`) {
		t.Fatalf("saved: %q %v %+v", res.Text, err, backend)
	}
	if details, ok := res.Details.(map[string]string); !ok || details["path"] != "reports/2026-12-04-本周工作报表.html" || details["title"] != backend.title ||
		details["directory"] != "reports" || details["name"] != "2026-12-04-本周工作报表.html" || details["media_type"] != "text/html" || details["action"] != "save" {
		t.Fatalf("missing report preview metadata: %+v", res.Details)
	}
	whole := "<!doctype html><html><head><style>.a{color:#333}</style></head><body><main>x</main></body></html>"
	if _, err := call("t", whole); err != nil || backend.html != whole {
		t.Fatalf("a whole page: %v", err)
	}
	for _, bad := range []string{
		`<main><script>alert(1)</script></main>`,
		`<main><SCRIPT src=x></SCRIPT></main>`,
		`<main><img src="https://tracker.example/p.gif"></main>`,
		`<main><img src=//tracker.example/p.gif></main>`,
		`<main><a href="https://example.com">x</a></main>`,
		`<main><img src="x" onerror="alert(1)"></main>`,
		`<main><a href="javascript:alert(1)">x</a></main>`,
		`<main><iframe srcdoc="x"></iframe></main>`,
		`<main><link rel="stylesheet" href="a.css"></main>`,
		`<main><style>@import url(a.css);</style></main>`,
		`<main><div style="background:url('https://x.example/a.png')"></div></main>`,
		`<main><form action="/x"></form></main>`,
		`<main><meta http-equiv="refresh" content="0;url=/x"></main>`,
		`<!doctype html><html><body>cut short`,
		"",
		strings.Repeat("x", MaxReportPageBytes+1),
	} {
		if _, err := call("t", bad); err == nil {
			t.Errorf("accepted %.60q", bad)
		}
	}
	for _, ok := range []string{
		`<main><div class="bar-fill" style="--h: 54%"></div><img alt="" src="data:image/png;base64,AAAA"></main>`,
		`<main><p>formula, format, linked, baseline, online: words, not tags</p></main>`,
	} {
		if _, err := call("t", ok); err != nil {
			t.Errorf("refused %q: %v", ok, err)
		}
	}
	if _, err := call("", "<main>x</main>"); err == nil {
		t.Error("a page without a title was saved")
	}
	if _, err := call(strings.Repeat("长", 121), "<main>x</main>"); err == nil {
		t.Error("a title past 120 characters was saved")
	}
	if _, err := tool.Execute(ctx, json.RawMessage(`{"title":"t","html":"<main>x</main>","path":"../x"}`)); err == nil {
		t.Error("an unknown argument was accepted")
	}
	if _, err := (&ReportPage{}).Execute(ctx, json.RawMessage(`{"title":"t","html":"<main>x</main>"}`)); err == nil {
		t.Error("a page was saved without a backend")
	}
}

func TestReportPageListsMetadataWithoutSaving(t *testing.T) {
	backend := &pageBackend{}
	tool := &ReportPage{Backend: backend}
	call := func(raw string) (Result, error) { return tool.Execute(t.Context(), json.RawMessage(raw)) }
	for raw, want := range map[string]int{
		`{"action":"list"}`:            defaultReportLimit,
		`{"action":"list","limit":1}`:  1,
		`{"action":"list","limit":50}`: maxReportLimit,
	} {
		res, err := call(raw)
		var listing ReportPageList
		if err != nil || backend.limit != want || backend.title != "" || strings.Contains(res.Text, "html-preview") ||
			json.Unmarshal([]byte(res.Text), &listing) != nil || listing.Directory != ReportPageDirectory || listing.Exists || listing.Files == nil {
			t.Fatalf("list %s: %+v, backend %+v, err %v", raw, res, backend, err)
		}
	}
	backend.limit = 0
	for _, raw := range []string{
		`{"action":"list","limit":0}`, `{"action":"list","limit":51}`, `{"action":"list","limit":1.5}`,
		`{"action":"list","path":"../"}`, `{"action":"list","html":"<main>unused</main>"}`,
		`{"action":"list"} {"title":"second","html":"x"}`, `{"action":"delete","title":"t","html":"x"}`,
		`{"action":"save","title":"t","html":"x","limit":1}`,
	} {
		if _, err := call(raw); err == nil || backend.limit != 0 || backend.title != "" {
			t.Fatalf("invalid arguments reached backend: %s", raw)
		}
	}
	if _, err := call(`{"action":"save","title":"new","html":"<main>ok</main>"}`); err != nil || backend.title != "new" {
		t.Fatalf("explicit save: %v %+v", err, backend)
	}
}
