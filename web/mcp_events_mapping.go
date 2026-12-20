package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/mcpclient"
)

// Only the public occurrence fields can become workflow inputs. In particular
// the transport's cursor and correlation metadata never reach the workflow.
func eventPointer(path string) ([]string, error) {
	if !strings.HasPrefix(path, "/") || len(path) > 2048 {
		return nil, fmt.Errorf("invalid JSON Pointer")
	}
	parts := strings.Split(path[1:], "/")
	if len(parts) > 64 {
		return nil, fmt.Errorf("JSON Pointer too deep")
	}
	for i, part := range parts {
		for j := 0; j < len(part); j++ {
			if part[j] == '~' {
				j++
				if j == len(part) || (part[j] != '0' && part[j] != '1') {
					return nil, fmt.Errorf("invalid JSON Pointer escape")
				}
			}
		}
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
	}
	switch parts[0] {
	case "data":
	case "name", "eventId", "timestamp":
		if len(parts) == 1 {
			break
		}
		fallthrough
	default:
		return nil, fmt.Errorf("field is outside the event payload")
	}
	return parts, nil
}

func validateMCPEventMapping(d af.Definition, mapping map[string]string) error {
	known := make(map[string]bool, len(d.Inputs))
	for _, input := range d.Inputs {
		known[input.Key] = true
		if input.Required && input.Default == "" && mapping[input.Key] == "" {
			return &eventFieldError{input.Key, "required input has no mapping"}
		}
	}
	for key, path := range mapping {
		if !known[key] {
			return &eventFieldError{"", "unknown workflow input"}
		}
		if _, err := eventPointer(path); err != nil {
			return &eventFieldError{key, err.Error()}
		}
	}
	return nil
}

func eventValue(root any, parts []string) (any, bool) {
	for _, part := range parts {
		switch v := root.(type) {
		case map[string]any:
			var ok bool
			root, ok = v[part]
			if !ok {
				return nil, false
			}
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(v) || strconv.Itoa(index) != part {
				return nil, false
			}
			root = v[index]
		default:
			return nil, false
		}
	}
	return root, true
}

// The durable error record only contains a configured workflow key. The
// event payload and any rejected value stay out of history and logs.
type eventFieldError struct{ key, detail string }

func (e *eventFieldError) Error() string {
	if e.key == "" {
		return e.detail
	}
	return e.key + ": " + e.detail
}
func eventMappingFailureReason(err error) string {
	var field *eventFieldError
	if errors.As(err, &field) && field.key != "" {
		return "invalid_workflow_input/" + field.key
	}
	return "invalid_workflow_input"
}

// Simple property schemas can rule out incompatible mappings at configuration
// time. Compositions, references and unconstrained values are checked when
// the actual event arrives.
func checkEventMappingSchema(d af.Definition, mapping map[string]string, raw json.RawMessage) error {
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil
	}
	for _, input := range d.Inputs {
		path, ok := mapping[input.Key]
		if !ok {
			continue
		}
		parts, err := eventPointer(path)
		if err != nil {
			return &eventFieldError{input.Key, err.Error()}
		}
		kind := "string"
		if parts[0] == "data" {
			node := schema
			for _, part := range parts[1:] {
				if node["type"] == "array" {
					i, err := strconv.Atoi(part)
					if err != nil || i < 0 || strconv.Itoa(i) != part {
						return &eventFieldError{input.Key, "invalid array index"}
					}
					if _, tuple := node["prefixItems"]; tuple {
						node = nil
						break
					}
					node, _ = node["items"].(map[string]any)
				} else {
					properties, _ := node["properties"].(map[string]any)
					next, present := properties[part]
					if additional, closed := node["additionalProperties"].(bool); closed && !additional && !present && node["patternProperties"] == nil {
						return &eventFieldError{input.Key, "undeclared property"}
					}
					node, _ = next.(map[string]any)
				}
			}
			kind, _ = node["type"].(string)
		}
		expected := input.Type
		if expected == "" || expected == "select" || expected == "text" {
			expected = "string"
		}
		// Schema "number" can deliver an integer; the concrete value decides.
		numeric := (kind == "number" || kind == "integer") && (expected == "number" || expected == "integer")
		if kind != "" && kind != expected && !numeric {
			return &eventFieldError{input.Key, "incompatible schema"}
		}
	}
	return nil
}

func mapMCPEventInputs(d af.Definition, mapping map[string]string, frame mcpclient.EventFrame) (map[string]string, error) {
	if err := validateMCPEventMapping(d, mapping); err != nil {
		return nil, err
	}
	var data map[string]any
	decoder := json.NewDecoder(bytes.NewReader(frame.Data))
	decoder.UseNumber()
	if !json.Valid(frame.Data) || decoder.Decode(&data) != nil || data == nil {
		return nil, fmt.Errorf("event data must be a JSON object")
	}
	root := map[string]any{"eventId": frame.EventID, "name": frame.Name, "timestamp": frame.Timestamp, "data": data}
	result := make(map[string]any, len(mapping))
	for _, input := range d.Inputs {
		path, ok := mapping[input.Key]
		if !ok {
			continue
		}
		parts, _ := eventPointer(path)
		value, found := eventValue(root, parts)
		if !found {
			if input.Required && input.Default == "" {
				return nil, &eventFieldError{input.Key, "required field is missing"}
			}
			continue
		}
		if value == nil {
			return nil, &eventFieldError{input.Key, "null event value"}
		}
		var matches bool
		switch input.Type {
		case "", "text", "select":
			_, matches = value.(string)
		case "boolean":
			_, matches = value.(bool)
		case "number", "integer":
			_, matches = value.(json.Number)
		case "array":
			_, matches = value.([]any)
		case "object":
			_, matches = value.(map[string]any)
		}
		if !matches {
			return nil, &eventFieldError{input.Key, "incompatible event type"}
		}
		result[input.Key] = value
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	inputs, err := af.DecodeInputs(d, raw)
	if err == nil {
		return inputs, nil
	}
	// Normalize with the complete published definition first (including its
	// total size limit). If it rejected a field-specific constraint, identify
	// the key using the same decoder without exposing the rejected value.
	for _, input := range d.Inputs {
		field := map[string]any{}
		if value, ok := result[input.Key]; ok {
			field[input.Key] = value
		}
		data, _ := json.Marshal(field)
		if _, e := af.DecodeInputs(af.Definition{Inputs: []af.Input{input}}, data); e != nil {
			return nil, &eventFieldError{input.Key, "value rejected by workflow input"}
		}
	}
	return nil, &eventFieldError{"", "workflow inputs rejected"}
}
