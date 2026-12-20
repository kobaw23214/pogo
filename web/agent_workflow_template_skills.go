package web

import (
	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/skills"
)

// A step names a skill by an ID that is local to its instance: a skill's ID
// comes from where it is installed there. A template therefore also carries
// each skill's name, and the importing instance looks for its own skill of
// that name.

// awTemplateUnresolvedSkill is a skill a template step used that the importing
// Agent has none (or more than one) of by that name. The step keeps the
// reference, so the draft cannot run until the skill is chosen again.
type awTemplateUnresolvedSkill struct {
	StepID string `json:"step_id"`
	Name   string `json:"name"`
}

// awNameTemplateSkills writes into an exported template the name of every
// skill its steps use. A template whose steps use no skill the Agent knows
// stays a version 1 template, importable by instances that predate names.
func (m *Manager) awNameTemplateSkills(owner *identity.Scope, a studioAgent, template *af.WorkflowTemplate) error {
	_, targets := af.ResourceStepTargets(template.Workflow.Steps)
	var known map[string]skills.Skill
	names := map[string]af.TemplateSkill{}
	for _, step := range targets {
		for _, id := range step.Skills {
			if known == nil {
				var err error
				if known, err = m.awResourceSkills(owner, a); err != nil {
					return err
				}
			}
			// A runtime skill that is gone stands in under its own ID: that
			// is not a name another instance could match.
			if sk, ok := known[id]; ok && sk.Name != "" && sk.Name != id {
				names[id] = af.TemplateSkill{Name: sk.Name}
			}
		}
	}
	if len(names) > 0 {
		template.Version = af.WorkflowTemplateVersionResources
		template.Resources = &af.TemplateResources{Skills: names}
	}
	return nil
}

// awMatchTemplateSkills points every step skill the importing Agent does not
// know at the Agent's own skill of the name the template gives, when exactly
// one has that name, and reports by name the ones it could not match.
func (m *Manager) awMatchTemplateSkills(owner *identity.Scope, a studioAgent, template *af.WorkflowTemplate) ([]awTemplateUnresolvedSkill, error) {
	if template.Resources == nil || len(template.Resources.Skills) == 0 {
		return nil, nil
	}
	known, err := m.awResourceSkills(owner, a)
	if err != nil {
		return nil, err
	}
	byName := map[string][]string{}
	for id, sk := range known {
		if sk.Name != "" && sk.Name != id {
			byName[sk.Name] = append(byName[sk.Name], id)
		}
	}
	var unresolved []awTemplateUnresolvedSkill
	reported := map[awTemplateUnresolvedSkill]bool{}
	ids, targets := af.ResourceStepTargets(template.Workflow.Steps)
	for i, step := range targets {
		if len(step.Skills) == 0 {
			continue
		}
		seen := map[string]bool{}
		matched := make([]string, 0, len(step.Skills))
		for _, id := range step.Skills {
			if _, ok := known[id]; !ok {
				if named, ok := template.Resources.Skills[id]; ok {
					if own := byName[named.Name]; len(own) == 1 {
						id = own[0]
					} else if miss := (awTemplateUnresolvedSkill{StepID: ids[i], Name: named.Name}); !reported[miss] {
						reported[miss] = true
						unresolved = append(unresolved, miss)
					}
				}
			}
			// Two exported skills can be the same skill here.
			if !seen[id] {
				seen[id] = true
				matched = append(matched, id)
			}
		}
		step.Skills = matched
	}
	return unresolved, nil
}
