package taskqueue

import (
	"bytes"
	"errors"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
)

func TestAgentWorkflowTemplateExportsLegacyDataflowWithoutRewriting(t *testing.T) {
	s, _ := testStore(t)
	legacy := awFixture(t, s, "alice", "research")
	if _, err := s.db.Exec(`INSERT INTO agent_workflow_legacy_dataflows(workflow_id,through_revision) VALUES(?,?)`, legacy.ID, legacy.Revision); err != nil {
		t.Fatal(err)
	}
	original := awVersionRaw(t, s, "agent_workflow_definitions", "definition", "id", legacy.ID)
	template, err := s.AWExportTemplate(legacy.OwnerID, legacy.AgentID, legacy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if template.Workflow.StartMode != af.StartDataflow || !bytes.Equal(original, awVersionRaw(t, s, "agent_workflow_definitions", "definition", "id", legacy.ID)) {
		t.Fatal("legacy dataflow semantics or stored bytes changed")
	}
	d, _, err := s.AWImportTemplateWithWorkspace("bob", "copy", "legacy-import", template, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d.StartMode != af.StartDataflow || d.LegacyDataflow || d.EnabledVersion != "" || d.DefinitionHash == legacy.DefinitionHash {
		t.Fatalf("legacy import did not become a new explicit draft: %+v", d)
	}
}

func TestAgentWorkflowTemplateRollsBackLayoutOnWorkspaceError(t *testing.T) {
	s, _ := testStore(t)
	template := af.WorkflowTemplate{
		Format: af.WorkflowTemplateFormat, Version: af.WorkflowTemplateVersion,
		Workflow: af.TemplateWorkflow{Name: "Portable draft", Steps: []af.Step{{ID: "review", Kind: "confirm", Prompt: "Review"}}},
		Layout:   &af.TemplateLayout{Positions: map[string]af.Position{"review": {X: 20, Y: 10}}},
	}
	want := errors.New("workspace setup failed")
	_, _, err := s.AWImportTemplateWithWorkspace("alice", "research", "failed-import", template, func() error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("wanted workspace failure, got %v", err)
	}
	for _, table := range []string{"agent_workflow_definitions", "agent_workflow_layouts", "agent_workflow_edits"} {
		var count int
		if err := s.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("failed import persisted %d rows in %s: %v", count, table, err)
		}
	}
	if _, reused, err := s.AWImportTemplateWithWorkspace("alice", "research", "failed-import", template, nil); err != nil || reused {
		t.Fatalf("successful retry failed or reused a rolled back receipt: %v %v", reused, err)
	}
}
