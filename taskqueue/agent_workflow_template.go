package taskqueue

import (
	"database/sql"
	"encoding/json"
	"fmt"

	af "github.com/yosukeno/pogo/agentworkflow"
)

func (s *Store) AWExportTemplate(owner, agent, workflow string) (af.WorkflowTemplate, error) {
	var template af.WorkflowTemplate
	if err := awScope(owner, agent); err != nil {
		return template, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return template, err
	}
	defer tx.Rollback()
	d, err := awGet(tx, owner, agent, workflow)
	if err != nil {
		return template, err
	}
	if d.Deleted {
		return template, ErrNotFound
	}
	template = af.WorkflowTemplate{
		Format: af.WorkflowTemplateFormat, Version: af.WorkflowTemplateVersion,
		Workflow: af.TemplateWorkflow{
			Name: d.Name, Description: d.Description, Inputs: d.Inputs, Steps: d.Steps,
			Graph: d.Graph, StartMode: d.EffectiveStartMode(), ToolApprovalMode: d.EffectiveToolApprovalMode(),
		},
	}
	layout, err := awLayout(tx, owner, agent, workflow)
	if err != nil {
		return template, err
	}
	if len(layout.Positions) != 0 || len(layout.EdgePorts) != 0 {
		template.Layout = &af.TemplateLayout{Positions: layout.Positions, EdgePorts: layout.EdgePorts}
	}
	return template, nil
}

func (s *Store) AWImportTemplateWithWorkspace(owner, agent, requestID string, template af.WorkflowTemplate, ensureWorkspace func() error) (af.Definition, bool, error) {
	if template.Format != af.WorkflowTemplateFormat {
		return af.Definition{}, false, fmt.Errorf("%w: 不是 Pogo 工作流模板", af.ErrInvalid)
	}
	if err := af.ValidateTemplateVersion(template); err != nil {
		return af.Definition{}, false, err
	}
	body := template.Workflow
	req := af.EditRequest{
		Action: "create", RequestID: requestID, Name: body.Name, Description: body.Description,
		Inputs: body.Inputs, Steps: body.Steps, Graph: body.Graph, StartMode: body.StartMode,
		ToolApprovalMode: body.ToolApprovalMode,
	}
	return s.awEditWithWorkspace(owner, agent, req, &template, ensureWorkspace)
}

func awSaveImportedLayout(tx *sql.Tx, d af.Definition, layout af.TemplateLayout) error {
	if err := af.ValidateLayout(layout.Positions, nil); err != nil {
		return err
	}
	if err := af.ValidateEdgePorts(layout.EdgePorts); err != nil {
		return err
	}
	if err := awValidateLayoutMembership(d, layout.Positions, layout.EdgePorts); err != nil {
		return err
	}
	if layout.Positions == nil {
		layout.Positions = map[string]af.Position{}
	}
	raw, err := json.Marshal(af.Layout{
		WorkflowID: d.ID, DefinitionRevision: d.Revision, LayoutRevision: 1,
		Positions: layout.Positions, EdgePorts: layout.EdgePorts,
	})
	if err != nil || len(raw) > af.MaxLayoutBytes {
		return fmt.Errorf("%w: 流程模板的画布布局过大或无法读取", af.ErrInvalid)
	}
	_, err = tx.Exec(`INSERT INTO agent_workflow_layouts(owner_id,agent_id,workflow_id,layout) VALUES(?,?,?,?)`, d.OwnerID, d.AgentID, d.ID, raw)
	return err
}
