package agent

import (
	"bytes"
	"encoding/json"
	"slices"

	strict "github.com/go-json-experiment/json"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// The rejected operation lives only in this stack frame. A correction may
// supply one missing or invalid argument, preserving every other value, or
// finish. Never echo provider arguments, UI labels or text in diagnostics.
type desktopRepair struct {
	kind, field string
	op          map[string]json.RawMessage
}

func desktopProposal(raw json.RawMessage) (map[string]json.RawMessage, string, string) {
	var fields map[string]json.RawMessage
	if len(raw) > protocol.MaxBytes || strict.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, "", "shape"
	}
	var action string
	if json.Unmarshal(fields["action"], &action) != nil {
		return nil, "", "action"
	}
	if fields["observation"] != nil {
		return nil, "", "binding"
	}
	if (action == "watch" || action == "observe") && len(fields) > 1 {
		return nil, "", "extra_fields"
	}
	if action == "finish" && len(fields) == 2 && fields["text"] != nil {
		return nil, "finish", ""
	}
	if action != "act" {
		return nil, "", "action"
	}
	var op map[string]json.RawMessage
	var kind string
	if strict.Unmarshal(fields["op"], &op) != nil || json.Unmarshal(op["kind"], &kind) != nil || kind == "finish" {
		return nil, "", "shape"
	}
	if op["frame_id"] != nil {
		return nil, "", "binding"
	}
	if len(fields) != 2 {
		return nil, "", "extra_fields"
	}
	return op, kind, ""
}

// Diagnose only after normal binding or validation has rejected a single
// proposal. The returned category and any field name are from fixed sets.
func desktopIssue(raw json.RawMessage, s tools.ComputerState, reason string) (string, *desktopRepair) {
	op, kind, code := desktopProposal(raw)
	if code != "" {
		return code, nil
	}
	if kind == "finish" {
		return "finish", nil
	}
	if s.PointerFallback && (kind == "hotkey" || kind == "press") {
		return "key_unavailable", nil
	}
	required := tools.DesktopOperationFields(kind)
	if !s.HasOperation(kind) || len(required) == 0 {
		return "scope", nil
	}
	if op["ref"] != nil && (kind != "invoke" || reason == "binding") {
		return "binding", nil
	}
	for field := range op {
		if field != "kind" && !slices.Contains(required, field) {
			return "extra_fields", nil
		}
	}
	var bad string
	for _, field := range required {
		value := op[field]
		category := ""
		switch {
		case value == nil:
			category = "missing_argument"
		case string(value) == "null":
			return "invalid_argument", nil
		case field == "key":
			var key string
			if json.Unmarshal(value, &key) != nil || !slices.Contains(s.Keys(kind), key) {
				return "key_unavailable", nil
			}
		case field == "ref":
			return "binding", nil
		case field == "text":
			return "invalid_argument", nil
		case field == "direction":
			if string(value) != `"up"` && string(value) != `"down"` {
				category = "invalid_argument"
			}
		case field == "steps":
			var n int
			if json.Unmarshal(value, &n) != nil || n < 1 || n > 5 {
				category = "invalid_argument"
			}
		default:
			var n int
			limit := s.View.TargetWidth
			if field == "y" || field == "to_y" {
				limit = s.View.TargetHeight
			}
			if json.Unmarshal(value, &n) != nil || n < 0 || n >= limit {
				category = "invalid_coordinates"
			}
		}
		if category != "" {
			if bad != "" {
				return reason, nil // Several unknowns cannot be repaired safely.
			}
			bad, reason = field, category
		}
	}
	if bad == "" || s.Phase != "react" || !s.Visual || !slices.Contains(s.Actions, "act") ||
		s.Receipt != "" && s.Receipt != "verified" || s.View.Observation == "" || s.View.Frame == "" {
		return reason, nil
	}
	delete(op, bad)
	return reason, &desktopRepair{kind: kind, field: bad, op: op}
}

func (r *desktopRepair) accepts(resp llm.Response) bool {
	calls := resp.Message.ToolCalls()
	if resp.StopReason != llm.StopToolUse || len(calls) != 1 || calls[0].Name != tools.ComputerName ||
		calls[0].ID == "" || calls[0].InputInvalid {
		return false
	}
	op, kind, code := desktopProposal(calls[0].Input)
	if code != "" {
		return false
	}
	if kind == "finish" {
		return true
	}
	if kind != r.kind || op[r.field] == nil || len(op) != len(r.op)+1 {
		return false
	}
	for field, raw := range r.op {
		if !bytes.Equal(raw, op[field]) {
			return false
		}
	}
	// Ordinary binding and protocol checks still run on this exact input.
	return true
}
