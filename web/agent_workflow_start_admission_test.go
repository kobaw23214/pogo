package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/mcpclient"
	"github.com/yosukeno/pogo/taskqueue"
)

func TestAgentWorkflowStartModeHTTPAndConversationAdmission(t *testing.T) {
	root := t.TempDir()
	mcpPath := filepath.Join(root, "mcp.json")
	t.Setenv(mcpclient.EnvFile, mcpPath)
	h := newMultiuserHarness(t, nil, func(c *Config) { c.MCPClientStore = mcpPath })
	h.psrv.auth.mu.Lock()
	h.psrv.auth.path = filepath.Join(root, "users.json")
	h.psrv.auth.mu.Unlock()
	a := awTestAgent(t, h, "数据流受理测试")
	backend := h.mgr.agentWorkflowToolBackend(h.session(h.studioConversationAs(aliceToken, a.ID)))
	d := awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "edit", map[string]any{"action": "create", "request_id": "create", "name": "确认事件", "start_mode": "dataflow", "steps": []af.Step{{ID: "review", Kind: "confirm", Prompt: "检查事件"}}}, 200), "workflow")
	publish := func() {
		t.Helper()
		d = awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "enable", map[string]any{"action": "enable", "workflow_id": d.ID, "expected_revision": d.Revision, "expected_hash": d.DefinitionHash}, 200), "workflow")
	}
	editMode := func(mode string) {
		t.Helper()
		d = awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "edit", map[string]any{"action": "patch", "workflow_id": d.ID, "request_id": "set-" + mode, "expected_revision": d.Revision, "operations": []any{map[string]string{"op": "set_metadata", "start_mode": mode}}}, 200), "workflow")
	}
	targetMode := func(want string) {
		t.Helper()
		var target struct {
			Mode    string `json:"start_mode"`
			Version string `json:"version_id"`
		}
		eventProcessRequest(t, h.srv.URL, aliceToken, "GET", eventAccountPath+"/target?agent_id="+a.ID+"&workflow_id="+d.ID, nil, &target)
		if target.Mode != want || target.Version != d.EnabledVersion {
			t.Fatalf("published target %+v, want %s at %s", target, want, d.EnabledVersion)
		}
	}
	request := func(action, id string) map[string]any {
		return map[string]any{"action": action, "workflow_id": d.ID, "request_id": id, "expected_revision": d.Revision, "expected_hash": d.DefinitionHash}
	}
	denied := func(action string) {
		t.Helper()
		q := request(action, action+"-denied")
		awTestCall(t, h, aliceToken, a.ID, "run", q, http.StatusForbidden)
		_, err := backend.AgentWorkflowCall(t.Context(), "run", json.RawMessage(studioBody(q)))
		if !errors.Is(err, taskqueue.ErrAWEventStartRequired) {
			t.Fatalf("conversation %s returned %v", action, err)
		}
	}
	publish()
	denied("start")
	denied("run_saved")
	runs := awTestValue[[]af.Run](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "runs", "workflow_id": d.ID}, 200), "runs")
	if len(runs) != 0 {
		t.Fatalf("denied ordinary starts created %d runs", len(runs))
	}
	targetMode(af.StartDataflow)
	trial := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", request("trial", "try-dataflow"), 200), "run")
	awTestRun(t, h, aliceToken, a.ID, d.ID, trial.ID, af.WaitingConfirmation)
	if !trial.Trial {
		t.Fatal("explicit trial started a production run")
	}
	cancel := request("cancel", "cancel-dataflow")
	cancel["run_id"] = trial.ID
	awTestCall(t, h, aliceToken, a.ID, "run", cancel, 200)
	retry := request("retry", "retry-dataflow")
	retry["run_id"] = trial.ID
	child := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", retry, 200), "run")
	if !child.Trial || child.RetryOf != trial.ID {
		t.Fatalf("retry lost lineage: %+v", child)
	}
	awTestRun(t, h, aliceToken, a.ID, d.ID, child.ID, af.WaitingConfirmation)
	awTestCall(t, h, aliceToken, a.ID, "confirm", map[string]any{"workflow_id": d.ID, "run_id": child.ID, "step_id": "review", "request_id": "confirm-dataflow", "feedback": "继续"}, 200)
	awTestRun(t, h, aliceToken, a.ID, d.ID, child.ID, af.Completed)

	db := taskRunsDB(t, h.mgr)
	owner, err := h.psrv.eventOwnerForGrant("alice")
	if err != nil {
		t.Fatal(err)
	}
	g, err := db.MCPCreateEventGrant(taskqueue.MCPEventGrant{OwnerID: owner.OwnerID, AccountID: owner.AccountID, SourceName: "incidents", SourceFingerprint: "test", IdentityMode: "personal", Label: "alice"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := db.MCPCreateSubscription(taskqueue.MCPEventSubscription{OwnerID: owner.OwnerID, AccountID: owner.AccountID, GrantID: g.ID, AgentID: a.ID, WorkflowID: d.ID, VersionID: d.EnabledVersion, EventName: "issue.created"}, "before-manual")
	if err != nil {
		t.Fatal(err)
	}
	editMode(af.StartManual)
	targetMode(af.StartDataflow)
	denied("start")
	publish()
	targetMode(af.StartManual)
	checkBindingRejected := func(path string, body any) {
		t.Helper()
		resp := h.doAs(aliceToken, "POST", eventAccountPath+path, studioBody(body))
		defer resp.Body.Close()
		var reply struct{ Code string }
		if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil || resp.StatusCode != http.StatusConflict || reply.Code != "mcp_event_version" {
			t.Fatalf("%s: %d %+v %v", path, resp.StatusCode, reply, err)
		}
	}
	checkBindingRejected("/subscriptions", map[string]any{"request_id": "new-manual", "grant_id": g.ID, "agent_id": a.ID, "workflow_id": d.ID, "version_id": d.EnabledVersion, "event_name": sub.EventName})
	for _, action := range []string{"enable", "resume"} {
		checkBindingRejected("/subscriptions/"+sub.ID+"/"+action, map[string]int64{"expected_revision": sub.Revision})
	}
	manual := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", request("start", "manual-start"), 200), "run")
	if manual.Trial || manual.FromSaved {
		t.Fatalf("manual published start changed semantics: %+v", manual)
	}
	editMode(af.StartDataflow)
	targetMode(af.StartManual)
	denied("start")
	denied("run_saved")
}
