package tools

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	strict "github.com/go-json-experiment/json"
	"github.com/yosukeno/pogo/computeruse/protocol"
)

// Keep the model's required arguments and the correction checker in sync.
// The wire protocol has separate mandatory host bindings (frame or ref).
var desktopForms = []struct{ kinds, fields []string }{
	{[]string{"click", "double_click", "move", "right_click"}, []string{"x", "y"}},
	{[]string{"drag"}, []string{"x", "y", "to_x", "to_y"}},
	{[]string{"wheel"}, []string{"x", "y", "steps", "direction"}},
	{[]string{"invoke"}, []string{"ref"}},
	{[]string{"type", "insert"}, []string{"text"}},
	{[]string{"hotkey"}, []string{"key"}},
	{[]string{"press"}, []string{"key"}},
}

func DesktopOperationFields(kind string) []string {
	for _, form := range desktopForms {
		if slices.Contains(form.kinds, kind) {
			return slices.Clone(form.fields)
		}
	}
	return nil
}

// Keep simple properties for providers reading only the common schema.
// Nested alternatives constrain each kind to its own arguments and keys.
// The server still validates every call independently before dispatch.
func (s ComputerState) desktopOperationSchema(op map[string]any) {
	common := op["properties"].(map[string]any)
	var variants []map[string]any
	for _, form := range desktopForms {
		var kinds []string
		for _, kind := range form.kinds {
			if s.HasOperation(kind) {
				kinds = append(kinds, kind)
			}
		}
		if len(kinds) == 0 {
			continue
		}
		// Some providers validate each alternative in isolation. Repeat
		// every required property with its type and negotiated limits.
		fields := map[string]any{"kind": map[string]any{"type": "string", "enum": kinds}}
		for _, name := range form.fields {
			if name == "key" {
				fields[name] = map[string]any{"type": "string", "enum": s.Keys(kinds[0])}
			} else {
				fields[name] = common[name]
			}
		}
		variant := object(append([]string{"kind"}, form.fields...), fields)
		variant["additionalProperties"] = false
		variants = append(variants, variant)
	}
	if len(variants) == 1 {
		// A single closed form needs neither a union nor a fallback.
		// Keep every required field, including the exact key set.
		op["properties"] = variants[0]["properties"]
		op["required"] = variants[0]["required"]
	} else if len(variants) > 1 {
		op["anyOf"] = variants
	}
}

var integralPixel = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})(?:\.0+)?$`)

// CanonicalDesktopProposal accepts only lossless spellings of a single
// proposed operation. It grants no capability: the result must go through
// binding, command validation and ordinary tool review. Never clamp pixels,
// drop conflicting fields, rewrite literal text, or repair a sequence here.
func CanonicalDesktopProposal(raw json.RawMessage, s ComputerState) (json.RawMessage, bool) {
	if !s.FullDesktop || !s.Realtime || !s.Visual || s.Phase != "react" || s.View == nil ||
		!slices.Contains(s.Actions, "act") || len(raw) > protocol.MaxBytes {
		return raw, false
	}
	var body, op map[string]json.RawMessage
	var kind string
	if strict.Unmarshal(raw, &body) != nil {
		return raw, false
	}
	// Providers sometimes supply an empty unused field on a read. Never
	// erase a populated operation or promote a read to a write.
	if a := string(body["action"]); (a == `"observe"` || a == `"watch"`) && len(body) == 2 &&
		(string(body["op"]) == "{}" || string(body["op"]) == "null" || string(body["text"]) == `""`) {
		return json.RawMessage(`{"action":` + a + `}`), true
	}
	if string(body["action"]) != `"act"` ||
		len(body) != 2 && (len(body) != 3 || body["text"] == nil) ||
		strict.Unmarshal(body["op"], &op) != nil || json.Unmarshal(op["kind"], &kind) != nil || !s.HasOperation(kind) {
		return raw, false
	}
	changed := false
	switch kind {
	case "press", "hotkey":
		var key string
		if json.Unmarshal(op["key"], &key) != nil || len(key) > 48 || key == "" {
			return raw, false
		}
		// Only ASCII key names without control characters. A chord's exact
		// modifier set must stay intact, even for an incorrect kind tag.
		for _, c := range key {
			if c < ' ' || c > '~' {
				return raw, false
			}
		}
		parts := strings.Split(strings.ToLower(key), "+")
		for i, p := range parts {
			// Accept common names, but never add or drop a modifier or
			// infer a character from a layout-dependent virtual key.
			part := strings.TrimSpace(p)
			switch part {
			case "control":
				part = "ctrl"
			case "windows", "winkey":
				part = "win"
			case "esc":
				part = "escape"
			case "return":
				part = "enter"
			case "spacebar":
				part = "space"
			case "pgup", "page up":
				part = "pageup"
			case "pgdn", "page down":
				part = "pagedown"
			case "arrowup":
				part = "up"
			case "arrowdown":
				part = "down"
			case "arrowleft":
				part = "left"
			case "arrowright":
				part = "right"
			case "-":
				part = "minus"
			}
			parts[i] = part
		}
		if len(parts) == 3 && parts[0] == "shift" && (parts[1] == "ctrl" || parts[1] == "alt") {
			parts[0], parts[1] = parts[1], parts[0]
		}
		if len(parts) == 3 && parts[0] == "ctrl" && parts[1] == "" && parts[2] == "" {
			parts = []string{"ctrl", "plus"}
		}
		normal := strings.Join(parts, "+")
		expected := "press"
		if len(parts) > 1 {
			expected = "hotkey"
		}
		if !s.HasOperation(expected) || !slices.Contains(s.Keys(expected), normal) {
			return raw, false
		}
		if key != normal || kind != expected {
			op["kind"], _ = json.Marshal(expected)
			op["key"], _ = json.Marshal(normal)
			changed = true
		}
	case "type", "insert":
		// The text field also exists on finish. An unambiguous misplaced
		// literal can be moved without guessing, transforming or echoing it.
		if body["text"] != nil && op["text"] == nil {
			var text string
			if json.Unmarshal(body["text"], &text) == nil && validComputerString(text, 1024) {
				op["text"] = body["text"]
				delete(body, "text")
				changed = true
			}
		}
	case "click", "double_click", "right_click", "drag", "wheel", "move":
		for _, name := range DesktopOperationFields(kind) {
			value := op[name]
			if len(value) == 0 || name == "direction" {
				continue
			}
			digits := string(value)
			if value[0] == '"' && json.Unmarshal(value, &digits) != nil {
				continue
			}
			if match := integralPixel.FindStringSubmatch(digits); match != nil && match[1] != string(value) {
				op[name] = json.RawMessage(match[1])
				changed = true
			}
		}
	}
	if !changed {
		return raw, false
	}
	opData, err := json.Marshal(op)
	if err != nil {
		return raw, false
	}
	body["op"] = opData
	data, err := json.Marshal(body)
	if err != nil {
		return raw, false
	}
	return data, true
}
