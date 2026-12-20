package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	strict "github.com/go-json-experiment/json"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
)

// A decision can only accept the host's immutable literal plan with an
// explicit transfer, or finish without changing the desktop.
func literalDecisionSchema(s ComputerState) llm.ToolSchema {
	description := "Exact source value for transfer. No added prefix. Short reason for finish."
	if width := TransferDigits(s.Goal); width > 0 {
		description = fmt.Sprintf("transfer: exactly %d ASCII digits as a string, no label, prefix or whitespace. finish: short blocker.", width)
	}
	obj := object([]string{"action", "text"}, map[string]any{
		"action": map[string]any{"type": "string", "enum": []string{"transfer", "finish"}},
		"text":   map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": description},
	})
	obj["additionalProperties"] = false
	return llm.ToolSchema{Name: ComputerName, Description: "One decision on the selected transfer plan.", InputSchema: obj}
}

var transferDigits = regexp.MustCompile(`(?i)(?:([零一二三四五六七八九十两百0-9]+)\s*位(?:数|的数|的编号)|\b([0-9]+|one|two|three|four|five|six|seven|eight|nine|ten)[ -]digits?\b)`)
var digitValue = regexp.MustCompile(`^[0-9]+$`)

// TransferDigits is the exact length explicitly specified for the source.
// A missing constraint is zero. Conflicting or unsupported counts disable
// the shortcut rather than authorizing a guessed length.
func TransferDigits(goal string) int {
	width := 0
	for _, m := range transferDigits.FindAllStringSubmatch(strings.ToLower(goal), -1) {
		v := m[1] + m[2]
		n, err := strconv.Atoi(v)
		if err != nil {
			if v == "两" {
				v = "二"
			}
			for i, word := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"} {
				if v == word || v == string([]rune("一二三四五六七八九十")[i]) {
					n = i + 1
					break
				}
			}
		}
		if n < 1 || n > 128 || width > 0 && n != width {
			return -1
		}
		width = n
	}
	return width
}

// PrepareLiteralDecision checks a single proposal before the ordinary
// ref binding, review, admission and device gates. It never invokes a tool.
// Code is a closed category, not a fragment of provider output.
func PrepareLiteralDecision(raw json.RawMessage, st ComputerState) (canonical json.RawMessage, normalized bool, code string) {
	app, plan, ok := LiteralTransferPlan(st)
	if !ok || len(raw) > protocol.MaxBytes {
		return nil, false, "scope"
	}
	var body map[string]json.RawMessage
	if strict.Unmarshal(raw, &body) != nil || body == nil {
		return nil, false, "shape"
	}
	var verb string
	if json.Unmarshal(body["action"], &verb) != nil {
		return nil, false, "action"
	}
	switch verb {
	case "finish":
		if len(body) != 2 || body["text"] == nil {
			return nil, false, "finish"
		}
		return raw, false, ""
	case "transfer":
	default:
		return nil, false, "action"
	}
	for key := range body {
		if key != "action" && key != "text" {
			return nil, false, "extra_fields"
		}
	}
	v := bytes.TrimSpace(body["text"])
	if len(v) == 0 || bytes.Equal(v, []byte("null")) {
		return nil, false, "missing_value"
	}
	var text string
	width := TransferDigits(st.Goal)
	if v[0] == '"' {
		if json.Unmarshal(v, &text) != nil {
			return nil, false, "shape"
		}
	} else if width > 0 && digitValue.Match(v) && len(v) == width {
		// The exact ASCII representation is preserved. No float conversions,
		// padding, rounding, or extraction of digits from arbitrary prose.
		text = string(v)
		normalized = true
	} else {
		return nil, false, "value_type"
	}
	if width < 0 || width > 0 && (len(text) != width || !digitValue.MatchString(text)) {
		return nil, false, "value_format"
	}
	if !plan.Matches(st.Goal, text) {
		return nil, false, "value_policy"
	}
	b, err := json.Marshal(ComputerRequest{Action: "switch_app", App: app, Transfer: &plan, Text: text})
	if err != nil {
		return nil, false, "shape"
	}
	return b, normalized, ""
}

// CanonicalComputerKey is deliberately narrower than a JSON fixer. Only
// case of an explicit ASCII key can change. Extra fields still go through
// the original strict decoder and old refs never become valid again.
func CanonicalComputerKey(raw json.RawMessage, s ComputerState) (json.RawMessage, bool) {
	if s.View == nil || !s.Realtime || len(raw) > protocol.MaxBytes || !bytes.Contains(raw, []byte(`"key"`)) {
		return raw, false
	}
	var body map[string]json.RawMessage
	if strict.Unmarshal(raw, &body) != nil || string(body["action"]) != `"act"` {
		return raw, false
	}
	change := func(data json.RawMessage) (json.RawMessage, bool) {
		var op map[string]json.RawMessage
		if strict.Unmarshal(data, &op) != nil || !(string(op["kind"]) == `"press"` || string(op["kind"]) == `"hotkey"`) {
			return data, false
		}
		var key string
		if json.Unmarshal(op["key"], &key) != nil || strings.ToLower(key) == key {
			return data, false
		}
		for _, c := range key {
			if c > 127 {
				return data, false
			}
		}
		lower := strings.ToLower(key)
		var kind string
		if json.Unmarshal(op["kind"], &kind) != nil || !slices.Contains(s.Keys(kind), lower) {
			return data, false
		}
		op["key"], _ = json.Marshal(lower)
		b, e := json.Marshal(op)
		if e != nil {
			return data, false
		}
		return b, true
	}
	next, changed := change(body["op"])
	if changed {
		body["op"] = next
	}
	if data, ok := body["then"]; ok {
		var list []json.RawMessage
		if strict.Unmarshal(data, &list) != nil || len(list) < 1 || len(list) > 3 {
			return raw, false
		}
		thenChanged := false
		for i, v := range list {
			if nv, ok := change(v); ok {
				thenChanged = true
				list[i] = nv
			}
		}
		if thenChanged {
			body["then"], _ = json.Marshal(list)
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	b, err := json.Marshal(body)
	if err != nil {
		return raw, false
	}
	return b, true
}
