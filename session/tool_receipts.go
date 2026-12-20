package session

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/yosukeno/pogo/llm"
)

// ToolReceipt is host-supplied evidence of an external action. It identifies
// the input that delegated the action and the turn that actually issued it.
type ToolReceipt struct {
	InboxID, RunID string
	Details        json.RawMessage
}

type receiptOrigin struct{ inbox, turn string }

type receiptBranch struct {
	input receiptOrigin
	calls map[string]receiptOrigin
}

// ToolReceipts finds successful, structured results on all committed branches.
// Rewinding the chat cannot undo external work. Each call inherits its own
// branch's input, never an input on a sibling. No chat text, tool arguments or
// abandoned messages are returned to the caller.
func (s *Store) ToolReceipts(tool string) []ToolReceipt {
	branches := make(map[string]receiptBranch, len(s.records))
	var receipts []ToolReceipt
	for _, record := range s.records {
		// A repaired link may bridge a missing user message. Only the stored
		// parent can establish the origin of a side effect.
		state := branches[record.ParentID]
		if m := record.Message; m != nil && record.Type == "message" {
			switch m.Role {
			case llm.RoleUser:
				state.observeInput(m)
				state.collect(m, &receipts)
			case llm.RoleAssistant:
				state.observeCalls(m, tool)
			}
		}
		branches[record.ID] = state
	}
	return receipts
}

func (b *receiptBranch) observeInput(m *llm.Message) {
	if llm.IsCompactionContinuation(m) {
		return
	}
	text := strings.TrimSpace(m.Text())
	if text == "" && !slices.ContainsFunc(m.Content, func(block llm.Block) bool { return block.Type == llm.BlockImage || block.Type == llm.BlockFile }) {
		return
	}
	// A background notification can start a fresh turn for the same brief.
	// Host notifications historically had no inbox ID. New shell
	// notifications have a reserved ID containing a colon. A notice of the
	// loop's, mid-run, is neither a new input nor a new turn; and a message
	// a person sent is an input whatever its text begins with (IsNotice).
	if IsNotice(*m) && (m.InboxID == "" || strings.Contains(m.InboxID, ":")) {
		if m.RunID != "" {
			b.input.turn = m.RunID
		}
		return
	}
	b.input = receiptOrigin{m.InboxID, m.RunID}
}

func (b *receiptBranch) observeCalls(m *llm.Message, tool string) {
	calls := m.ToolCalls()
	if len(calls) == 0 {
		return
	}
	// Calls are immutable once this branch state is stored. Following
	// another branch from the same point must see its original pending calls.
	b.calls = nil
	for _, call := range calls {
		if call.Name != tool || call.ID == "" {
			continue
		}
		if b.calls == nil {
			b.calls = make(map[string]receiptOrigin)
		}
		source := b.input
		if m.RunID != "" {
			source.turn = m.RunID
		}
		b.calls[call.ID] = source
	}
}

func (b *receiptBranch) collect(m *llm.Message, receipts *[]ToolReceipt) {
	copied := false
	for _, result := range m.Content {
		source, ok := b.calls[result.ToolUseID]
		if result.Type != llm.BlockToolResult || !ok {
			continue
		}
		if !copied {
			b.calls = maps.Clone(b.calls)
			copied = true
		}
		delete(b.calls, result.ToolUseID)
		if !result.IsError && len(result.Details) > 0 {
			*receipts = append(*receipts, ToolReceipt{source.inbox, source.turn, result.Details})
		}
	}
}
