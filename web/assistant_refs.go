package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/yosukeno/pogo/inputref"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

// What the user attaches when they hand the assistant something — shortcuts,
// files and images, Skills, MCP methods, page elements, Office selections —
// travels with the work it belongs to (docs/assistant-mode-p0.md). The
// assistant itself runs no Skill or MCP method: it sees a note for each and
// accepts them without checking them against tools it does not have. When it
// starts or sends a work item, the host takes the references of the user's
// messages since its last hand-off from its own transcript and delivers them
// with the brief, as the parts the user attached. The conversation doing the
// work gets them exactly as if the user had sent them there, and checks them
// as it would any message of its own.

// Bounds on what one hand-off carries: how far back it looks, in user
// messages, and how many references it takes.
const (
	handoffMessages      = 6
	handoffReferenceCap  = 20
	handoffDroppedNotice = "（用户还附了%s，这个会话用不了，没有带过来。）"
)

func (s *Session) isAssistantRouter() bool {
	// Set once when the session is built (manager.go): no lock needed. The
	// account's own assistant hands references on the same way.
	return s.assistant != nil && (s.assistant.Role == assistantRoleRouter || s.assistant.Role == assistantRoleSuper)
}

// keepsRoleTools reports whether the conversation's tools are its role's: the
// Router of assistant mode and an account's own assistant, in its account's
// window or as a member's own Agent in a room. Such a conversation is built
// with a read-only core and its coordination tools (manager.go) and is never
// given what its Agent selects: not its tools, not the tools its Skills
// declare, not its MCP servers. Every way a selection reaches a conversation
// knows this: the syncs at the idle boundaries, on saving the Agent and on
// opening the conversation's page (the three syncStudio…Policy) leave it its
// tools and take its Agent's Skills and MCP servers as lists only, what may
// be attached there to go with its next hand-off; and the MCP catalog each
// run refreshes (refreshMCP) leaves it alone.
func (b studioBinding) keepsRoleTools() bool {
	return b.Assistant != nil && (b.Assistant.Role == assistantRoleRouter || b.Assistant.Role == assistantRoleSuper)
}

// routerReferenceBlocks stands in for the Skill and MCP atoms of a message to
// the assistant: a note that they go with its next hand-off. The block keeps
// the reference itself, which is what a hand-off reads back.
func routerReferenceBlocks(parts []MessageInputPart) map[int]llm.Block {
	blocks := map[int]llm.Block{}
	for index, part := range flatInputParts(parts) {
		switch part.Type {
		case "skill":
			blocks[index] = llm.Block{Type: llm.BlockText, InputSkill: part.Name,
				Text: fmt.Sprintf("[The user attached the Skill %q. You do not run it: it goes with your next work_item start or send, to the conversation that does the work.]\n", part.Name)}
		case "mcp":
			label := "MCP method " + part.Server + "/" + part.Name
			if part.WholePlugin() {
				label = "DSH plugin " + part.PluginID + " for the receiving Agent to choose a suitable method"
			}
			blocks[index] = llm.Block{Type: llm.BlockText, InputMCP: &inputref.MCPReference{Server: part.Server, Name: part.Name, PluginID: part.PluginID},
				Text: fmt.Sprintf("[The user attached the %s. You do not call it: it goes with your next work_item start or send, to the conversation that does the work.]\n", label)}
		}
	}
	return blocks
}

// referencePartsFromBlocks reads the references of a user message back from
// its blocks (orderedInputBlocks writes them). Typed text is left out: the
// brief says what to do.
func referencePartsFromBlocks(blocks []llm.Block) []MessageInputPart {
	var out []MessageInputPart
	for i := 0; i < len(blocks); i++ {
		b := blocks[i]
		switch {
		case b.InputShortcut != nil:
			sc := b.InputShortcut
			parts := inputref.Clone(sc.Parts)
			end := i + 1 + min(max(sc.BlockCount, 0), len(blocks)-i-1)
			bindShortcutAttachmentIDs(parts, blocks[i+1:end])
			out = append(out, MessageInputPart{Type: "shortcut", ShortcutID: sc.ID, Title: sc.Title, Text: sc.Text, Icon: sc.Icon, Language: sc.Language, Parts: parts})
			i = end - 1 // the blocks it expanded to are part of it
		case b.InputSkill != "":
			out = append(out, MessageInputPart{Type: "skill", Name: b.InputSkill})
		case b.InputMCP != nil:
			out = append(out, MessageInputPart{Type: "mcp", Server: b.InputMCP.Server, Name: b.InputMCP.Name, PluginID: b.InputMCP.PluginID})
		case b.InputOffice != nil:
			o := *b.InputOffice
			out = append(out, MessageInputPart{Type: "office", Office: &o})
		case b.InputElement:
			out = append(out, MessageInputPart{Type: "element", Text: b.Text, Favicon: b.InputElementFavicon})
		case b.Type == llm.BlockFile && b.FilePath != "":
			out = append(out, MessageInputPart{Type: "file", Path: b.FilePath, AsFile: true, AttachmentID: b.AttachmentID})
		case b.Type == llm.BlockImage && b.ImageRef != "":
			out = append(out, MessageInputPart{Type: "file", Path: b.ImageRef, AttachmentID: b.AttachmentID})
		}
	}
	return out
}

// Shortcut snapshots retain the original input. The expanded blocks, not
// the snapshot, have the final attachment IDs assigned by the host at send.
func bindShortcutAttachmentIDs(parts []MessageInputPart, blocks []llm.Block) {
	ids := make(map[string]string)
	for _, b := range blocks {
		switch b.Type {
		case llm.BlockFile:
			ids[b.FilePath] = b.AttachmentID
		case llm.BlockImage:
			ids[b.ImageRef] = b.AttachmentID
		}
	}
	var visit func([]MessageInputPart)
	visit = func(parts []MessageInputPart) {
		for i := range parts {
			p := &parts[i]
			if p.Type == "file" {
				p.AttachmentID = ids[p.Path]
			} else if p.Type == "shortcut" {
				visit(p.Parts)
			}
		}
	}
	visit(parts)
}

// isHandoffCall reports whether a work_item call starts an item or sends one
// a follow-up: the calls that carry the user's references.
func isHandoffCall(b llm.Block) bool {
	if b.Type != llm.BlockToolUse || b.Name != tools.WorkItemName {
		return false
	}
	var in struct {
		Action string `json:"action"`
	}
	return json.Unmarshal(b.Input, &in) == nil && (in.Action == "start" || in.Action == "send")
}

// referencesSinceHandoff collects, in order, the references of the user's
// messages after the last completed hand-off — a work_item start or send whose
// result came back without an error — looking back at most handoffMessages
// user messages. A clarifying question in between does not lose them: they
// wait for the hand-off that follows.
func referencesSinceHandoff(msgs []llm.Message) []MessageInputPart {
	handoffs := map[string]bool{}
	last := -1
	for i, m := range msgs {
		for _, b := range m.Content {
			if isHandoffCall(b) {
				handoffs[b.ID] = true
			}
			if b.Type == llm.BlockToolResult && handoffs[b.ToolUseID] && !b.IsError {
				last = i
			}
		}
	}
	var groups [][]MessageInputPart
	seen := 0
	for i := len(msgs) - 1; i > last && seen < handoffMessages; i-- {
		m := msgs[i]
		if m.Role != llm.RoleUser || hasToolResult(m) {
			continue
		}
		seen++
		if refs := referencePartsFromBlocks(m.Content); len(refs) > 0 {
			groups = append(groups, refs)
		}
	}
	var out []MessageInputPart
	for i := len(groups) - 1; i >= 0; i-- {
		out = append(out, groups[i]...)
	}
	if len(out) > handoffReferenceCap {
		out = out[len(out)-handoffReferenceCap:]
	}
	return out
}

func hasToolResult(m llm.Message) bool {
	for _, b := range m.Content {
		if b.Type == llm.BlockToolResult {
			return true
		}
	}
	return false
}

// pendingHandoffReferences reads the Router's transcript for the references
// its next hand-off carries.
func (m *Manager) pendingHandoffReferences(routerID string) []MessageInputPart {
	if routerID == "" {
		return nil
	}
	store, err := session.Open(m.transcriptPath(routerID))
	if err != nil {
		return nil
	}
	timed := store.TimedMessages("")
	msgs := make([]llm.Message, len(timed))
	for i, t := range timed {
		msgs[i] = t.Message
	}
	return referencesSinceHandoff(msgs)
}

// acceptReferences keeps the references the conversation can take as a
// message of its own and names the ones it cannot: a Skill or MCP method it
// does not have, a file outside its workspace. A shortcut keeps whatever of
// its contents it can take.
func (s *Session) acceptReferences(refs []MessageInputPart) (kept []MessageInputPart, dropped []string) {
	return s.acceptHandoffReferences(refs, &handoffFiles{target: s})
}

func (s *Session) acceptHandoffReferences(refs []MessageInputPart, files *handoffFiles) (kept []MessageInputPart, dropped []string) {
	for _, ref := range refs {
		if ref.Type == "shortcut" && len(ref.Parts) > 0 {
			inner, lost := s.acceptHandoffReferences(ref.Parts, files)
			for _, name := range lost {
				dropped = append(dropped, fmt.Sprintf("快捷方式「%s」里的%s", ref.Title, name))
			}
			ref.Parts = inner
			if msg := skills.ValidateInputParts([]MessageInputPart{ref}, "top", "workspace"); msg != "" {
				dropped = append(dropped, fmt.Sprintf("快捷方式「%s」", ref.Title))
				continue
			}
			kept = append(kept, ref)
			continue
		}
		if ref.Type == "file" {
			bound, ok := files.bind(ref)
			if !ok {
				dropped = append(dropped, referenceLabel(ref)+"（来源或内容无法核实，请重新附上）")
				continue
			}
			ref = bound
		}
		one := []MessageInputPart{ref}
		if s.checkInputSkillAccess(one) != nil || s.validateInputFiles(one) != nil {
			dropped = append(dropped, referenceLabel(ref))
			continue
		}
		kept = append(kept, ref)
	}
	return kept, dropped
}

func referenceLabel(ref MessageInputPart) string {
	switch ref.Type {
	case "skill":
		return fmt.Sprintf("技能「%s」", ref.Name)
	case "mcp":
		if ref.WholePlugin() {
			return fmt.Sprintf("DSH 插件「%s」", ref.PluginID)
		}
		return fmt.Sprintf("MCP 方法 %s/%s", ref.Server, ref.Name)
	case "file":
		return "文件 " + ref.Path
	case "shortcut":
		return fmt.Sprintf("快捷方式「%s」", ref.Title)
	case "office":
		return "Office 选区"
	case "element":
		return "网页元素"
	}
	return ref.Type
}

type handoffReceipt struct {
	kept    []MessageInputPart
	dropped []string
}

func (r handoffReceipt) summary() string {
	summary := carriedRefs(r.kept)
	if len(r.dropped) != 0 {
		summary += "; " + fmt.Sprintf(handoffDroppedNotice, strings.Join(r.dropped, "、"))
	}
	return summary
}

// deliverHandoff delivers a brief or follow-up to the conversation doing the
// work. Receipts count only what reached the worker, including after a queue.
func deliverHandoff(s *Session, sourceID, id, text string, refs []MessageInputPart, mode string) (handoffReceipt, error) {
	files := &handoffFiles{source: sourceID, target: s}
	defer files.close()
	kept, dropped := s.acceptHandoffReferences(refs, files)
	if len(dropped) > 0 {
		text += "\n\n" + fmt.Sprintf(handoffDroppedNotice, strings.Join(dropped, "、"))
	}
	if len(kept) > 0 {
		parts := append([]MessageInputPart{{Type: "text", Text: text + "\n\n（下面是用户随这件事附上的引用，原样转给你。）\n"}}, kept...)
		_, err := s.ReceiveParts(id, "", parts, "top", mode, "")
		if !errors.Is(err, errInboxInvalid) {
			return handoffReceipt{kept: kept, dropped: dropped}, err
		}
		for _, ref := range kept {
			dropped = append(dropped, referenceLabel(ref))
		}
		text += "\n\n（用户附的引用没能带过来。）"
	}
	_, err := s.ReceiveInput(id, text, mode, "")
	return handoffReceipt{dropped: dropped}, err
}

// Never claim a queued reference is already available in the worker.
func waitingRefs(refs []MessageInputPart) string {
	if len(refs) == 0 {
		return ""
	}
	return fmt.Sprintf(", with %d pending reference(s) to check at delivery", len(refs))
}

// carriedRefs tells the Router what went with a hand-off.
func carriedRefs(refs []MessageInputPart) string {
	switch len(refs) {
	case 0:
		return ""
	case 1:
		return ", carrying the 1 reference the user attached"
	}
	return fmt.Sprintf(", carrying the %d references the user attached", len(refs))
}
