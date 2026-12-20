package llm

import "strings"

const CompactionContinuationOpening = "This session continues from an earlier conversation."

// CompactionSpanOpening is the first sentence of the message that stands for
// the later part of a conversation, after the person had it summarised from
// one of their messages on. Unlike a continuation it is not the conversation's
// first message: what was said before it is still above it, as it was.
//
// The sentence is for the model to read. What says that a message is one of
// these is Message.CompactionSpan, which only the host sets: such a message
// sits in the middle of a conversation, where a person's own message or a
// tool's output could otherwise repeat the sentence and be taken for one.
const CompactionSpanOpening = "The conversation from this point on has been replaced by a summary, at the person's request."

// IsCompactionContinuation identifies the messages a compaction writes — a
// continuation, or the summary of a later part (CompactionSpanOpening) — so
// that no projection mistakes one for something a person typed.
func IsCompactionContinuation(m *Message) bool {
	if m == nil || m.Role != RoleUser {
		return false
	}
	text := m.Text()
	return m.CompactionSpan || strings.Contains(text, CompactionContinuationOpening) &&
		strings.Contains(text, "<summary>\n") && strings.Contains(text, "\n</summary>")
}
