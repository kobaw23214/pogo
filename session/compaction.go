package session

import "github.com/yosukeno/pogo/llm"

// Compaction is a durable model-context checkpoint on the visible transcript.
// Messages is the replacement prompt, not a user-visible message.
type Compaction struct {
	Summary      string        `json:"summary"`
	Instructions string        `json:"instructions,omitempty"`
	Before       int           `json:"before"`
	BeforeTokens int64         `json:"before_tokens"`
	AfterTokens  int64         `json:"after_tokens"`
	StartedAt    int64         `json:"started_at,omitempty"`
	FinishedAt   int64         `json:"finished_at,omitempty"`
	Messages     []llm.Message `json:"messages"`
	// Scope and Anchor are set when the person aimed the compaction at one of
	// their messages: "upto" summarised what was before it, "from" the
	// message and what followed. Anchor is how many visible messages came
	// before that message. Both absent: the compaction chose its own cut.
	Scope  string `json:"scope,omitempty"`
	Anchor int    `json:"anchor,omitempty"`
}

// The two scopes of an aimed compaction (Compaction.Scope).
const (
	CompactionUpTo = "upto"
	CompactionFrom = "from"
)

// CompactionView is the UI-safe form of a checkpoint, anchored after a visible
// message count so its position survives snapshot reconstruction.
//
// After is where the summarised part ends, which is where the page draws its
// line: for most compactions that is everything said until then; for one
// aimed "up to" a message it is just above that message. Scope says when a
// compaction was aimed, and for "from" From is where the summarised part
// begins — the messages above that are still as they were.
type CompactionView struct {
	ID           string `json:"id"`
	After        int    `json:"after"`
	Time         int64  `json:"ts"`
	Summary      string `json:"summary"`
	Instructions string `json:"instructions,omitempty"`
	Before       int    `json:"before"`
	BeforeTokens int64  `json:"before_tokens"`
	AfterTokens  int64  `json:"after_tokens"`
	StartedAt    int64  `json:"started_at,omitempty"`
	FinishedAt   int64  `json:"finished_at,omitempty"`
	Scope        string `json:"scope,omitempty"`
	From         int    `json:"from,omitempty"`
}

// AppendCompaction commits a checkpoint without forking or hiding any real messages.
func (s *Store) AppendCompaction(c Compaction) (CompactionView, error) {
	if err := s.append(Record{Type: "compaction", Compaction: &c}); err != nil {
		return CompactionView{}, err
	}
	record := s.records[len(s.records)-1]
	after := 0
	for _, r := range s.chain("") {
		if r.Type == "message" && r.Message != nil && visible(r.Message) {
			after++
		}
	}
	return compactionView(record, after), nil
}

// Compactions returns UI-safe checkpoints in transcript order.
func (s *Store) Compactions(leaf string) []CompactionView {
	var out []CompactionView
	after := 0
	for _, r := range s.chain(leaf) {
		if r.Type == "message" && r.Message != nil && visible(r.Message) {
			after++
		}
		if r.Type == "compaction" && r.Compaction != nil {
			out = append(out, compactionView(r, after))
		}
	}
	return out
}

func compactionView(r Record, after int) CompactionView {
	c := r.Compaction
	view := CompactionView{
		ID: r.ID, After: after, Time: r.Time,
		Summary: c.Summary, Instructions: c.Instructions,
		Before: c.Before, BeforeTokens: c.BeforeTokens, AfterTokens: c.AfterTokens,
		StartedAt: c.StartedAt, FinishedAt: c.FinishedAt,
	}
	// An aimed compaction's anchor is only trusted where it can be: inside
	// what had been said when the compaction was made.
	if c.Anchor > 0 && c.Anchor <= after {
		switch c.Scope {
		case CompactionUpTo:
			view.Scope, view.After = c.Scope, c.Anchor
		case CompactionFrom:
			view.Scope, view.From = c.Scope, c.Anchor
		}
	}
	return view
}

// AimedMessage is one of the person's messages as a compaction aimed at it
// needs to find it (UserMessageAt).
type AimedMessage struct {
	Message llm.Message
	// Before is how many visible messages come before it: where a line drawn
	// just above it sits.
	Before int
	// Index is how many message records come before it, visible or not —
	// its place in the model's context while nothing has replaced any of it,
	// which Compacted says is no longer so.
	Index     int
	Compacted bool
}

// UserMessageAt finds the kth visible user message, counted the way
// RewindPoint counts.
func (s *Store) UserMessageAt(k int) (AimedMessage, bool) {
	if k < 1 {
		return AimedMessage{}, false
	}
	var out AimedMessage
	found := false
	users, visibleSoFar, records := 0, 0, 0
	for _, r := range s.chain("") {
		if r.Type == "compaction" && r.Compaction != nil && len(r.Compaction.Messages) > 0 {
			out.Compacted = true
		}
		if r.Type != "message" || r.Message == nil {
			continue
		}
		if !found && visible(r.Message) {
			if r.Message.Role == llm.RoleUser {
				users++
				if users == k {
					out.Message, out.Before, out.Index, found = *r.Message, visibleSoFar, records, true
				}
			}
			visibleSoFar++
		}
		records++
	}
	return out, found
}

// PromptTimedMessages reconstructs model context from the latest checkpoint and
// subsequent real messages. With no checkpoint it is exactly TimedMessages.
func (s *Store) PromptTimedMessages(leaf string) []Timed {
	records := s.chain(leaf)
	start := 0
	var checkpoint *Compaction
	var checkpointTime int64
	for i, r := range records {
		if r.Type == "compaction" && r.Compaction != nil && len(r.Compaction.Messages) > 0 {
			checkpoint, checkpointTime, start = r.Compaction, r.Time, i+1
		}
	}
	var raw []Timed
	if checkpoint != nil {
		for _, m := range checkpoint.Messages {
			raw = append(raw, Timed{Message: m, Time: checkpointTime})
		}
	}
	for _, r := range records[start:] {
		if r.Type == "message" && r.Message != nil {
			raw = append(raw, Timed{Message: *r.Message, Time: r.Time})
		}
	}
	out, _ := recoverToolResults(raw, s.unconfirmed)
	return out
}
