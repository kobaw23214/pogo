package agent

import (
	"fmt"
	"unicode/utf8"

	"github.com/yosukeno/pogo/llm"
)

// Replay: what the view logic would have sent, request by request, for a
// transcript that already exists, under thresholds it was not run with.
//
// Choosing where clearing and compaction start (docs/sota-agent-core-roadmap.md,
// items 3 and 13) is a question about long conversations, and running long
// conversations against a model to answer it costs a day and a budget for every
// candidate. Most of the answer needs no model at all: given the history, which
// requests would have crossed which threshold, what each would have weighed,
// and how much of each a provider could have served from its cache, follow from
// the history and the view logic alone. That is what this replays.
//
// For every assistant message in the history — every model call — the request
// that produced it is rebuilt from the messages in front of it, the way the
// loop builds one:
//
//   - the tool-output budget's views (tool_budget.go), modelled by size;
//   - context editing, exactly: editContext with the frozen set carried from
//     request to request, compared against a prompt size computed with the
//     loop's own arithmetic (the previous request's size plus an estimate of
//     what has arrived since);
//   - the speaker view of a group conversation.
//
// # What is modelled rather than replayed
//
// Sizes are estimates throughout (llm.EstimateTokens, four bytes a token),
// where the loop has a provider's measurement for the previous request. The
// estimate reads high for Chinese (session.Composition.Calibration), so
// thresholds are crossed a little earlier here than in a session.
//
// The tool-output budget writes previews whose text carries a saved result's
// handle, which is random; replaying that text would make every run different.
// So the budget is replayed by size: the same planner decides each result's
// allowance when its batch arrives, and a result over its allowance is stood in
// for by its own first bytes up to that size and a fixed note. The size is the
// budget's; the text is not, and the prefix comparison sees the stand-in, which
// is as stable from request to request as the budget's own views are.
//
// Images are sent as their text stand-in: no file is read.
//
// Compaction is reported where it would trigger, at the start of a run whose
// prompt is over the threshold, and not performed: performing it needs a model
// to write the summary. Rows after the first such point describe a history the
// session would no longer have had.

// ReplayConfig is one set of thresholds to replay a history under.
type ReplayConfig struct {
	// ContextEdit is the clearing policy; a zero Trigger replays no clearing.
	ContextEdit ContextEditConfig
	// Budget is the tool-output budget; Disabled replays without one.
	Budget ToolOutputBudgetConfig
	// CompactThreshold is the prompt size at which a run would start with a
	// compaction; zero never compacts.
	CompactThreshold int64
	// FixedTokens is what every request carries before its history: the
	// system prompt and the tool declarations. A transcript does not record
	// it, so the caller says.
	FixedTokens int64
	// Window is the model's context window; a request over it would have been
	// refused. Zero does not check.
	Window int64
}

// ReplayRequest is one rebuilt request.
type ReplayRequest struct {
	// N is the request's number, from 1; Message is the index of the
	// assistant message it produced; Run is the run it belongs to, from 1.
	N       int `json:"n"`
	Message int `json:"message"`
	Run     int `json:"run"`
	// RunStart marks a run's first request, where compaction is decided.
	RunStart bool `json:"run_start,omitempty"`
	// HistoryTokens is the history as stored; BudgetedTokens the same after
	// the tool-output budget; PromptTokens what was sent, the fixed part
	// included, after clearing.
	HistoryTokens  int64 `json:"history_tokens"`
	BudgetedTokens int64 `json:"budgeted_tokens"`
	PromptTokens   int64 `json:"prompt_tokens"`
	// TriggerTokens is the size the clearing trigger and the compaction
	// threshold were compared against.
	TriggerTokens int64 `json:"trigger_tokens"`
	// Cleared is how many tool results are blanked in this request, and
	// NewlyCleared how many of those this request's pass added.
	Cleared      int `json:"cleared"`
	NewlyCleared int `json:"newly_cleared,omitempty"`
	// CommonMessages is how many leading messages are the same as in the
	// previous request, and CommonTokens their size with the fixed part: the
	// most a provider could serve from cache. FreshTokens is the rest, and
	// RewriteTokens the part of it the previous request also carried, as it
	// looks now — what editing the view cost in cache.
	CommonMessages int   `json:"common_messages"`
	CommonTokens   int64 `json:"common_tokens"`
	FreshTokens    int64 `json:"fresh_tokens"`
	RewriteTokens  int64 `json:"rewrite_tokens,omitempty"`
	// CompactBefore marks a run start whose prompt is over the compaction
	// threshold: the session would have compacted before this request.
	CompactBefore bool `json:"compact_before,omitempty"`
	// OverWindow marks a request bigger than the model's window.
	OverWindow bool `json:"over_window,omitempty"`
	// HistoryFP is the fingerprint of the rebuilt history
	// (llm.HistoryFingerprints). Replayed under the configuration a session
	// ran with and without a budget that reduced anything, it equals the
	// history fingerprint that session's call record carries — which is how
	// a replay is checked against what was really sent.
	HistoryFP string `json:"history_fp"`
}

// ReplayResult is a whole replay: the requests, and their totals.
type ReplayResult struct {
	Requests []ReplayRequest `json:"requests"`
	Runs     int             `json:"runs"`
	// MaxPrompt and FinalPrompt are the largest and the last request.
	MaxPrompt   int64 `json:"max_prompt_tokens"`
	FinalPrompt int64 `json:"final_prompt_tokens"`
	// ClearingPasses counts requests that cleared something new;
	// ClearedResults is how many results were blanked by the end.
	ClearingPasses int `json:"clearing_passes"`
	ClearedResults int `json:"cleared_results"`
	// FirstClearing is the number of the first request that cleared, 0 none.
	FirstClearing int `json:"first_clearing,omitempty"`
	// BudgetReduced counts tool results the budget held back.
	BudgetReduced int `json:"budget_reduced"`
	// SentTokens sums every request; FreshTokens what a provider could not
	// have served from cache; RewriteTokens the part of that caused by
	// editing the view rather than by new messages.
	SentTokens    int64 `json:"sent_tokens"`
	FreshTokens   int64 `json:"fresh_tokens"`
	RewriteTokens int64 `json:"rewrite_tokens"`
	// CompactRuns counts run starts over the compaction threshold, and
	// FirstCompact is the number of the first request before which a session
	// would have compacted, 0 none.
	CompactRuns  int `json:"compact_runs"`
	FirstCompact int `json:"first_compact,omitempty"`
	// OverWindow counts requests bigger than the window.
	OverWindow int `json:"over_window"`
}

// replayNote is the stand-in's closing line.
const replayNote = "\n[replay: %d of %d bytes; the rest is held back by the tool-output budget]"

// Replay rebuilds every request of a history under one configuration.
func Replay(history []llm.Message, cfg ReplayConfig) ReplayResult {
	var out ReplayResult
	// views holds the budget's stand-in for each result it reduced, decided
	// once, when the result's batch arrived: the budget never expands a view
	// it has established.
	views := map[toolResultPosition]string{}
	budgeted := 0 // messages whose results have been through the budget
	var frozen map[string]bool
	var prevView []llm.Message
	var prevFP []string
	var prevPrompt int64
	prevLen := 0
	run := 0

	budgetView := func(msgs []llm.Message) []llm.Message {
		if len(views) == 0 {
			return msgs
		}
		var view []llm.Message
		for i, m := range msgs {
			copied := false
			for j, b := range m.Content {
				text, ok := views[toolResultPosition{i, j}]
				if !ok || b.Type != llm.BlockToolResult {
					continue
				}
				if view == nil {
					view = append([]llm.Message(nil), msgs...)
				}
				if !copied {
					view[i].Content = append([]llm.Block(nil), m.Content...)
					copied = true
				}
				view[i].Content[j].Text = text
			}
		}
		if view == nil {
			return msgs
		}
		return view
	}
	// sizeSince is the loop's arithmetic: the previous request as sent, plus
	// an estimate of the messages that have arrived since.
	sizeSince := func(view []llm.Message, upTo int) int64 {
		if prevView == nil {
			return cfg.FixedTokens + llm.EstimateTokens(view[:upTo])
		}
		return prevPrompt + llm.EstimateTokens(view[prevLen:upTo])
	}

	for i, m := range history {
		if m.Role != llm.RoleAssistant {
			continue
		}
		msgs := history[:i]

		// Batches that arrived since the last request go through the budget,
		// each planned against the prompt as it stood in front of it.
		for ; budgeted < i; budgeted++ {
			if cfg.Budget.Disabled {
				continue
			}
			var results []llm.Block
			var positions []int
			for j, b := range history[budgeted].Content {
				if b.Type == llm.BlockToolResult {
					results, positions = append(results, b), append(positions, j)
				}
			}
			if len(results) == 0 {
				continue
			}
			costs, failures := make([]int64, len(results)), make([]bool, len(results))
			for k, b := range results {
				costs[k], failures[k] = estimatedToolText(b.Text), b.IsError
			}
			prior := sizeSince(budgetView(history[:budgeted]), budgeted)
			plan := planToolResultBudgetWhole(cfg.Budget, prior, costs, failures, nil)
			for k, b := range results {
				if costs[k] <= plan.PerResult[k] {
					continue
				}
				views[toolResultPosition{budgeted, positions[k]}] = budgetStandIn(b.Text, plan.PerResult[k])
				out.BudgetReduced++
			}
		}

		bv := budgetView(msgs)
		trigger := sizeSince(bv, len(bv))
		before := len(frozen)
		view, edit := editContext(bv, cfg.ContextEdit, frozen, trigger)
		if edit.cleared != nil {
			frozen = edit.cleared
		}
		view = speakerView(view)

		req := ReplayRequest{
			N: len(out.Requests) + 1, Message: i,
			HistoryTokens:  llm.EstimateTokens(msgs),
			BudgetedTokens: llm.EstimateTokens(bv),
			PromptTokens:   cfg.FixedTokens + llm.EstimateTokens(view),
			TriggerTokens:  trigger,
			Cleared:        edit.ClearedResults,
			NewlyCleared:   max(0, len(frozen)-before),
		}
		if runStarts(history, i) {
			run++
			req.RunStart = true
			if cfg.CompactThreshold > 0 && trigger >= cfg.CompactThreshold {
				req.CompactBefore = true
				out.CompactRuns++
				if out.FirstCompact == 0 {
					out.FirstCompact = req.N
				}
			}
		}
		req.Run = max(run, 1)

		fp := llm.MessageFingerprints(view)
		req.HistoryFP, _ = llm.HistoryFingerprints(view, -1)
		req.FreshTokens = req.PromptTokens
		if prevView != nil {
			k := 0
			for k < len(fp) && k < len(prevFP) && fp[k] == prevFP[k] {
				k++
			}
			// Each part estimated on its own messages: a difference of two
			// rounded estimates would leave a token of rewrite where nothing
			// was rewritten.
			req.CommonMessages = k
			req.CommonTokens = cfg.FixedTokens + llm.EstimateTokens(view[:k])
			req.FreshTokens = llm.EstimateTokens(view[k:])
			if k < prevLen {
				req.RewriteTokens = llm.EstimateTokens(view[k:min(prevLen, len(view))])
			}
		}
		if cfg.Window > 0 && req.PromptTokens > cfg.Window {
			req.OverWindow = true
			out.OverWindow++
		}
		if req.NewlyCleared > 0 {
			out.ClearingPasses++
			if out.FirstClearing == 0 {
				out.FirstClearing = req.N
			}
		}
		out.SentTokens += req.PromptTokens
		out.FreshTokens += req.FreshTokens
		out.RewriteTokens += req.RewriteTokens
		out.MaxPrompt = max(out.MaxPrompt, req.PromptTokens)
		out.FinalPrompt = req.PromptTokens
		out.Requests = append(out.Requests, req)

		prevView, prevFP, prevPrompt, prevLen = view, fp, req.PromptTokens, len(view)
	}
	out.Runs = run
	out.ClearedResults = len(frozen)
	return out
}

// runStarts reports whether the assistant message at i is the first reply of
// a run: the nearest message in front of it that is not an assistant's is a
// user's own words (no tool results, not steering), and the assistant message
// in front of that, if any, asked for no tools — the run before it had ended.
func runStarts(history []llm.Message, i int) bool {
	j := i - 1
	if j < 0 {
		return true
	}
	m := history[j]
	if m.Role != llm.RoleUser || m.Steering {
		return false
	}
	for _, b := range m.Content {
		if b.Type == llm.BlockToolResult {
			return false
		}
	}
	for k := j - 1; k >= 0; k-- {
		if history[k].Role == llm.RoleAssistant {
			return len(history[k].ToolCalls()) == 0
		}
	}
	return true
}

// budgetStandIn is the replay's stand-in for a result the budget reduced to
// allowance tokens: the result's own first bytes up to that size, and a note.
func budgetStandIn(text string, allowance int64) string {
	limit := max(0, int(allowance)*llm.BytesPerToken-len(fmt.Sprintf(replayNote, len(text), len(text))))
	keep := min(limit, len(text))
	for keep > 0 && keep < len(text) && !utf8.RuneStart(text[keep]) {
		keep--
	}
	return text[:keep] + fmt.Sprintf(replayNote, keep, len(text))
}
