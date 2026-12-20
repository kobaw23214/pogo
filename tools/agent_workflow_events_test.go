package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The actions a conversation reaches the panel's version history, templates
// and event triggers with. Each call is checked for its shape before the host
// sees it, and a refusal names what is wrong; what passes reaches the host
// unchanged, in the tool's own group.
func TestAgentWorkflowVersionsTemplatesAndTriggersShapes(t *testing.T) {
	hash := strings.Repeat("a", 64)
	cases := []struct {
		group, args, refusal string
	}{
		// Saved versions and restoring one.
		{"read", `{"action":"versions","workflow_id":"aw_1"}`, ""},
		{"read", `{"action":"versions","workflow_id":"aw_1","before_revision":4}`, ""},
		{"read", `{"action":"versions"}`, `missing required field "workflow_id"`},
		{"read", `{"action":"versions","workflow_id":"aw_1","before_revision":0}`, "before_revision must be a positive number"},
		{"read", `{"action":"version","workflow_id":"aw_1","version_id":"` + hash + `","target_revision":2}`, ""},
		{"read", `{"action":"version","workflow_id":"aw_1","target_revision":2}`, `missing required field "version_id"`},
		{"read", `{"action":"version","workflow_id":"aw_1","version_id":"short","target_revision":2}`, "version_id must be an exact 64-character lowercase definition hash"},
		{"edit", `{"action":"restore","request_id":"r1","workflow_id":"aw_1","expected_revision":3,"version_id":"` + hash + `","target_revision":1}`, ""},
		{"edit", `{"action":"restore","request_id":"r1","workflow_id":"aw_1","version_id":"` + hash + `","target_revision":1}`, `missing required field "expected_revision"`},
		{"edit", `{"action":"restore","request_id":"r1","workflow_id":"aw_1","expected_revision":3,"version_id":"` + hash + `","target_revision":1,"operations":[{"op":"remove_step","step_id":"a"}]}`, "restore does not accept operations"},
		{"edit", `{"action":"patch","request_id":"r1","workflow_id":"aw_1","expected_revision":3,"version_id":"` + hash + `","operations":[{"op":"remove_step","step_id":"a"}]}`, "patch does not accept version_id"},
		// Templates.
		{"read", `{"action":"export_template","workflow_id":"aw_1"}`, ""},
		{"read", `{"action":"export_template","workflow_id":"aw_1","run_id":"x"}`, "export_template does not accept run_id"},
		{"edit", `{"action":"import_template","request_id":"i1","path":"exports/report.workflow.json"}`, ""},
		{"edit", `{"action":"import_template","request_id":"i1"}`, `missing required field "path"`},
		{"edit", `{"action":"import_template","request_id":"i1","path":"/etc/passwd"}`, "relative to this conversation's workspace"},
		{"edit", `{"action":"import_template","request_id":"i1","path":"../other/flow.json"}`, "relative to this conversation's workspace"},
		{"edit", `{"action":"import_template","request_id":"i1","path":"flow.json","name":"x"}`, "import_template does not accept name"},
		{"edit", `{"action":"create","request_id":"c1","name":"x","steps":[{"id":"a","kind":"confirm","prompt":"ok?"}],"path":"flow.json"}`, "create does not accept path"},
		// Reading event triggers.
		{"read", `{"action":"event_sources"}`, ""},
		{"read", `{"action":"event_sources","source_id":"g1"}`, "event_sources does not accept source_id"},
		{"read", `{"action":"event_types","source_id":"g1"}`, ""},
		{"read", `{"action":"event_types"}`, `missing required field "source_id"`},
		{"read", `{"action":"event_bindings"}`, ""},
		{"read", `{"action":"event_bindings","workflow_id":"aw_1"}`, ""},
		{"read", `{"action":"event_history","binding_id":"s1","before":9}`, ""},
		{"read", `{"action":"event_history"}`, `missing required field "binding_id"`},
		{"read", `{"action":"event_preview","source_id":"g1","event_name":"issue.created","workflow_id":"aw_1","version_id":"` + hash + `","arguments":{"team":"x"},"mapping":{"topic":"/data/title"},"sample":{"data":{"title":"t"}}}`, ""},
		{"read", `{"action":"event_preview","binding_id":"s1","sample":{"event_id":"e1","data":{"title":"t"}}}`, ""},
		{"read", `{"action":"event_preview","binding_id":"s1"}`, `missing required field "sample"`},
		{"read", `{"action":"event_preview","source_id":"g1","event_name":"issue.created","sample":{"data":{}}}`, `missing required field "workflow_id"`},
		{"read", `{"action":"event_preview","binding_id":"s1","sample":{"data":"not an object"}}`, "data"},
		{"read", `{"action":"event_preview","binding_id":"s1","sample":{"data":{},"extra":1}}`, "extra"},
		{"read", `{"action":"event_preview","binding_id":"s1","mapping":{"topic":7},"sample":{"data":{}}}`, "topic"},
		// Changing them.
		{"enable", `{"action":"enable","workflow_id":"aw_1","expected_revision":2,"expected_hash":"` + hash + `"}`, ""},
		{"enable", `{"action":"enable","workflow_id":"aw_1","expected_revision":2}`, `missing required field "expected_hash"`},
		{"enable", `{"action":"disable","workflow_id":"aw_1","expected_revision":2,"expected_hash":"` + hash + `","binding_id":"s1"}`, "disable does not accept binding_id"},
		{"enable", `{"action":"bind_event","request_id":"b1","source_id":"g1","event_name":"issue.created","workflow_id":"aw_1","version_id":"` + hash + `","arguments":{},"mapping":{"topic":"/data/title"}}`, ""},
		{"enable", `{"action":"bind_event","source_id":"g1","event_name":"issue.created","workflow_id":"aw_1","version_id":"` + hash + `"}`, `missing required field "request_id"`},
		{"enable", `{"action":"bind_event","request_id":"b1","source_id":"g1","event_name":"issue.created","workflow_id":"aw_1"}`, `missing required field "version_id"`},
		{"enable", `{"action":"bind_event","request_id":"b1","source_id":"g1","event_name":"e","workflow_id":"aw_1","version_id":"` + hash + `","sample":{"data":{}}}`, "sample"},
		{"enable", `{"action":"update_binding","binding_id":"s1","binding_revision":3,"mapping":{"topic":"/data/subject"}}`, ""},
		{"enable", `{"action":"update_binding","binding_id":"s1","binding_revision":3}`, "update_binding changes mapping or version_id"},
		{"enable", `{"action":"update_binding","binding_id":"s1","binding_revision":3,"event_name":"other"}`, "update_binding does not accept event_name"},
		{"enable", `{"action":"enable_binding","binding_id":"s1","binding_revision":1}`, ""},
		{"enable", `{"action":"pause_binding","binding_id":"s1"}`, `missing required field "binding_revision"`},
		{"enable", `{"action":"archive_binding","binding_id":"s1","binding_revision":0}`, "binding_revision must be a positive number"},
		{"enable", `{"action":"skip_event","binding_id":"s1","binding_revision":4,"event_id":"bad","reason":"upstream sent an empty title"}`, ""},
		{"enable", `{"action":"skip_event","binding_id":"s1","binding_revision":4,"event_id":"bad"}`, `missing required field "reason"`},
		{"enable", `{"action":"skip_event","binding_id":"s1","binding_revision":4,"event_id":"bad","reason":"` + strings.Repeat("x", 513) + `"}`, "at most 512 bytes"},
	}
	for _, c := range cases {
		backend := &agentWorkflowFixture{}
		tool := internalFlowTool(t, backend, c.group)
		_, err := tool.Execute(context.Background(), json.RawMessage(c.args))
		if c.refusal == "" {
			if err != nil || backend.calls != 1 || backend.group != c.group || string(backend.raw) != c.args {
				t.Errorf("%s %s: refused or changed on the way to the host: %v (calls %d, group %q, %s)", c.group, c.args, err, backend.calls, backend.group, backend.raw)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.refusal) {
			t.Errorf("%s %s: want a refusal naming %q, got %v", c.group, c.args, c.refusal, err)
		}
		if backend.calls != 0 {
			t.Errorf("%s %s: a refused call reached the host", c.group, c.args)
		}
	}
}

// What a binding change answers is the host's; the tool passes a refusal on
// as an error the model reads.
func TestAgentWorkflowTriggerRefusalReachesTheModel(t *testing.T) {
	backend := &agentWorkflowFixture{result: json.RawMessage(`{"ok":false,"error":{"message":"binding_revision 不对：先用 event_bindings 读最新的"}}`)}
	tool := internalFlowTool(t, backend, "enable")
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"pause_binding","binding_id":"s1","binding_revision":2}`))
	if err == nil || !strings.Contains(err.Error(), "event_bindings") || result.Details == nil {
		t.Fatalf("refusal: %v %+v", err, result)
	}
}
