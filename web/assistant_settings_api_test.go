package web

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/prefs"
	"github.com/yosukeno/pogo/tools"
)

func TestAssistantSettingsEndpoint(t *testing.T) {
	sweepEnv(t)
	const path = "/api/assistant-settings"
	if err := prefs.Save(prefs.Path(), prefs.Prefs{SpillRetentionDays: 8, WorkflowTimeLimitMinutes: 90}); err != nil {
		t.Fatal(err)
	}
	front := prefsTestServer(t)
	check := func(code int, got map[string]any, want int) {
		t.Helper()
		if code != http.StatusOK || got["max_running"] != float64(want) ||
			got["default_max_running"] != 10.0 || got["max_allowed"] != 100.0 {
			t.Fatalf("settings: %d %v, want %d", code, got, want)
		}
	}
	code, got := prefsRequest(t, front, "GET", path, "")
	check(code, got, 10)
	for _, n := range []int{1, 100, 7} {
		code, got = prefsRequest(t, front, "PUT", path, fmt.Sprintf(`{"max_running":%d}`, n))
		check(code, got, n)
	}
	for _, bad := range []string{`{}`, `{"max_running":null}`, `{"max_running":0}`, `{"max_running":-1}`, `{"max_running":101}`, `{"max_running":1.2}`} {
		if code, _ := prefsRequest(t, front, "PUT", path, bad); code != http.StatusBadRequest {
			t.Fatalf("invalid input %s: %d", bad, code)
		}
	}
	if p, err := prefs.Load(prefs.Path()); err != nil || p.AssistantMaxRunning != 7 || p.WorkflowTimeLimitMinutes != 90 || p.SpillRetentionDays != 8 {
		t.Fatalf("saved prefs %+v, %v", p, err)
	}
	// A storage edit on an older or stale page must not reset the limit.
	for _, body := range []string{`{"spill_retention_days":5}`, `{"spill_retention_days":9,"assistant_max_running":3}`} {
		if code, _ := prefsRequest(t, front, "PUT", "/api/prefs", body); code != http.StatusOK {
			t.Fatalf("storage edit: %d", code)
		}
	}
	code, got = prefsRequest(t, prefsTestServer(t), "GET", path, "")
	check(code, got, 7)
	if err := os.WriteFile(prefs.Path(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _ := prefsRequest(t, front, "PUT", path, `{"max_running":9}`); code != http.StatusConflict {
		t.Fatalf("save over a broken file: %d", code)
	}
	if data, _ := os.ReadFile(prefs.Path()); string(data) != "{broken" {
		t.Fatalf("broken file was rewritten: %q", data)
	}
	code, got = prefsRequest(t, front, "GET", path, "")
	check(code, got, 7)
}

func TestAssistantSettingsLiveQueue(t *testing.T) {
	sweepEnv(t)
	withAssistantQueue(t, assistantLongTool, time.Hour)
	h, log := newAssistantHarness(t)
	release := log.holdReplyTo("hold-worker")
	defer release()
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	b := &assistantWorkBackend{m: h.mgr, agentID: a.ID, router: ensureRouter(t, h, a.ID)}
	start := func(i int, queued bool) {
		t.Helper()
		out, err := b.Work(context.Background(), tools.WorkItemRequest{Action: "start", Title: fmt.Sprintf("task-%d", i), Brief: tools.WorkBrief{Objective: fmt.Sprintf("hold-worker-%d", i)}})
		if err != nil || strings.Contains(out, "Queued") != queued {
			t.Fatalf("start %d (want queued=%v): %q, %v", i, queued, out, err)
		}
	}
	for i := 1; i <= 11; i++ {
		start(i, i > 10)
	}
	change := func(n int) {
		t.Helper()
		if code, got := prefsRequest(t, h.srv, "PUT", "/api/assistant-settings", fmt.Sprintf(`{"max_running":%d}`, n)); code != http.StatusOK {
			t.Fatalf("limit change: %d %v", code, got)
		}
	}
	change(11)
	waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		for _, it := range items {
			if it.State != "running" {
				return false
			}
		}
		return len(items) == 11
	})
	change(1)
	start(12, true)
	active := 0
	for _, it := range assistantItems(t, h, a.ID) {
		if it.State == "running" {
			active++
		}
	}
	if active != 11 {
		t.Fatalf("lowering the cap interrupted workers: %d still active", active)
	}
	release()
	waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		for _, it := range items {
			if it.LastReport == nil {
				return false
			}
		}
		return len(items) == 12
	})
}

func TestSuperAssistantUsesAssistantSettings(t *testing.T) {
	sweepEnv(t)
	h, log := newAssistantHarness(t)
	defer log.holdReplyTo("hold-super")()
	a := createStudioAgent(t, h, "Writer", "", "ready")
	b := &superWorkBackend{m: h.mgr, router: ensureSuper(t, h).SessionID}
	req := tools.WorkItemRequest{Action: "start", Agent: a.ID, Title: "first", Brief: tools.WorkBrief{Objective: "hold-super"}}
	h.mgr.setAssistantMaxRunning(1)
	if _, err := b.start(req); err != nil {
		t.Fatal(err)
	}
	req.Title = "second"
	if _, err := b.start(req); err == nil || !strings.Contains(err.Error(), "1 work items are running") {
		t.Fatalf("expected personal assistant at capacity: %v", err)
	}
	h.mgr.setAssistantMaxRunning(2)
	if _, err := b.start(req); err != nil {
		t.Fatal(err)
	}
}
