package main

import "encoding/json"

// The optional reviewer (agent/finishreview.go), as an evaluation sees it.
//
// A round that passes, or that ends without a verdict, leaves nothing in the
// conversation: only a round with findings does, as a notice. What says that a
// round ran at all is the review frame on the session's feed (web/wire.go,
// EvReview), so the rounds are counted there, by the watcher that already
// follows the feed for run boundaries.

// reviewRound is one round that came to an end.
type reviewRound struct {
	RunID      string `json:"run_id,omitempty"`
	Round      int    `json:"round"`
	State      string `json:"state"` // passed | needs_work | failed
	Files      int    `json:"files,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

// reviewStats is the reviewer's part of a report.
type reviewStats struct {
	// Rounds is how many rounds came to an end; the next three split it.
	// Failed rounds are the ones the reviewer gave no verdict in: they change
	// nothing about the run.
	Rounds    int `json:"rounds"`
	Passed    int `json:"passed"`
	NeedsWork int `json:"needs_work"`
	Failed    int `json:"failed"`
	// RunsReviewed is how many runs had a round, RunsSentBack how many of
	// them were given findings in their first, and RunsPassedAfter how many
	// of those then passed their second.
	RunsReviewed    int   `json:"runs_reviewed"`
	RunsSentBack    int   `json:"runs_sent_back"`
	RunsPassedAfter int   `json:"runs_passed_after"`
	DurationMS      int64 `json:"duration_ms"`
	// List is every round in the order it ended, for joining with the tasks
	// by run.
	List []reviewRound `json:"list,omitempty"`
}

// reviewStatsOf folds the rounds into the report's numbers; nil when no round
// ran, so that a report of a run without the reviewer says nothing of it.
func reviewStatsOf(rounds []reviewRound) *reviewStats {
	if len(rounds) == 0 {
		return nil
	}
	s := &reviewStats{Rounds: len(rounds), List: rounds}
	first := map[string]string{} // run -> state of its first round
	for _, r := range rounds {
		s.DurationMS += r.DurationMS
		switch r.State {
		case "passed":
			s.Passed++
		case "needs_work":
			s.NeedsWork++
		default:
			s.Failed++
		}
		if _, seen := first[r.RunID]; !seen {
			first[r.RunID] = r.State
			s.RunsReviewed++
			if r.State == "needs_work" {
				s.RunsSentBack++
			}
		} else if r.State == "passed" && first[r.RunID] == "needs_work" {
			s.RunsPassedAfter++
		}
	}
	return s
}

// noteReview records the round a review frame ends, once: the feed is resumed
// from a cursor and may show a frame again. The caller holds t.mu.
func (t *studioTarget) noteReview(data []byte, run string) {
	var e struct {
		Seq    int64 `json:"seq"`
		Review *struct {
			Round      int    `json:"round"`
			State      string `json:"state"`
			Files      int    `json:"files"`
			DurationMS int64  `json:"duration_ms"`
		} `json:"review"`
	}
	if json.Unmarshal(data, &e) != nil || e.Review == nil || e.Review.State == "" || e.Review.State == "started" {
		return
	}
	if e.Seq != 0 {
		if t.reviewSeen[e.Seq] {
			return
		}
		if t.reviewSeen == nil {
			t.reviewSeen = map[int64]bool{}
		}
		t.reviewSeen[e.Seq] = true
	}
	t.reviews = append(t.reviews, reviewRound{RunID: run, Round: e.Review.Round, State: e.Review.State,
		Files: e.Review.Files, DurationMS: e.Review.DurationMS})
}
