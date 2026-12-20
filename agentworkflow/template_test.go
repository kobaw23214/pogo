package agentworkflow

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateTemplateVersion(t *testing.T) {
	named := &TemplateResources{Skills: map[string]TemplateSkill{"21f7670a5e5b602b5c07c5f54e9088a3": {Name: "ioc-expand"}}}
	cases := []struct {
		name string
		t    WorkflowTemplate
		ok   bool
	}{
		{"version 1", WorkflowTemplate{Version: WorkflowTemplateVersion}, true},
		{"version 1 cannot name resources", WorkflowTemplate{Version: WorkflowTemplateVersion, Resources: named}, false},
		{"version 2 with names", WorkflowTemplate{Version: WorkflowTemplateVersionResources, Resources: named}, true},
		{"version 2 without names", WorkflowTemplate{Version: WorkflowTemplateVersionResources}, true},
		{"empty name", WorkflowTemplate{Version: WorkflowTemplateVersionResources, Resources: &TemplateResources{Skills: map[string]TemplateSkill{"id": {}}}}, false},
		{"empty id", WorkflowTemplate{Version: WorkflowTemplateVersionResources, Resources: &TemplateResources{Skills: map[string]TemplateSkill{"": {Name: "x"}}}}, false},
		{"long name", WorkflowTemplate{Version: WorkflowTemplateVersionResources, Resources: &TemplateResources{Skills: map[string]TemplateSkill{"id": {Name: strings.Repeat("x", maxTemplateResourceText+1)}}}}, false},
		{"invalid utf-8", WorkflowTemplate{Version: WorkflowTemplateVersionResources, Resources: &TemplateResources{Skills: map[string]TemplateSkill{"id": {Name: "\xff"}}}}, false},
		{"unknown version", WorkflowTemplate{Version: 3}, false},
	}
	for _, c := range cases {
		err := ValidateTemplateVersion(c.t)
		if (err == nil) != c.ok || err != nil && !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	many := map[string]TemplateSkill{}
	for i := range maxTemplateSkills + 1 {
		many[strings.Repeat("a", 1+i%7)+string(rune('A'+i%26))+strings.Repeat("b", i/182)] = TemplateSkill{Name: "x"}
	}
	if len(many) > maxTemplateSkills {
		if err := ValidateTemplateVersion(WorkflowTemplate{Version: WorkflowTemplateVersionResources, Resources: &TemplateResources{Skills: many}}); err == nil {
			t.Error("too many named skills accepted")
		}
	}
}

func TestResourceStepTargetsReachRepeatBodies(t *testing.T) {
	steps := []Step{
		{ID: "a", Kind: "agent", Skills: []string{"one"}},
		{ID: "b", Kind: "iteration", Iteration: &IterationSpec{Body: &Step{ID: "b-body", Kind: "agent", Skills: []string{"two"}}}},
		{ID: "c", Kind: "loop", Loop: &LoopSpec{Body: &Step{ID: "c-body", Kind: "agent", Skills: []string{"three"}}}},
	}
	ids, targets := ResourceStepTargets(steps)
	if strings.Join(ids, ",") != "a,b,c" || len(targets) != 3 {
		t.Fatalf("ids %v", ids)
	}
	for _, target := range targets {
		target.Skills = []string{"rewritten"}
	}
	if steps[0].Skills[0] != "rewritten" || steps[1].Iteration.Body.Skills[0] != "rewritten" || steps[2].Loop.Body.Skills[0] != "rewritten" {
		t.Fatalf("targets do not point into the steps: %+v %+v %+v", steps[0].Skills, steps[1].Iteration.Body.Skills, steps[2].Loop.Body.Skills)
	}
}
