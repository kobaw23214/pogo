package web

import (
	"encoding/json"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
)

func TestAgentWorkflowDetailKeepsEnabledStartModeWhenDraftChanges(t *testing.T) {
	h := newMultiuserHarness(t, nil)
	a := awTestAgent(t, h, "监听状态")
	var d af.Definition
	check := func(response map[string]json.RawMessage, draft, enabled string) {
		t.Helper()
		var view struct {
			af.Definition
			EnabledStartMode string `json:"enabled_start_mode"`
		}
		if err := json.Unmarshal(response["workflow"], &view); err != nil {
			t.Fatal(err)
		}
		if view.StartMode != draft || view.EnabledStartMode != enabled {
			t.Fatalf("draft=%q enabled=%q, want %q and %q", view.StartMode, view.EnabledStartMode, draft, enabled)
		}
		d = view.Definition
	}
	call := func(group string, payload map[string]any) map[string]json.RawMessage {
		t.Helper()
		return awTestCall(t, h, aliceToken, a.ID, group, payload, 200)
	}
	enable := func(action string) map[string]json.RawMessage {
		return call("enable", map[string]any{"action": action, "workflow_id": d.ID, "expected_revision": d.Revision, "expected_hash": d.DefinitionHash})
	}
	check(call("edit", map[string]any{"action": "create", "name": "事件", "start_mode": af.StartDataflow, "request_id": "create",
		"steps": []af.Step{{ID: "review", Kind: "confirm", Prompt: "review"}}}), af.StartDataflow, "")
	check(enable("enable"), af.StartDataflow, af.StartDataflow)
	check(call("edit", map[string]any{"action": "patch", "workflow_id": d.ID, "request_id": "draft-manual", "expected_revision": d.Revision,
		"operations": []any{map[string]string{"op": "set_metadata", "start_mode": af.StartManual}}}), af.StartManual, af.StartDataflow)
	check(call("read", map[string]any{"action": "get", "workflow_id": d.ID}), af.StartManual, af.StartDataflow)
	check(enable("enable"), af.StartManual, af.StartManual)
	check(enable("disable"), af.StartManual, "")
}
