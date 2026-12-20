package agentworkflow

import (
	"fmt"
	"unicode/utf8"
)

const (
	WorkflowTemplateFormat  = "pogo.workflow-template"
	WorkflowTemplateVersion = 1
	// WorkflowTemplateVersionResources also names the skills its steps use.
	// A step names a skill by an ID local to the instance it was saved on (it
	// comes from where the skill is installed), so another instance finds its
	// own skill by the name instead. Only templates whose steps use skills are
	// written in this version; an instance that predates it then says it
	// cannot import the template rather than failing on an unknown field.
	WorkflowTemplateVersionResources = 2
	// Bounds on the names a template carries, well above what a workflow uses.
	maxTemplateSkills       = 1024
	maxTemplateResourceText = 512
)

// WorkflowTemplate carries a portable draft. Only fields listed here travel
// to another instance. The destination assigns workflow identity and revision.
type WorkflowTemplate struct {
	Format    string             `json:"format"`
	Version   int                `json:"version"`
	Workflow  TemplateWorkflow   `json:"workflow"`
	Layout    *TemplateLayout    `json:"layout,omitempty"`
	Resources *TemplateResources `json:"resources,omitempty"`
}

type TemplateWorkflow struct {
	Name             string  `json:"name"`
	Description      string  `json:"description,omitempty"`
	Inputs           []Input `json:"inputs"`
	Steps            []Step  `json:"steps"`
	Graph            *Graph  `json:"graph,omitempty"`
	ToolApprovalMode string  `json:"tool_approval_mode,omitempty"`
	StartMode        string  `json:"start_mode,omitempty"`
}

type TemplateLayout struct {
	Positions map[string]Position  `json:"positions"`
	EdgePorts map[string]EdgePorts `json:"edge_ports,omitempty"`
}

// TemplateResources says what the steps' resource IDs stood for on the
// instance the template was exported from, keyed by those IDs.
type TemplateResources struct {
	Skills map[string]TemplateSkill `json:"skills,omitempty"`
}

type TemplateSkill struct {
	Name string `json:"name"`
}

// ValidateTemplateVersion accepts the versions this instance imports. Only a
// version 2 template may name its resources.
func ValidateTemplateVersion(t WorkflowTemplate) error {
	switch t.Version {
	case WorkflowTemplateVersion:
		if t.Resources != nil {
			return fmt.Errorf("%w: 第 1 版工作流模板不带资源名称", ErrInvalid)
		}
		return nil
	case WorkflowTemplateVersionResources:
	default:
		return fmt.Errorf("%w: 不支持此工作流模板版本", ErrInvalid)
	}
	if t.Resources == nil {
		return nil
	}
	if len(t.Resources.Skills) > maxTemplateSkills {
		return fmt.Errorf("%w: 工作流模板列出的技能过多", ErrInvalid)
	}
	for id, skill := range t.Resources.Skills {
		if id == "" || len(id) > maxTemplateResourceText || !utf8.ValidString(id) ||
			skill.Name == "" || len(skill.Name) > maxTemplateResourceText || !utf8.ValidString(skill.Name) {
			return fmt.Errorf("%w: 工作流模板里的技能名称无效", ErrInvalid)
		}
	}
	return nil
}

// ResourceStepTargets returns, for each top-level step, its ID and the step
// that holds its skills and shortcuts (a repeat step's body, otherwise the step
// itself), as pointers into steps so a caller can rewrite those references.
func ResourceStepTargets(steps []Step) ([]string, []*Step) {
	ids := make([]string, 0, len(steps))
	targets := make([]*Step, 0, len(steps))
	for i := range steps {
		target := repeatBody(steps[i])
		if target == nil {
			target = &steps[i]
		}
		ids = append(ids, steps[i].ID)
		targets = append(targets, target)
	}
	return ids, targets
}
