package web

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/computeruse/protocol"
	"github.com/yosukeno/pogo/tools"
)

// Only an entire, imperative user instruction can select this lease.
// No history, named subset, model text, UI label or follow-up can widen it.
// Keep the quantifier and noun together. "All files" is ambiguous;
// it must never select "all windows" or even "all folder windows".
const (
	windowLead     = `(?:(?:啊|嗯|呃|额|哦|哎|好|那|请|請|麻烦|麻煩|你|您|帮我|幫我|给我|給我|现在|現在|先)[ ,，]*)*`
	currentDesktop = `(?:(?:当前|當前|这个|這個)?(?:桌面|屏幕|螢幕)(?:上|里|裡)?的?)?`
	everyWindow    = `(?:所有|全部)的?(?:(?:可见|可見|打开|打開)的?)?`
	windowNoun     = `(?:窗口|視窗)`
	folderNoun     = `(?:文件夹|文件夾|資料夾)(?:的?(?:窗口|視窗))?`
	openNoun       = `(?:(?:已|正在)?(?:打开|打開)的?)?`
	closeVerb      = `(?:关上|关掉|关闭|關閉|關掉|關上|关|關)`
	minimizeVerb   = `最小化`
)

func batchCommand(noun, verb, englishNoun, englishVerb string) *regexp.Regexp {
	all := currentDesktop + everyWindow + noun
	tail := `(?:给|給|帮我|幫我)?` + verb
	subject := `(?:把|将|將)?(?:` + all + `(?:全都|都|全部|全)?|` + currentDesktop + openNoun + noun + `(?:全都|全部|都))` + tail
	return regexp.MustCompile(`(?i)^(?:` + windowLead + `(?:` + subject + `|` + verb + all + `)(?:一下)?(?:吧|啦)?[。.!！]*|(?:please )?` + englishVerb + ` all (?:the )?(?:visible |open )?` + englishNoun + `(?: on (?:this |the |my )?desktop)?[.!]*)$`)
}

var (
	closeWindows    = batchCommand(windowNoun, closeVerb, "windows", "close")
	closeFolders    = batchCommand(folderNoun, closeVerb, "folder windows", "close")
	minimizeFolders = batchCommand(folderNoun, minimizeVerb, "folder windows", "minimi[sz]e")
	minimizeWindows = batchCommand(windowNoun, minimizeVerb, "windows", "minimi[sz]e")
)

// The original v18 flag and v19 selector are mutually exclusive. The
// explicit user goal alone sets scope, never the model or a screen label.
func requestedWindowAction(goal string) (closeVisible bool, action string) {
	if len(goal) > 384 {
		return false, ""
	}
	text := strings.TrimSpace(goal)
	switch {
	case closeFolders.MatchString(text):
		return false, "close_folders"
	case minimizeFolders.MatchString(text):
		return false, "minimize_folders"
	case minimizeWindows.MatchString(text):
		return false, "minimize_visible"
	case closeWindows.MatchString(text):
		return true, ""
	default:
		return false, ""
	}
}

func isWindowBatch(l *cu.Lease) bool { return l.CloseVisible() || l.WindowAction() != "" }

type windowBatch struct {
	enabled            bool
	action             string
	initial, confirmed int
	ref                string // Valid only for the current observation.
	terminal           string // Sticky, never restart after a refusal, edit or dialog.
}

// Every dispatch has a separate accepted action, deadline, receipt and new
// observation. The host may rebind only the next member of the frozen set.
func (w *workspace) bindWindowBatch(o cu.Observation, edited bool) error {
	b := &w.batch
	state, n, ref := protocol.WindowBatchFor(o.Nodes, b.action)
	if !b.enabled || state == "" || !completeLiveView(o) || w.view == nil || w.view.Observation != o.ID {
		return cu.ErrDenied
	}
	b.ref = ""
	w.next = nil
	w.claimed = false
	if edited {
		b.terminal = "edited"
	} else if b.terminal == "" {
		switch {
		case state == "blocked":
			b.terminal = "blocked"
		case b.initial != 0 && b.initial-b.confirmed != n:
			b.terminal = "changed"
		case state == "done":
			b.terminal = "done"
		case b.confirmed >= 16:
			b.terminal = "changed"
		default:
			if b.initial == 0 {
				b.initial = n
			}
			b.ref = ref
		}
	}
	w.reporting = b.terminal != ""
	if !w.reporting && b.confirmed > 0 {
		w.next = &tools.ComputerRequest{Action: "act", Observation: o.ID, Op: &protocol.Operation{Kind: "invoke", Ref: b.ref}}
	}
	return nil
}

func (w *workspace) admitWindowAction(req tools.ComputerRequest) bool {
	b := &w.batch
	if b.terminal != "" || b.ref == "" || b.confirmed >= b.initial || b.initial > 16 ||
		req.Action != "act" || req.Op == nil || *req.Op != (protocol.Operation{Kind: "invoke", Ref: b.ref}) ||
		len(req.Then) != 0 || req.Transfer != nil || req.ReportAfter || w.view == nil || w.view.Observation != req.Observation {
		return false
	}
	if b.confirmed > 0 {
		if w.next == nil || !w.claimed || w.next.Observation != req.Observation || w.next.Op == nil || *w.next.Op != *req.Op {
			return false
		}
		w.fastSteps++
	}
	w.next = nil
	b.ref = ""
	return true
}

// The final count is an attested prefix, not the number of calls, clicks,
// UI elements or visible images. A model cannot convert partial into success.
func (b *windowBatch) report(goal string) string {
	if b.terminal == "" {
		return ""
	}
	verb, subject, done, object := "关闭", "普通窗口", "closed", "normal windows"
	if b.action == "minimize_folders" || b.action == "minimize_visible" {
		verb, done = "最小化", "minimized"
	}
	if b.action == "close_folders" || b.action == "minimize_folders" {
		subject, object = "文件夹窗口", "folder windows"
	}
	if strings.IndexFunc(goal, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
		prefix := fmt.Sprintf("已核实%s %d 个%s。", verb, b.confirmed, subject)
		switch b.terminal {
		case "done":
			if b.confirmed == 0 {
				return "当前桌面没有符合条件的" + subject + "需要" + verb + "。"
			}
			return fmt.Sprintf("已核实%s当前桌面的 %d 个%s。其他桌面和原先最小化的窗口未处理。", verb, b.confirmed, subject)
		case "edited":
			return prefix + "已停止原任务。请重新发送修改后的任务。"
		case "limit":
			return prefix + "已达到安全步数上限，未继续操作。"
		case "changed":
			return prefix + "窗口清单发生变化，已停止。"
		default:
			return prefix + "无法安全确认下一个目标，已停止。请检查是否有保存提示、新窗口或超过 16 个待处理窗口。"
		}
	}
	prefix := fmt.Sprintf("Verified %d eligible %s %s on this desktop. ", b.confirmed, object, done)
	switch b.terminal {
	case "done":
		return prefix + "Previously minimized windows and other desktops were left alone."
	case "limit":
		return prefix + "Stopped at the step limit."
	case "edited":
		return prefix + "Stopped. Please send the revised task separately."
	default:
		return prefix + "Stopped. Check for a dialog, an ambiguous or changed window list, or more than 16 eligible windows."
	}
}
