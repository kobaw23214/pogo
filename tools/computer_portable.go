package tools

import (
	"slices"
	"strings"

	"github.com/yosukeno/pogo/llm"
)

// PortableComputerSchema supplies a separate declaration for an endpoint
// that cannot parse nested alternatives. Keep the exact negotiated action,
// operation, key, coordinate and continuation limits. Only the relationships
// between fields move to a description. ValidateComputerCommand still checks
// those relationships on the original state before any operation is sent.
func PortableComputerSchema(schema llm.ToolSchema) llm.ToolSchema {
	if schema.InputSchema == nil {
		return schema
	}
	schema.InputSchema = cloneComputerField(schema.InputSchema).(map[string]any)
	if schema.Name != ComputerName {
		return schema
	}
	props, _ := schema.InputSchema["properties"].(map[string]any)
	op, _ := props["op"].(map[string]any)
	if _, hasForms := op["anyOf"]; !hasForms {
		return schema
	}
	delete(op, "anyOf")
	fields, _ := op["properties"].(map[string]any)
	kind, _ := fields["kind"].(map[string]any)
	allowed := func(name string) bool {
		switch kinds := kind["enum"].(type) {
		case []string:
			return slices.Contains(kinds, name)
		case []any: // Already passed through a JSON decoder.
			return slices.Contains(kinds, any(name))
		}
		return false
	}
	description, _ := op["description"].(string)
	for _, form := range desktopForms {
		var choices []string
		for _, name := range form.kinds {
			if allowed(name) {
				choices = append(choices, name)
			}
		}
		if len(choices) == 0 {
			continue
		}
		description += " " + strings.Join(choices, "|") + "(" + strings.Join(form.fields, ",") + ")"
		switch choices[0] {
		case "press":
			description += " for a single key"
		case "hotkey":
			description += " for a chord"
		}
		description += "."
	}
	op["description"] = strings.TrimSpace(description)
	return schema
}

// Preserve native schema types, including integer coordinate limits and
// typed enum slices, as well as JSON-decoded forms of the same declaration.
func cloneComputerField(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, child := range v {
			out[name] = cloneComputerField(child)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(v))
		for i, child := range v {
			out[i] = cloneComputerField(child).(map[string]any)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = cloneComputerField(child)
		}
		return out
	case []string:
		return slices.Clone(v)
	case []bool:
		return slices.Clone(v)
	default:
		return value
	}
}
