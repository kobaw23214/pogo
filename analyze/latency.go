package analyze

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Quantiles summarises one measurement over N samples, by nearest rank. The
// unit is whatever the field holding it says (milliseconds, tokens, calls).
type Quantiles struct {
	N   int   `json:"n"`
	P50 int64 `json:"p50"`
	P75 int64 `json:"p75"`
	P90 int64 `json:"p90"`
	Max int64 `json:"max"`
}

// ModelLatency is where the time of one model's calls went.
//
// A transcript records an assistant message that asked for tools together with
// those tools' results, after they ran. So the gap between a prompt (or tool
// results) and the next assistant record is a whole *step* — the model call plus
// the tools it asked for — not the call. Step is that gap, as observed. Call is
// the model's share: exact where the call was recorded with the message
// (llm.CallStats, written since 2026-11), and otherwise the step minus the
// recorded tool durations, which is an estimate and is counted as one.
type ModelLatency struct {
	Model string `json:"model"`
	Calls int    `json:"calls"`

	StepMS Quantiles `json:"step_ms"`
	CallMS Quantiles `json:"call_ms"`
	// FirstCallMS is CallMS for the first call after a user message only: how
	// long a person waited for the first step of an answer to finish.
	FirstCallMS Quantiles `json:"first_call_ms"`
	ToolMS      Quantiles `json:"tool_ms"`
	// Recorded counts calls whose own record was present; Estimated is the rest.
	Recorded  int `json:"recorded"`
	Estimated int `json:"estimated"`

	// The fields below exist only for recorded calls.
	//
	// TTFTMS is request to first content of any kind; FirstTextMS is request to
	// first visible text, over the calls that produced any.
	TTFTMS      Quantiles `json:"ttft_ms"`
	FirstTextMS Quantiles `json:"first_text_ms"`
	InputTokens Quantiles `json:"input_tokens"`
	// CacheShare is cached prompt tokens over all prompt tokens, summed across
	// recorded calls — the provider-side cache hit rate by volume.
	CacheShare float64 `json:"cache_share"`
	// ColdCalls counts recorded calls with a prompt of at least 4,000 tokens of
	// which less than half came from cache: the calls that paid a full prefill.
	ColdCalls int `json:"cold_calls"`
	// ColdCauses sorts those calls by why nothing was cached; see coldcalls.go.
	ColdCauses ColdCauses `json:"cold_causes"`
	// Prefix is how often each layer of the prompt prefix moved between
	// consecutive calls, cold or not.
	Prefix PrefixChanges `json:"prefix"`
}

// LatencyReport is the model-call latency of every session under a directory.
type LatencyReport struct {
	Dir string `json:"dir"`
	// Since is the cutoff in epoch milliseconds; zero means everything.
	Since      int64 `json:"since,omitempty"`
	Sessions   int   `json:"sessions"`
	Unreadable int   `json:"unreadable,omitempty"`
	Runs       int   `json:"runs"`
	// CallsPerRun counts model calls between one user message and the next.
	CallsPerRun Quantiles      `json:"calls_per_run"`
	Models      []ModelLatency `json:"models"`
	// CacheLifetimeMS is the cache lifetime the cold calls were sorted against.
	CacheLifetimeMS int64 `json:"cache_lifetime_ms"`
	// Cold lists every cold call with its cause, oldest first.
	Cold []ColdCall `json:"cold,omitempty"`
}

type latencyAgg struct {
	step, call, firstCall, tool, ttft, firstText, input []int64
	recorded, estimated, cold                           int
	inputSum, cacheSum                                  int64
}

// maxStepMS drops gaps that are not a step at all: a conversation resumed the
// next day leaves hours between two records.
const maxStepMS = 30 * 60 * 1000

// AnalyzeLatency walks dir recursively (conversations of an assistant live in
// subdirectories) and summarises model-call latency per model, over the calls
// recorded at or after since. It reads timings, token counts and tool names
// only, never message text.
func AnalyzeLatency(dir string, since int64) (*LatencyReport, error) {
	return AnalyzeLatencyWith(dir, since, LatencyOptions{})
}

// AnalyzeLatencyWith is AnalyzeLatency with its assumptions stated by the caller.
func AnalyzeLatencyWith(dir string, since int64, opt LatencyOptions) (*LatencyReport, error) {
	report := &LatencyReport{Dir: dir, Since: since}
	aggs := map[string]*latencyAgg{}
	tracker := newColdTracker(opt)
	report.CacheLifetimeMS = tracker.lifetime
	var perRun []int64

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			return nil // one unreadable subdirectory does not hide the rest
		}
		if d.IsDir() {
			// Workspace checkpoints are bare git repositories beside the
			// transcripts: large, and never holding one.
			if path != dir && (d.Name() == "checkpoints" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		chain, err := liveChain(path)
		if err != nil {
			report.Unreadable++
			return nil
		}
		report.Sessions++
		session, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			session = path
		}
		perRun = append(perRun, latencyFrom(chain, since, aggs, session, tracker)...)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read session directory: %w", err)
	}

	report.Cold = tracker.resolve()
	causes := map[string]*ColdCauses{}
	for _, c := range report.Cold {
		if causes[c.Model] == nil {
			causes[c.Model] = &ColdCauses{}
		}
		causes[c.Model].add(c.Cause)
	}

	report.Runs = len(perRun)
	report.CallsPerRun = quantiles(perRun)
	for model, a := range aggs {
		m := ModelLatency{
			Model: model, Calls: len(a.step),
			StepMS: quantiles(a.step), CallMS: quantiles(a.call), FirstCallMS: quantiles(a.firstCall),
			ToolMS: quantiles(a.tool), Recorded: a.recorded, Estimated: a.estimated,
			TTFTMS: quantiles(a.ttft), FirstTextMS: quantiles(a.firstText), InputTokens: quantiles(a.input),
			ColdCalls: a.cold, Prefix: tracker.prefixChanges(model),
		}
		if c := causes[model]; c != nil {
			m.ColdCauses = *c
		}
		if a.inputSum > 0 {
			m.CacheShare = float64(a.cacheSum) / float64(a.inputSum)
		}
		report.Models = append(report.Models, m)
	}
	sort.Slice(report.Models, func(i, j int) bool {
		if report.Models[i].Calls != report.Models[j].Calls {
			return report.Models[i].Calls > report.Models[j].Calls
		}
		return report.Models[i].Model < report.Models[j].Model
	})
	return report, nil
}

// latencyFrom adds one conversation's calls to aggs and returns the number of
// model calls in each of its runs that falls inside the window.
func latencyFrom(chain []record, since int64, aggs map[string]*latencyAgg, session string, tracker *coldTracker) []int64 {
	var messages []record
	models := map[int]string{} // index into messages -> model named by the latest meta record
	model := ""
	for _, r := range chain {
		if r.Type == "meta" && r.Meta != nil && r.Meta.Model != "" {
			model = r.Meta.Model
		}
		if r.Type == "message" && r.Message != nil {
			models[len(messages)] = model
			messages = append(messages, r)
		}
	}
	// modelOf is the model that produced a message: the one its own call
	// record names, and otherwise the session's at the time.
	modelOf := func(i int) string {
		name := models[i]
		if c := messages[i].Message.Call; c != nil && c.Model != "" {
			name = c.Model
		}
		if name == "" {
			name = "(unknown)"
		}
		return name
	}
	// Every request's prefix is noted before any is judged, and whatever the
	// window: an earlier request is what a later one could have hit.
	contexts := callContexts(chain)
	for i, r := range messages {
		if r.Message.Role == "assistant" {
			tracker.use(modelOf(i), r.Message, contexts[i].start)
		}
	}

	var perRun []int64
	inRun := int64(-1) // calls in the current run; -1 before the first prompt
	firstOfRun := false
	closeRun := func() {
		if inRun > 0 {
			perRun = append(perRun, inRun)
		}
	}
	for i, r := range messages {
		m := r.Message
		if m.Role == "user" {
			if !hasToolResult(m) {
				closeRun()
				inRun, firstOfRun = 0, true
			}
			continue
		}
		if m.Role != "assistant" || i == 0 || inRun < 0 {
			continue
		}
		prev := messages[i-1]
		if prev.Message.Role != "user" || r.Time < since {
			continue
		}
		step := r.Time - prev.Time
		if step <= 0 || step > maxStepMS {
			continue
		}
		inRun++

		name := modelOf(i)
		a := aggs[name]
		if a == nil {
			a = &latencyAgg{}
			aggs[name] = a
		}

		tool := int64(0)
		if i+1 < len(messages) {
			tool = toolTimeFor(m, messages[i+1].Message)
		}
		call := step - tool
		if call < 0 {
			call = 0
		}
		if c := m.Call; c != nil && c.TotalMS > 0 {
			call = c.TotalMS
			a.recorded++
			var before *messageRecord
			beforeModel, beforeStart := "", int64(0)
			if p := contexts[i].prev; p >= 0 {
				before, beforeModel, beforeStart = messages[p].Message, modelOf(p), contexts[p].start
			}
			tracker.observe(name, m, before, contexts[i])
			if c.TTFTMS > 0 {
				a.ttft = append(a.ttft, c.TTFTMS)
			}
			if c.FirstTextMS > 0 {
				a.firstText = append(a.firstText, c.FirstTextMS)
			}
			if c.Usage.Input > 0 {
				a.input = append(a.input, c.Usage.Input)
				a.inputSum += c.Usage.Input
				a.cacheSum += c.Usage.CacheRead
				if c.Usage.Input >= 4000 && c.Usage.CacheRead*2 < c.Usage.Input {
					a.cold++
					tracker.cold(session, name, beforeModel, r.Time, m, before, contexts[i], beforeStart)
				}
			}
		} else {
			a.estimated++
		}
		a.step = append(a.step, step)
		a.call = append(a.call, call)
		if hasToolUse(m) {
			a.tool = append(a.tool, tool)
		}
		if firstOfRun {
			a.firstCall = append(a.firstCall, call)
			firstOfRun = false
		}
	}
	closeRun()
	return perRun
}

func hasToolResult(m *messageRecord) bool {
	for _, b := range m.Content {
		if b.Type == "tool_result" {
			return true
		}
	}
	return false
}

func hasToolUse(m *messageRecord) bool {
	for _, b := range m.Content {
		if b.Type == "tool_use" {
			return true
		}
	}
	return false
}

// toolTimeFor sums the recorded durations of the results answering assistant's
// calls. A sum, not a maximum: batches of more than one call are rare and often
// sequential, and an overestimate of tool time only makes the model's share an
// underestimate — the conservative direction for a report about model latency.
func toolTimeFor(assistant, next *messageRecord) int64 {
	if next == nil || next.Role != "user" {
		return 0
	}
	ids := map[string]bool{}
	for _, b := range assistant.Content {
		if b.Type == "tool_use" && b.ID != "" {
			ids[b.ID] = true
		}
	}
	var total int64
	for _, b := range next.Content {
		if b.Type == "tool_result" && ids[b.ToolUseID] {
			total += b.DurationMS
		}
	}
	return total
}

func quantiles(values []int64) Quantiles {
	if len(values) == 0 {
		return Quantiles{}
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	at := func(p int) int64 {
		rank := (p*len(sorted) + 99) / 100 // nearest rank, rounded up
		if rank < 1 {
			rank = 1
		}
		if rank > len(sorted) {
			rank = len(sorted)
		}
		return sorted[rank-1]
	}
	return Quantiles{N: len(sorted), P50: at(50), P75: at(75), P90: at(90), Max: sorted[len(sorted)-1]}
}

// FormatLatencyJSON renders the report as indented JSON.
func FormatLatencyJSON(report *LatencyReport) (string, error) {
	b, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// FormatLatencyText renders the report for reading in a terminal.
func FormatLatencyText(report *LatencyReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Model Call Latency: %s\n", report.Dir)
	b.WriteString(strings.Repeat("=", 80) + "\n\n")
	if report.Since > 0 {
		fmt.Fprintf(&b, "Window: calls since %s\n", time.UnixMilli(report.Since).Format("2006-01-02 15:04"))
	}
	fmt.Fprintf(&b, "Sessions read: %d", report.Sessions)
	if report.Unreadable > 0 {
		fmt.Fprintf(&b, " (%d unreadable)", report.Unreadable)
	}
	b.WriteString("\n")
	if report.Runs == 0 {
		b.WriteString("No model calls in this window.\n")
		return b.String()
	}
	q := report.CallsPerRun
	fmt.Fprintf(&b, "Runs: %d    model calls per run: p50 %d, p75 %d, p90 %d, max %d\n", report.Runs, q.P50, q.P75, q.P90, q.Max)

	for _, m := range report.Models {
		fmt.Fprintf(&b, "\n%s — %d calls\n", m.Model, m.Calls)
		fmt.Fprintf(&b, "  One step (the call plus the tools it asked for):  %s\n", secondsLine(m.StepMS))
		how := fmt.Sprintf("%d recorded", m.Recorded)
		if m.Estimated > 0 {
			how += fmt.Sprintf(", %d estimated as step minus tool time", m.Estimated)
		}
		fmt.Fprintf(&b, "  The model call alone:                             %s   (%s)\n", secondsLine(m.CallMS), how)
		fmt.Fprintf(&b, "  First call after a user message:                  %s\n", secondsLine(m.FirstCallMS))
		if m.ToolMS.N > 0 {
			fmt.Fprintf(&b, "  Tools, per step that used any:                    %s\n", secondsLine(m.ToolMS))
		}
		if m.Recorded == 0 {
			b.WriteString("  First token, prompt size, cache share: not recorded in these transcripts yet.\n")
			continue
		}
		fmt.Fprintf(&b, "  First token (any content):                        %s\n", secondsLine(m.TTFTMS))
		if m.FirstTextMS.N > 0 {
			fmt.Fprintf(&b, "  First visible text:                               %s\n", secondsLine(m.FirstTextMS))
		}
		if m.InputTokens.N > 0 {
			fmt.Fprintf(&b, "  Prompt size: p50 %s, p90 %s tokens; served from cache: %.0f%%; cold calls: %d of %d\n",
				kTokens(m.InputTokens.P50), kTokens(m.InputTokens.P90), 100*m.CacheShare, m.ColdCalls, m.InputTokens.N)
		}
		if m.ColdCalls > 0 {
			fmt.Fprintf(&b, "  Cold calls by cause: %s\n", coldCausesLine(m.ColdCauses))
		}
		if p := m.Prefix; p.ToolSets > 0 {
			fmt.Fprintf(&b, "  Prompt prefix: %d tool sets and %d system prompts seen", p.ToolSets, p.SystemPrompts)
			if p.Pairs > 0 {
				fmt.Fprintf(&b, "; between consecutive calls the tool declarations changed %d times, the system prompt %d, the history %d (of %d)",
					p.Tools, p.System, p.History, p.Pairs)
			}
			b.WriteString("\n")
		}
	}
	if len(report.Cold) > 0 {
		fmt.Fprintf(&b, "\nCold calls are sorted against a cache lifetime of %s.\n",
			time.Duration(report.CacheLifetimeMS)*time.Millisecond)
		writeColdExamples(&b, report.Cold)
	}
	return b.String()
}

func secondsLine(q Quantiles) string {
	if q.N == 0 {
		return "no samples"
	}
	return fmt.Sprintf("p50 %5.1fs  p75 %5.1fs  p90 %5.1fs  (n=%d)",
		float64(q.P50)/1000, float64(q.P75)/1000, float64(q.P90)/1000, q.N)
}

func kTokens(n int64) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}
