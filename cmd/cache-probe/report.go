package main

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

type priceInfo struct {
	Input     float64 `json:"input"`
	CacheRead float64 `json:"cache_read"`
	Source    string  `json:"source"`
	// Ratio is Input over CacheRead; zero when cached reads are free.
	Ratio float64 `json:"ratio,omitempty"`
}

// stepResult is one step over every round: medians of what came back.
type stepResult struct {
	Step    string  `json:"step"`
	Label   string  `json:"label"`
	Samples int     `json:"samples"`
	Prompt  float64 `json:"prompt_tokens"`
	Cached  float64 `json:"cached_tokens"`
	// Kept is Cached over Prompt; Reread is Prompt minus Cached, what the
	// provider read afresh.
	Kept   float64 `json:"kept"`
	Reread float64 `json:"reread_tokens"`
	// Predicted is what the best-fitting order says this step should keep,
	// as a share of its request; absent for a step that says nothing about
	// the order.
	Predicted *float64 `json:"predicted_kept,omitempty"`
}

type appendResult struct {
	Verdict       string  `json:"verdict"`
	RereadTokens  float64 `json:"reread_tokens"`
	HistoryTokens float64 `json:"history_tokens"`
	// ExtraCost is what the re-read cost beyond a cached read, at the declared
	// prices, and CachedCost what the whole request costs when it is all
	// served from cache: the second is the unit the first is worth reading in.
	ExtraCost  float64 `json:"extra_cost,omitempty"`
	CachedCost float64 `json:"cached_cost,omitempty"`
}

type probeReport struct {
	Model         string     `json:"model"`
	Endpoint      string     `json:"endpoint"`
	Provider      string     `json:"provider"`
	Compatibility string     `json:"compatibility"`
	Rounds        int        `json:"rounds"`
	PauseMS       int64      `json:"pause_ms"`
	MaxTokens     int64      `json:"max_tokens"`
	HistoryKB     int        `json:"history_kb"`
	StartedAt     string     `json:"started_at"`
	Tools         int        `json:"tools"`
	Layers        layerBytes `json:"layer_bytes"`
	Samples       []sample   `json:"samples"`

	// What the samples say.
	AnsweredModels []string     `json:"answered_models,omitempty"`
	CacheFields    []string     `json:"cache_fields,omitempty"`
	Steps          []stepResult `json:"steps"`
	// Reach is the share of an identical request served from cache (the
	// repeat step); every prediction is scaled by it.
	Reach    float64      `json:"reach"`
	Sizes    sizes        `json:"layer_tokens"`
	Fits     []orderFit   `json:"order_fits,omitempty"`
	Order    string       `json:"order,omitempty"`
	Append   appendResult `json:"tool_appended"`
	Clearing float64      `json:"history_cleared_reread_tokens"`
	Price    *priceInfo   `json:"price,omitempty"`
	Warnings []string     `json:"warnings,omitempty"`
}

// read turns the samples into the findings.
func (r *probeReport) read() {
	byStep := map[string][]sample{}
	answered, fields := map[string]bool{}, map[string]bool{}
	failed := 0
	for _, s := range r.Samples {
		if s.Error != "" || s.Prompt == 0 {
			failed++
			continue
		}
		byStep[s.Step] = append(byStep[s.Step], s)
		if s.Model != "" {
			answered[s.Model] = true
		}
		if s.Field != "" {
			fields[s.Field] = true
		}
	}
	r.AnsweredModels, r.CacheFields = sortedKeys(answered), sortedKeys(fields)

	kept := map[string]float64{}
	for _, st := range steps {
		ss := byStep[st.name]
		res := stepResult{Step: st.name, Label: st.label, Samples: len(ss)}
		if len(ss) > 0 {
			var prompt, cached []float64
			for _, s := range ss {
				prompt, cached = append(prompt, float64(s.Prompt)), append(cached, float64(s.Cached))
			}
			res.Prompt, res.Cached = median(prompt), median(cached)
			res.Kept, res.Reread = res.Cached/res.Prompt, res.Prompt-res.Cached
			kept[st.name] = res.Cached
		}
		r.Steps = append(r.Steps, res)
	}
	step := func(name string) stepResult {
		for _, s := range r.Steps {
			if s.Step == name {
				return s
			}
		}
		return stepResult{}
	}

	if r.Price != nil && r.Price.CacheRead > 0 {
		r.Price.Ratio = r.Price.Input / r.Price.CacheRead
	}
	cold, repeat := step(stepCold), step(stepRepeat)
	if cold.Samples > 0 {
		r.Sizes = scaleLayers(r.Layers, int64(cold.Prompt))
	}
	if cold.Samples > 0 && repeat.Samples > 0 {
		r.Reach = repeat.Cached / cold.Prompt
	}

	switch {
	case len(r.CacheFields) == 0 && len(byStep) > 0:
		r.warn("这条线路的回复里没有缓存命中的数字（认得的字段：%s）。它可能不缓存，也可能用了这里不认识的字段名；下面关于命中的结论都不成立。", strings.Join(cacheFields, "、"))
	case repeat.Samples > 0 && r.Reach < 0.5:
		r.warn("原样再发一次只命中了 %.0f%%。可能是间隔太短，服务商还没存好前缀（加大 -pause 再跑），也可能请求低于它的最小缓存长度，或者这条线路不缓存。层的顺序没有据此推断。", 100*r.Reach)
	}
	if cold.Samples > 0 && cold.Cached > 0.05*cold.Prompt {
		r.warn("第一次请求就命中了 %.0f%%。每一轮的前缀是新的，按理不该命中；这条线路可能按别的方式缓存（比如只看工具声明或系统提示的一部分），结论要谨慎看。", 100*cold.Cached/cold.Prompt)
	}
	if again := step(stepBaseAgain); again.Samples > 0 && repeat.Samples > 0 && again.Cached < 0.8*repeat.Cached {
		r.warn("一轮结束时基础请求只命中 %.0f%%，比开头的 %.0f%% 少：这一轮里缓存被挤掉过，单步的结论要打折扣。", 100*again.Kept, 100*repeat.Kept)
	}
	for _, m := range r.AnsweredModels {
		if m != r.Model {
			r.warn("服务商说回答的模型是 %s，请求的是 %s。先确认这是同一个模型，再用这些数字。", m, r.Model)
		}
	}
	if failed > 0 {
		r.warn("%d 次请求失败或没有用量报告，没有计入（每次的错误在 JSON 结果的 samples 里）。", failed)
	}

	if len(r.CacheFields) > 0 && r.Reach >= 0.5 {
		r.Fits = fitOrder(kept, r.Sizes, cold.Prompt, r.Reach)
		if len(r.Fits) > 0 && r.Fits[0].Error <= goodFit {
			r.Order = r.Fits[0].Order
		}
		if r.Order != "" {
			for i := range r.Steps {
				s := &r.Steps[i]
				if p, ok := predicted(r.Order, s.Step, r.Sizes); ok && s.Prompt > 0 {
					share := p * r.Reach / s.Prompt
					s.Predicted = &share
				}
			}
		}
	}

	appended := step(stepToolAppended)
	r.Append = appendResult{Verdict: appendUnknown, RereadTokens: appended.Reread, HistoryTokens: r.Sizes.M}
	if appended.Samples > 0 && len(r.CacheFields) > 0 && r.Reach >= 0.5 {
		// What an identical request already leaves uncached is not the
		// append's doing.
		extra := appended.Reread - (1-r.Reach)*cold.Prompt
		r.Append.Verdict = appendVerdict(math.Max(extra, 0), r.Sizes.M)
		if r.Price != nil {
			r.Append.ExtraCost = appended.Reread * (r.Price.Input - r.Price.CacheRead) / 1e6
			r.Append.CachedCost = appended.Prompt * r.Price.CacheRead / 1e6
		}
	}
	if cleared := step(stepHistoryClear); cleared.Samples > 0 {
		r.Clearing = cleared.Reread
	}
}

func (r *probeReport) warn(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (r *probeReport) json() []byte {
	b, _ := json.MarshalIndent(r, "", "  ")
	return append(b, '\n')
}

func pct(f float64) string { return fmt.Sprintf("%.0f%%", 100*f) }

var appendVerdictText = map[string]string{
	appendRereadsHistory: "是：在工具列表末尾追加一个工具之后，系统提示和整段历史都要重读",
	appendKeepsHistory:   "否：追加的工具只让它自己是新的，前面的历史仍然命中",
	appendPartly:         "部分：重读了历史的一部分，看下面的数字",
	appendUnknown:        "没法判断（没有缓存数字，或者原样再发都没命中多少）",
}

// text is the report for reading in a terminal, in the order a reader needs
// it: what was measured, the two answers, then the evidence.
func (r *probeReport) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n# cache-probe：%s（%s，%s）\n\n", r.Model, r.Endpoint, r.Provider)
	fmt.Fprintf(&b, "- %s；%d 轮，每轮 %d 步，间隔 %s；max_tokens %d\n", r.Compatibility, r.Rounds, len(steps), fmtMS(r.PauseMS), r.MaxTokens)
	fmt.Fprintf(&b, "- 请求：工具声明 %d 个 %d 字节，系统提示 %d 字节，历史约 %d 字节；服务商数的第一次请求 %s token\n",
		r.Tools, r.Layers.Tools, r.Layers.System, r.Layers.Messages, tokens(r.stepPrompt(stepCold)))
	if len(r.AnsweredModels) > 0 {
		fmt.Fprintf(&b, "- 服务商报的模型：%s；缓存数字的字段：%s\n", strings.Join(r.AnsweredModels, "、"), orNone(r.CacheFields))
	}

	if len(r.Warnings) > 0 {
		b.WriteString("\n## 先看这几条\n\n")
		for _, w := range r.Warnings {
			fmt.Fprintf(&b, "- %s\n", w)
		}
	}

	b.WriteString("\n## 两个问题\n\n")
	b.WriteString("1. 缓存读取和新读取的价格比：")
	switch {
	case r.Price == nil:
		b.WriteString("没有价格。用 -price-input 和 -price-cached 填这条线路公布的价格（每百万 token，单位随意），或者写进 providers.json 的 price。\n")
	case r.Price.CacheRead == 0:
		fmt.Fprintf(&b, "缓存读取不收费（来自%s）。\n", r.Price.Source)
	default:
		fmt.Fprintf(&b, "新读取是缓存读取的 %.1f 倍（%g 对 %g，来自%s）。\n", r.Price.Ratio, r.Price.Input, r.Price.CacheRead, r.Price.Source)
	}
	fmt.Fprintf(&b, "2. 在工具列表末尾追加工具，会不会让整段历史重读：%s。\n", appendVerdictText[r.Append.Verdict])
	if r.Append.Verdict != appendUnknown {
		fmt.Fprintf(&b, "   追加那一次重读了 %s token，历史约 %s token", tokens(r.Append.RereadTokens), tokens(r.Append.HistoryTokens))
		if r.Price != nil && r.Append.CachedCost > 0 {
			fmt.Fprintf(&b, "；按上面的价格，多花 %.4g，相当于这个请求全部命中时的 %.1f 倍", r.Append.ExtraCost, r.Append.ExtraCost/r.Append.CachedCost)
		}
		b.WriteString("。\n")
	}

	b.WriteString("\n## 层的顺序\n\n")
	switch {
	case len(r.Fits) == 0:
		b.WriteString("没有推断（见上面几条）。\n")
	case r.Order == "":
		fmt.Fprintf(&b, "没有一种顺序对得上：最接近的是“%s”，误差 %s（超过 %s 就不采信）。看下面每一步的数字。\n", r.Fits[0].Label, pct(r.Fits[0].Error), pct(goodFit))
	default:
		fmt.Fprintf(&b, "这条线路按“%s”排（误差 %s", r.Fits[0].Label, pct(r.Fits[0].Error))
		if len(r.Fits) > 1 {
			fmt.Fprintf(&b, "；其次是“%s”，误差 %s", r.Fits[1].Label, pct(r.Fits[1].Error))
		}
		b.WriteString("）。改动哪一层，它后面的都要重读。\n")
	}
	fmt.Fprintf(&b, "清理一个最早的工具结果：重读 %s token（历史约 %s token）。\n", tokens(r.Clearing), tokens(r.Sizes.M))

	b.WriteString("\n## 每一步（各轮的中位数）\n\n| 步骤 | 次数 | 请求 token | 命中 | 命中比例 | 按推断的顺序应命中 |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, s := range r.Steps {
		want := "—"
		if s.Predicted != nil {
			want = pct(*s.Predicted)
		}
		if s.Samples == 0 {
			fmt.Fprintf(&b, "| %s | 0 | — | — | — | %s |\n", s.Label, want)
			continue
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s |\n", s.Label, s.Samples, tokens(s.Prompt), tokens(s.Cached), pct(s.Kept), want)
	}
	return b.String()
}

func (r *probeReport) stepPrompt(name string) float64 {
	for _, s := range r.Steps {
		if s.Step == name {
			return s.Prompt
		}
	}
	return 0
}

func tokens(f float64) string {
	if f >= 1000 {
		return fmt.Sprintf("%.1fk", f/1000)
	}
	return fmt.Sprintf("%.0f", f)
}

func orNone(list []string) string {
	if len(list) == 0 {
		return "没有"
	}
	return strings.Join(list, "、")
}

func fmtMS(ms int64) string {
	if ms%1000 == 0 {
		return fmt.Sprintf("%d 秒", ms/1000)
	}
	return fmt.Sprintf("%d 毫秒", ms)
}
