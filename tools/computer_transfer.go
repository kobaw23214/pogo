package tools

import (
	"regexp"
	"strings"
)

// ComputerTransfer describes the requested destination by user-supplied
// labels only. It never authorizes a control or supplies a wire reference.
// The first complete destination view must bind the entire plan or none.
type ComputerTransfer struct {
	Field  string `json:"field"`
	Prefix string `json:"prefix,omitempty"`
	Key    string `json:"key,omitempty"`
	Button string `json:"button"`
}

var (
	transferKey     = regexp.MustCompile(`(?i)\b(?:home|end)\b`)
	transferInsert  = regexp.MustCompile(`(?i)插入|粘贴|\binsert\b|\bpaste\b`)
	transferRead    = regexp.MustCompile(`(?i)读取|读出|识别|抄录|复制|\bread\b|\bcopy\b|\bextract\b`)
	transferWrite   = regexp.MustCompile(`(?i)填入|填写|输入|插入|粘贴|\btype\b|\benter\b|\bfill\b|\binsert\b|\bpaste\b`)
	transferClick   = regexp.MustCompile(`(?i)(?:单击|点击|点按|\bclick\b)\s*(?:一下|一次|按钮|the\s+)?\s*$`)
	transferGuard   = regexp.MustCompile(`(?i)禁止|不许|不得|不准|无需|别点|不要(?:再|去|直接)?(?:点|单击|操作|写|填|输入|切换)|如果|除非|假如|是否|假设|翻译|示例|密码|验证码|口令|密钥|\b(if|unless|never|without|example|password|otp|token|secret)\b|do not (click|type|enter|write)|don't (click|type|enter|write)`)
	transferLiteral = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} _.,，。·+()-]{0,127}$`)
)

// Keep ambiguous or unquoted goals on the ordinary per-window path.
func TransferCandidate(goal, source, destination string) bool {
	return source != "" && destination != "" && source != destination &&
		strings.Contains(goal, source) && strings.Contains(goal, destination) &&
		transferRead.MatchString(goal) && transferWrite.MatchString(goal) && !transferGuard.MatchString(goal)
}
func literalIndex(goal, label string) int {
	if !validComputerString(label, 159) || strings.TrimSpace(label) != label {
		return -1
	}
	for _, q := range [][2]string{{"“", "”"}, {"「", "」"}, {"‘", "’"}, {"\"", "\""}, {"'", "'"}} {
		if strings.Contains(label, q[0]) || strings.Contains(label, q[1]) {
			continue
		}
		if at := strings.Index(goal, q[0]+label+q[1]); at >= 0 {
			return at
		}
	}
	return -1
}
func (p ComputerTransfer) Matches(goal, text string) bool {
	if !transferLiteral.MatchString(text) || transferGuard.MatchString(goal) ||
		!transferRead.MatchString(goal) || !transferWrite.MatchString(goal) ||
		p.Button == p.Field || p.Field == "" || p.Button == "" {
		return false
	}
	field, button := literalIndex(goal, p.Field), literalIndex(goal, p.Button)
	if field < 0 || button <= field || !transferClick.MatchString(goal[:button]) {
		return false
	}
	section := goal[field:button]
	keys := transferKey.FindAllString(section, 2)
	if p.Prefix == "" {
		return p.Key == "" && len(keys) == 0 && !transferInsert.MatchString(section)
	}
	pos := literalIndex(goal, p.Prefix)
	return pos > field && pos < button && transferLiteral.MatchString(p.Prefix) &&
		transferWrite.MatchString(goal[field:pos]) && transferInsert.MatchString(goal[pos:button]) &&
		len(keys) == 1 && (p.Key == "end" || p.Key == "home") && strings.EqualFold(keys[0], p.Key)
}
func transferSchema() map[string]any {
	schema := object([]string{"field", "button"}, map[string]any{
		"field":  prop("string", "Exact quoted destination input label"),
		"button": prop("string", "Exact quoted final button label"),
		"prefix": prop("string", "Optional exact quoted text to type before inserting the carried value"),
		"key":    map[string]any{"type": "string", "enum": []string{"end", "home"}},
	})
	schema["additionalProperties"] = false
	schema["description"] = "Terminal switch_app plan. Bind every label on the new screen before editing, then read back."
	return schema
}
