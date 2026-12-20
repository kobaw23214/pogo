package analyze

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Why a call found no cache.
//
// A provider's usage report says how much of a prompt came from cache and
// nothing about why the rest did not. The reasons are few, and all but one of
// them are visible in a transcript once each call records what its prefix was
// (llm.CallStats: the tool declarations, the system prompt, the history):
//
//   - nothing could have been cached: the conversation's first request, with a
//     set of tools and a system prompt no other conversation had sent lately;
//   - the cache had expired: longer since the previous request than a provider
//     keeps a prefix;
//   - a different model answered, which has its own cache;
//   - a layer in front of the new messages changed: the tool declarations, the
//     system prompt, or the history itself (a compaction, or a view edit —
//     cleared tool results, a retired image);
//   - none of the above, which leaves the provider: an evicted entry, a request
//     routed to a machine that had not seen the prefix.
//
// The last is the only one this file cannot tell from the others, and it is
// what "unknown" means here: every layer was recorded, none moved, and the
// previous request was recent.
//
// # One cause per call, and why this order
//
// Several can hold at once: a conversation resumed the next morning with one
// more tool declared has both expired and changed. Each cold call is counted
// under one cause, the first that applies in the order below, and that order
// is "what would have made it cold whatever else happened" first. A request
// after a long pause is cold however stable the prompt was, so charging it to
// a layer change would overstate what the change cost. What is left under the
// layer causes is then the part that is in pogo's hands: misses that happened
// although the cache was still there to hit. Every layer that did move is
// listed on the call (ColdCall.Changed) whichever cause it was filed under.

// DefaultCacheLifetime is how long a provider is assumed to keep a prompt
// prefix after the last request that used it, when the caller does not say.
//
// Five minutes is the documented default on Anthropic's API and on Kimi's, and
// the lower end of what OpenAI states; the others pogo talks to publish no
// figure. It is a threshold for sorting calls into "paused too long" and "did
// not", not a measurement: a provider that keeps entries for an hour will show
// some calls filed as idle here that were in fact warm, and they are not cold
// calls in the first place, so they never reach this sorting.
const DefaultCacheLifetime = 5 * time.Minute

// LatencyOptions adjusts AnalyzeLatencyWith. The zero value is AnalyzeLatency.
type LatencyOptions struct {
	// CacheLifetime replaces DefaultCacheLifetime.
	CacheLifetime time.Duration
}

// The causes a cold call is filed under, in the order they are tried.
const (
	// CauseFirstCall: the conversation's first request, and no other
	// conversation under the directory sent the same model, tools and system
	// prompt within the cache lifetime before it.
	CauseFirstCall = "first_call"
	// CauseModelChanged: the previous request went to a different model.
	CauseModelChanged = "model_changed"
	// CauseIdle: longer since the previous request than the cache lifetime.
	CauseIdle = "idle"
	// CauseTools: the tool declarations differ from the previous request's.
	CauseTools = "tools_changed"
	// CauseSystem: the system prompt differs from the previous request's.
	CauseSystem = "system_changed"
	// CauseCompacted: the history was compacted since the previous request.
	CauseCompacted = "history_compacted"
	// CauseRewritten: the history in front of the new messages is not what the
	// previous request sent — tool results cleared, an image retired.
	CauseRewritten = "history_rewritten"
	// CauseNotRecorded: this call or the one before it carries no fingerprints
	// (a transcript from before they were recorded), so the layers cannot be
	// compared.
	CauseNotRecorded = "not_recorded"
	// CauseUnknown: everything was recorded, nothing moved, and the previous
	// request was recent. What remains is the provider.
	CauseUnknown = "unknown"
)

// ColdCauses counts one model's cold calls by cause. The fields add up to
// ModelLatency.ColdCalls.
type ColdCauses struct {
	FirstCall    int `json:"first_call"`
	ModelChanged int `json:"model_changed"`
	Idle         int `json:"idle"`
	Tools        int `json:"tools_changed"`
	System       int `json:"system_changed"`
	Compacted    int `json:"history_compacted"`
	Rewritten    int `json:"history_rewritten"`
	NotRecorded  int `json:"not_recorded"`
	Unknown      int `json:"unknown"`
}

func (c *ColdCauses) add(cause string) {
	switch cause {
	case CauseFirstCall:
		c.FirstCall++
	case CauseModelChanged:
		c.ModelChanged++
	case CauseIdle:
		c.Idle++
	case CauseTools:
		c.Tools++
	case CauseSystem:
		c.System++
	case CauseCompacted:
		c.Compacted++
	case CauseRewritten:
		c.Rewritten++
	case CauseNotRecorded:
		c.NotRecorded++
	default:
		c.Unknown++
	}
}

// PrefixChanges counts how often each layer of the prefix moved between one
// request and the next of the same conversation, whether or not the call came
// back cold. It is the stability of the prompt itself, which a provider that
// reports no cache figures still lets one measure.
type PrefixChanges struct {
	// Pairs is how many consecutive calls both carried fingerprints.
	Pairs int `json:"pairs"`
	// Tools, System and History count the pairs in which that layer differed.
	// History counts compactions and view edits alike.
	Tools   int `json:"tools"`
	System  int `json:"system"`
	History int `json:"history"`
	// ToolSets and SystemPrompts are how many distinct fingerprints of each
	// kind this model's calls carried in all. One agent used by many
	// conversations should show few: a system prompt count near the number of
	// conversations means something that varies per conversation is in it.
	ToolSets      int `json:"tool_sets"`
	SystemPrompts int `json:"system_prompts"`
}

// ColdCall is one call that paid a full prefill, with what the transcript says
// about why.
type ColdCall struct {
	// Session is the transcript, relative to the analysed directory.
	Session string `json:"session"`
	// Time is when the reply was recorded, in epoch milliseconds.
	Time      int64  `json:"time"`
	Model     string `json:"model"`
	Input     int64  `json:"input"`
	CacheRead int64  `json:"cache_read"`
	Cause     string `json:"cause"`
	// IdleMS is the time from the previous request of the conversation to this
	// one. Zero for a conversation's first.
	IdleMS int64 `json:"idle_ms,omitempty"`
	// Changed lists every layer that differs from the previous request,
	// whichever cause the call is filed under: "model", "tools", "system",
	// "history".
	Changed []string `json:"changed,omitempty"`
}

// callContext is what a transcript says about the request behind one
// assistant message.
type callContext struct {
	// prev is the index of the assistant message before this one, -1 for the
	// conversation's first.
	prev int
	// compacted reports a compaction record between prev and this message.
	compacted bool
	// start is when the request went out.
	start int64
}

// callContexts lines every assistant message of a chain up with the one
// before it. The result is indexed like the chain's message records.
//
// A request's start is taken as the time of the record in front of the reply:
// the prompt, or the tool results the previous step ended with. The reply's own
// record cannot be counted back from, because an assistant message that asked
// for tools is written together with their results, after they ran. Measured
// this way a tool that runs for ten minutes counts as ten idle minutes, which
// is what it is to a provider's cache.
func callContexts(chain []record) []callContext {
	var out []callContext
	prev, compacted := -1, false
	var before int64
	for _, r := range chain {
		if r.Type == "compaction" {
			compacted = true
			continue
		}
		if r.Type != "message" || r.Message == nil {
			continue
		}
		i := len(out)
		ctx := callContext{prev: -1, start: before}
		if r.Message.Role == "assistant" {
			ctx.prev, ctx.compacted = prev, compacted
			if ctx.start == 0 {
				ctx.start = r.Time
			}
			prev, compacted = i, false
		}
		out = append(out, ctx)
		before = r.Time
	}
	return out
}

type prefixKey struct{ model, tools, system string }

type pendingFirst struct {
	call  int // index into coldTracker.calls
	key   prefixKey
	start int64
}

// coldTracker collects, across every transcript of one analysis, what the
// attribution needs: the cold calls themselves, and when each fixed prefix
// was last sent by anyone.
type coldTracker struct {
	lifetime int64 // milliseconds
	// uses holds the start time of every fingerprinted request, by its fixed
	// prefix. A conversation's first request can only hit what some other
	// conversation left behind, so that question needs all of them.
	uses    map[prefixKey][]int64
	pending []pendingFirst
	calls   []ColdCall
	changes map[string]*PrefixChanges
	seen    map[string]*fingerprintSets
}

type fingerprintSets struct{ tools, system map[string]bool }

func newColdTracker(opt LatencyOptions) *coldTracker {
	lifetime := opt.CacheLifetime
	if lifetime <= 0 {
		lifetime = DefaultCacheLifetime
	}
	return &coldTracker{
		lifetime: lifetime.Milliseconds(),
		uses:     map[prefixKey][]int64{},
		changes:  map[string]*PrefixChanges{},
		seen:     map[string]*fingerprintSets{},
	}
}

// use notes that a request with this fixed prefix went out at start. Every
// fingerprinted call is noted, inside the report's window or not: a request
// from before the window still warmed the cache for one inside it.
func (t *coldTracker) use(model string, c *messageRecord, start int64) {
	if c.Call == nil || c.Call.ToolsFP == "" || c.Call.SystemFP == "" {
		return
	}
	key := prefixKey{model, c.Call.ToolsFP, c.Call.SystemFP}
	t.uses[key] = append(t.uses[key], start)
}

// layersChanged compares a call with the one before it, layer by layer.
// comparable is false when either lacks fingerprints.
func layersChanged(cur, prev *messageRecord, ctx callContext) (changed []string, comparable bool) {
	if cur.Call == nil || prev == nil || prev.Call == nil || cur.Call.ToolsFP == "" || prev.Call.ToolsFP == "" {
		if ctx.compacted {
			changed = append(changed, "history")
		}
		return changed, false
	}
	if cur.Call.ToolsFP != prev.Call.ToolsFP {
		changed = append(changed, "tools")
	}
	if cur.Call.SystemFP != prev.Call.SystemFP {
		changed = append(changed, "system")
	}
	if ctx.compacted || cur.Call.HeadFP != "" && prev.Call.HistoryFP != "" && cur.Call.HeadFP != prev.Call.HistoryFP {
		changed = append(changed, "history")
	}
	return changed, true
}

// observe counts the layer changes between a recorded call and the one before
// it. Called for every recorded call inside the report's window.
func (t *coldTracker) observe(model string, cur, prev *messageRecord, ctx callContext) {
	if cur.Call == nil || cur.Call.ToolsFP == "" {
		return
	}
	sets := t.seen[model]
	if sets == nil {
		sets = &fingerprintSets{tools: map[string]bool{}, system: map[string]bool{}}
		t.seen[model] = sets
	}
	sets.tools[cur.Call.ToolsFP] = true
	sets.system[cur.Call.SystemFP] = true

	changed, comparable := layersChanged(cur, prev, ctx)
	if !comparable {
		return
	}
	pc := t.changes[model]
	if pc == nil {
		pc = &PrefixChanges{}
		t.changes[model] = pc
	}
	pc.Pairs++
	for _, layer := range changed {
		switch layer {
		case "tools":
			pc.Tools++
		case "system":
			pc.System++
		case "history":
			pc.History++
		}
	}
}

// cold files one cold call under its cause. prev and prevModel describe the
// assistant message before it in the conversation; prev is nil for the first.
func (t *coldTracker) cold(session, model, prevModel string, at int64, cur, prev *messageRecord, ctx callContext, prevStart int64) {
	call := ColdCall{
		Session: session, Time: at, Model: model,
		Input: cur.Call.Usage.Input, CacheRead: cur.Call.Usage.CacheRead,
	}
	if prev == nil {
		// Decided once every transcript has been read: whether anyone else had
		// sent this prefix lately.
		call.Cause = CauseFirstCall
		t.calls = append(t.calls, call)
		if cur.Call.ToolsFP != "" && cur.Call.SystemFP != "" {
			t.pending = append(t.pending, pendingFirst{
				call:  len(t.calls) - 1,
				key:   prefixKey{model, cur.Call.ToolsFP, cur.Call.SystemFP},
				start: ctx.start,
			})
		}
		return
	}

	if ctx.start > 0 && prevStart > 0 && ctx.start > prevStart {
		call.IdleMS = ctx.start - prevStart
	}
	changed, comparable := layersChanged(cur, prev, ctx)
	modelChanged := prevModel != "" && prevModel != model
	if modelChanged {
		changed = append([]string{"model"}, changed...)
	}
	call.Changed = changed

	has := func(layer string) bool {
		for _, c := range changed {
			if c == layer {
				return true
			}
		}
		return false
	}
	switch {
	case modelChanged:
		call.Cause = CauseModelChanged
	case call.IdleMS > t.lifetime:
		call.Cause = CauseIdle
	case has("tools"):
		call.Cause = CauseTools
	case has("system"):
		call.Cause = CauseSystem
	case ctx.compacted:
		call.Cause = CauseCompacted
	case has("history"):
		call.Cause = CauseRewritten
	case !comparable:
		call.Cause = CauseNotRecorded
	default:
		call.Cause = CauseUnknown
	}
	t.calls = append(t.calls, call)
}

// resolve settles the conversations' first calls now that every use of every
// prefix is known, and returns the cold calls oldest first.
//
// A first call whose fixed prefix some other request sent within the cache
// lifetime before it should have found that prefix cached; cold all the same,
// it is filed as unknown rather than excused as a first call.
func (t *coldTracker) resolve() []ColdCall {
	for _, times := range t.uses {
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	}
	for _, p := range t.pending {
		times := t.uses[p.key]
		// The latest use strictly before this request; the request itself is
		// in the list too.
		i := sort.Search(len(times), func(i int) bool { return times[i] >= p.start })
		if i > 0 && p.start-times[i-1] <= t.lifetime {
			t.calls[p.call].Cause = CauseUnknown
		}
	}
	sort.SliceStable(t.calls, func(i, j int) bool { return t.calls[i].Time < t.calls[j].Time })
	return t.calls
}

func (t *coldTracker) prefixChanges(model string) PrefixChanges {
	var pc PrefixChanges
	if c := t.changes[model]; c != nil {
		pc = *c
	}
	if s := t.seen[model]; s != nil {
		pc.ToolSets, pc.SystemPrompts = len(s.tools), len(s.system)
	}
	return pc
}

// causeLabels is the wording of each cause in the text report, in the order
// they are tried.
var causeLabels = []struct {
	cause, label string
}{
	{CauseFirstCall, "first call of a conversation"},
	{CauseModelChanged, "model changed"},
	{CauseIdle, "idle longer than the cache lifetime"},
	{CauseTools, "tool declarations changed"},
	{CauseSystem, "system prompt changed"},
	{CauseCompacted, "history compacted"},
	{CauseRewritten, "history rewritten (cleared results, retired images)"},
	{CauseNotRecorded, "fingerprints not recorded"},
	{CauseUnknown, "unknown"},
}

func (c ColdCauses) count(cause string) int {
	switch cause {
	case CauseFirstCall:
		return c.FirstCall
	case CauseModelChanged:
		return c.ModelChanged
	case CauseIdle:
		return c.Idle
	case CauseTools:
		return c.Tools
	case CauseSystem:
		return c.System
	case CauseCompacted:
		return c.Compacted
	case CauseRewritten:
		return c.Rewritten
	case CauseNotRecorded:
		return c.NotRecorded
	}
	return c.Unknown
}

// coldCausesLine renders one model's causes, largest first, leaving out the
// ones that did not occur.
func coldCausesLine(c ColdCauses) string {
	type entry struct {
		label string
		n     int
	}
	var entries []entry
	for _, l := range causeLabels {
		if n := c.count(l.cause); n > 0 {
			entries = append(entries, entry{l.label, n})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].n > entries[j].n })
	parts := make([]string, len(entries))
	for i, e := range entries {
		parts[i] = fmt.Sprintf("%s %d", e.label, e.n)
	}
	return strings.Join(parts, "; ")
}

// layerCause reports whether a cause is one of pogo's own making: a layer that
// moved while the cache was still there to hit.
func layerCause(cause string) bool {
	switch cause {
	case CauseTools, CauseSystem, CauseCompacted, CauseRewritten:
		return true
	}
	return false
}

// maxColdExamples bounds the calls the text report lists one by one. The JSON
// report carries all of them.
const maxColdExamples = 12

// writeColdExamples lists the most recent cold calls that a layer change
// caused, newest last: the ones worth opening a transcript for.
func writeColdExamples(b *strings.Builder, calls []ColdCall) {
	var layer []ColdCall
	for _, c := range calls {
		if layerCause(c.Cause) {
			layer = append(layer, c)
		}
	}
	if len(layer) == 0 {
		return
	}
	shown := layer
	if len(shown) > maxColdExamples {
		shown = shown[len(shown)-maxColdExamples:]
	}
	fmt.Fprintf(b, "\nCold calls caused by a layer change (%d", len(layer))
	if len(shown) < len(layer) {
		fmt.Fprintf(b, ", the latest %d shown", len(shown))
	}
	b.WriteString("):\n")
	for _, c := range shown {
		label := c.Cause
		for _, l := range causeLabels {
			if l.cause == c.Cause {
				label = l.label
			}
		}
		fmt.Fprintf(b, "  %s  %s  %s — %s; prompt %s tokens, %s from cache\n",
			time.UnixMilli(c.Time).Format("2006-01-02 15:04:05"), c.Session, c.Model, label,
			kTokens(c.Input), kTokens(c.CacheRead))
	}
}
