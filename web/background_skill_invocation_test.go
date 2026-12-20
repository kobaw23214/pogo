package web

import (
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

func TestRetiredBackgroundSkillOnSavedAgentAndRestoredConversation(t *testing.T) {
	for _, bash := range []bool{true, false} {
		name := "without-bash"
		if bash {
			name = "with-bash"
		}
		t.Run(name, func(t *testing.T) {
			root := canonicalSkillPath(t.TempDir())
			retired := skills.Skill{Name: "background-tasks", Source: "embedded", Path: filepath.Join(root, "background-tasks", "SKILL.md")}
			h, capture := newStudioHarness(t, []llm.Response{textTurn("ok")}, func(c *Config) {
				c.Cwd = canonicalSkillPath(c.Cwd)
				c.SessionDir = canonicalSkillPath(c.SessionDir)
				c.SkillOptions.Embedded = []string{filepath.Join(root, "office")}
			})
			a := postStudioAgent(t, h, studioAgentCapsBody("Old background permission", "ready", map[string]any{"skills": []string{}, "tools": []string{}}), http.StatusCreated)
			registry := h.mgr.studio
			registry.mu.Lock()
			old := registry.data.Agents[a.ID]
			given := []string{tools.BackgroundTaskName}
			if bash {
				given = append(given, "bash")
			}
			old.Tools, old.Skills = &given, bindingStrings(skillIDOf(retired))
			old.SkillToolBindings = []string{"background-tasks"}
			registry.data.Agents[a.ID] = old
			err := registry.save(registry.data)
			registry.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}

			check := func(names []string) {
				t.Helper()
				for _, name := range append(tools.LegacyBackgroundPermissions(), tools.WatchDecideName) {
					if slices.Contains(names, name) {
						t.Fatalf("retired tool %s in %v", name, names)
					}
				}
				for _, name := range []string{"bash", tools.ShellTaskName} {
					if slices.Contains(names, name) != bash {
						t.Fatalf("shell capability %s changed: %v", name, names)
					}
				}
			}
			sid := startStudioConversation(t, h, a.ID)
			s := h.session(sid)
			check(s.agent.NativeToolNames())
			if names := sessionSkillNamesHTTP(t, h, sid); slices.Contains(names, retired.Name) {
				t.Fatalf("retired Skill still advertised: %v", names)
			}
			// An unrelated save from an older client must accept the retired ID.
			old.Name = "Renamed agent"
			if _, err = registry.put(old.ID, old.studioInput, old.Revision); err != nil {
				t.Fatal(err)
			}
			check(syncStudioToolsHTTP(t, h, a.ID, sid).Tools)
			h.mgr.mu.Lock()
			delete(h.mgr.sessions, sid)
			h.mgr.mu.Unlock()
			s.closeUnpublished()
			restored, err := h.mgr.Get(sid)
			if err != nil {
				t.Fatal(err)
			}
			check(restored.agent.NativeToolNames())
			studioAsk(t, h, sid, "3分钟后查看上海时间")
			sent := capture.toolSchemas()
			if len(sent) != 1 {
				t.Fatalf("expected one model request, got %d", len(sent))
			}
			for _, schemas := range sent {
				check(schemas)
			}
		})
	}
}
