package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/taskqueue"
	"github.com/yosukeno/pogo/tools"
)

// awPurgeClient runs an Agent step that writes notes.md and says so, with
// usage on every call so the server's usage ledger has lines to keep.
type awPurgeClient struct {
	mu    sync.Mutex
	calls int
}

func (c *awPurgeClient) Model() string { return "k3" }
func (c *awPurgeClient) Stream(_ context.Context, _ string, history []llm.Message, _ []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	var r llm.Response
	last := history[len(history)-1]
	if slices.ContainsFunc(last.Content, func(b llm.Block) bool { return b.Type == llm.BlockToolResult }) {
		r = textTurn("要点已写入 notes.md。")
	} else {
		r = toolTurn("write", `{"path":"notes.md","content":"PURGE-FIXTURE：测试资料要点。"}`)
		r.Message.Content[0].ID = fmt.Sprintf("purge_call_%d", c.calls)
	}
	r.Usage = llm.Usage{Input: 1200, Output: 80}
	return r, nil
}

// awPurgeTree is every file under dir with its bytes: what the usage
// ledger holds, compared before and after.
func awPurgeTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		out[path] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// awLedgerMentions lists the rows of runs.db that contain any of ids.
func awLedgerMentions(t *testing.T, h *muHarness, ids ...string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(h.mgr.cfg.SessionDir, "task-runs", "runs.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tables := []string{}
	rows, err := db.Query(`SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	found := []string{}
	for _, table := range tables {
		r, err := db.Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			t.Fatal(err)
		}
		columns, _ := r.Columns()
		for r.Next() {
			values := make([]any, len(columns))
			targets := make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			if err = r.Scan(targets...); err != nil {
				t.Fatal(err)
			}
			line := fmt.Sprint(values...)
			for _, value := range values {
				if b, ok := value.([]byte); ok {
					line += string(b)
				}
			}
			if slices.ContainsFunc(ids, func(id string) bool { return id != "" && strings.Contains(line, id) }) {
				found = append(found, table)
			}
		}
		r.Close()
	}
	return found
}

func awPurgeAgentFlow(t *testing.T, h *muHarness, aid, request, name string) af.Definition {
	t.Helper()
	return awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, aid, "edit", map[string]any{
		"action": "create", "request_id": request, "name": name,
		"steps": []af.Step{{ID: "collect", Kind: "agent", Task: "把测试资料的要点写进 notes.md。", OutputFile: "notes.md"}},
	}, 200), "workflow")
}

func awPurgeCompletedTrial(t *testing.T, h *muHarness, aid, source string, d af.Definition) af.Run {
	t.Helper()
	trial := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, aid, "run", map[string]any{
		"action": "trial", "workflow_id": d.ID, "request_id": "trial-" + d.ID, "source_session_id": source,
		"expected_revision": d.Revision, "expected_hash": d.DefinitionHash,
	}, 200), "run")
	done := awTestRun(t, h, aliceToken, aid, d.ID, trial.ID, af.Completed)
	if done.ExecutionSessionID == "" || done.Steps[0].Artifact != "notes.md" {
		t.Fatalf("fixture run has no conversation or artifact: %+v", done)
	}
	return done
}

func awExists(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestAgentWorkflowPurgeAPIRemovesHistoryConversationsAndFiles(t *testing.T) {
	model := &awPurgeClient{}
	h := newMultiuserHarness(t, nil, func(c *Config) { c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model } })
	a := awTestAgent(t, h, "彻底删除测试助手", "write")
	other := awTestAgent(t, h, "另一个助手", "write")
	source := h.studioConversationAs(aliceToken, a.ID)
	d := awPurgeAgentFlow(t, h, a.ID, "purge-create", "要彻底删除的流程")
	kept := awPurgeAgentFlow(t, h, a.ID, "kept-create", "保留的流程")
	run := awPurgeCompletedTrial(t, h, a.ID, source, d)
	keptRun := awPurgeCompletedTrial(t, h, a.ID, source, kept)

	root := h.mgr.UserRoot(identity.LocalScope("alice"))
	folder := func(r af.Run) string { return filepath.Join(root, "agents", a.ID, awRunDirectory, r.ID) }
	artifacts := func(r af.Run) string { return filepath.Join(h.mgr.cfg.SessionDir, "agent-workflow-artifacts", r.ID) }
	for _, r := range []af.Run{run, keptRun} {
		for _, path := range []string{filepath.Join(folder(r), "notes.md"), artifacts(r), h.mgr.transcriptPath(r.ExecutionSessionID)} {
			if !awExists(path) {
				t.Fatalf("fixture is missing %s", path)
			}
		}
	}
	// A Run record that names a conversation its steps did not run in (here
	// the person's own chat) must not take that conversation with it.
	ledgerDB, err := sql.Open("sqlite", filepath.Join(h.mgr.cfg.SessionDir, "task-runs", "runs.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ledgerDB.Exec(`UPDATE agent_workflow_runs SET record=json_set(CAST(record AS TEXT),'$.steps[0].session_id',?) WHERE id=?`, source, run.ID); err != nil {
		t.Fatal(err)
	}
	ledgerDB.Close()
	// The usage ledger: the per-call lines the trials wrote (调用明细), and a
	// closed month (月账) as the server keeps one once a day has ended.
	usage := filepath.Join(h.mgr.cfg.SessionDir, ".usage")
	month := `{"2026-11-30":[{"account":"alice","agent":"` + a.ID + `","line":"kimi","model":"k3","calls":2,"input":2400,"output":160}]}`
	if err := os.WriteFile(filepath.Join(usage, "days-2026-11.json"), []byte(month), 0o600); err != nil {
		t.Fatal(err)
	}
	ledger := awPurgeTree(t, usage)
	calls, _ := filepath.Glob(filepath.Join(usage, "calls-*.ndjson"))
	if len(calls) == 0 || len(ledger) < 2 {
		t.Fatalf("the usage ledger has nothing to keep: %v", slices.Sorted(maps.Keys(ledger)))
	}

	purge := map[string]any{"action": "purge", "workflow_id": d.ID, "expected_revision": d.Revision, "request_id": "purge-1"}
	// Only the account that sees the workflow, through the Agent it belongs to.
	awTestCall(t, h, bobToken, a.ID, "edit", purge, http.StatusNotFound)
	awTestCall(t, h, aliceToken, other.ID, "edit", purge, http.StatusNotFound)
	// Not from a conversation: a model cannot delete the person's history.
	backend := h.mgr.agentWorkflowToolBackend(h.session(source))
	if _, err := backend.AgentWorkflowCall(context.Background(), "edit", json.RawMessage(studioBody(purge))); err == nil || !strings.Contains(err.Error(), "工作流面板") {
		t.Fatalf("a conversation purged a workflow: %v", err)
	}
	stale := maps.Clone(purge)
	stale["expected_revision"] = d.Revision + 1
	awTestCall(t, h, aliceToken, a.ID, "edit", stale, http.StatusConflict)
	unknown := maps.Clone(purge)
	unknown["include_history"] = true
	awTestCall(t, h, aliceToken, a.ID, "edit", unknown, http.StatusBadRequest)
	if got := awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "get", "workflow_id": d.ID}, 200), "workflow"); got.Deleted || got.Revision != d.Revision {
		t.Fatalf("a refused purge changed the workflow: %+v", got)
	}

	if purged := awTestValue[[]string](t, awTestCall(t, h, aliceToken, a.ID, "edit", purge, 200), "purged"); !slices.Equal(purged, []string{d.ID}) {
		t.Fatalf("purged %v", purged)
	}
	awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "get", "workflow_id": d.ID}, http.StatusNotFound)
	if runs := awTestValue[[]af.Run](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "runs", "workflow_id": d.ID}, 200), "runs"); len(runs) != 0 {
		t.Fatalf("runs still listed: %+v", runs)
	}
	history := awTestValue[[]af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "list", "include_deleted": true}, 200), "workflows")
	if len(history) != 1 || history[0].ID != kept.ID {
		t.Fatalf("listed after purge: %+v", history)
	}
	for _, path := range []string{folder(run), artifacts(run), h.mgr.transcriptPath(run.ExecutionSessionID)} {
		if awExists(path) {
			t.Errorf("purge left %s", path)
		}
	}
	if _, err := h.mgr.Get(run.ExecutionSessionID); err == nil {
		t.Error("the Run's conversation still opens")
	}
	if found := awLedgerMentions(t, h, d.ID, run.ID, run.ExecutionSessionID); len(found) != 0 {
		t.Errorf("runs.db still mentions the workflow in %v", found)
	}
	// What is not the workflow's stays: the other workflow and its Run, the
	// conversation the trial was started from, and the usage ledger.
	for _, path := range []string{filepath.Join(folder(keptRun), "notes.md"), artifacts(keptRun), h.mgr.transcriptPath(keptRun.ExecutionSessionID)} {
		if !awExists(path) {
			t.Errorf("purge removed %s", path)
		}
	}
	awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "run", "workflow_id": kept.ID, "run_id": keptRun.ID}, 200), "run")
	if _, err := h.mgr.Get(source); err != nil {
		t.Errorf("the source conversation went: %v", err)
	}
	if after := awPurgeTree(t, usage); !maps.Equal(ledger, after) {
		t.Errorf("the usage ledger changed:\nbefore %v\nafter  %v", slices.Sorted(maps.Keys(ledger)), slices.Sorted(maps.Keys(after)))
	}
	// Asking again finds nothing to delete.
	awTestCall(t, h, aliceToken, a.ID, "edit", purge, http.StatusNotFound)
}

func awPurgeConfirmFlow(t *testing.T, h *muHarness, aid, request string) af.Definition {
	t.Helper()
	return awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, aid, "edit", map[string]any{
		"action": "create", "request_id": request, "name": "确认流程 " + request,
		"steps": []af.Step{{ID: "review", Kind: "confirm", Prompt: "请本人核对"}},
	}, 200), "workflow")
}

func TestAgentWorkflowPurgeRemovedClearsOnlyTheListedRemovedWorkflows(t *testing.T) {
	h := newMultiuserHarness(t, func(int) (llm.Response, error) { return textTurn("unused"), nil })
	a := awTestAgent(t, h, "清空测试助手")
	deleted := awPurgeConfirmFlow(t, h, a.ID, "removed-deleted")
	trial := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "trial", "workflow_id": deleted.ID, "request_id": "removed-trial", "expected_revision": deleted.Revision, "expected_hash": deleted.DefinitionHash}, 200), "run")
	awTestRun(t, h, aliceToken, a.ID, deleted.ID, trial.ID, af.WaitingConfirmation)
	awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "cancel", "workflow_id": deleted.ID, "run_id": trial.ID, "request_id": "removed-stop"}, 200)
	deleted = awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "edit", map[string]any{"action": "delete", "workflow_id": deleted.ID, "expected_revision": deleted.Revision, "request_id": "removed-delete"}, 200), "workflow")
	archived := awPurgeConfirmFlow(t, h, a.ID, "removed-archived")
	archived = awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "edit", map[string]any{"action": "archive", "workflow_id": archived.ID, "expected_revision": archived.Revision, "request_id": "removed-archive"}, 200), "workflow")
	live := awPurgeConfirmFlow(t, h, a.ID, "still-live")
	folder := filepath.Join(h.mgr.UserRoot(identity.LocalScope("alice")), "agents", a.ID, awRunDirectory, trial.ID)
	if !awExists(folder) {
		t.Fatalf("fixture Run has no folder %s", folder)
	}
	target := func(d af.Definition) map[string]any {
		return map[string]any{"workflow_id": d.ID, "expected_revision": d.Revision}
	}
	type failure struct {
		WorkflowID string `json:"workflow_id"`
		Status     int    `json:"status"`
		Error      string `json:"error"`
	}
	clear := func(token string, want int, targets ...map[string]any) ([]string, []failure) {
		t.Helper()
		out := awTestCall(t, h, token, a.ID, "edit", map[string]any{"action": "purge_removed", "workflows": targets, "request_id": "clear"}, want)
		if want != 200 {
			return nil, nil
		}
		return awTestValue[[]string](t, out, "purged"), awTestValue[[]failure](t, out, "failed")
	}
	removed := func() []string {
		list := awTestValue[[]af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "list", "include_deleted": true}, 200), "workflows")
		ids := []string{}
		for _, d := range list {
			ids = append(ids, d.ID)
		}
		slices.Sort(ids)
		return ids
	}
	all := removed()

	// Bob names alice's workflows: none is his to delete.
	purged, failed := clear(bobToken, 200, target(deleted), target(archived))
	if len(purged) != 0 || len(failed) != 2 || failed[0].Status != http.StatusNotFound || failed[1].Status != http.StatusNotFound {
		t.Fatalf("bob cleared %v, failed %+v", purged, failed)
	}
	if !slices.Equal(removed(), all) {
		t.Fatal("bob's request removed alice's workflows")
	}
	// Malformed lists are refused whole.
	clear(aliceToken, http.StatusBadRequest)
	clear(aliceToken, http.StatusBadRequest, target(deleted), target(deleted))
	many := []map[string]any{}
	for i := range awPurgeBatch + 1 {
		many = append(many, map[string]any{"workflow_id": fmt.Sprintf("aw_missing_%d", i), "expected_revision": 1})
	}
	clear(aliceToken, http.StatusBadRequest, many...)
	// Not from a conversation either.
	conversation := h.studioConversationAs(aliceToken, a.ID)
	if _, err := h.mgr.agentWorkflowToolBackend(h.session(conversation)).AgentWorkflowCall(context.Background(), "edit",
		json.RawMessage(studioBody(map[string]any{"action": "purge_removed", "workflows": []map[string]any{target(deleted)}, "request_id": "tool-clear"}))); err == nil {
		t.Fatal("a conversation cleared the removed list")
	}

	// The removed ones go; a live workflow that slipped into the list stays,
	// and the ones after it still go.
	purged, failed = clear(aliceToken, 200, target(deleted), target(live), target(archived))
	if !slices.Equal(purged, []string{deleted.ID, archived.ID}) || len(failed) != 1 || failed[0].WorkflowID != live.ID || failed[0].Status != http.StatusConflict {
		t.Fatalf("cleared %v, failed %+v", purged, failed)
	}
	if left := removed(); !slices.Equal(left, []string{live.ID}) {
		t.Fatalf("left %v", left)
	}
	if awExists(folder) {
		t.Error("the deleted workflow's Run folder is still there")
	}
	if found := awLedgerMentions(t, h, deleted.ID, archived.ID, trial.ID); len(found) != 0 {
		t.Errorf("runs.db still mentions the cleared workflows in %v", found)
	}
}

func TestAgentWorkflowPurgeWaitsForUnfinishedRunsAndTheEditGrant(t *testing.T) {
	h := newMultiuserHarness(t, func(int) (llm.Response, error) { return textTurn("unused"), nil })
	a := awTestAgent(t, h, "运行中删除测试")
	d := awPurgeConfirmFlow(t, h, a.ID, "busy")
	later := awPurgeConfirmFlow(t, h, a.ID, "after-revoke")
	trial := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "trial", "workflow_id": d.ID, "request_id": "busy-trial", "expected_revision": d.Revision, "expected_hash": d.DefinitionHash}, 200), "run")
	awTestRun(t, h, aliceToken, a.ID, d.ID, trial.ID, af.WaitingConfirmation)
	purge := map[string]any{"action": "purge", "workflow_id": d.ID, "expected_revision": d.Revision, "request_id": "busy-purge"}
	out := awTestCall(t, h, aliceToken, a.ID, "edit", purge, http.StatusConflict)
	if !strings.Contains(string(out["error"]), "请先结束运行后再删除") {
		t.Fatalf("busy purge says %s", out["error"])
	}
	if waiting := awTestRun(t, h, aliceToken, a.ID, d.ID, trial.ID, af.WaitingConfirmation); waiting.CancelRequested {
		t.Fatal("a refused purge stopped the Run")
	}
	if got := awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "get", "workflow_id": d.ID}, 200), "workflow"); got.Deleted {
		t.Fatal("a refused purge deleted the workflow")
	}
	awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "cancel", "workflow_id": d.ID, "run_id": trial.ID, "request_id": "busy-stop"}, 200)
	awTestCall(t, h, aliceToken, a.ID, "edit", purge, 200)

	// Without the edit grant, as with deleting, nothing can be purged.
	purge = map[string]any{"action": "purge", "workflow_id": later.ID, "expected_revision": later.Revision, "request_id": "revoked-purge"}
	body := studioAgentBody(a.Name, a.Instructions, "ready")
	body["revision"], body["tools"], body["skills"], body["mcp_servers"] = a.Revision, []string{tools.AgentWorkflowReadName}, []string{}, []string{}
	response := h.doAs(h.token, http.MethodPatch, "/api/manage/agents/"+a.ID, studioBody(body))
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("revoke edit %d", response.StatusCode)
	}
	awTestCall(t, h, aliceToken, a.ID, "edit", purge, http.StatusForbidden)
}

func TestAgentWorkflowPurgeRemovesOnlyARunsOwnFolder(t *testing.T) {
	h := newMultiuserHarness(t, nil)
	owner := identity.LocalScope("alice")
	root := h.mgr.UserRoot(owner)
	aid := "agent-folder-check"
	write := func(rel string) string {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	current := write("agents/" + aid + "/.pogo-workflows/afr_current/notes.md")
	legacy := write("agents/" + aid + "/workflow-runs/afr_legacy/workspace/notes.md")
	legacyInputs := write("agents/" + aid + "/workflow-runs/afr_legacy/inputs/01-source.md")
	elsewhere := write("agents/" + aid + "/reports/afr_elsewhere/notes.md")
	sibling := write("agents/" + aid + "/.pogo-workflows/afr_sibling/notes.md")
	for _, run := range []struct{ id, workspace string }{
		{"afr_current", filepath.Join(root, "agents", aid, ".pogo-workflows", "afr_current")},
		{"afr_legacy", filepath.Join(root, "agents", aid, "workflow-runs", "afr_legacy", "workspace")},
		// Folders a record names that this server does not make for a Run.
		{"afr_elsewhere", filepath.Join(root, "agents", aid, "reports", "afr_elsewhere")},
		{"afr_other_name", filepath.Join(root, "agents", aid, ".pogo-workflows", "afr_sibling")},
		{"afr_outside", t.TempDir()},
	} {
		if err := h.mgr.awRemoveRunFolder(&owner, aid, taskqueue.AWPurgeRun{ID: run.id, Workspace: run.workspace}); err != nil {
			t.Fatalf("%s: %v", run.id, err)
		}
	}
	for _, gone := range []string{current, legacy, legacyInputs} {
		if awExists(gone) || awExists(filepath.Dir(gone)) {
			t.Errorf("left %s", gone)
		}
	}
	if awExists(filepath.Join(root, "agents", aid, "workflow-runs", "afr_legacy")) {
		t.Error("left the older Run's folder around its workspace")
	}
	for _, kept := range []string{elsewhere, sibling} {
		if !awExists(kept) {
			t.Errorf("removed %s", kept)
		}
	}
}
