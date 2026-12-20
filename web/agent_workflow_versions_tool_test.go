package web

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
)

// A conversation with the Agent reaches what the workflow page has for saved
// versions and templates: it lists versions, reads an old one and restores it
// as the draft, exports the workflow as a template and imports a template
// file from its workspace as a new workflow. A path outside the workspace, or
// one given where there is no conversation, is refused.
func TestAgentWorkflowVersionsAndTemplatesFromAConversation(t *testing.T) {
	h := newMultiuserHarness(t, nil)
	a := awTestAgent(t, h, "版本助手")
	sid := h.studioConversationAs(aliceToken, a.ID)
	backend := h.mgr.agentWorkflowToolBackend(h.session(sid))
	call := func(group string, body map[string]any) (map[string]json.RawMessage, error) {
		t.Helper()
		raw, err := backend.AgentWorkflowCall(context.Background(), group, json.RawMessage(studioBody(body)))
		if err != nil {
			return nil, err
		}
		var value map[string]json.RawMessage
		if err = json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err, string(raw))
		}
		return value, nil
	}
	must := func(group string, body map[string]any) map[string]json.RawMessage {
		t.Helper()
		value, err := call(group, body)
		if err != nil {
			t.Fatalf("%s %v: %v", group, body, err)
		}
		return value
	}

	first := awTestValue[af.Definition](t, must("edit", map[string]any{"action": "create", "request_id": "daily-create", "name": "日报",
		"inputs": []af.Input{{Key: "topic", Required: true}}, "steps": []af.Step{{ID: "review", Kind: "confirm", Prompt: "核对 {{ inputs.topic }}"}}}), "workflow")
	second := awTestValue[af.Definition](t, must("edit", map[string]any{"action": "patch", "request_id": "daily-rename", "workflow_id": first.ID, "expected_revision": first.Revision,
		"operations": []any{map[string]any{"op": "set_metadata", "name": "日报（第二版）"}}}), "workflow")

	versions := awTestValue[[]af.VersionSummary](t, must("read", map[string]any{"action": "versions", "workflow_id": first.ID}), "versions")
	var old af.VersionSummary
	for _, v := range versions {
		if v.Revision == first.Revision {
			old = v
		}
	}
	if len(versions) < 2 || old.VersionID != first.DefinitionHash || !versions[0].IsCurrentDraft || versions[0].Revision != second.Revision {
		t.Fatalf("versions: %+v", versions)
	}
	read := must("read", map[string]any{"action": "version", "workflow_id": first.ID, "version_id": old.VersionID, "target_revision": old.Revision})
	if got := awTestValue[af.Definition](t, read, "workflow"); got.Name != "日报" {
		t.Fatalf("the old version reads %q", got.Name)
	}
	restored := awTestValue[af.Definition](t, must("edit", map[string]any{"action": "restore", "request_id": "daily-restore", "workflow_id": first.ID, "expected_revision": second.Revision,
		"version_id": old.VersionID, "target_revision": old.Revision}), "workflow")
	if restored.Name != "日报" || restored.Revision != second.Revision+1 || restored.EnabledVersion != "" {
		t.Fatalf("restore: %+v", restored)
	}
	// A stale draft revision is refused, not overwritten.
	if _, err := call("edit", map[string]any{"action": "restore", "request_id": "daily-restore-stale", "workflow_id": first.ID, "expected_revision": second.Revision,
		"version_id": old.VersionID, "target_revision": old.Revision}); err == nil {
		t.Fatal("a restore over a stale revision went through")
	}

	exported := must("read", map[string]any{"action": "export_template", "workflow_id": first.ID})
	var text string
	if err := json.Unmarshal(exported["template_json"], &text); err != nil || !strings.Contains(text, "pogo.workflow-template") {
		t.Fatalf("export_template: %s (%v)", exported["template_json"], err)
	}
	folder := filepath.Join(h.session(sid).cwd, "exports")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "daily.workflow.json"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	importing := map[string]any{"action": "import_template", "request_id": "daily-import", "path": "exports/daily.workflow.json"}
	imported := must("edit", importing)
	copyOf := awTestValue[af.Definition](t, imported, "workflow")
	if copyOf.ID == first.ID || copyOf.Name != "日报" || len(copyOf.Steps) != 1 || string(imported["reused"]) != "false" {
		t.Fatalf("import_template: %+v %s", copyOf, imported["reused"])
	}
	again := must("edit", importing)
	if awTestValue[af.Definition](t, again, "workflow").ID != copyOf.ID || string(again["reused"]) != "true" {
		t.Fatalf("a repeated import made another workflow: %s", again["workflow"])
	}
	for _, path := range []string{"../../../etc/passwd", "/etc/passwd", "exports/missing.json"} {
		if _, err := call("edit", map[string]any{"action": "import_template", "request_id": "bad-" + strings.Trim(strings.ReplaceAll(path, "/", "-"), "-."), "path": path}); err == nil {
			t.Errorf("import_template read %s", path)
		}
	}
	// Over HTTP there is no conversation whose workspace a path would be in.
	awTestCall(t, h, aliceToken, a.ID, "edit", map[string]any{"action": "import_template", "request_id": "http-import", "path": "exports/daily.workflow.json"}, 400)
	awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "list", "path": "exports/daily.workflow.json"}, 400)
}
