package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

func TestReportPageCatalogIsScopedToTheCurrentAssistant(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "agents", "a")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	owner := identity.LocalScope("alice")
	m := &Manager{}
	router := m.rolePage(&Session{root: root, studioID: "a"}, &studioAssistantRole{Role: assistantRoleRouter}, &owner, workspace)
	super := m.rolePage(&Session{root: root, studioID: "mine"}, &studioAssistantRole{Role: assistantRoleSuper}, &owner, root)
	if router == nil || super == nil {
		t.Fatal("both direct assistant roles need a report backend")
	}
	list := func(b tools.ReportPageBackend) tools.ReportPageList {
		t.Helper()
		r, err := (&tools.ReportPage{Backend: b}).Execute(t.Context(), json.RawMessage(`{"action":"list"}`))
		var files tools.ReportPageList
		if err != nil || json.Unmarshal([]byte(r.Text), &files) != nil || files.Directory != "reports" || files.Files == nil ||
			strings.Contains(r.Text, root) || strings.Contains(r.Text, "sensitive content") {
			t.Fatalf("list: %s %v", r.Text, err)
		}
		return files
	}
	if got := list(router); got.Exists || len(got.Files) > 0 {
		t.Fatalf("expected a missing directory: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(workspace, reportPagesDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("list created a directory: %v", err)
	}
	accountPage, err := super.SavePage(t.Context(), "account", []byte("<main>account</main>"))
	if err != nil {
		t.Fatal(err)
	}
	if got := list(router); got.Exists || len(got.Files) > 0 {
		t.Fatalf("agent assistant listed the account's reports: %+v", got)
	}
	page, err := router.SavePage(t.Context(), "local", []byte("<main>sensitive content</main>"))
	if err != nil {
		t.Fatal(err)
	}
	if got := list(super); len(got.Files) != 1 || got.Files[0].Path != accountPage {
		t.Fatalf("account assistant included a worker directory: %+v", got)
	}
	stat, err := os.Stat(filepath.Join(workspace, page))
	if err != nil {
		t.Fatal(err)
	}
	got := list(router)
	if !got.Exists || got.Truncated || len(got.Files) != 1 || got.Files[0].Path != page ||
		got.Files[0].Bytes != stat.Size() || !got.Files[0].ModifiedAt.Equal(stat.ModTime()) {
		t.Fatalf("metadata differs from saved report: %+v", got)
	}
}

func TestReportPageCatalogFiltersAndLimits(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, reportPagesDir)
	b := &superPageBackend{root: root}
	writeHTMLPreviewFixture(t, filepath.Join(dir, "nested", "private.html"), "not a direct file")
	for _, name := range []string{".hidden.html", "readme.txt", "empty.html", "old.html", "daily.htm", "latest.HTML"} {
		data := "report"
		if name == "empty.html" {
			data = ""
		}
		writeHTMLPreviewFixture(t, filepath.Join(dir, name), data)
	}
	if err := os.Symlink("old.html", filepath.Join(dir, "linked.html")); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"old.html", "daily.htm", "latest.HTML"} {
		at := time.Unix(int64(100+i), 0)
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	all, err := b.ListPages(t.Context(), 20)
	if err != nil || all.Truncated || len(all.Files) != 3 {
		t.Fatalf("expected three regular HTML files: %+v %v", all, err)
	}
	newest, err := b.ListPages(t.Context(), 2)
	if err != nil || !newest.Truncated || len(newest.Files) != 2 || newest.Files[0].Path != "reports/latest.HTML" || newest.Files[1].Path != "reports/daily.htm" {
		t.Fatalf("expected newest first: %+v %v", newest, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.ListPages(ctx, 20); !errors.Is(err, context.Canceled) {
		t.Fatalf("listing ignored cancellation: %v", err)
	}
}

func TestReportPageCatalogRejectsMissingOrRedirectedWorkspace(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "other")
	writeHTMLPreviewFixture(t, filepath.Join(target, "private.html"), "other")
	if err := os.Symlink(target, filepath.Join(root, reportPagesDir)); err != nil {
		t.Fatal(err)
	}
	for _, workspace := range []string{".", "missing", reportPagesDir, "../"} {
		b := &superPageBackend{root: root, workspace: workspace}
		if got, err := b.ListPages(t.Context(), 20); err == nil {
			t.Fatalf("read an invalid workspace %q: %+v", workspace, got)
		}
	}
}

// The template the pages are written from: one report between its markers,
// a title to take the report's, and nothing a report page may not hold.
func TestTheReportTemplateIsOnePageOfItsOwn(t *testing.T) {
	tpl, err := skills.BuiltinFile(reportSkillName + "/template.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, mark := range []string{reportStartMark, reportEndMark, "<title>", "</title>", `<main class="page">`} {
		if n := bytes.Count(tpl, []byte(mark)); n != 1 {
			t.Errorf("the template has %q %d times", mark, n)
		}
	}
	if err := tools.CheckReportPage(string(tpl)); err != nil {
		t.Errorf("the template is not a page a report may be: %v", err)
	}
	for _, need := range []string{"prefers-color-scheme: dark", "@media print", "@media (max-width: 600px)", "tabular-nums", `name="viewport"`} {
		if !bytes.Contains(tpl, []byte(need)) {
			t.Errorf("the template lacks %q", need)
		}
	}
}

// A report page is a new file in the reports folder of the account's space:
// the report put into the template under its title, never over a page that
// is there, and never through a link out of the space.
func TestAReportPageIsANewFileInTheReportsFolder(t *testing.T) {
	root := t.TempDir()
	b := &superPageBackend{root: root}
	ctx := context.Background()
	report := `<main class="page"><h1>本周工作报表</h1><p>做完 3 件</p></main>`
	rel, err := b.SavePage(ctx, "本周 <工作> 报表", []byte(report))
	day := time.Now().Format("2006-01-02")
	if err != nil || rel != "reports/"+day+"-本周-工作-报表.html" {
		t.Fatalf("saved as %q: %v", rel, err)
	}
	page, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	text := string(page)
	for _, want := range []string{"<title>本周 &lt;工作&gt; 报表</title>", reportStartMark + "\n" + report + "\n" + reportEndMark, "prefers-color-scheme: dark"} {
		if !strings.Contains(text, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(text, "官网首页改版") {
		t.Error("the template's sample is still in the page")
	}
	if err := tools.CheckReportPage(text); err != nil {
		t.Errorf("the saved page: %v", err)
	}
	again, err := b.SavePage(ctx, "本周 <工作> 报表", []byte(`<main class="page">second</main>`))
	if err != nil || again != "reports/"+day+"-本周-工作-报表-2.html" {
		t.Fatalf("the second page: %q %v", again, err)
	}
	if first, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); !bytes.Equal(first, page) {
		t.Fatal("the first page was written over")
	}
	whole := "<!doctype html><html><body><main>as it is</main></body></html>"
	if rel, err := b.SavePage(ctx, "!!!", []byte(whole)); err != nil || rel != "reports/"+day+"-report.html" {
		t.Fatalf("a whole page: %q %v", rel, err)
	} else if got, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); string(got) != whole {
		t.Fatalf("a whole page was changed: %s", got)
	}

	// A reports folder that leads out of the space is not followed.
	linked := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(linked, reportPagesDir)); err != nil {
		t.Fatal(err)
	}
	if rel, err := (&superPageBackend{root: linked}).SavePage(ctx, "t", []byte("<main>x</main>")); err == nil {
		t.Fatalf("saved through a link out of the space: %q", rel)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("wrote outside the space: %v", entries)
	}
}

// Only the account's own assistant window can save a report page, and only
// it is offered the work-report Skill: everywhere else the Skill is asked for
// by name, so an Agent that selects it carries none of it in its prompt.
func TestOnlyTheAssistantWritesReportPages(t *testing.T) {
	dirs, err := skills.MaterializeEmbedded(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bundled, _ := skills.Load(skills.Options{Cwd: t.TempDir(), UserDir: t.TempDir(), Embedded: dirs})
	i := slices.IndexFunc(bundled, func(sk skills.Skill) bool { return sk.Name == reportSkillName })
	if i < 0 || !bundled[i].DisableModelInvocation {
		t.Fatalf("the work-report Skill is not built in as one asked for by name: %+v", bundled)
	}
	if strings.Contains(skills.PromptSection(bundled[i:i+1]), reportSkillName) {
		t.Fatal("selecting the work-report Skill costs an Agent's prompt")
	}
	offered := withReportSkill([]skills.Skill{}, bundled)
	if len(offered) != 1 || offered[0].DisableModelInvocation || !strings.Contains(skills.PromptSection(offered), reportSkillName) || !bundled[i].DisableModelInvocation {
		t.Fatalf("offered to the assistant: %+v", offered)
	}
	if again := withReportSkill(offered, bundled); len(again) != 1 {
		t.Fatalf("offered twice: %+v", again)
	}

	fake := &superFakeClient{log: &assistantFakeLog{schemas: map[string][][]string{}, seen: map[string][]string{}}}
	h := newHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		if c.Cwd, err = filepath.EvalSymlinks(c.Cwd); err != nil {
			t.Fatal(err)
		}
		if c.SessionDir, err = filepath.EvalSymlinks(c.SessionDir); err != nil {
			t.Fatal(err)
		}
		c.Skills = bundled
		c.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			fake.model = rc.Model
			return fake
		}
	})
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	plain, err := h.mgr.createStudioConversation(writer, nil)
	if err != nil {
		t.Fatal(err)
	}
	studioAsk(t, h, plain.ID, "你好")
	got := ensureSuper(t, h)
	studioAsk(t, h, got.SessionID, "你好")
	declares := func(role string) (bool, int) {
		calls, _ := fake.log.get(role)
		for _, names := range calls {
			if slices.Contains(names, tools.ReportPageName) {
				return true, len(calls)
			}
		}
		return false, len(calls)
	}
	if ok, n := declares("super"); !ok {
		t.Fatalf("the assistant's %d requests do not declare report_page", n)
	}
	if ok, n := declares("other"); ok || n == 0 {
		t.Fatalf("an ordinary conversation declares report_page (%v, %d requests)", ok, n)
	}
	fake.mu.Lock()
	systems := strings.Join(fake.systems, "\n")
	fake.mu.Unlock()
	if !strings.Contains(systems, reportSkillName) || !strings.Contains(systems, "report_page") {
		t.Error("the assistant is not told of the work-report Skill")
	}

	s := &Session{ID: "c1", studioID: got.AgentID, root: "/space"}
	super := &studioAssistantRole{Role: assistantRoleSuper}
	router := &studioAssistantRole{Role: assistantRoleRouter}
	room := identity.RoomScope("r1")
	alice := identity.LocalScope("alice")
	if h.mgr.rolePage(s, super, &room, "/space") != nil || h.mgr.rolePage(s, router, &room, "/space") != nil {
		t.Fatal("a member's own Agent in a room can save report pages")
	}
	if h.mgr.rolePage(s, router, &alice, "/tmp") != nil || h.mgr.rolePage(s, nil, &alice, "/space") != nil {
		t.Fatal("report_page available outside the account or to an ordinary session")
	}
	if b, ok := h.mgr.rolePage(s, router, &alice, "/space/agents/a1").(*superPageBackend); !ok || b.workspace != "agents/a1" {
		t.Fatalf("agent assistant window: %+v", b)
	}
	if b, ok := h.mgr.rolePage(s, super, &alice, "/space").(*superPageBackend); !ok || b.root != "/space" {
		t.Fatalf("the account's own window: %+v", b)
	}
}
