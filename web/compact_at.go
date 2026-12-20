package web

import (
	"context"
	"errors"
	"slices"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// A compaction the person aims at one of their messages (agent/compact_at.go):
// "从这里往后整理" summarises that message and everything after it and leaves
// what came before as it is; "整理到这里为止" summarises what came before and
// leaves the message and everything after it.
//
// It is the compaction this layer already has, with one more thing decided by
// the person: where the cut is. So everything said of compact holds — one
// reservation, one compact_start and one compact_end, a checkpoint saved
// before the context is swapped, the visible transcript untouched (every
// message is still on the page, and a rewind to any of them still works: one
// to a message from before the compaction finds the conversation as it was
// then) — and three things are added:
//
//   - the message is found in the model's context by the run it started, and
//     a message that is no longer there verbatim, because an earlier
//     compaction took it into a summary, cannot be aimed at;
//   - the checkpoint records the scope and where the message stands, so the
//     page draws its line where the summarised part ends and can say where it
//     begins (session.CompactionView);
//   - the summarising call is written to the usage ledger with what it was
//     for ("compact_from", "compact_upto").
//
// Not in a group conversation: its context is every member's, and which part
// of it is spent is not one member's to decide by pointing at a message.

// errMessageSummarized is returned when the message is on the page but no
// longer in the model's context as a message: an earlier compaction replaced
// it. There is no cut to make at something that is already inside a summary.
var errMessageSummarized = errors.New("the message is no longer in the model's context as it was sent: an earlier compaction summarised it")

// errRoomCompactAt refuses an aimed compaction in a group conversation.
var errRoomCompactAt = errors.New("群聊里不能只整理一段对话")

// compactAim is the person's aim, and where it lands.
type compactAim struct {
	messageID string
	scope     agent.CompactScope
	// at is the message's index in the model's context; anchor is how many
	// visible messages come before it. Both are set by resolveAimLocked.
	at, anchor int
	// stoodFor is how many of the context's messages the summary replaced,
	// as the checkpoint records it; set by record.
	stoodFor int
}

// CompactAt summarises one side of the user message with timeline id
// messageID: what is before it (agent.CompactUpTo), or the message and what
// follows (agent.CompactFrom). instructions is what the person asked the
// summary to keep, as for CompactWithInstructions. The result's Before is the
// number of messages the summary stands for, the same number the checkpoint
// and the page's line carry, not everything the context held.
func (s *Session) CompactAt(ctx context.Context, messageID string, scope agent.CompactScope, instructions string) (agent.CompactResult, error) {
	if scope != agent.CompactUpTo && scope != agent.CompactFrom {
		return agent.CompactResult{}, agent.ErrCompactScope
	}
	if s.room != nil {
		return agent.CompactResult{}, errRoomCompactAt
	}
	aim := &compactAim{messageID: messageID, scope: scope}
	res, err := s.compactAimed(ctx, 0, instructions, compactManual, aim)
	if aim.stoodFor > 0 {
		res.Before = aim.stoodFor
	}
	return res, err
}

// resolveAimLocked finds the aimed message in the model's context. Called
// with s.mu held and no run in flight, which is what makes the agent's
// messages safe to read.
//
// The page names a message by its timeline id; the transcript knows it as the
// kth of the person's messages; the model's context holds it — when it still
// does — as one message among those a compaction may have rebuilt. What ties
// the three together is the run the message started, which every copy of it
// carries. A conversation from before messages carried that is matched by
// place instead, which is only sound while nothing has been compacted.
func (s *Session) resolveAimLocked(aim *compactAim) error {
	k, ok := s.hub.UserMessageOrdinal(aim.messageID)
	if !ok {
		return errMessageUnknown
	}
	found, ok := s.store.UserMessageAt(k)
	if !ok {
		return errMessageUnknown
	}
	if found.Message.Steering {
		// Said in the middle of a run: not where a turn begins.
		return agent.ErrCompactAnchor
	}
	msgs := s.agent.Messages()
	at := -1
	switch id := found.Message.RunID; {
	case id != "":
		at = slices.IndexFunc(msgs, func(m llm.Message) bool {
			return m.Role == llm.RoleUser && m.RunID == id && !m.Steering && !m.CompactionSpan
		})
	case !found.Compacted && found.Index < len(msgs) && msgs[found.Index].Role == llm.RoleUser &&
		msgs[found.Index].Text() == found.Message.Text():
		at = found.Index
	}
	if at < 0 {
		return errMessageSummarized
	}
	// What can be known without the model is refused here, before the
	// compaction is announced: a message that does not begin a turn, nothing
	// before it or after it.
	if err := agent.CanCompactAt(msgs, at, aim.scope); err != nil {
		return err
	}
	aim.at, aim.anchor = at, found.Before
	return nil
}

// record writes the aim into the checkpoint being saved: its scope and where
// the message stands, how many of the context's messages the summary stands
// for (Before, which the page's line counts by, arrives as all of them), and
// — for "from here" — the summary, which is in the last message rather than
// the first. A compaction from the conversation's first message took the
// whole conversation and the manual shape; it is recorded as what it was.
func (aim *compactAim) record(c *session.Compaction, msgs []llm.Message) {
	switch aim.scope {
	case agent.CompactUpTo:
		c.Scope, c.Anchor, c.Before = session.CompactionUpTo, aim.anchor, aim.at
	case agent.CompactFrom:
		if n := len(msgs); n > 0 && msgs[n-1].CompactionSpan {
			c.Scope, c.Anchor, c.Before = session.CompactionFrom, aim.anchor, c.Before-aim.at
			c.Summary, _ = agent.CompactionContinuationSummary(msgs[n-1])
		}
	}
	aim.stoodFor = c.Before
}
