package agent

import (
	"fmt"
	"strings"

	"github.com/yosukeno/pogo/llm"
)

// speakerView renders who wrote each user message of a group conversation
// into the request view: a short header block ahead of the message's text.
//
// The transcript keeps a member's words as written and the author as
// metadata (llm.Message.Author); only the copy sent to the model carries the
// header. Like context editing, this is a view built per request, so the same
// history renders to the same text every time and the prompt cache holds.
// Messages without an author (every message outside a group conversation,
// and every tool result) pass through untouched, and so does the whole slice
// when there is nothing to render.
func speakerView(msgs []llm.Message) []llm.Message {
	var out []llm.Message
	for i, m := range msgs {
		if m.Role != llm.RoleUser || m.Author == nil {
			if out != nil {
				out = append(out, m)
			}
			continue
		}
		if out == nil {
			out = append(make([]llm.Message, 0, len(msgs)), msgs[:i]...)
		}
		out = append(out, withSpeaker(m))
	}
	if out == nil {
		return msgs
	}
	return out
}

// withSpeaker returns a copy of m with the speaker header inserted before its
// first text block. Images stay first, which is the order every provider
// prefers; an attachment-only message gets the header at the end.
func withSpeaker(m llm.Message) llm.Message {
	header := llm.Block{Type: llm.BlockText, Text: speakerHeader(m.Author)}
	content := make([]llm.Block, 0, len(m.Content)+1)
	inserted := false
	for _, b := range m.Content {
		// The room's chat comes first as context; the header names who is
		// asking, so it sits right before the request's own words.
		if !inserted && b.Type == llm.BlockText && !b.InputRoomEvents {
			content = append(content, header)
			inserted = true
		}
		content = append(content, b)
	}
	if !inserted {
		content = append(content, header)
	}
	m.Content = content
	return m
}

// speakerHeader is the line a model reads before a member's message. The name
// is account data, not the member's own words, but it is still quoted: an
// account name must not be able to close the tag and speak as the host.
//
// It ends its own line. Providers that take one string per message join a
// message's text blocks end to end, and a tag run into the member's first
// word is harder to read as a tag.
func speakerHeader(a *llm.Author) string {
	return fmt.Sprintf(`<from member="%s" id="%s"/>`, quoteAttr(a.Name), quoteAttr(a.ID)) + "\n"
}

// speakerLabel is the compact form the compaction transcript uses.
func speakerLabel(m llm.Message) string {
	if m.Author == nil {
		return string(m.Role)
	}
	return fmt.Sprintf("%s (%s)", m.Role, quoteAttr(m.Author.Name))
}

var attrQuoter = strings.NewReplacer(`&`, "&amp;", `"`, "&quot;", `<`, "&lt;", `>`, "&gt;", "\n", " ", "\r", " ")

func quoteAttr(s string) string { return attrQuoter.Replace(s) }
