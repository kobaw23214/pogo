package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/schedule"
)

// The scheduled report was taken out on 2026-12-04 (docs/work-report.md):
// the account's assistant takes no scheduled task. A new one is refused; the
// ones made before for its report or brief stay in jobs.json as they are,
// and nothing runs them, lists them or reaches them — the timer passes over
// them without writing, and a run already queued does not start.
func TestTheAssistantTakesNoScheduledTask(t *testing.T) {
	h := newContinueHarness(t, func(int) (llm.Response, error) { return textTurn("不该有这一轮"), nil })
	ensured := h.request(aliceToken, "POST", "/api/me/assistant", nil, 200)
	agentID, sid := ensured["agent_id"].(string), ensured["session_id"].(string)

	body := scheduleSafetyBody(agentID, sid, "weekly-report")
	body["continue_session"], body["prompt"] = true, "生成本周的工作报表"
	h.refused(aliceToken, "POST", "/api/schedule/jobs", body, http.StatusBadRequest, "我的助理不接定时任务")

	// A task the page's dialog made before, as it was saved then.
	alice := identity.LocalScope("alice")
	store := schedule.NewStore(h.dir)
	old := schedule.Job{ID: "weekly-report", Title: "工作报表 · 每周五 17:00", AgentID: agentID, ContinueSessionID: sid, Owner: &alice,
		Prompt: "生成本周的工作报表（定时报表：用 activity_report 的 period=this_week）", Kind: schedule.KindCron, Cron: "0 17 * * 5",
		Timezone: "Asia/Shanghai", Enabled: true, CreatedAt: time.Now().Add(-30 * 24 * time.Hour)}
	if err := store.Add(old); err != nil {
		t.Fatal(err)
	}
	jobsFile := filepath.Join(h.dir, "jobs.json")
	before, err := os.ReadFile(jobsFile)
	if err != nil {
		t.Fatal(err)
	}

	// The timer: long overdue, and passed over without a word on disk.
	h.mgr.mu.Lock()
	h.mgr.scheduleOwnerValid = func(*identity.Scope) bool { return true }
	h.mgr.mu.Unlock()
	if next := h.mgr.fireDuePass(time.Now(), true); next != nil {
		t.Errorf("the timer means to wake for the assistant's task at %v", next)
	}
	if after, _ := os.ReadFile(jobsFile); !bytes.Equal(before, after) {
		t.Errorf("the timer rewrote jobs.json:\n%s", after)
	}
	if runs, _ := store.Runs(old.ID, 10); len(runs) != 0 {
		t.Errorf("the timer recorded runs: %+v", runs)
	}

	// Not listed, not reachable.
	for _, path := range []string{"/api/schedule/jobs", "/api/schedule/jobs?agent_id=" + agentID, "/api/tasks", "/api/tasks?agent_id=" + agentID} {
		if raw := h.raw(aliceToken, "GET", path); strings.Contains(raw, old.ID) || strings.Contains(raw, old.Title) {
			t.Errorf("%s lists the assistant's task: %s", path, raw)
		}
	}
	h.request(aliceToken, "GET", "/api/schedule/jobs/"+old.ID, nil, http.StatusNotFound)
	h.request(aliceToken, "POST", "/api/schedule/jobs/"+old.ID+"/run-now", nil, http.StatusNotFound)
	h.request(aliceToken, "POST", "/api/schedule/jobs/"+old.ID+"/enable", nil, http.StatusNotFound)

	// A run queued before the release does not start.
	out := h.mgr.runAgentSchedule(context.Background(), old, schedule.LogPaths{}, nil)
	if !strings.Contains(out.Err, "我的助理不接定时任务") || out.SessionID != "" || h.calls.Load() != 0 {
		t.Errorf("a queued run of the assistant's task: %+v, %d model calls", out, h.calls.Load())
	}
}

// raw is a response body, whatever its status.
func (h *continueHarness) raw(token, method, path string) string {
	h.t.Helper()
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(w, r)
	return w.Body.String()
}

// refused asks and expects a refusal that says why.
func (h *continueHarness) refused(token, method, path string, body any, want int, says string) {
	h.t.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(w, r)
	if w.Code != want || !strings.Contains(w.Body.String(), says) {
		h.t.Fatalf("%s %s: %d %s, want %d saying %q", method, path, w.Code, w.Body.String(), want, says)
	}
}
