package web

import (
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
)

func TestStartModeCandidateHashMatchesCreatedWorkflow(t *testing.T) {
	h := newMultiuserHarness(t, nil)
	agent := awTestAgent(t, h, "开始节点")
	var defaultHash string
	for _, mode := range []string{"", af.StartManual, af.StartDataflow} {
		def := map[string]any{"name": "test", "steps": []af.Step{{ID: "review", Kind: "confirm", Prompt: "review"}}}
		if mode != "" {
			def["start_mode"] = mode
		}
		result := awTestCall(t, h, aliceToken, agent.ID, "read", map[string]any{"action": "validate", "definition": def}, 200)
		want := awTestValue[string](t, result, "definition_hash")
		def["action"], def["request_id"] = "create", "candidate-"+mode
		saved := awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, agent.ID, "edit", def, 200), "workflow")
		if saved.DefinitionHash != want {
			t.Fatalf("mode %q: reviewed hash %s, saved hash %s", mode, want, saved.DefinitionHash)
		}
		switch mode {
		case "":
			defaultHash = want
		case af.StartManual:
			if want != defaultHash {
				t.Fatal("an explicit manual candidate changed the default version hash")
			}
		case af.StartDataflow:
			if want == defaultHash {
				t.Fatal("the dataflow candidate lost its distinct reviewed hash")
			}
		}
	}
}
