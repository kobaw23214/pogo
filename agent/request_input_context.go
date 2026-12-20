package agent

import (
	"context"
	"slices"

	"github.com/yosukeno/pogo/llm"
)

// A reference belongs to the current user's input, including its follow-up
// tool calls. Keep the index and resolved suffix on the run, never in history.
type requestInputContext struct {
	at     int
	suffix string
}

func (c *requestInputContext) accept(ctx context.Context, m *llm.Message, at int) {
	resolve := m.RequestSuffix
	m.RequestSuffix = nil
	if m.HostNotice {
		m.HostNotice = false
		return
	}
	c.at, c.suffix = at, ""
	if resolve != nil {
		c.suffix = resolve(ctx)
	}
}

func (c requestInputContext) apply(view []llm.Message) []llm.Message {
	if c.suffix == "" {
		return view
	}
	// editContext and forceClear replace blocks in place in their request
	// views, preserving the indexes of all messages in history.
	view = slices.Clone(view)
	m := &view[c.at]
	// Providers concatenate adjacent text blocks. A separate block also
	// keeps the suffix outside any attached page element or Skill material.
	m.Content = append(slices.Clone(m.Content), llm.Block{Type: llm.BlockText, Text: c.suffix})
	return view
}
