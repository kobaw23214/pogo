package web

import (
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// Calls beside a run: a model call a conversation makes that is not a turn of
// any run — the recap written after one (recap.go), a question asked on the
// side of one (side_question.go), a review asked for by hand (code_review.go),
// a drawn block of an answer written again (diagram_repair.go).
//
// Two things set them apart from the run's own calls, and both are here so
// that there is one place for each.
//
// They are quiet. A run's client reports its retries to the conversation's
// stream, where the page shows "retrying…" on the run in progress, and feeds
// the run watchdog's sign of life. A call beside the run must do neither: a
// retry of a side question is not the run stalling, and its bytes arriving
// are not the run being alive.
//
// They are spent all the same, and counted in the two places a run's calls
// are. The usage ledger hears of each call from the client itself, which is
// wrapped in the ledger's meter like every client this server builds
// (usage_meter.go) — against the conversation's owner and its Agent, and
// marked with what the call was for, which is the one thing the ledger could
// not tell from the client. The conversation's own totals — the transcript's
// stats and the hub's live figure — would have been recorded by the run, and
// the run is over or is someone else's business, so each call is appended
// there as it returns, the way a background subagent's completion is
// (recordAsideSpend). All but a drawn block's repair, which a page asks for
// when a conversation is merely opened: its spend is kept beside the
// transcript, which it leaves as it was (diagram_repair.go).

// asideKind names what a call beside a run was for.
type asideKind string

const (
	asideRecap        asideKind = "recap"
	asideSideQuestion asideKind = "side_question"
)

// asideClient is client for a call beside a run: the same endpoint and
// options, with no retry notices to the stream and no sign of life to the
// run watchdog, and metered for the usage ledger under kind, against the
// conversation (Session.usageWho).
func (s *Session) asideClient(cfg config.Resolved, kind asideKind) llm.Client {
	return s.asideClientFor(cfg, kind, s.usageWho())
}

// asideClientFor is asideClient metered against who: in a room, a call one
// member asked for is that member's (diagram_repair.go).
func (s *Session) asideClientFor(cfg config.Resolved, kind asideKind, who usageWho) llm.Client {
	c := s.mgr.metered(s.newClient(cfg, func(llm.RetryInfo) {}, nil), cfg, fixedUsageWho(who))
	if m, ok := c.(*meteredClient); ok {
		m.kind = string(kind)
	}
	return c
}

// recordAsideSpend records what a call beside a run spent in the
// conversation's own totals: on disk, where they are summed from, and in the
// hub's live figure. The usage ledger is not written here: the client did
// that as the call returned.
func (s *Session) recordAsideSpend(kind asideKind, u llm.Usage) {
	if u.Input == 0 && u.Output == 0 {
		return
	}
	s.mu.Lock()
	if s.closing || s.store == nil {
		s.mu.Unlock()
		return
	}
	err := s.store.AppendStats(session.Stats{Usage: &session.UsageStats{
		Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, Reasoning: u.Reasoning,
	}})
	s.mu.Unlock()
	if err != nil {
		// Under-reported spend is worth saying; it must not cost the answer.
		s.hub.Publish(Event{Type: EvError, Error: "failed to record usage of a " + string(kind) + " call: " + err.Error()})
	}
	s.hub.RecordSpend(u)
}
