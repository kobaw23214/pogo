package web

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

// awSkilledTestAgent is awTestAgent with these embedded skills selected too.
func awSkilledTestAgent(t *testing.T, h *muHarness, name string, skillNames ...string) studioAgent {
	t.Helper()
	body := studioAgentBody(name, "Use actual tools for the specified step only; report real outputs and input sources.", "ready")
	loaded := h.mgr.Skills()
	if !slices.ContainsFunc(loaded, func(sk skills.Skill) bool { return sk.Name == "agent-workflows" && sk.Source == "embedded" }) {
		loaded = bindingTestSkills(t)
		h.mgr.SetSkills(loaded)
	}
	selected := []string{bindingSkillID(t, loaded, "agent-workflows")}
	for _, skill := range skillNames {
		selected = append(selected, bindingSkillID(t, loaded, skill))
	}
	body["tools"] = []string{tools.AgentWorkflowReadName, tools.AgentWorkflowEditName, tools.AgentWorkflowEnableName, tools.AgentWorkflowRunName}
	body["skills"], body["mcp_servers"] = selected, []string{}
	r := h.doAs(h.token, http.MethodPost, "/api/manage/agents", studioBody(body))
	defer r.Body.Close()
	if r.StatusCode != 201 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("create test Agent: %d %s", r.StatusCode, b)
	}
	var a studioAgent
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		t.Fatal(err)
	}
	return a
}

// A skill's ID comes from where it is installed, so the same skill has another
// ID on another instance (here: each harness materializes the embedded skills
// in its own directory). The template now names the skills its steps use, and
// the importing instance points each step at its own skill of that name; a
// skill the importing Agent has none of is reported by name, and its step keeps
// the old reference so the draft cannot run without it unnoticed.
func TestAgentWorkflowTemplateFindsSkillsByNameOnAnotherInstance(t *testing.T) {
	source := newMultiuserHarness(t, nil)
	destination := newMultiuserHarness(t, nil)
	from := awSkilledTestAgent(t, source, "Template source", "web-development", "web-drawing")
	to := awSkilledTestAgent(t, destination, "Template destination", "web-development")
	sourceDev, sourceDraw := bindingSkillID(t, source.mgr.Skills(), "web-development"), bindingSkillID(t, source.mgr.Skills(), "web-drawing")
	destinationDev := bindingSkillID(t, destination.mgr.Skills(), "web-development")
	if sourceDev == destinationDev {
		t.Fatal("both instances gave the skill one ID; this test needs them to differ")
	}

	step := af.Step{ID: "expand", Kind: "agent", Title: "Expand", Task: "Expand {{ inputs.topic }}", Skills: []string{sourceDev, sourceDraw}, OutputFile: "expand.md"}
	repeat := af.Step{ID: "scout", Kind: "iteration", Title: "Scout each", Iteration: &af.IterationSpec{Items: af.CodeBinding{Type: "array", Value: json.RawMessage(`["a","b"]`)}, Concurrency: 1, OnItemError: "continue", Body: &af.Step{ID: "scout-body", Kind: "agent", Title: "Scout", Task: "Scout {{ iteration.item }}", Skills: []string{sourceDev}, OutputFile: "scout.json"}}}
	created := awTestValue[af.Definition](t, awTestCall(t, source, aliceToken, from.ID, "edit", map[string]any{
		"action": "create", "request_id": "skills-flow", "name": "Expand IOCs",
		"inputs": []af.Input{{Key: "topic", Required: true}}, "steps": []af.Step{step, repeat},
	}, 200), "workflow")
	exported := awTestCall(t, source, aliceToken, from.ID, "read", map[string]any{"action": "export_template", "workflow_id": created.ID}, 200)
	templateJSON := awTestValue[string](t, exported, "template_json")
	var template af.WorkflowTemplate
	if err := json.Unmarshal([]byte(templateJSON), &template); err != nil {
		t.Fatal(err)
	}
	want := map[string]af.TemplateSkill{sourceDev: {Name: "web-development"}, sourceDraw: {Name: "web-drawing"}}
	if template.Version != af.WorkflowTemplateVersionResources || template.Resources == nil || !reflect.DeepEqual(template.Resources.Skills, want) {
		t.Fatalf("the template does not name its skills: version %d resources %+v", template.Version, template.Resources)
	}

	accepted := awTestCall(t, destination, bobToken, to.ID, "edit", map[string]any{"action": "import_template", "request_id": "import-skills", "template_json": templateJSON}, 200)
	imported := awTestValue[af.Definition](t, accepted, "workflow")
	if got := imported.Steps[0].Skills; !reflect.DeepEqual(got, []string{destinationDev, sourceDraw}) {
		t.Fatalf("step skills after import = %v, want this instance's web-development and the unmatched reference", got)
	}
	if got := imported.Steps[1].Iteration.Body.Skills; !reflect.DeepEqual(got, []string{destinationDev}) {
		t.Fatalf("repeat body skills after import = %v", got)
	}
	unresolved := awTestValue[[]awTemplateUnresolvedSkill](t, accepted, "unresolved_skills")
	if !reflect.DeepEqual(unresolved, []awTemplateUnresolvedSkill{{StepID: "expand", Name: "web-drawing"}}) {
		t.Fatalf("unresolved = %+v", unresolved)
	}

	// The same upload again is the same draft, matched the same way.
	replayed := awTestCall(t, destination, bobToken, to.ID, "edit", map[string]any{"action": "import_template", "request_id": "import-skills", "template_json": templateJSON}, 200)
	if !awTestValue[bool](t, replayed, "reused") || awTestValue[af.Definition](t, replayed, "workflow").ID != imported.ID {
		t.Fatal("replay created a different workflow")
	}
}

// A workflow whose steps use no skill still exports as version 1, which an
// instance that predates skill names imports.
func TestAgentWorkflowTemplateWithoutSkillsStaysVersionOne(t *testing.T) {
	h := newMultiuserHarness(t, nil)
	a := awTestAgent(t, h, "Template plain")
	created := awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "edit", map[string]any{
		"action": "create", "request_id": "plain-flow", "name": "Plain",
		"inputs": []af.Input{{Key: "topic", Required: true}}, "steps": []af.Step{{ID: "review", Kind: "confirm", Prompt: "Review {{ inputs.topic }}"}},
	}, 200), "workflow")
	exported := awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "export_template", "workflow_id": created.ID}, 200)
	var template af.WorkflowTemplate
	if err := json.Unmarshal([]byte(awTestValue[string](t, exported, "template_json")), &template); err != nil {
		t.Fatal(err)
	}
	if template.Version != af.WorkflowTemplateVersion || template.Resources != nil {
		t.Fatalf("a template without skills changed version: %d %+v", template.Version, template.Resources)
	}
}
