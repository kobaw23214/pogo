package tools

import (
	"reflect"
	"slices"
	"testing"
)

func TestSkillBindingCatalogKeepsIndependentPermissionsSeparate(t *testing.T) {
	want := map[string][]string{
		"agent-workflows": {AgentWorkflowReadName, AgentWorkflowEditName, AgentWorkflowEnableName, AgentWorkflowRunName},
		"browser-use":     {"browser"},
		"skill-creator":   {SkillSaveName},
	}
	names := SkillBindingNames()
	if len(names) != len(want) {
		t.Fatalf("binding groups: %v", names)
	}
	for _, name := range names {
		if !reflect.DeepEqual(SkillBindingTools(name), want[name]) {
			t.Fatalf("binding %s: %v", name, SkillBindingTools(name))
		}
	}
	seen := map[string]bool{}
	for _, info := range BuiltinCatalog() {
		seen[info.Name] = true
		if info.SkillBinding != SkillBindingForTool(info.Name) {
			t.Fatalf("catalog association differs: %+v", info)
		}
		if info.SkillBinding != "" && (!slices.Contains(want[info.SkillBinding], info.Name) || info.Protected) {
			t.Fatalf("unreviewed or non-revocable associated tool: %+v", info)
		}
	}
	for _, name := range []string{"read", "ls", "find", "grep", "write", "edit", "bash", SkillSearchName, SkillReadName, ShortcutQueryName, ShortcutManageName, ShortcutDeleteName, ShortcutMergeName} {
		if !seen[name] || SkillBindingForTool(name) != "" {
			t.Fatalf("general permission was hidden or absorbed by a Skill: %s", name)
		}
	}
	for _, name := range []string{BackgroundTaskName, WatchName, WatchTestName, WatchDecideName} {
		if seen[name] || !BuiltinNameSet()[name] {
			t.Fatalf("compatibility/context name must be hidden but loadable: %s", name)
		}
	}
	runtimeOnly := map[string]BuiltinInfo{}
	for _, info := range BuiltinRuntimeCatalog() {
		if !seen[info.Name] {
			runtimeOnly[info.Name] = info
		}
	}
	if len(runtimeOnly) != 10 || !runtimeOnly[WatchDecideName].ContextOnly || runtimeOnly[WatchDecideName].ReadOnly {
		t.Fatalf("runtime-only compatibility/context metadata: %+v", runtimeOnly)
	}
	for _, name := range []string{MemorySearchName, WorkspaceInfoName} {
		info := runtimeOnly[name]
		if !info.ContextOnly || !info.Protected || !info.ReadOnly || info.Legacy || info.SkillBinding != "" || BuiltinNameSet()[name] {
			t.Fatalf("context lookup must be read-only and unavailable as a grant: %+v", info)
		}
	}
	// The host supplies DSH configuration only to an eligible session.
	// It can propose changes and is never a selectable Agent permission.
	if dsh := runtimeOnly[DSHPluginsName]; !dsh.ContextOnly || dsh.ReadOnly || dsh.Legacy || dsh.SkillBinding != "" {
		t.Fatalf("DSH plugin administration runtime metadata: %+v", dsh)
	}
	if git := runtimeOnly[ProjectGitName]; !git.ContextOnly || git.ReadOnly || git.Legacy {
		t.Fatalf("project Git runtime metadata: %+v", git)
	}
	if shell := runtimeOnly[ShellDescribeName]; !shell.ContextOnly || !shell.ReadOnly || shell.Legacy || BuiltinNameSet()[ShellDescribeName] {
		t.Fatalf("shell inventory must be available only through Bash: %+v", shell)
	}
	for _, name := range []string{ShellTaskName, ShellTasksName, ShellOutputName, ShellStopName} {
		if !runtimeOnly[name].ContextOnly {
			t.Fatalf("shell helper is not marked context-only: %+v", runtimeOnly[name])
		}
	}
}

func TestSkillBindingCatalogCannotBeMutatedByCallers(t *testing.T) {
	names := SkillBindingNames()
	names[0] = "outside"
	grants := SkillBindingTools("agent-workflows")
	grants[0] = "bash"
	legacy := LegacyBackgroundPermissions()
	legacy[0] = "bash"
	if SkillBindingNames()[0] != "agent-workflows" || SkillBindingTools("agent-workflows")[0] != AgentWorkflowReadName || LegacyBackgroundPermissions()[0] != BackgroundTaskName {
		t.Fatal("caller changed the host-owned binding catalog")
	}
	if SkillBindingTools("outside") != nil || SkillBindingForTool("outside") != "" {
		t.Fatal("unknown names acquired a binding")
	}
}
