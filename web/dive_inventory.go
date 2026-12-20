package web

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
)

// Only a direct request to identify *open* views grants this scope. A
// general screenshot, a folder's contents, or an instruction in the image
// must not reveal titles behind the foreground. Never infer a different
// scope from the correction, a generated answer, or a control label.
var (
	inventoryDecline        = regexp.MustCompile("(?i)[“”‘’「」\x22\x60]|别看|不要|不用|不许|无需|忽略|不包括|排除|除了|只看|仅看|假如|如果|比如|举例|翻译|解释|如何|为什么|怎么|是不是应该|关闭|删除|创建|发送|保存|\\b(?:without|except|never|don't|do not|if|translate|explain|only|why|should|close|delete)\\b")
	inventoryEnglishRequest = regexp.MustCompile(`^(?:please |(?:can|could|would) you (?:please )?)?(?:what|which|how many|count|list|show|tell|read|check|name|give|provide)\b`)
	inventoryEnglishWord    = regexp.MustCompile(`\b(?:what|which|how|many|count|list|show|tell|read|check|name|give|provide|a|number|titles?|names?|of|me|my|the|this|on|in|all|is|are|i|do|have|currently|now|right|current|open|folders?|windows?|tabs?|and|or|desktop|virtual|including|minimized|covered|hidden|please|can|could|would|you)\b|[\s,&/]`)
	inventoryNoun           = regexp.MustCompile(`文件夹|文件夾|資料夾|窗口|[视視]窗|标签页?|標籤頁?|分頁`)
	inventoryOpen           = regexp.MustCompile(`已[经經]?打?[开開]了?|打?[开開](?:了|[着著]|的)`)
	inventoryQuery          = regexp.MustCompile(`哪些|哪?[几幾]|多少|什么|什麼|名字|名[称稱]?|[标標][题題]|[数數]量|清[单單]|列表|看一下|看下|看看|查看|检查|檢查|查一下|确认一下|核对一下|列[出举舉]|列一下|[显顯]示|告诉我|告訴我|[读讀]出|[数數]一[数數下]|是不是|有没有|多不多`)
	inventoryModifier       = regexp.MustCompile(`然后|接着|帮我|幫我|请问|請問|麻烦|麻煩|能否|能不能|可以|目前|现在|現在|当前|當前|虚拟桌面|虛擬桌面|桌面|电脑|電腦|总共|一共|分别|所有|全部|很多|好几|以及|包括|包含|被?遮[挡擋住]|最小化的|[请請你您我啊嗯呃那这這台上下还還都是的有个個扇和与與及或吗嗎呢吧,，、/再]`)
	inventoryClick          = regexp.MustCompile(`(?:[点點单單][击擊](?:一[下次])?|[点點]一[下次]|[点點][开開]|\bclick\b)`)
)

func requestedInventory(prompt string, click bool) string {
	if prompt == "" || utf8.RuneCountInString(prompt) > 512 || inventoryDecline.MatchString(prompt) {
		return ""
	}
	s := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	s = strings.TrimRight(s, " ？?！!。.,，")
	if click {
		matches := inventoryClick.FindAllStringIndex(s, 2)
		if len(matches) != 1 {
			return ""
		}
		s = strings.TrimLeft(s[matches[0][1]:], " ,，")
		// A target may follow the verb. Only the final inspection
		// clause can authorize the separate inventory.
		if i := strings.LastIndexAny(s, ",，。"); i >= 0 {
			s = strings.TrimLeft(s[i:], " ,，。")
		}
	} else if inventoryClick.MatchString(s) {
		return ""
	}
	if !strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		if click {
			if i := strings.LastIndex(s, " and "); i >= 0 {
				s = s[i+5:]
			}
		}
		if !inventoryEnglishRequest.MatchString(s) || !strings.Contains(s, "open") || inventoryEnglishWord.ReplaceAllString(s, "") != "" {
			return ""
		}
		switch {
		case strings.Contains(s, "folder") && !strings.Contains(s, "window"):
			return "folders"
		case strings.Contains(s, "tab"):
			return "tabs"
		case strings.Contains(s, "window"):
			return "windows"
		}
		return ""
	}
	s = strings.ReplaceAll(s, " ", "")
	if !inventoryOpen.MatchString(s) || !inventoryQuery.MatchString(s) || !inventoryNoun.MatchString(s) {
		return ""
	}
	rest := inventoryNoun.ReplaceAllString(s, "")
	rest = inventoryOpen.ReplaceAllString(rest, "")
	rest = inventoryQuery.ReplaceAllString(rest, "")
	if inventoryModifier.ReplaceAllString(rest, "") != "" {
		return ""
	}
	if strings.Contains(s, "文件夹") || strings.Contains(s, "文件夾") || strings.Contains(s, "資料夾") {
		return "folders"
	}
	if strings.Contains(s, "标签") || strings.Contains(s, "標籤") || strings.Contains(s, "分頁") {
		return "tabs"
	}
	return "windows"
}

type inventoryRow struct {
	group, tab          int
	minimized, selected bool
	label               string
}
type desktopInventory struct {
	frame    string
	scope    string
	complete bool
	groups   int
	rows     []inventoryRow
}

func inventoryNumber(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 48 || strconv.Itoa(n) != s {
		return -1
	}
	return n
}

func readInventory(scope, frame string, nodes []protocol.Node) desktopInventory {
	empty := desktopInventory{scope: scope, frame: frame}
	if scope == "" || frame == "" {
		return empty
	}
	var header string
	var slots [48]string
	seen := 0
	for _, n := range nodes {
		if n.Ref != "inventory" && !strings.HasPrefix(n.Ref, "inventory_") {
			continue
		}
		if n.Role != "Text" || n.Name == "" || n.State != "" || n.Parent != "" || len(n.Actions)+len(n.Bounds) != 0 {
			return empty
		}
		if n.Ref == "inventory" {
			if header != "" {
				return empty
			}
			header = n.Name
			continue
		}
		id := inventoryNumber(strings.TrimPrefix(n.Ref, "inventory_"))
		if id < 1 || slots[id-1] != "" {
			return empty
		}
		slots[id-1] = n.Name
		seen++
	}
	fields := strings.Split(header, ":")
	if len(fields) != 4 || fields[0] != scope || fields[1] != "complete" && fields[1] != "partial" || inventoryNumber(fields[3]) != seen {
		return empty
	}
	result := desktopInventory{frame: frame, scope: scope, complete: fields[1] == "complete"}
	selected, tab := 0, -1
	var minimized bool
	for _, raw := range slots[:seen] {
		parts := strings.SplitN(raw, ":", 5)
		if len(parts) != 5 || (parts[2] != "0" && parts[2] != "1") || (parts[3] != "0" && parts[3] != "1") {
			return empty
		}
		r := inventoryRow{inventoryNumber(parts[0]), inventoryNumber(parts[1]), parts[2] == "1", parts[3] == "1", desktopLabel(parts[4])}
		if r.label == "" || utf8.RuneCountInString(r.label) > 48 || strings.Contains(r.label, "…") || strings.Contains(r.label, "...") || strings.ContainsAny(r.label, "\u2028\u2029") {
			return empty
		}
		if r.group == result.groups+1 {
			if tab > 0 && selected != 1 {
				return empty
			}
			result.groups++
			minimized = r.minimized
			selected, tab = 0, 0
			if r.tab == 0 && scope == "tabs" && !r.selected {
				result.rows = append(result.rows, r)
				continue
			}
		} else if r.group != result.groups || tab < 1 || minimized != r.minimized {
			return empty
		}
		if r.tab != tab+1 || scope == "windows" && r.tab != 1 {
			return empty
		}
		tab = r.tab
		if r.selected {
			selected++
		}
		result.rows = append(result.rows, r)
	}
	if tab > 0 && selected != 1 || result.groups != inventoryNumber(fields[2]) {
		return empty
	}
	return result
}

func (inv desktopInventory) answer(zh bool) string {
	var out strings.Builder
	count := len(inv.rows)
	for _, r := range inv.rows {
		if r.tab == 0 {
			count--
		}
	}
	if !inv.complete {
		if zh {
			out.WriteString("只核实了部分窗口，无法确认完整清单。")
		} else {
			out.WriteString("The complete list could not be verified. ")
		}
		if len(inv.rows) == 0 {
			if zh {
				return "当前没有取得可核实的完整清单，无法确认数量和名称。"
			}
			return "I couldn't verify the count or names."
		}
	}
	if zh {
		switch inv.scope {
		case "folders":
			fmt.Fprintf(&out, "核实到 %d 个文件夹窗口，共 %d 个文件夹视图。", inv.groups, count)
		case "tabs":
			fmt.Fprintf(&out, "核实到 %d 个窗口，共 %d 个标签页。", inv.groups, count)
		default:
			fmt.Fprintf(&out, "核实到 %d 个窗口。", inv.groups)
		}
	} else {
		fmt.Fprintf(&out, "Verified %d windows", inv.groups)
		if inv.scope != "windows" {
			fmt.Fprintf(&out, " with %d %s", count, inv.scope)
		}
		out.WriteString(".")
	}
	for i, r := range inv.rows {
		if i == 0 || inv.rows[i-1].group != r.group {
			fmt.Fprintf(&out, "\n- %d. ", r.group)
			if r.minimized {
				if zh {
					out.WriteString("（已最小化）")
				} else {
					out.WriteString("(Minimized) ")
				}
			}
		} else {
			out.WriteString(" · ")
		}
		// Escape untrusted UI names before they reach any Markdown surface.
		for _, ch := range r.label {
			if strings.ContainsRune("\\`*_[]()<>!~|#&", ch) {
				out.WriteRune('\\')
			}
			out.WriteRune(ch)
		}
		if r.selected && (r.tab > 1 || i+1 < len(inv.rows) && inv.rows[i+1].group == r.group) {
			if zh {
				out.WriteString("（当前）")
			} else {
				out.WriteString(" (selected)")
			}
		}
	}
	return out.String()
}

// Retain only a verified read result on a malformed proposal. There is no
// second model request and no permission to send any input. The failed
// action remains eligible for an explicit position clarification.
func (t *computerTask) InventoryAfterRejection(st tools.ComputerState) string {
	if !t.authorized() {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.oneClick() || t.clickAttempted || !t.inventory.complete || t.live.final ||
		t.live.inflight != nil || t.live.hold != nil || st.LastCall != t.callID ||
		!t.inventoryCurrentLocked(st) {
		return ""
	}
	t.live.proposedOutcome = "failed"
	zh := strings.ContainsFunc(st.Goal+st.ReferenceGoal, func(r rune) bool { return unicode.Is(unicode.Han, r) })
	message := "The click did not pass validation and was not sent. "
	if zh {
		message = "点击指令未通过校验，未发送。"
	}
	return message + t.inventory.answer(zh)
}

func (t *computerTask) inventoryCurrentLocked(st tools.ComputerState) bool {
	return st.InventoryScope != "" && st.InventoryScope == t.inventory.scope &&
		st.View != nil && st.View == t.workspace.view && t.image != nil && t.inventory.frame == t.image.ImageRef &&
		t.live.cancelModel != nil && !t.obsoleteLocked() && t.ctx.Err() == nil && t.lease != nil &&
		st.ViewRevision == t.lease.ViewRevision()
}

// Verify after the model decision and before publication. The model cannot
// set this condition, supply labels, or elevate a count into a complete list.
func (t *computerTask) VerifyViewInventory(st tools.ComputerState, outcome string) (string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	inv := t.inventory
	zh := strings.ContainsFunc(st.Goal+st.ReferenceGoal, func(r rune) bool { return unicode.Is(unicode.Han, r) })
	if !t.inventoryCurrentLocked(st) {
		return desktopInventory{}.answer(zh), "uncertain"
	}
	answer := inv.answer(zh)
	if st.OneClick() {
		if !t.clickAttempted || t.live.lastAction != "verified" {
			if zh {
				answer = "未核实目标点击，请补充目标位置。" + answer
			} else {
				answer = "The click is unverified. Please specify the target. " + answer
			}
			if outcome != "failed" {
				outcome = "needs_target"
			}
		} else if !inv.complete {
			if outcome != "failed" {
				outcome = "needs_target"
			}
		} else if outcome != "completed" {
			if zh {
				answer += "\n\n已取得清单，但尚不能确认点中了指定目标。"
			} else {
				answer += "\n\nThe click target is still unconfirmed."
			}
		}
	}
	return answer, outcome
}
