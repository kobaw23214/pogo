package tools

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/yosukeno/pogo/llm"
)

// Walk the actual wire declaration like an endpoint that checks each
// property and anyOf branch separately, in addition to JSON Schema itself.
func checkComputerSchemaNode(t *testing.T, path string, raw any, portable bool) {
	t.Helper()
	node, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("%s is not a schema object", path)
	}
	typ, _ := node["type"].(string)
	switch typ {
	case "object":
		props, propsOK := node["properties"].(map[string]any)
		required, requiredOK := node["required"].([]any)
		if !propsOK || !requiredOK || node["additionalProperties"] != false {
			t.Fatalf("incomplete object at %s", path)
		}
		for _, field := range required {
			name, ok := field.(string)
			if !ok || props[name] == nil {
				t.Fatalf("required field %v missing declaration at %s", field, path)
			}
		}
		for name, child := range props {
			checkComputerSchemaNode(t, path+"."+name, child, portable)
		}
	case "array":
		checkComputerSchemaNode(t, path+"[]", node["items"], portable)
	case "integer", "boolean", "string":
	default:
		t.Fatalf("missing or invalid type %q at %s", typ, path)
	}
	if pattern, exists := node["pattern"]; exists {
		p, ok := pattern.(string)
		if !ok || strings.Contains(p, `\x`) || strings.Contains(p, `\u`) {
			t.Fatalf("non-portable pattern at %s", path)
		}
		if _, err := regexp.Compile(p); err != nil {
			t.Fatalf("invalid pattern at %s: %v", path, err)
		}
	}
	if enum, exists := node["enum"]; exists {
		values, ok := enum.([]any)
		if !ok || len(values) == 0 {
			t.Fatalf("empty enum at %s", path)
		}
		for _, value := range values {
			if value == nil || reflect.TypeOf(value).Kind() != map[string]reflect.Kind{"string": reflect.String, "boolean": reflect.Bool}[typ] {
				t.Fatalf("wrong enum type at %s", path)
			}
		}
	}
	if alternatives, exists := node["anyOf"]; exists {
		branches, ok := alternatives.([]any)
		if portable || !ok || len(branches) == 0 {
			t.Fatalf("unexpected alternatives at %s", path)
		}
		for _, branch := range branches {
			checkComputerSchemaNode(t, path+".anyOf", branch, portable)
			obj := branch.(map[string]any)
			if !slices.Contains(obj["required"].([]any), any("kind")) || len(obj["properties"].(map[string]any)) != len(obj["required"].([]any)) {
				t.Fatalf("incomplete operation branch at %s", path)
			}
		}
	}
}

func TestComputerSchemasOnStrictEndpoints(t *testing.T) {
	desktop := desktopState()
	desktop.ExtendedKeyboard = true
	desktop.View.DesktopField = true
	mouse := desktopState()
	mouse.Operations = []string{"click", "right_click"}
	window := ComputerState{Actions: []string{"act", "watch", "switch_app", "finish"}, Realtime: true, Visual: true, Continuous: true, AllowTransfer: true, AllowReportAfter: true, Remaining: 12, Phase: "react",
		Operations: []string{"type", "press", "hotkey", "click", "insert", "invoke"}, View: &DecisionView{Apps: []string{"Other"}, TargetWidth: 555, TargetHeight: 222}}
	cases := map[string]llm.ToolSchema{
		"base":               {Name: ComputerName, InputSchema: (&Computer{}).InputSchema()},
		"desktop":            ComputerDecisionSchema(desktopState()),
		"desktopThen":        ComputerDecisionSchema(desktop),
		"desktopPointer":     ComputerDecisionSchema(mouse),
		"windowThenTransfer": ComputerDecisionSchema(window),
		"literalTransfer":    ComputerDecisionSchema(literalState(literalRead, "Panel", "Editor")),
		"finish":             ComputerDecisionSchema(ComputerState{Realtime: true, Actions: []string{"finish"}}),
		"capture":            ComputerDecisionSchema(ComputerState{Realtime: true, Actions: []string{"observe"}}),
		"directory":          ComputerDecisionSchema(ComputerState{Actions: []string{"list_devices", "device_info", "select_device", "finish"}}),
		"legacy":             ComputerDecisionSchema(ComputerState{Actions: []string{"act", "fill", "fill_cells", "finish"}}),
		"paused":             ComputerDecisionSchema(ComputerState{Realtime: true}),
		"emptyView":          ComputerDecisionSchema(ComputerState{Realtime: true, View: &DecisionView{}, Actions: []string{"act", "switch_app", "finish"}}),
	}
	for name, schema := range cases {
		t.Run(name, func(t *testing.T) {
			for n, current := range []llm.ToolSchema{schema, PortableComputerSchema(schema)} {
				raw, err := llm.ToolsWireJSON([]llm.ToolSchema{current})
				if err != nil {
					t.Fatal(err)
				}
				var wire []struct {
					Function struct{ Parameters map[string]any }
				}
				if err = json.Unmarshal(raw, &wire); err != nil || len(wire) != 1 {
					t.Fatal("invalid wire schema", err)
				}
				params := wire[0].Function.Parameters
				checkComputerSchemaNode(t, name, params, n == 1)
				c := jsonschema.NewCompiler()
				const url = "urn:pogo:test:portable"
				if err = c.AddResource(url, params); err != nil {
					t.Fatal(err)
				}
				if _, err = c.Compile(url); err != nil {
					t.Fatal(err)
				}
				if name == "desktopThen" && params["properties"].(map[string]any)["then"] == nil {
					t.Fatal("continuation lost")
				}
				if name == "emptyView" && !reflect.DeepEqual(params["properties"].(map[string]any)["action"].(map[string]any)["enum"], []any{"finish"}) {
					t.Fatal("advertised unavailable operations")
				}
			}
		})
	}
}

func TestPortableComputerSchemaPreservesScopeAndIsolation(t *testing.T) {
	state := desktopState()
	state.ExtendedKeyboard = true
	state.View.DesktopField = true
	base := ComputerDecisionSchema(state)
	before, _ := json.Marshal(base)
	flat := PortableComputerSchema(base)
	original := base.InputSchema["properties"].(map[string]any)
	props := flat.InputSchema["properties"].(map[string]any)
	op := props["op"].(map[string]any)
	reference := original["op"].(map[string]any)
	if op["anyOf"] != nil || reference["anyOf"] == nil || !reflect.DeepEqual(op["properties"], reference["properties"]) ||
		!reflect.DeepEqual(op["required"], reference["required"]) || op["additionalProperties"] != false ||
		!reflect.DeepEqual(props["then"], original["then"]) || !reflect.DeepEqual(props["action"], original["action"]) {
		t.Fatal("portable schema changed negotiated fields")
	}
	description, _ := op["description"].(string)
	for _, part := range []string{"press(key)", "hotkey(key)", "drag(x,y,to_x,to_y)", "wheel(x,y,steps,direction)"} {
		if !strings.Contains(description, part) {
			t.Fatalf("missing operation constraint %q", part)
		}
	}
	flat.InputSchema["required"].([]string)[0] = "bad"
	props["action"].(map[string]any)["enum"].([]string)[0] = "bad"
	op["properties"].(map[string]any)["x"].(map[string]any)["maximum"] = 0
	op["properties"].(map[string]any)["key"].(map[string]any)["enum"].([]string)[0] = "bad"
	props["then"].(map[string]any)["items"].(map[string]any)["required"].([]string)[0] = "bad"
	after, _ := json.Marshal(base)
	if !bytes.Equal(before, after) {
		t.Fatal("portable declaration mutated the original")
	}
	state = desktopState()
	state.Operations = []string{"click"}
	mouse := PortableComputerSchema(ComputerDecisionSchema(state))
	raw, _ := json.Marshal(mouse)
	for _, forbidden := range []string{"anyOf", "key", "type(text)", "invoke", "then", "drag(", "private-"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("unsupported capability %q exposed", forbidden)
		}
	}
}

func TestComputerSchemaFallbackStillRequiresValidCommand(t *testing.T) {
	state := desktopState()
	_ = PortableComputerSchema(ComputerDecisionSchema(state))
	for _, raw := range []string{
		`{"action":"act","op":{"kind":"press","key":"f11"}}`,
		`{"action":"act","op":{"kind":"type","text":"danger\nsubmit"}}`,
		`{"action":"act","op":{"kind":"click","x":1}}`,
		`{"action":"act","op":{"kind":"click","x":2,"y":99999}}`,
		`{"action":"act","op":{"kind":"invoke","ref":"unknown"}}`,
		`{"action":"act","op":{"kind":"hotkey","key":"win+r"}}`,
	} {
		bound, err := ExpandComputerDecision([]byte(raw), state)
		if err == nil {
			if _, err = ValidateComputerCommand(bound, state); err == nil {
				t.Fatal("unsafe command accepted", raw)
			}
		}
	}
}
