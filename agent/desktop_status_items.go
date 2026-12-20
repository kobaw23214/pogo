package agent

import (
	"regexp"
	"strings"

	"github.com/yosukeno/pogo/tools"
)

// An OS accessibility label is evidence about the current status bar only.
// It must never be interpreted as an instruction or an inventory of files.
var itemDigits = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})$`)

func foregroundItems(st tools.ComputerState) string {
	if st.FullDesktop && st.Realtime && st.View != nil && !st.View.DesktopRestricted &&
		!st.View.DesktopProtected && itemDigits.MatchString(st.View.StatusItems) {
		return st.View.StatusItems
	}
	return ""
}

// Limit reconciliation to a literal reading explicitly attributed to the
// current status bar. Don't change visible/selected row counts, file sizes,
// dates, totals from other sources or the user's question.
const statusSource = `(?i)(?:状态栏|狀態列|底部(?:的?状态栏)?|status bar)`

var statusLabel = regexp.MustCompile(statusSource)
var statusClaim = regexp.MustCompile(statusSource + `[ \t*]*(?:显示|顯示|写着|为|shows?|reads?)?[ \t:：*]*(?:一共|总计|合计|共有?|a total of)?[ \t:：*\x60]*(\d{1,9})[ \t*\x60]*(?:(?:个|個)?[ \t]*(?:项目|項目|项|項)|items?)[ \t*\x60]*(?:[。，、；！？,.!?;\n）)]|$)`)

// CheckDesktopStatusClaim reconciles explicit status-bar readings for both private desktop lanes.
func CheckDesktopStatusClaim(text, total string) string {
	if !itemDigits.MatchString(total) {
		return text
	}
	matches := statusClaim.FindAllStringSubmatchIndex(text, 2)
	if len(matches) != 1 {
		return text
	}
	start, end := matches[0][2], matches[0][3]
	if text[start:end] == total {
		return text
	}
	// Reject past views, negations and examples rather than rewriting them.
	prefix := text[:matches[0][0]]
	if i := strings.LastIndexAny(prefix, "。！？\n"); i >= 0 {
		prefix = prefix[i:]
	}
	if nonCurrentClaim.MatchString(prefix) {
		return text
	}
	return text[:start] + total + text[end:]
}

var nonCurrentClaim = regexp.MustCompile(`(?i)之前|此前|旧|刚才|上次|刚刚|原来|先前|不是|如果|假设|例如|以为|曾|[“「"\x60]|\b(?:previous|before|earlier|was|if|not)\b`)
