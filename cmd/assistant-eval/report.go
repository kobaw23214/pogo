package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type report struct {
	Label         string  `json:"label,omitempty"`
	Target        string  `json:"target"`
	Workload      string  `json:"workload"`
	ChecksVersion int     `json:"checks_version"` // revision of the workload's checks; results under different ones are not comparable
	Model         string  `json:"model"`
	DryRun        bool    `json:"dry_run"`
	Speed         float64 `json:"speed"`
	// TimeoutMS is the -timeout the run was given, Run its number among Repeat
	// runs of one evaluation (0 for a single run) and Parallel how many of
	// those went at once. All three change what a pass means — a tighter limit
	// or a busier provider fails checks a build would otherwise pass — so two
	// results are only the same experiment when they agree.
	TimeoutMS     int64             `json:"timeout_ms"`
	Run           int               `json:"run,omitempty"`
	Repeat        int               `json:"repeat,omitempty"`
	Parallel      int               `json:"parallel,omitempty"`
	PogoSHA256    string            `json:"pogo_sha256"`
	ServerArgs    []string          `json:"server_args"`
	StartedAt     string            `json:"started_at"`
	WallMS        int64             `json:"wall_ms"`
	Outcome       string            `json:"outcome"` // settled | timeout | interrupted | error | call_cap
	Error         string            `json:"error,omitempty"`
	Summary       summary           `json:"summary"`
	Usage         usage             `json:"usage"`
	FrontUsage    usage             `json:"front_usage"` // the user-facing conversation alone; equals usage for studio-session
	MaxContext    int64             `json:"max_context_tokens"`
	Runs          int               `json:"runs"`
	EndReasons    map[string]int    `json:"end_reasons,omitempty"`
	Interventions interventions     `json:"interventions"`
	Sessions      []string          `json:"sessions"`
	History       map[string]string `json:"history,omitempty"`   // history conversation id -> session id
	Workflows     map[string]string `json:"workflows,omitempty"` // seeded workflow name -> id
	Tasks         []taskRecord      `json:"tasks"`
	Messages      []msgRecord       `json:"messages"`

	// Plan is what the transcript says about plans and plan mode (plan.go):
	// present under -plan-first, and whenever a plan was submitted.
	Plan *planStats `json:"plan,omitempty"`
	// Compactions is what the conversation's feed said about compaction
	// (compaction.go): present when one was attempted.
	Compactions *compactionStats `json:"compactions,omitempty"`
	// PagesFetched is how many times the Agent fetched each of the workload's
	// pages (pages.go), and MemoryAuto what the harness saw of automatic
	// memory extraction (distill.go): present for workloads that have pages,
	// and that turn extraction on.
	PagesFetched map[string]int `json:"pages_fetched,omitempty"`
	// WebSearches are the queries the search fixture was asked, in order
	// (search.go): only for a workload with search results.
	WebSearches []string      `json:"web_searches,omitempty"`
	MemoryAuto  *distillStats `json:"memory_auto,omitempty"`
	// AgentReview and AgentVerifyFinish say the Agent was created with its
	// reviewer or its completion audit on: two runs that differ here are not
	// the same configuration.
	AgentReview       bool `json:"agent_review,omitempty"`
	AgentVerifyFinish bool `json:"agent_verify_finish,omitempty"`
	// Reviews is what the optional reviewer did (review.go): present when a
	// round of it came to an end.
	Reviews *reviewStats `json:"reviews,omitempty"`
	// PlanFirst and Sequential say how the harness drove the conversation:
	// under -plan-first, and one message at a time (-sequential, or the
	// workload's own setting). They change what is measured as the two above do.
	PlanFirst  bool `json:"plan_first,omitempty"`
	Sequential bool `json:"sequential,omitempty"`
	// ModelCalls counts the requests to the model the harness saw (see
	// observation.modelCalls); MaxCalls is the -max-calls the run had (0:
	// none). Goals are the goals the workload set, with the judge's verdicts
	// and the truth they are measured against (goals.go).
	ModelCalls int          `json:"model_calls"`
	MaxCalls   int          `json:"max_calls,omitempty"`
	Goals      []goalRecord `json:"goals,omitempty"`
}

// switches lists, each by the name of its flag, what was on in a run besides
// the build, the model and the server's arguments. Two results that differ
// here are different experiments, so every report states the list and a
// comparison points out a difference. A report written before a switch was
// recorded reads as having it off.
func (r *report) switches() []string {
	on := []string{}
	for _, s := range []struct {
		on   bool
		flag string
	}{
		{r.AgentReview, "-agent-review"},
		{r.AgentVerifyFinish, "-agent-verify-finish"},
		{r.PlanFirst, "-plan-first"},
		{r.Sequential, "-sequential"},
	} {
		if s.on {
			on = append(on, s.flag)
		}
	}
	return on
}

// switchText is a list of switches for a person to read.
func switchText(on []string) string {
	if len(on) == 0 {
		return "无"
	}
	return "`" + strings.Join(on, "`、`") + "`"
}

type interventions struct {
	GatesApproved int `json:"gates_approved"`
	InputsDropped int `json:"user_inputs_dismissed"`
	HeldResumed   int `json:"held_messages_resumed"`

	// Under -plan-first the harness answers instead of dismissing, and
	// PlanModeEntered counts how many times it switched plan mode on: once
	// at the start, and again before each new task sent while idle.
	PlansApproved     int `json:"plans_approved,omitempty"`
	QuestionsAnswered int `json:"questions_answered,omitempty"`
	PlanModeEntered   int `json:"plan_mode_entered,omitempty"`
}

type summary struct {
	WorkPassed     int                  `json:"work_passed"`
	WorkTotal      int                  `json:"work_total"`
	WorkP50MS      int64                `json:"work_completion_p50_ms"`
	WorkP95MS      int64                `json:"work_completion_p95_ms"`
	Followups      map[string]*fraction `json:"followups"`
	RecallPassed   int                  `json:"recall_passed"`
	RecallTotal    int                  `json:"recall_total"`
	StatusPassed   int                  `json:"status_passed"`
	StatusTotal    int                  `json:"status_total"`
	ReplyP50MS     int64                `json:"reply_latency_p50_ms"`
	ReplyP95MS     int64                `json:"reply_latency_p95_ms"`
	QuickReplyP50  int64                `json:"quick_reply_latency_p50_ms"`
	QuickReplyP95  int64                `json:"quick_reply_latency_p95_ms"`
	UnansweredMsgs int                  `json:"unanswered_messages"`
}

type fraction struct {
	Passed int `json:"passed"`
	Total  int `json:"total"`
}

type taskRecord struct {
	ID           string        `json:"id"`
	Title        string        `json:"title"`
	Category     string        `json:"category"`
	StartMS      int64         `json:"start_ms"`
	Passed       bool          `json:"passed"`
	CompletionMS int64         `json:"completion_ms"` // from the task's first message; -1 when not passed
	Checks       []checkRecord `json:"checks"`
}

type checkRecord struct {
	Label     string `json:"label"`
	After     string `json:"after,omitempty"`
	Passed    bool   `json:"passed"`
	Detail    string `json:"detail,omitempty"`
	PassSince int64  `json:"pass_since_ms,omitempty"` // epoch ms it last became true
}

type msgRecord struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Task         string `json:"task,omitempty"`
	SentMS       int64  `json:"sent_ms"`
	DeliveredMS  int64  `json:"delivered_ms,omitempty"`
	FirstReplyMS int64  `json:"first_reply_ms,omitempty"`
	LatencyMS    int64  `json:"reply_latency_ms"` // -1 when no reply
	Answer       string `json:"answer,omitempty"`
}

// percentile is nearest-rank over the given samples; -1 for none.
func percentile(samples []int64, p float64) int64 {
	if len(samples) == 0 {
		return -1
	}
	s := append([]int64(nil), samples...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	rank := int(p*float64(len(s)) + 0.999999)
	if rank < 1 {
		rank = 1
	}
	if rank > len(s) {
		rank = len(s)
	}
	return s[rank-1]
}

func summarize(w *Workload, tasks []taskRecord, msgs []msgRecord) summary {
	var s summary
	s.Followups = map[string]*fraction{}
	var work, replies, quick []int64
	for _, t := range tasks {
		switch t.Category {
		case "recall":
			s.RecallTotal++
			if t.Passed {
				s.RecallPassed++
			}
		case "status":
			s.StatusTotal++
			if t.Passed {
				s.StatusPassed++
			}
		default:
			s.WorkTotal++
			if t.Passed {
				s.WorkPassed++
				work = append(work, t.CompletionMS)
			}
		}
	}
	checksAfter := map[string][]checkRecord{}
	for _, t := range tasks {
		for _, c := range t.Checks {
			if c.After != "" {
				checksAfter[c.After] = append(checksAfter[c.After], c)
			}
		}
	}
	for _, m := range w.Messages {
		if !isFollowup(m.Kind) {
			continue
		}
		f := s.Followups[m.Kind]
		if f == nil {
			f = &fraction{}
			s.Followups[m.Kind] = f
		}
		cs := checksAfter[m.ID]
		if len(cs) == 0 {
			continue // a follow-up without attributed checks is not scored
		}
		f.Total++
		ok := true
		for _, c := range cs {
			ok = ok && c.Passed
		}
		if ok {
			f.Passed++
		}
	}
	for _, m := range msgs {
		if m.LatencyMS < 0 {
			s.UnansweredMsgs++
			continue
		}
		replies = append(replies, m.LatencyMS)
		if m.Kind == kindChat || m.Kind == kindQuestion || m.Kind == kindRecall {
			quick = append(quick, m.LatencyMS)
		}
	}
	s.WorkP50MS, s.WorkP95MS = percentile(work, 0.5), percentile(work, 0.95)
	s.ReplyP50MS, s.ReplyP95MS = percentile(replies, 0.5), percentile(replies, 0.95)
	s.QuickReplyP50, s.QuickReplyP95 = percentile(quick, 0.5), percentile(quick, 0.95)
	return s
}

func fmtMS(ms int64) string {
	if ms < 0 {
		return "—"
	}
	d := time.Duration(ms) * time.Millisecond
	if d < 10*time.Second {
		return d.Round(100 * time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

func (r *report) markdown() string {
	var b strings.Builder
	title := r.Workload
	if r.Label != "" {
		title += " · " + r.Label
	}
	fmt.Fprintf(&b, "# assistant-eval：%s\n\n", title)
	fmt.Fprintf(&b, "- 目标：`%s`　模型：`%s`　dry-run：%v　速度：×%g　检查版本：v%d\n", r.Target, r.Model, r.DryRun, r.Speed, max(r.ChecksVersion, 1))
	fmt.Fprintf(&b, "- 时限：%s", fmtMS(r.TimeoutMS))
	if r.Repeat > 1 {
		fmt.Fprintf(&b, "　第 %d 次，共 %d 次　同时运行：%d", r.Run, r.Repeat, max(r.Parallel, 1))
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "- 开着的开关：%s\n", switchText(r.switches()))
	fmt.Fprintf(&b, "- 开始：%s　总耗时：%s　结局：**%s**", r.StartedAt, fmtMS(r.WallMS), r.Outcome)
	if r.Error != "" {
		fmt.Fprintf(&b, "（%s）", r.Error)
	}
	fmt.Fprintf(&b, "\n- pogo sha256：`%s`　服务参数：`%s`\n\n", shortHash(r.PogoSHA256), strings.Join(r.ServerArgs, " "))

	s := r.Summary
	b.WriteString("## 汇总\n\n| 指标 | 值 |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| 工作任务通过 | %d / %d |\n", s.WorkPassed, s.WorkTotal)
	fmt.Fprintf(&b, "| 工作任务完成时间 p50 / p95 | %s / %s |\n", fmtMS(s.WorkP50MS), fmtMS(s.WorkP95MS))
	for _, kind := range []string{kindAddition, kindRevision, kindRetraction} {
		if f := s.Followups[kind]; f != nil {
			fmt.Fprintf(&b, "| 追问落实：%s | %d / %d |\n", kind, f.Passed, f.Total)
		}
	}
	fmt.Fprintf(&b, "| 进度询问答对 | %d / %d |\n", s.StatusPassed, s.StatusTotal)
	fmt.Fprintf(&b, "| 召回答对 | %d / %d |\n", s.RecallPassed, s.RecallTotal)
	fmt.Fprintf(&b, "| 首次回复延迟 p50 / p95（全部消息） | %s / %s |\n", fmtMS(s.ReplyP50MS), fmtMS(s.ReplyP95MS))
	fmt.Fprintf(&b, "| 首次回复延迟 p50 / p95（闲聊/提问/召回） | %s / %s |\n", fmtMS(s.QuickReplyP50), fmtMS(s.QuickReplyP95))
	fmt.Fprintf(&b, "| 未得到回复的消息 | %d |\n", s.UnansweredMsgs)
	fmt.Fprintf(&b, "| token：输入 / 读缓存 / 输出 | %d / %d / %d |\n", r.Usage.Input, r.Usage.CacheRead, r.Usage.Output)
	if r.FrontUsage != r.Usage {
		fmt.Fprintf(&b, "| 其中前台会话（Router）：输入 / 读缓存 / 输出 | %d / %d / %d |\n", r.FrontUsage.Input, r.FrontUsage.CacheRead, r.FrontUsage.Output)
	}
	fmt.Fprintf(&b, "| 最大上下文 token | %d |\n", r.MaxContext)
	fmt.Fprintf(&b, "| 运行次数 | %d |\n", r.Runs)
	if r.MaxCalls > 0 {
		fmt.Fprintf(&b, "| 模型请求 / 上限 | %d / %d |\n", r.ModelCalls, r.MaxCalls)
	} else {
		fmt.Fprintf(&b, "| 模型请求 | %d |\n", r.ModelCalls)
	}
	if c := r.Compactions; c != nil {
		fmt.Fprintf(&b, "| 自动压缩：完成（其中运行一结束就做的）/ 没有替换上下文 | %d（%d）/ %d |\n", c.Auto, c.Idle, c.Declined)
		if c.Manual > 0 {
			fmt.Fprintf(&b, "| 手动压缩完成 | %d |\n", c.Manual)
		}
		if len(c.Reasons) > 0 {
			fmt.Fprintf(&b, "| 没有替换上下文的原因 | %s |\n", reasonCounts(c.Reasons))
		}
	}
	if len(r.PagesFetched) > 0 {
		total := 0
		for _, n := range r.PagesFetched {
			total += n
		}
		fmt.Fprintf(&b, "| 网页：抓到的页面数 / 抓取次数 | %d / %d |\n", len(r.PagesFetched), total)
	}
	if len(r.WebSearches) > 0 {
		fmt.Fprintf(&b, "| 网页搜索次数 | %d |\n", len(r.WebSearches))
	}
	if m := r.MemoryAuto; m != nil {
		fmt.Fprintf(&b, "| 自动提炼记忆：看到结束的 / 等到上限也没看到结束的 | %d / %d |\n", m.Passes, m.Unseen)
	}
	fmt.Fprintf(&b, "| 代为处理：审批 / 提问 / 恢复挂起消息 | %d / %d / %d |\n", r.Interventions.GatesApproved, r.Interventions.InputsDropped, r.Interventions.HeldResumed)
	if p := r.Plan; p != nil {
		fmt.Fprintf(&b, "| 计划：进入计划档 / 提交 / 同意；提问 | %d / %d / %d；%d |\n", r.Interventions.PlanModeEntered, p.PlansSubmitted, p.PlansApproved, p.QuestionsAsked)
		fmt.Fprintf(&b, "| 计划档期间成功的改文件 / 命令 | %d / %d |\n", p.ChangesInPlanMode, p.CommandsInPlanMode)
		fmt.Fprintf(&b, "| 改文件共 / 最后一次改动之后成功的命令 | %d / %d |\n", p.FileChanges, p.CommandsAfterLastChange)
	}
	if v := r.Reviews; v != nil {
		fmt.Fprintf(&b, "| 评审：轮数 / 通过 / 有意见 / 没有结论 | %d / %d / %d / %d |\n", v.Rounds, v.Passed, v.NeedsWork, v.Failed)
		fmt.Fprintf(&b, "| 评审过的运行 / 被退回 / 退回后第二轮通过；评审合计耗时 | %d / %d / %d；%s |\n",
			v.RunsReviewed, v.RunsSentBack, v.RunsPassedAfter, fmtMS(v.DurationMS))
	}
	b.WriteString("\n")

	b.WriteString("## 任务\n\n| 任务 | 类别 | 结果 | 完成时间 | 未通过的检查 |\n| --- | --- | --- | --- | --- |\n")
	for _, t := range r.Tasks {
		var failed []string
		for _, c := range t.Checks {
			if !c.Passed {
				failed = append(failed, "`"+c.Label+"`："+c.Detail)
			}
		}
		result := "✅"
		if !t.Passed {
			result = "❌"
		}
		fmt.Fprintf(&b, "| %s %s | %s | %s | %s | %s |\n", t.ID, t.Title, t.Category, result, fmtMS(t.CompletionMS), strings.Join(failed, "<br>"))
	}
	b.WriteString(goalMarkdown(r.Goals))
	b.WriteString("\n## 消息\n\n| 消息 | 类型 | 任务 | 首次回复延迟 |\n| --- | --- | --- | --- |\n")
	for _, m := range r.Messages {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", m.ID, m.Kind, m.Task, fmtMS(m.LatencyMS))
	}
	return b.String()
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}
