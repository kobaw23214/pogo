package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Exercise the actual report tool via the model loop, not a direct SavePage.
// Neither the model nor the ordinary Agent needs general file or browser access.
func TestAssistantHTMLDeliveryInReadOnlyAgent(t *testing.T) {
	for _, kind := range []string{assistantRoleRouter, assistantRoleSuper} {
		t.Run(kind, func(t *testing.T) {
			sweepEnv(t)
			const document = "<!doctype html><html><body>四项样本分析综合汇报</body></html>"
			args, _ := json.Marshal(map[string]string{"title": "综合汇报", "html": document})
			var first atomic.Bool
			h := newMultiuserHarness(t, func(int) (llm.Response, error) {
				if !first.Swap(true) {
					return toolTurn(tools.ReportPageName, string(args)), nil
				}
				return textTurn("已生成报告"), nil
			})
			t.Cleanup(h.psrv.Close)
			alice := identity.LocalScope("alice")
			var sid string
			var err error
			if kind == assistantRoleRouter {
				a, e := h.mgr.studio.put("", studioInput{Name: "只读分析", Instructions: "分析样本", Model: "k3", Status: "ready", Tools: &[]string{"read", "ls", "grep"}}, 0)
				if e != nil {
					t.Fatal(e)
				}
				sid, err = h.mgr.ensureAssistantRouter(a, &alice)
			} else {
				_, sid, err = h.mgr.ensureSuperAssistant(&alice, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			s := h.session(sid)
			s.SetPolicy(ModeStandard, 0)
			resp := h.doAs(aliceToken, "POST", "/api/sessions/"+sid+"/messages", `{"prompt":"请将结果生成一页离线 HTML 报告"}`)
			resp.Body.Close()
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("posting prompt: %d", resp.StatusCode)
			}
			deadline := time.Now().Add(8 * time.Second)
			for (!first.Load() || s.Active()) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			snap := s.Hub().Snapshot()
			result, ok := snap.Results["call_report_page"]
			if !ok || result.IsError || !strings.Contains(result.Text, "```html-preview") {
				t.Fatalf("report result: %+v, active=%v, end=%+v", result, s.Active(), snap.Run)
			}
			if !strings.Contains(strings.Join(h.rec.systems(), "\n"), assistantReportDelivery) {
				t.Error("assistant missing delivery instructions")
			}
			raw, _ := json.Marshal(result.Details)
			var page workHTMLPreview
			if err := json.Unmarshal(raw, &page); err != nil || page.Title != "综合汇报" || !strings.HasPrefix(page.Path, "reports/") {
				t.Fatalf("report card metadata: %s", raw)
			}
			// The UI attaches the workspace, including users/<key>/ if present.
			relative, err := filepath.Rel(h.mgr.Cwd(), filepath.Join(s.cwd, page.Path))
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.ToSlash(relative)
			view := createHTMLPreviewTest(t, h, sid, path)
			got, body := htmlPreviewGetTest(t, h, "GET", view.URL)
			if got.StatusCode != http.StatusOK || !strings.HasPrefix(body, document) {
				t.Fatalf("preview: HTTP %d %q", got.StatusCode, body)
			}
			download := "/api/files/content?raw=1&download=1&path=" + url.QueryEscape(path)
			res := h.doAs(aliceToken, "GET", download, "")
			data, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != http.StatusOK || string(data) != document {
				t.Fatalf("download: HTTP %d %.260s", res.StatusCode, data)
			}
			req, _ := json.Marshal(map[string]string{"path": path})
			other := h.doAs(bobToken, "POST", "/api/sessions/"+sid+"/html-previews", string(req))
			other.Body.Close()
			if other.StatusCode != http.StatusNotFound {
				t.Fatalf("someone else's preview: %d", other.StatusCode)
			}
			other = h.doAs(bobToken, "GET", download, "")
			other.Body.Close()
			if other.StatusCode == http.StatusOK {
				t.Fatal("someone else's download")
			}
		})
	}
}

func TestAssistantHTMLWorkerReceipt(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "agents", "a")
	s := &Session{root: root, cwd: cwd}
	for _, file := range []string{"reports/one.html", "two.htm", "failed.html", "../other.html"} {
		writeHTMLPreviewFixture(t, filepath.Join(cwd, file), "<p>report</p>")
	}
	if err := os.Symlink("two.htm", filepath.Join(cwd, "link.html")); err != nil {
		t.Fatal(err)
	}
	answer := strings.Repeat("说明", 1600) + "\n```html-preview\n" + `{"path":"reports/one.html","title":"主报告"}` + "\n```"
	snap := Snapshot{Messages: []Message{
		{Role: "assistant", RunID: "r", Content: []llm.Block{
			{Type: llm.BlockToolUse, ID: "1", Name: "write", Input: json.RawMessage(`{"path":"two.htm"}`)},
			{Type: llm.BlockToolUse, ID: "2", Name: "edit", Input: json.RawMessage(`{"path":"failed.html"}`)},
			{Type: llm.BlockToolUse, ID: "3", Name: "write", Input: json.RawMessage(`{"path":"absent.html"}`)},
		}},
		{Role: "assistant", RunID: "r", Content: []llm.Block{{Type: llm.BlockText, Text: answer}}},
	}, Results: map[string]ToolResult{"1": {}, "2": {IsError: true}}}
	snap.Run.EndReason = "completed"
	r := workerReport(s, snap, "r")
	want := []workHTMLPreview{{Path: "reports/one.html", Title: "主报告"}, {Path: "two.htm"}}
	history := appendWorkReport(nil, *r)
	if !slices.Equal(history[0].HTMLPreviews, want) || !slices.Equal(r.Artifacts, []string{"two.htm"}) || !strings.Contains(workNotificationText(workItem{ID: "w1"}, r, ""), "reports/one.html") {
		t.Fatalf("worker receipt: %+v, files %v", r.HTMLPreviews, r.Artifacts)
	}
	if got := workHTMLPreviews(s, "", []string{"link.html", "../other.html", "missing.html", "/.hidden/a.html", "file.md"}); len(got) > 0 {
		t.Fatalf("unexpected preview of %v", got)
	}
	// A workspace redirected to a sibling cannot receive a new report.
	if err := os.Symlink("a", filepath.Join(root, "agents", "other")); err != nil {
		t.Fatal(err)
	}
	b := &superPageBackend{root: root, workspace: "agents/other"}
	if _, err := b.SavePage(context.Background(), "redirected", []byte("<main>x</main>")); err == nil {
		t.Fatal("redirected assistant workspace allowed")
	}
}

func TestAssistantHTMLBlockedChecklistIsNotDelivery(t *testing.T) {
	todo := func(id, status string) Message {
		return Message{Role: "assistant", RunID: "r", Content: []llm.Block{{Type: llm.BlockToolUse, ID: id, Name: "todo", Input: json.RawMessage(`{"todos":[{"task":"save report","status":"` + status + `"}]}`)}}}
	}
	snap := Snapshot{Messages: []Message{todo("a", "blocked"), todo("b", "completed")}, Results: map[string]ToolResult{"a": {}, "b": {IsError: true}}}
	snap.Run.EndReason = "completed"
	r := workerReport(&Session{}, snap, "r")
	if r.Status != "blocked" || !strings.Contains(workNotificationText(workItem{ID: "w5"}, r, ""), "report_page") {
		t.Fatal("worker with a blocked checklist was announced as done")
	}
	snap.Results["b"] = ToolResult{}
	if workerReport(&Session{}, snap, "r").Status != "done" {
		t.Fatal("a resolved checklist item still blocks delivery")
	}
}

// A write-capable worker need not paste the page or repeat the fence for it
// to reach the assistant. Verify the persisted receipt on the real status API.
func TestAssistantHTMLWorkerHandoff(t *testing.T) {
	sweepEnv(t)
	h := newHarness(t, scriptedTurns(
		toolTurn("write", `{"path":"reports/worker.html","content":"<!doctype html><html><body>工作会话的报告</body></html>"}`),
		textTurn("已写好单页报告。"), textTurn("报告已交付。")), func(c *Config) {
		var err error
		if c.Cwd, err = filepath.EvalSymlinks(c.Cwd); err != nil {
			t.Fatal(err)
		}
		if c.SessionDir, err = filepath.EvalSymlinks(c.SessionDir); err != nil {
			t.Fatal(err)
		}
	})
	a := createStudioAgent(t, h, "交接测试", "", "ready")
	router := ensureRouter(t, h, a.ID)
	h.session(router).SetPolicy(ModeStandard, 0)
	worker := &assistantWorkBackend{m: h.mgr, agentID: a.ID, router: router}
	if _, err := worker.Work(context.Background(), tools.WorkItemRequest{Action: "start", Title: "生成页面", Brief: tools.WorkBrief{Objective: "保存汇总报告"}}); err != nil {
		t.Fatal(err)
	}
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && items[0].LastReport != nil })
	it := items[0]
	if len(it.Reports) != 1 || len(it.Reports[0].HTMLPreviews) != 1 || it.Reports[0].HTMLPreviews[0].Path != "reports/worker.html" {
		snap := h.session(it.WorkerSessionID).Hub().Snapshot()
		for _, m := range snap.Messages {
			for _, b := range m.Content {
				if b.Type == llm.BlockToolUse {
					t.Logf("use %s (%s) %s: %s", b.Name, m.RunID, b.ID, b.Input)
				}
			}
		}
		t.Fatalf("missing report on the assistant card: %+v results %+v", it.LastReport, snap.Results)
	}
	s := h.session(it.WorkerSessionID)
	path, err := filepath.Rel(h.mgr.Cwd(), filepath.Join(s.cwd, it.Reports[0].HTMLPreviews[0].Path))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"path": filepath.ToSlash(path)})
	h.post("/api/sessions/"+s.ID+"/html-previews", string(body), http.StatusCreated)
}
