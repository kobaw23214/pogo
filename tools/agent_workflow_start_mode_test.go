package tools

import (
	"context"
	"encoding/json"
	"testing"
)

func TestAgentWorkflowToolStartModeContract(t *testing.T) {
	for _, tc := range []struct {
		name, group, body string
		valid             bool
	}{
		{"create dataflow", "edit", `{"action":"create","name":"in","request_id":"new","start_mode":"dataflow","steps":[{"id":"one","kind":"confirm","prompt":"OK?"}]}`, true},
		{"change to manual", "edit", `{"action":"patch","workflow_id":"w","request_id":"m","expected_revision":1,"operations":[{"op":"set_metadata","start_mode":"manual"}]}`, true},
		{"validate dataflow", "read", `{"action":"validate","definition":{"name":"in","start_mode":"dataflow","steps":[{"id":"one","kind":"confirm","prompt":"OK?"}]}}`, true},
		{"unknown mode", "edit", `{"action":"patch","workflow_id":"w","request_id":"m","expected_revision":1,"operations":[{"op":"set_metadata","start_mode":"webhook"}]}`, false},
		{"patch needs operation", "edit", `{"action":"patch","workflow_id":"w","request_id":"m","expected_revision":1,"start_mode":"manual","operations":[{"op":"set_metadata","name":"other"}]}`, false},
		{"run cannot supply mode", "run", `{"action":"start","workflow_id":"w","request_id":"fake","start_mode":"dataflow"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &agentWorkflowFixture{}
			_, err := internalFlowTool(t, host, tc.group).Execute(context.Background(), json.RawMessage(tc.body))
			if (err == nil) != tc.valid || (host.calls == 1) != tc.valid {
				t.Fatalf("valid=%v, host calls=%d, err=%v", tc.valid, host.calls, err)
			}
		})
	}
}
