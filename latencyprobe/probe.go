// Package latencyprobe measures how long a configured model takes to start
// answering, through the same client and with the same tool declarations a
// conversation uses.
//
// It exists because "the model is slow" has several unrelated causes that look
// identical from the page: the provider's own queue, the size of the prompt, a
// slower serving path for requests that declare tools, or reasoning effort.
// The probe sends the same short question in a few shapes that differ in one
// respect each, interleaved so a busy minute at the provider lands on every
// shape alike, and reports the first-token time of each.
package latencyprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// Options selects what to measure.
type Options struct {
	Config config.Resolved
	// Rounds is how many times every case is sent. Cases are interleaved
	// within a round. Zero means three.
	Rounds int
	// Efforts adds one case per value: the tool-declaring request with a
	// planning prompt and that reasoning_effort. Empty adds none.
	Efforts []string
	// Timeout bounds one call. Zero means three minutes.
	Timeout time.Duration
	// Cwd is named in the system prompt only; nothing is read or written.
	Cwd string
	// Pause separates calls. Zero means half a second.
	Pause time.Duration
	// Progress, when set, is told about each finished call.
	Progress func(line string)
}

// Sample is one call.
type Sample struct {
	TTFBMS      int64  `json:"ttfb_ms"`
	TTFTMS      int64  `json:"ttft_ms"`
	FirstTextMS int64  `json:"first_text_ms,omitempty"`
	TotalMS     int64  `json:"total_ms"`
	Input       int64  `json:"input_tokens,omitempty"`
	Cached      int64  `json:"cached_tokens,omitempty"`
	Reasoning   int64  `json:"reasoning_tokens,omitempty"`
	Stop        string `json:"stop_reason,omitempty"`
	Error       string `json:"error,omitempty"`
}

// Case is one request shape and what it measured.
type Case struct {
	Name string `json:"name"`
	// Tools is how many tool declarations the request carried; ToolBytes is
	// their size on the wire.
	Tools     int      `json:"tools"`
	ToolBytes int      `json:"tool_bytes,omitempty"`
	Samples   []Sample `json:"samples"`
	// Medians over the samples that succeeded.
	OK          int   `json:"ok"`
	TTFTMS      int64 `json:"ttft_ms"`
	TTFTMinMS   int64 `json:"ttft_min_ms"`
	TTFTMaxMS   int64 `json:"ttft_max_ms"`
	FirstTextMS int64 `json:"first_text_ms,omitempty"`
	TotalMS     int64 `json:"total_ms"`
	Input       int64 `json:"input_tokens,omitempty"`
	Reasoning   int64 `json:"reasoning_tokens,omitempty"`
}

// Report is a finished probe.
type Report struct {
	Model    string `json:"model"`
	Endpoint string `json:"endpoint"`
	Rounds   int    `json:"rounds"`
	Cases    []Case `json:"cases"`
}

const (
	question     = "你好"
	planQuestion = "我有一个 3 万行的销售 CSV（列：日期、地区、品类、销售额、成本），想做成带透视汇总和趋势图的 Excel 周报，并且每周一自动更新。先想清楚整体做法，再开始第一步。"
)

type probeCase struct {
	name   string
	client *llm.OpenAIClient
	system string
	prompt string
	tools  []llm.ToolSchema
}

// Run sends every case Rounds times and returns the measurements. A failed
// call is recorded on its sample and does not stop the probe.
func Run(ctx context.Context, o Options) (*Report, error) {
	if o.Rounds <= 0 {
		o.Rounds = 3
	}
	if o.Timeout <= 0 {
		o.Timeout = 3 * time.Minute
	}
	if o.Pause <= 0 {
		o.Pause = 500 * time.Millisecond
	}
	if o.Cwd == "" {
		o.Cwd = "."
	}
	cfg := o.Config
	schemas := defaultSchemas(o.Cwd)
	toolBytes := 0
	if wire, err := llm.ToolsWireJSON(schemas); err == nil {
		toolBytes = len(wire)
	}
	system := agent.SystemPrompt(o.Cwd, agent.CitationSection())

	client := func(compat llm.Compatibility, extra map[string]any) *llm.OpenAIClient {
		return llm.New(llm.Options{
			BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: cfg.Model, Headers: cfg.Headers,
			ExtraBody: extra, MaxTokens: cfg.MaxTokens, Compatibility: compat,
			// No retries: a retried call would report the retry policy, not the model.
			MaxRetries: -1, Timeout: o.Timeout,
		})
	}
	configured := client(cfg.Compatibility, cfg.ExtraBody)
	native := llm.Compatibility{PreserveReasoning: cfg.Compatibility.PreserveReasoning}
	text := llm.Compatibility{ToolCalls: "json", ToolHistory: "text", PreserveReasoning: cfg.Compatibility.PreserveReasoning}

	cases := []probeCase{
		{name: "bare question, no system prompt, no tools", client: configured, prompt: question},
		{name: "system prompt, no tools", client: configured, system: system, prompt: question},
		{name: fmt.Sprintf("system prompt + %d tools, native function calling", len(schemas)),
			client: client(native, cfg.ExtraBody), system: system, prompt: question, tools: schemas},
		{name: fmt.Sprintf("system prompt + %d tools, written into the prompt (text protocol)", len(schemas)),
			client: client(text, cfg.ExtraBody), system: system, prompt: question, tools: schemas},
	}
	for _, effort := range o.Efforts {
		effort = strings.TrimSpace(effort)
		if effort == "" {
			continue
		}
		extra := map[string]any{}
		for k, v := range cfg.ExtraBody {
			extra[k] = v
		}
		extra["reasoning_effort"] = effort
		cases = append(cases, probeCase{
			name:   fmt.Sprintf("planning request with tools, reasoning_effort=%s", effort),
			client: client(native, extra), system: system, prompt: planQuestion, tools: schemas,
		})
	}

	report := &Report{Model: cfg.Model, Endpoint: cfg.BaseURL, Rounds: o.Rounds}
	for _, c := range cases {
		entry := Case{Name: c.name, Tools: len(c.tools)}
		if len(c.tools) > 0 {
			entry.ToolBytes = toolBytes
		}
		report.Cases = append(report.Cases, entry)
	}
	for round := 1; round <= o.Rounds; round++ {
		for i, c := range cases {
			if err := ctx.Err(); err != nil {
				return report, err
			}
			s := measure(ctx, c, o.Timeout)
			report.Cases[i].Samples = append(report.Cases[i].Samples, s)
			if o.Progress != nil {
				o.Progress(fmt.Sprintf("round %d/%d  %-66s %s", round, o.Rounds, c.name, sampleLine(s)))
			}
			select {
			case <-ctx.Done():
				return report, ctx.Err()
			case <-time.After(o.Pause):
			}
		}
	}
	for i := range report.Cases {
		summarise(&report.Cases[i])
	}
	return report, nil
}

func measure(ctx context.Context, c probeCase, timeout time.Duration) Sample {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := c.client.Stream(callCtx, c.system, []llm.Message{llm.UserText(c.prompt)}, c.tools, nil)
	s := Sample{
		TTFBMS: resp.Timing.TTFB.Milliseconds(), TTFTMS: resp.Timing.TTFT.Milliseconds(),
		FirstTextMS: resp.Timing.FirstText.Milliseconds(), TotalMS: resp.Timing.Total.Milliseconds(),
		Input: resp.Usage.Input, Cached: resp.Usage.CacheRead, Reasoning: resp.Usage.Reasoning,
		Stop: string(resp.StopReason),
	}
	switch {
	case err != nil:
		s.Error = err.Error()
	case resp.Timing.TTFT <= 0:
		s.Error = "the call returned no content"
	}
	return s
}

func summarise(c *Case) {
	var ttft, firstText, total, input, reasoning []int64
	for _, s := range c.Samples {
		if s.Error != "" {
			continue
		}
		c.OK++
		ttft = append(ttft, s.TTFTMS)
		total = append(total, s.TotalMS)
		if s.FirstTextMS > 0 {
			firstText = append(firstText, s.FirstTextMS)
		}
		if s.Input > 0 {
			input = append(input, s.Input)
		}
		reasoning = append(reasoning, s.Reasoning)
	}
	if len(ttft) == 0 {
		return
	}
	sort.Slice(ttft, func(i, j int) bool { return ttft[i] < ttft[j] })
	c.TTFTMS, c.TTFTMinMS, c.TTFTMaxMS = median(ttft), ttft[0], ttft[len(ttft)-1]
	c.FirstTextMS, c.TotalMS = median(firstText), median(total)
	c.Input, c.Reasoning = median(input), median(reasoning)
}

// median is the middle value, the lower of the two for an even count: with a
// handful of samples an interpolated number would be one nobody measured.
func median(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[(len(sorted)-1)/2]
}

func sampleLine(s Sample) string {
	if s.Error != "" {
		return "failed: " + s.Error
	}
	line := fmt.Sprintf("first token %5.1fs  whole call %5.1fs", seconds(s.TTFTMS), seconds(s.TotalMS))
	if s.Input > 0 {
		line += fmt.Sprintf("  prompt %d tokens (%d cached)", s.Input, s.Cached)
	}
	return line
}

func seconds(ms int64) float64 { return float64(ms) / 1000 }

// FormatJSON renders the report as indented JSON.
func FormatJSON(r *Report) (string, error) {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// FormatText renders the report as a table with one reading aid: how much the
// tool declarations add to the first token.
func FormatText(r *Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Latency probe: %s via %s (%d rounds, cases interleaved)\n", r.Model, r.Endpoint, r.Rounds)
	b.WriteString(strings.Repeat("=", 80) + "\n\n")
	for _, c := range r.Cases {
		fmt.Fprintf(&b, "%s\n", c.Name)
		if c.OK == 0 {
			reason := "no samples"
			if len(c.Samples) > 0 {
				reason = c.Samples[len(c.Samples)-1].Error
			}
			fmt.Fprintf(&b, "    every call failed: %s\n", reason)
			continue
		}
		fmt.Fprintf(&b, "    first token: median %.1fs (%.1f–%.1f, %d of %d calls)", seconds(c.TTFTMS), seconds(c.TTFTMinMS), seconds(c.TTFTMaxMS), c.OK, len(c.Samples))
		if c.FirstTextMS > 0 {
			fmt.Fprintf(&b, "   first text: %.1fs", seconds(c.FirstTextMS))
		}
		fmt.Fprintf(&b, "   whole call: %.1fs\n", seconds(c.TotalMS))
		detail := []string{}
		if c.Input > 0 {
			detail = append(detail, fmt.Sprintf("prompt %d tokens", c.Input))
		}
		if c.ToolBytes > 0 {
			detail = append(detail, fmt.Sprintf("%d tool declarations, %d bytes", c.Tools, c.ToolBytes))
		}
		if c.Reasoning > 0 {
			detail = append(detail, fmt.Sprintf("%d reasoning tokens", c.Reasoning))
		}
		if len(detail) > 0 {
			fmt.Fprintf(&b, "    %s\n", strings.Join(detail, "; "))
		}
	}
	if len(r.Cases) >= 4 && r.Cases[1].OK > 0 && r.Cases[2].OK > 0 {
		b.WriteString("\nReading:\n")
		fmt.Fprintf(&b, "  Declaring tools natively adds %+.1fs to the first token over the same system prompt without tools.\n",
			seconds(r.Cases[2].TTFTMS-r.Cases[1].TTFTMS))
		if r.Cases[3].OK > 0 {
			fmt.Fprintf(&b, "  The same tools written into the prompt instead: %+.1fs.\n", seconds(r.Cases[3].TTFTMS-r.Cases[1].TTFTMS))
		}
		if r.Cases[0].OK > 0 {
			fmt.Fprintf(&b, "  The system prompt alone adds %+.1fs over a bare question.\n", seconds(r.Cases[1].TTFTMS-r.Cases[0].TTFTMS))
		}
	}
	return b.String()
}

// defaultSchemas is the tool set a browser-enabled conversation declares: the
// file and shell built-ins, the task list, the information library, the browser
// and delegation. Nothing is executed; the registry is built for its schemas.
func defaultSchemas(cwd string) []llm.ToolSchema {
	registry := tools.New(tools.Options{
		Cwd:         cwd,
		Todo:        true,
		Information: &tools.Information{},
		Browser:     schemaOnlyBrowser{},
		Subagent:    &tools.Subagent{Cwd: cwd, Bg: &tools.BgRunner{}, Browser: schemaOnlyBrowser{}},
	})
	all := registry.All()
	schemas := make([]llm.ToolSchema, 0, len(all))
	for _, t := range all {
		schemas = append(schemas, llm.ToolSchema{Name: t.Name(), Description: t.Description(), InputSchema: t.InputSchema()})
	}
	return schemas
}

// schemaOnlyBrowser lets the browser tool be declared without a browser.
type schemaOnlyBrowser struct{}

func (schemaOnlyBrowser) BrowserBackend() string { return tools.BrowserBackendNative }
func (schemaOnlyBrowser) Execute(context.Context, json.RawMessage) (tools.BrowserReply, error) {
	return tools.BrowserReply{}, fmt.Errorf("the latency probe does not execute browser actions")
}
