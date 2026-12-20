package web

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/llm"
)

func TestAgentWorkflowTemplateRoundTripBetweenInstances(t *testing.T) {
	rejectModel := func(int) (llm.Response, error) {
		t.Error("import or export executed a model")
		return textTurn("unused"), nil
	}
	source, destination := newMultiuserHarness(t, rejectModel), newMultiuserHarness(t, rejectModel)
	from := awTestAgent(t, source, "Source Agent")
	to := awTestAgent(t, destination, "Destination Agent")
	draft := awGraphExampleDefinition()
	draft.Inputs[0].Type = "select"
	draft.Inputs[0].Options = []af.InputOption{{Value: "full", Label: "Full"}, {Value: "brief", Label: "Brief"}}
	draft.Inputs[0].Default = "full"
	draft.Steps[2].Skills = []string{"authored-skill-reference"}
	draft.Steps[2].Shortcuts = []string{"shortcut:source-shortcut-reference"}
	draft.Steps = append(draft.Steps, af.Step{ID: "bootstrap", Kind: "code", Code: &af.CodeSpec{
		Language: "javascript", Source: "export default () => ({ ready: true });",
		Inputs:  map[string]af.CodeBinding{"exact": {Type: "integer", Value: json.RawMessage("9007199254740993")}},
		Outputs: map[string]af.ValueSchema{"ready": {Type: "boolean"}},
	}, Policy: &af.CodePolicy{MaxRetries: 1}})
	draft.Graph.Edges[0].Source = "bootstrap"
	draft.Graph.Edges = append(draft.Graph.Edges, af.Edge{Source: af.GraphInput, Target: "bootstrap"})
	created := awTestValue[af.Definition](t, awTestCall(t, source, aliceToken, from.ID, "edit", map[string]any{
		"action": "create", "request_id": "source-create", "name": draft.Name, "description": draft.Description,
		"inputs": draft.Inputs, "steps": draft.Steps, "graph": draft.Graph,
		"start_mode": af.StartDataflow, "tool_approval_mode": af.ToolApprovalStrict,
	}, 200), "workflow")
	awTestCall(t, source, aliceToken, from.ID, "enable", map[string]any{
		"action": "enable", "workflow_id": created.ID, "expected_revision": created.Revision, "expected_hash": created.DefinitionHash,
	}, 200)
	renamed := "Latest saved draft"
	edited := awTestValue[af.Definition](t, awTestCall(t, source, aliceToken, from.ID, "edit", map[string]any{
		"action": "patch", "request_id": "after-enable", "workflow_id": created.ID, "expected_revision": created.Revision,
		"operations": []af.Operation{{Op: "set_metadata", Name: &renamed}},
	}, 200), "workflow")
	positions := map[string]af.Position{"bootstrap": {X: 250, Y: 90}, af.LayoutInputNode: {X: 40, Y: 60}}
	ports := map[string]af.EdgePorts{"__input::bootstrap": {Source: "bottom", Target: "top"}}
	awLayoutCall(t, source, aliceToken, http.MethodPut, from.ID, edited.ID, af.LayoutSave{
		RequestID: "source-layout", ExpectedDefinitionRevision: edited.Revision, Positions: positions,
		EdgePorts: ports, Viewport: &af.Viewport{X: 200, Y: 300, Zoom: 0.4},
	}, 200)
	exportRequest := map[string]any{"action": "export_template", "workflow_id": edited.ID}
	exported := awTestCall(t, source, aliceToken, from.ID, "read", exportRequest, 200)
	templateJSON := awTestValue[string](t, exported, "template_json")
	var template af.WorkflowTemplate
	if err := json.Unmarshal([]byte(templateJSON), &template); err != nil {
		t.Fatal(err)
	}
	if template.Format != af.WorkflowTemplateFormat || template.Version != 1 || template.Workflow.Name != renamed ||
		template.Workflow.StartMode != af.StartDataflow || template.Workflow.ToolApprovalMode != af.ToolApprovalStrict {
		t.Fatalf("export did not use the latest portable draft: %+v", template.Workflow)
	}
	if template.Layout == nil || !reflect.DeepEqual(template.Layout.Positions, positions) || !reflect.DeepEqual(template.Layout.EdgePorts, ports) {
		t.Fatalf("layout was not exported: %+v", template.Layout)
	}
	var envelope struct {
		Workflow map[string]json.RawMessage `json:"workflow"`
		Layout   map[string]json.RawMessage `json:"layout"`
	}
	if err := json.Unmarshal([]byte(templateJSON), &envelope); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"id", "owner_id", "agent_id", "enabled_version", "revision", "definition_hash", "created_at", "run_history", "credentials", "bindings"} {
		if _, exists := envelope.Workflow[field]; exists {
			t.Fatalf("template exported local field %q", field)
		}
	}
	if _, exists := envelope.Layout["viewport"]; exists {
		t.Fatal("template exported the local viewport")
	}
	awTestCall(t, source, bobToken, from.ID, "read", exportRequest, 404)
	awTestCall(t, source, aliceToken, awTestAgent(t, source, "Unrelated Agent").ID, "read", exportRequest, 404)

	importRequest := map[string]any{"action": "import_template", "request_id": "same-upload", "template_json": templateJSON}
	accepted := awTestCall(t, destination, bobToken, to.ID, "edit", importRequest, 200)
	imported := awTestValue[af.Definition](t, accepted, "workflow")
	if imported.ID == edited.ID || imported.AgentID != to.ID || imported.Revision != 1 || imported.EnabledVersion != "" ||
		imported.Archived || imported.Deleted || imported.StartMode != af.StartDataflow || imported.ToolApprovalMode != af.ToolApprovalStrict {
		t.Fatalf("invalid destination draft: %+v", imported)
	}
	if awTestValue[bool](t, accepted, "reused") || !reflect.DeepEqual(imported.Inputs, edited.Inputs) ||
		!reflect.DeepEqual(imported.Steps, edited.Steps) || !reflect.DeepEqual(imported.Graph, edited.Graph) {
		t.Fatal("round trip did not preserve the full portable definition")
	}
	exact := imported.Steps[len(imported.Steps)-1].Code.Inputs["exact"].Value
	if string(exact) != "9007199254740993" {
		t.Fatalf("large JSON integer changed: %s", exact)
	}
	replayed := awTestCall(t, destination, bobToken, to.ID, "edit", importRequest, 200)
	if !awTestValue[bool](t, replayed, "reused") || awTestValue[af.Definition](t, replayed, "workflow").ID != imported.ID {
		t.Fatal("replay created a different workflow")
	}
	layout := awTestValue[af.Layout](t, awLayoutCall(t, destination, bobToken, http.MethodGet, to.ID, imported.ID, nil, 200), "layout")
	if !reflect.DeepEqual(layout.Positions, positions) || !reflect.DeepEqual(layout.EdgePorts, ports) ||
		layout.Viewport != nil || layout.LayoutRevision != 1 || layout.DefinitionRevision != 1 {
		t.Fatalf("the draft did not get its portable layout: %+v", layout)
	}
	runs := awTestCall(t, destination, bobToken, to.ID, "read", map[string]any{"action": "runs", "workflow_id": imported.ID}, 200)
	if len(awTestValue[[]af.Run](t, runs, "runs")) != 0 {
		t.Fatal("import created a run")
	}
	awTestCall(t, destination, aliceToken, to.ID, "read", map[string]any{"action": "export_template", "workflow_id": imported.ID}, 404)
	awTestCall(t, destination, bobToken, to.ID, "edit", map[string]any{
		"action": "patch", "request_id": "edit-import", "workflow_id": imported.ID, "expected_revision": imported.Revision,
		"operations": []af.Operation{{Op: "set_metadata", Name: &renamed}},
	}, 200)
}

func TestAgentWorkflowTemplateRejectsInvalidOrUnauthorizedImportsAtomically(t *testing.T) {
	h := newMultiuserHarness(t, nil)
	a := awTestAgent(t, h, "Import validation Agent")
	readonlyBody := studioAgentBody("No workflow edit Agent", "Answer users.", "ready")
	readonlyBody["tools"], readonlyBody["skills"] = []string{}, []string{}
	response := h.doAs(h.token, http.MethodPost, "/api/manage/agents", studioBody(readonlyBody))
	defer response.Body.Close()
	var readonly studioAgent
	if err := json.NewDecoder(response.Body).Decode(&readonly); err != nil || response.StatusCode != http.StatusCreated {
		t.Fatalf("create Agent without edit capability: %d %v", response.StatusCode, err)
	}
	valid := af.WorkflowTemplate{
		Format: af.WorkflowTemplateFormat, Version: 1,
		Workflow: af.TemplateWorkflow{Name: "Portable draft", Steps: []af.Step{{ID: "review", Kind: "confirm", Prompt: "Review"}}},
	}
	importTemplate := func(token string, requestID string, template any, status int) map[string]json.RawMessage {
		raw, err := json.Marshal(template)
		if err != nil {
			t.Fatal(err)
		}
		return awTestCall(t, h, token, a.ID, "edit", map[string]any{
			"action": "import_template", "request_id": requestID, "template_json": string(raw),
		}, status)
	}
	validJSON, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	unknownVersion := valid
	unknownVersion.Version = 99
	importTemplate(aliceToken, "future-version", unknownVersion, 400)
	wrongFormat := valid
	wrongFormat.Format = "other.template"
	importTemplate(aliceToken, "different-format", wrongFormat, 400)
	badWorkflow := valid
	badWorkflow.Workflow.Steps = nil
	importTemplate(aliceToken, "missing-steps", badWorkflow, 400)
	importTemplate(aliceToken, "cannot-supply-identity", json.RawMessage(`{"format":"pogo.workflow-template","version":1,"workflow":{"name":"Portable draft","owner_id":"bob","steps":[{"id":"review","kind":"confirm","prompt":"Review"}]}}`), 400)
	badLayout := valid
	badLayout.Layout = &af.TemplateLayout{Positions: map[string]af.Position{"unknown": {X: 10, Y: 10}}}
	importTemplate(aliceToken, "layout-retry", badLayout, 400)
	awTestCall(t, h, bobToken, a.ID+"-missing", "edit", map[string]any{
		"action": "import_template", "request_id": "unreachable-agent", "template_json": string(validJSON),
	}, 404)
	awTestCall(t, h, aliceToken, readonly.ID, "edit", map[string]any{
		"action": "import_template", "request_id": "no-edit-capability", "template_json": string(validJSON),
	}, 403)
	list := awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "list"}, 200)
	if len(awTestValue[[]af.Definition](t, list, "workflows")) != 0 {
		t.Fatal("rejected template left a persisted workflow")
	}
	importTemplate(aliceToken, "layout-retry", valid, 200)
	changed := valid
	changed.Layout = &af.TemplateLayout{Positions: map[string]af.Position{"review": {X: 10, Y: 10}}}
	importTemplate(aliceToken, "layout-retry", changed, 409)
}
