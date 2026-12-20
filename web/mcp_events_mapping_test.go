package web

import (
	"encoding/json"
	"strings"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/mcpclient"
)

func TestMCPEventMappingPreservesTypedValuesAndScope(t *testing.T) {
	d := af.Definition{Inputs: []af.Input{
		{Key: "id", Required: true}, {Key: "count", Type: "integer"}, {Key: "flag", Type: "boolean"}, {Key: "tags", Type: "array"},
		{Key: "fallback", Default: "missing"}, {Key: "zero", Type: "integer"},
	}}
	mapping := map[string]string{"id": "/eventId", "count": "/data/a~1b/~0/0", "flag": "/data/flag", "tags": "/data/tags", "fallback": "/data/unknown", "zero": "/data/zero"}
	frame := mcpclient.EventFrame{EventID: "opaque", Data: json.RawMessage(`{"a/b":{"~":[9007199254740993]},"flag":false,"tags":["a"],"zero":0}`)}
	got, err := mapMCPEventInputs(d, mapping, frame)
	if err != nil {
		t.Fatal(err)
	}
	if got["count"] != "9007199254740993" || got["flag"] != "no" || got["tags"] != `["a"]` || got["id"] != "opaque" || got["fallback"] != "missing" || got["zero"] != "0" {
		t.Fatalf("mapped values: %#v", got)
	}
	for _, path := range []string{"/_meta", "/cursor", "/eventId/other", "/data/~2", "data/no-slash"} {
		mapping["id"] = path
		if _, err := mapMCPEventInputs(d, mapping, frame); err == nil {
			t.Fatalf("accepted forbidden pointer %q", path)
		}
	}
	mapping = map[string]string{"id": "/data/v"}
	for _, raw := range []string{`{"v":null}`, `{"v":17}`, `{}`} {
		frame.Data = json.RawMessage(raw)
		if _, err := mapMCPEventInputs(d, mapping, frame); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestMCPEventMappingAgainstDescriptor(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"flag":{"type":"boolean"},"count":{"type":"number"},"list":{"type":"array","items":{"type":"string"}},"varies":{"type":["number","string"]}}}`)
	for _, tc := range []struct {
		kind, path string
		valid      bool
	}{
		{"text", "/eventId", true},
		{"boolean", "/data/flag", true},
		{"text", "/data/flag", false},
		{"text", "/data/unknown", false},
		{"integer", "/data/count", true},
		{"text", "/data/list/0", true},
		{"text", "/data/list/01", false},
		{"text", "/data/varies", true},
	} {
		d := af.Definition{Inputs: []af.Input{{Key: "target", Type: tc.kind}}}
		err := checkEventMappingSchema(d, map[string]string{"target": tc.path}, schema)
		if (err == nil) != tc.valid || (err != nil && eventMappingFailureReason(err) != "invalid_workflow_input/target") {
			t.Errorf("%s -> %s: %v", tc.path, tc.kind, err)
		}
	}
}

func TestMCPEventFormPreservesEditorJSON(t *testing.T) {
	editor := `{"ticket":9007199254740993}`
	for _, useEditor := range []bool{true, false} {
		var raw json.RawMessage
		var text *string
		if useEditor {
			text = &editor
		} else {
			raw = json.RawMessage(editor)
		}
		value, err := eventFormJSON(raw, text)
		if err != nil {
			t.Fatal(err)
		}
		args, err := eventArguments(value)
		if err != nil || args["ticket"] != json.Number("9007199254740993") {
			t.Fatalf("editor=%v, arguments=%v, err=%v", useEditor, args, err)
		}
	}
	if _, err := eventFormJSON(json.RawMessage(`{}`), &editor); err == nil {
		t.Fatal("accepted two representations of one value")
	}
	invalid := "{}{}"
	if _, err := eventFormJSON(nil, &invalid); err == nil {
		t.Fatal("accepted multiple JSON values")
	}
}

func TestMCPEventMappingReportsWorkflowConstraintWithoutRejectedValue(t *testing.T) {
	d := af.Definition{Inputs: []af.Input{{Key: "level", Type: "select", Options: []af.InputOption{{Value: "normal"}, {Value: "urgent"}}}, {Key: "n", Type: "integer"}}}
	for _, tc := range []struct{ payload, key string }{
		{`{"level":"DO_NOT_ECHO","n":2}`, "level"},
		{`{"level":"normal","n":2.5}`, "n"},
	} {
		_, err := mapMCPEventInputs(d, map[string]string{"level": "/data/level", "n": "/data/n"}, mcpclient.EventFrame{Data: json.RawMessage(tc.payload)})
		if err == nil || eventMappingFailureReason(err) != "invalid_workflow_input/"+tc.key || strings.Contains(err.Error(), "DO_NOT_ECHO") {
			t.Errorf("rejected field %s: %v", tc.key, err)
		}
	}
}
