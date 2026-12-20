package agent

// The working window W is the prompt budget both reductions and the UI use.
// Users expect the full declared model window, including 1M, to be available by
// default. A per-model working_window may lower it to trade history for cost
// and latency; it never raises the model's hard limit.
//
// Compaction keeps bounded headroom for a reply and the next run's growth;
// reversible clearing starts no more than 128K below that point, or at W/2 on
// small windows. See ParseCompactSpec and ParseContextEdit.
//
// # History
//
// Until 2026-11-17 W defaulted to 200,000 even on a 1M model, on the argument
// that every token is billed again on each request, a longer prompt answers
// later, and results get worse as the input grows (docs/sota-agent-core-roadmap.md
// §3.1). Those costs are real and are written down in the roadmap's 2026-11-17
// note; the person running the product decided the window is theirs to use, as
// Claude Code (about 967K on 1M) and Codex (90%) let it be used. Lowering W per
// model is how to buy the old trade back.
//
// # A model with no declared window
//
// It gets the same policy as a known one, measured against the fallback below,
// because the model nobody declared a window for is the one whose limit nobody
// is watching. If its real window is smaller, the provider refuses a request
// before either threshold is reached, and the loop's forced clearing pass is
// what catches that (see forceClear).

// FallbackWorkingWindow is W when neither the model nor its entry declares a
// window. 200,000 is the size Claude Code assumed for a model it did not know.
const FallbackWorkingWindow = 200_000

// WorkingWindow resolves W from the model's window and the configured working
// window, either of which may be zero for "not declared". The result is always
// positive.
func WorkingWindow(modelWindow, configured int) int {
	w := configured
	if w <= 0 {
		w = modelWindow
	}
	if w <= 0 {
		w = FallbackWorkingWindow
	}
	if modelWindow > 0 && modelWindow < w {
		w = modelWindow
	}
	return w
}
