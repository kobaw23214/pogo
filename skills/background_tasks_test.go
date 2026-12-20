package skills

import (
	"strings"
	"testing"
)

// An upgraded deployment may reuse a cache populated by a previous binary.
// Only built-ins shipped by the running binary belong in the new skill catalog.
func TestRetiredBackgroundSkillStaysOutOfReusedCacheCatalog(t *testing.T) {
	cache := t.TempDir()
	writeSkill(t, cache, "background-tasks/SKILL.md", skillFile("background-tasks", "old scheduler", "old setup"))
	dirs, err := MaterializeEmbedded(cache)
	if err != nil {
		t.Fatal(err)
	}
	list, diagnostics := Load(Options{Cwd: t.TempDir(), UserDir: t.TempDir(), Embedded: dirs})
	reportSkillDiagnosticsInTest(t, diagnostics)
	for _, name := range []string{"background-tasks", "后台任务", "哨兵"} {
		if _, ok := Find(list, name); ok {
			t.Fatalf("retired Skill still resolves as %q", name)
		}
	}
	if strings.Contains(PromptSection(list), "background-tasks") {
		t.Fatal("background commands still advertise a prerequisite Skill")
	}
}

func TestExternalBackgroundTasksCannotAcquireTrustedAliases(t *testing.T) {
	dirs := materializeEmbeddedForTest(t)
	user := t.TempDir()
	writeSkill(t, user, "background-tasks/SKILL.md", skillFile("background-tasks", "custom instructions", "external body"))
	list, _ := Load(Options{Cwd: t.TempDir(), UserDir: user, Embedded: dirs})
	sk, ok := Find(list, "background-tasks")
	if !ok || sk.Source != "user" || len(sk.Aliases) != 0 {
		t.Fatalf("external replacement received trusted builtin aliases: %+v", sk)
	}
	for _, alias := range []string{"后台任务", "哨兵"} {
		if _, found := Find(list, alias); found {
			t.Fatalf("external replacement unexpectedly resolves builtin alias %q", alias)
		}
	}
}
