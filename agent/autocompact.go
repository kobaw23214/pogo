package agent

import (
	"fmt"
	"strconv"
	"strings"
)

// CompactConfig is the auto-compaction policy: the prompt size at which the
// driver should run Agent.Compact between runs. A zero Threshold disables it,
// which is the default — the manual /compact path never consults this.
//
// The agent itself never compacts on this config. v1's trigger is the driver's
// (main.go's run loop, web's Session.Start), between runs, because compaction
// has to move the session file and the persistence counters along with the
// history and those live above the loop; see docs/auto-compact.md for why that
// is the whole of v1 and what the in-run version costs.
type CompactConfig struct {
	// Threshold is the estimated prompt size that arms compaction, in the same
	// unit promptTokens reports — part the provider's own count, part estimate.
	Threshold int64
}

// CompactReserveFloor is the smallest headroom "-compact auto" keeps between
// the compaction threshold and the model's window.
//
// It has to cover the reply the model is about to write, the error in an
// estimate that is only part measured, and the growth of the run that starts
// after the check. 16384 is the value pi ships for the same role, and pi's
// check runs at the same place this one does — before the next user prompt.
const CompactReserveFloor = 16_384

// CompactReserveCap bounds headroom: one reply plus the next run's growth is an
// absolute budget, not a fixed share of a growing model window. Claude Code
// compacts around 967K on 1M (about 33K spare); Codex uses 90%. Pogo checks only
// between runs, so it allows 64K rather than 33K. forceClear handles in-run overflow.
const CompactReserveCap = 65_536

// autoCompactThreshold is shared by both automatic reductions, even when the
// session's actual -compact setting is manual or explicit. Zero means manual.
func autoCompactThreshold(modelWindow, workingWindow int) int64 {
	w := int64(WorkingWindow(modelWindow, workingWindow))
	limit := int64(modelWindow)
	if limit <= 0 {
		limit = w
	}
	reserve := max(int64(CompactReserveFloor), min(limit/10, int64(CompactReserveCap)))
	return max(int64(0), min(max(w*9/10, w-CompactReserveCap), limit-reserve))
}

// CompactKeepRecent is the verbatim tail the automatic paths keep through a
// compaction (CompactKeep). 20000 is the value pi and omp ship as their
// keepRecentTokens default and Codex budgets for retained user messages
// (COMPACT_USER_MESSAGE_MAX_TOKENS); Claude Code's window lands at 10–40K,
// Hermes protects the last 20 messages. The WorkOS tuning guide recommends
// 40000 for tool-heavy work on the argument that the tail is "the model's only
// verbatim transcript memory after compaction" — a knob, not a law, and one
// this constant deliberately does not expose until pogo has its own sessions
// to measure.
const CompactKeepRecent int64 = 20_000

// ParseCompactSpec resolves the -compact flag against the working window:
// modelWindow is what the catalogue declares for the model (zero when it
// declares nothing) and workingWindow what the model's entry configures (zero
// for the default). See WorkingWindow.
//
// "" and "off" keep compaction manual. "auto" uses
// C = min(max(9W/10, W-CompactReserveCap), L-R(L)), where
// R(L) = max(CompactReserveFloor, min(L/10, CompactReserveCap)). L is the model's
// declared limit, or W when unknown. This lets large windows fill with history
// while retaining bounded headroom; 200K still compacts at 180K, 128K at 111,616.
// Clearing is the cheaper, reversible first stage below C (ParseContextEdit).
//
// "auto:N%" remains a percentage of W; "auto:N" is an absolute token count.
// A nonpositive C resolves to manual. Below twice the reserve floor, compaction
// may precede clearing: fitting the reply takes priority on such tiny windows.
func ParseCompactSpec(spec string, modelWindow, workingWindow int) (CompactConfig, error) {
	w := int64(WorkingWindow(modelWindow, workingWindow))
	switch spec {
	case "", "off":
		return CompactConfig{}, nil
	case "auto":
		return CompactConfig{Threshold: autoCompactThreshold(modelWindow, workingWindow)}, nil
	}
	rest, ok := strings.CutPrefix(spec, "auto:")
	if !ok {
		return CompactConfig{}, fmt.Errorf(
			"-compact %q: want \"off\", \"auto\", \"auto:N%%\" or \"auto:N\" (a token count)", spec)
	}
	if pct, err := strconv.ParseInt(strings.TrimSuffix(rest, "%"), 10, 64); err == nil && strings.HasSuffix(rest, "%") {
		if pct < 1 || pct > 99 {
			return CompactConfig{}, fmt.Errorf("-compact %q: the percentage must be between 1 and 99", spec)
		}
		return CompactConfig{Threshold: w * pct / 100}, nil
	}
	n, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || n < 1 {
		return CompactConfig{}, fmt.Errorf(
			"-compact %q: want \"off\", \"auto\", \"auto:N%%\" or \"auto:N\" (a token count)", spec)
	}
	return CompactConfig{Threshold: n}, nil
}

// SetCompact re-points the auto-compaction threshold, which a model switch has
// to do for the same reason SetContextEdit exists: "auto" is a function of the
// working window, and that is per model. Same rule as SetClient:
// between runs only, on the goroutine that owns the agent.
func (a *Agent) SetCompact(cfg CompactConfig) { a.compactCfg = cfg }

// CompactThreshold is the prompt size at which the driver should compact, or 0
// when compaction is manual. Safe to read from any goroutine for the same
// reason ContextEditTrigger is: assigned between runs by the owning goroutine.
func (a *Agent) CompactThreshold() int64 { return a.compactCfg.Threshold }

// PromptTokens is the size ShouldCompact compares with the threshold: the whole
// prompt as the next request would send it — system prompt, tool declarations
// and conversation — part measured by the provider and part estimated (see
// promptTokens). Zero when nothing is measuring. Between runs only, like
// ShouldCompact.
//
// Exported for whoever reports a compaction. The sizes a compaction records
// (CompactResult.BeforeTokens and AfterTokens) count the conversation alone, so
// they can sit well under a threshold that was nonetheless crossed; this is the
// figure that explains why it fired.
func (a *Agent) PromptTokens() int64 { return a.promptTokens() }

// ShouldCompact reports whether the conversation has crossed the auto-compaction
// threshold. Between runs only — the estimate it reads (promptTokens) shares the
// single-writer rule of every counter here.
//
// Two messages is the same floor Compact itself enforces: below it there is
// nothing a summary could be smaller than, and asking the summariser would be
// the one call a session with one exchange in it can waste.
func (a *Agent) ShouldCompact() bool {
	if a.compactCfg.Threshold <= 0 || len(a.messages) < 2 {
		return false
	}
	return a.promptTokens() >= a.compactCfg.Threshold
}
