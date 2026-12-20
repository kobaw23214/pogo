package web

import (
	"path/filepath"
	"slices"

	"github.com/yosukeno/pogo/skillobserve"
	"github.com/yosukeno/pogo/skills"
)

// Keep historical Skill references resolvable without projecting the retired
// platform authoring instructions into any Agent or its delegated children.
func agentConversationSkill(sk skills.Skill) bool {
	return sk.Name != "workflow-authoring" && !(sk.Source == "embedded" && sk.Name == "background-tasks")
}

func agentConversationSkills(list []skills.Skill) []skills.Skill {
	out := make([]skills.Skill, 0, len(list))
	for _, sk := range list {
		if agentConversationSkill(sk) {
			out = append(out, sk)
		}
	}
	return out
}

// Historical embedded IDs were derived from the materialized path. Accept
// exactly those references on older definitions without loading their tools.
func (m *Manager) retiredSkillIDs(name string) map[string]bool {
	ids := map[string]bool{}
	if name == "workflow-authoring" {
		ids[name] = true
	}
	for _, sk := range m.loadedSkills() {
		if sk.Name == name && !agentConversationSkill(sk) {
			ids[skillIDOf(sk)] = true
		}
	}
	for _, dir := range m.SkillOptions().Embedded {
		if dir == "" {
			continue
		}
		// Resolve the surviving sibling before constructing the absent path.
		root := canonicalSkillPath(filepath.Dir(filepath.Clean(dir)))
		file := canonicalSkillPath(filepath.Join(root, name, "SKILL.md"))
		ids[skillobserve.Identify(name, "embedded", file).ID] = true
		ids[file], ids[filepath.Dir(file)] = true, true
	}
	delete(ids, "")
	return ids
}

func (m *Manager) retiredConversationSkillIDs() map[string]bool {
	ids := m.retiredSkillIDs("workflow-authoring")
	for id := range m.retiredSkillIDs("background-tasks") {
		ids[id] = true
	}
	return ids
}

func (m *Manager) includedRetiredBackgroundSkill(a studioAgent) bool {
	ids := m.retiredSkillIDs("background-tasks")
	if a.Skills == nil {
		return len(ids) > 0 && !m.SkillOptions().Disabled
	}
	return slices.ContainsFunc(*a.Skills, func(id string) bool { return ids[id] })
}
