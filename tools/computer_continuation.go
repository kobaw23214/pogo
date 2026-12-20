package tools

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	strict "github.com/go-json-experiment/json"
	"github.com/yosukeno/pogo/computeruse/protocol"
)

// Conservative opt-out for compound actions. Do not infer authority to
// submit from an input-only goal or a later operator correction.
var singleTextOnly = regexp.MustCompile(`(?i)(只需|只要|仅需|仅|只|光)\s*(替换|输入|填写|填入|键入|写入|打字)|(?:不要|别|不必|不许|勿|禁止|无需|不再|不可|不能|不).{0,10}(?:回车|按键|提交|确认|发送|换行|跳转|切换焦点|制表|enter\b|tab\b)|\b(?:only|just)\s+(?:type|fill|enter|write)\b|\b(?:do not|don't|never|without|no)\b.{0,28}\b(?:enter|tab|submit|submitting|send|sending|confirm|press|pressing)\b`)

// A type + key proposal is two separately reviewed operations. It cannot
// carry a second target, key chord, new text, coordinates, or report flag.
func (s ComputerState) CanFollowText() bool {
	return s.FullDesktop && s.ExtendedKeyboard && s.Realtime && s.Visual &&
		s.Phase == "react" && s.View != nil && s.View.DesktopField && s.Remaining >= 4 &&
		slices.Contains(s.Actions, "act") && s.HasOperation("type") && s.HasOperation("press") &&
		!singleTextOnly.MatchString(s.Goal) && !slices.ContainsFunc(s.Corrections, singleTextOnly.MatchString)
}

func (r ComputerRequest) IsTextFollowup() bool {
	if r.Action != "act" || r.Op == nil || r.Op.Kind != "type" || r.Op.Ref != protocol.KeyboardRef ||
		len(r.Then) != 1 || r.ReportAfter || r.Transfer != nil {
		return false
	}
	s := r.Then[0]
	return s.Kind == "press" && s.Ref == protocol.KeyboardRef && s.Text == "" && followKey(s.Key)
}

func followKey(k string) bool { return k == "enter" || k == "tab" }

func expandTextFollowup(raw json.RawMessage) ([]ComputerStep, bool) {
	var items []map[string]string
	if strict.Unmarshal(raw, &items) != nil || len(items) != 1 || len(items[0]) != 2 || items[0]["kind"] != "press" {
		return nil, false
	}
	k := strings.ToLower(items[0]["key"])
	if !followKey(k) || len(k) != len(items[0]["key"]) {
		return nil, false
	}
	return []ComputerStep{{Kind: "press", Key: k, Ref: protocol.KeyboardRef}}, true
}

func (s ComputerState) addDesktopContinuation(props map[string]any) {
	if !s.CanFollowText() {
		return
	}
	item := object([]string{"kind", "key"}, map[string]any{"kind": map[string]any{"type": "string", "enum": []string{"press"}}, "key": map[string]any{"type": "string", "enum": []string{"enter", "tab"}}})
	item["additionalProperties"] = false
	props["then"] = map[string]any{"type": "array", "minItems": 1, "maxItems": 1, "items": item,
		"description": "Only after verified type, if requested."}
}
