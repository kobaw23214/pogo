package web

import (
	"fmt"
	"slices"

	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

// These bindings belong to the host's embedded catalog. An imported/authored
// Skill with the same display name never gains a native capability.
func trustedNativeSkill(sk skills.Skill) bool {
	return sk.Source == "embedded" && len(tools.SkillBindingTools(sk.Name)) > 0
}

func selectedNativeSkill(selection *[]string, catalog map[string]skills.Skill, name string) bool {
	for id, sk := range catalog {
		if sk.Name == name && trustedNativeSkill(sk) && (selection == nil || slices.Contains(*selection, id)) {
			return true
		}
	}
	return false
}

func nativeBindingNames(in []string) ([]string, error) {
	out := []string{}
	for _, name := range in {
		if name == "background-tasks" {
			continue // Stored by earlier editors. It grants no conversation tools.
		}
		if !slices.Contains(tools.SkillBindingNames(), name) {
			return nil, fmt.Errorf("未知的内置技能工具关联：%s", name)
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, nil
}

func sameNativeBindingGrants(a, b *[]string, name string) bool {
	for _, tool := range tools.SkillBindingTools(name) {
		if tools.BuiltinSelected(a, tool) != tools.BuiltinSelected(b, tool) {
			return false
		}
	}
	return true
}

func explicitNativeSelection(selection *[]string, keepLegacy bool) []string {
	if selection != nil {
		return slices.Clone(*selection)
	}
	// What a nil selection grants: the catalog without the opt-in tools, so
	// writing it out grants nothing new.
	out := []string{}
	for _, info := range tools.BuiltinCatalog() {
		if !info.OptIn {
			out = append(out, info.Name)
		}
	}
	if keepLegacy {
		out = append(out, tools.LegacyBackgroundPermissions()...)
	}
	return out
}

// New definitions follow linked selection. A legacy definition keeps its exact
// native grants until its operator deliberately changes/adopts a Skill group.
// Never migrate old automatically checked Skill names into new executable rights.
func (m *Manager) normalizeStudioSkillTools(in *studioInput, previous *studioAgent) error {
	// A legacy grant can continue authorizing an already registered sentinel.
	// Accept old editors and snapshots without giving new Agents these grants,
	// or translating any of them into bash access.
	if in.Tools != nil || previous != nil && previous.Tools != nil {
		selected := explicitNativeSelection(in.Tools, in.Tools == nil)
		legacy := tools.LegacyBackgroundPermissions()
		selected = slices.DeleteFunc(selected, func(name string) bool {
			return slices.Contains(legacy, name) &&
				(previous == nil || !tools.BuiltinSelected(previous.Tools, name))
		})
		// A legacy picker materializes inherited visible tools on the first
		// edit. Keep its hidden historical grants on that transition only.
		// An empty list revokes every grant; a client naming legacy grants
		// explicitly supplies the complete selection.
		if previous != nil && previous.Tools == nil && len(selected) > 0 &&
			!slices.ContainsFunc(selected, func(name string) bool { return slices.Contains(legacy, name) }) {
			selected = append(selected, legacy...)
		}
		in.Tools = &selected
	}
	catalog := m.skillCatalogIDs()
	requested, err := nativeBindingNames(in.SkillToolBindings)
	if err != nil {
		return err
	}
	managed := requested
	if previous == nil {
		managed = tools.SkillBindingNames()
		if in.Skills == nil {
			empty := []string{}
			in.Skills = &empty
		}
	} else {
		old, err := nativeBindingNames(previous.SkillToolBindings)
		if err != nil {
			return err
		}
		managed = append(managed, old...)
		for _, name := range tools.SkillBindingNames() {
			changed := selectedNativeSkill(previous.Skills, catalog, name) != selectedNativeSkill(in.Skills, catalog, name)
			if changed {
				managed = append(managed, name)
			}
			if !slices.Contains(managed, name) && !sameNativeBindingGrants(previous.Tools, in.Tools, name) {
				return fmt.Errorf("%s 的关联工具需通过对应技能启用或停用，不能单独修改", name)
			}
		}
	}
	managed, err = nativeBindingNames(managed)
	if err != nil {
		return err
	}
	// The retired binding is part of old workflow seals. Round-trip it on
	// existing definitions, without adding it to new definitions.
	savedBindings := slices.Clone(managed)
	if previous != nil && slices.Contains(previous.SkillToolBindings, "background-tasks") {
		savedBindings = append(savedBindings, "background-tasks")
		slices.Sort(savedBindings)
	}
	if len(managed) == 0 {
		in.SkillToolBindings = savedBindings
		return nil
	}
	selected := explicitNativeSelection(in.Tools, previous != nil)
	for _, name := range managed {
		// Older editors auto-checked embedded guidance even when its native
		// tools were deliberately withheld. A stale client must never have its
		// explicit restriction silently expanded, including on a managed group.
		if selectedNativeSkill(in.Skills, catalog, name) && !slices.Contains(requested, name) {
			for _, tool := range tools.SkillBindingTools(name) {
				if !tools.BuiltinSelected(in.Tools, tool) {
					return fmt.Errorf("%s 将关联启用 %s；请刷新 Agent 配置页面并确认该技能的关联工具后保存", name, tool)
				}
			}
		}
		group := tools.SkillBindingTools(name)
		selected = slices.DeleteFunc(selected, func(tool string) bool { return slices.Contains(group, tool) })
		if selectedNativeSkill(in.Skills, catalog, name) {
			selected = append(selected, tools.SkillBindingTools(name)...)
		}
	}
	selected, err = normalizeIDList(selected, "内置工具")
	if err != nil {
		return err
	}
	in.Tools = &selected
	in.SkillToolBindings = savedBindings
	return nil
}

// Runtime authority is the intersection of the saved native grant and a live
// trusted Skill binding. Catalog replacement/revocation cannot add permissions.
func studioBoundNativeSelection(a studioAgent, catalog map[string]skills.Skill) *[]string {
	if len(a.SkillToolBindings) == 0 {
		return a.Tools
	}
	selected := explicitNativeSelection(a.Tools, true)
	for _, name := range a.SkillToolBindings {
		group := tools.SkillBindingTools(name)
		if !selectedNativeSkill(a.Skills, catalog, name) {
			selected = slices.DeleteFunc(selected, func(tool string) bool { return slices.Contains(group, tool) })
		}
	}
	return &selected
}

func (m *Manager) studioNativeSelection(a studioAgent) *[]string {
	return studioBoundNativeSelection(a, m.skillCatalogIDs())
}

func (m *Manager) studioNativeSelected(a studioAgent, name string) bool {
	return tools.BuiltinSelected(m.studioNativeSelection(a), name)
}

func (b studioBinding) effectiveNativeAgent() studioAgent {
	a := b.effectiveSkillBinding().Agent
	a.Tools = b.effectiveTools()
	if b.ToolPolicy != nil {
		a.SkillToolBindings = slices.Clone(b.ToolPolicy.SkillToolBindings)
	}
	return a
}

func nativeToolsForSkill(sk skills.Skill) []string {
	if trustedNativeSkill(sk) {
		return tools.SkillBindingTools(sk.Name)
	}
	return nil
}
