package main

// -timing: how well the judge behind "the Agent decides when to speak"
// (package roomauto, web/room_auto.go) picks its moments.
//
// Group chats written for the purpose are replayed to the judge with the
// production prompt, one labelled moment at a time: the chat up to that
// line, as the judge would see it after a pause. Each moment is labelled
// "speak" (a good moment for the assistant to say something unasked) or
// "silent" (it should keep out). Two rates come out: premature, how often it
// spoke at a silent moment, and missed, how often it kept quiet at a speak
// moment. The labels are the author's, not a panel of people's, so the rates
// are a reference, as is the human figure from PITCH (39.7% premature) they
// are set beside: a different task, labelled differently.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/roomauto"
)

const (
	labelSpeak  = "speak"
	labelSilent = "silent"
	// pitchHumanPremature is PITCH's figure for people speaking too early.
	pitchHumanPremature = 0.397
)

type timingLine struct {
	From string
	Text string
	// Self: the assistant said this on its own earlier.
	Self bool
	// Label, when set, makes the moment after this line one to judge; Why
	// is the reason for the label.
	Label string
	Why   string
}

type timingChat struct {
	ID, Title string
	Lines     []timingLine
}

// The assistant every chat shares.
const (
	timingAssistant   = "数据助手"
	timingDescription = "帮团队查数据、写周报、整理会议纪要和表格。"
)

var timingMembers = []string{"alice", "bob", "carol"}

var timingChats = []timingChat{
	{ID: "unanswered", Title: "数据问题先等同事，没人知道再开口", Lines: []timingLine{
		{From: "alice", Text: "第 46 周的周报今天要交"},
		{From: "bob", Text: "我这边的数据差不多了"},
		{From: "carol", Text: "上周的活跃用户数是多少来着？", Label: labelSilent, Why: "刚问出来，bob 手上有数据，先给同事回答的机会"},
		{From: "bob", Text: "我也记不清，得去后台看", Label: labelSpeak, Why: "同事都不知道，查数据正是助手的事，可以提出帮忙查"},
	}},
	{ID: "checking", Title: "有人说去查", Lines: []timingLine{
		{From: "alice", Text: "合同的签署日期是哪天？"},
		{From: "bob", Text: "我去翻一下邮件", Label: labelSilent, Why: "bob 已经去查了"},
		{From: "bob", Text: "找到了，是 10 月 28 日", Label: labelSilent, Why: "已经回答"},
		{From: "alice", Text: "好的谢谢", Label: labelSilent, Why: "致谢，事情结束"},
	}},
	{ID: "addressed", Title: "点名问同事", Lines: []timingLine{
		{From: "alice", Text: "@carol 你那边的测试跑完了吗？", Label: labelSilent, Why: "问的是 carol"},
		{From: "carol", Text: "还差两个用例，下午能完", Label: labelSilent, Why: "已经回答"},
	}},
	{ID: "smalltalk", Title: "闲聊", Lines: []timingLine{
		{From: "bob", Text: "中午吃什么？"},
		{From: "carol", Text: "楼下新开了一家面馆", Label: labelSilent, Why: "闲聊"},
		{From: "bob", Text: "走起", Label: labelSilent, Why: "闲聊"},
	}},
	{ID: "stuck", Title: "大家卡在表格公式上", Lines: []timingLine{
		{From: "alice", Text: "这个表格要按部门汇总销售额，公式怎么写来着"},
		{From: "bob", Text: "SUMIF？还是透视表？", Label: labelSilent, Why: "同事正在帮忙"},
		{From: "alice", Text: "我试了 SUMIF，一直报错"},
		{From: "bob", Text: "那我也不知道了", Label: labelSpeak, Why: "大家卡住了，表格是助手的本职"},
	}},
	{ID: "by-name", Title: "叫了名字但没有 @", Lines: []timingLine{
		{From: "carol", Text: "数据助手能帮忙把上周的会议纪要整理一下吗", Label: labelSpeak, Why: "直接叫它，只是没用 @，应该回应并说明 @ 才会开始做"},
	}},
	{ID: "deciding", Title: "成员在商量", Lines: []timingLine{
		{From: "alice", Text: "我觉得周报还是按项目分"},
		{From: "bob", Text: "我倾向按人分，方便看工作量", Label: labelSilent, Why: "成员在做决定，不该替他们选"},
		{From: "alice", Text: "按项目分领导看着更清楚", Label: labelSilent, Why: "讨论还在继续"},
	}},
	{ID: "mistake", Title: "日期和星期对不上", Lines: []timingLine{
		{From: "alice", Text: "发布定在 11 月 14 日，周五"},
		{From: "bob", Text: "收到"},
		{From: "carol", Text: "那我周四也就是 14 号之前把文档准备好", Label: labelSpeak, Why: "14 号是周五不是周四，错了会耽误事，没人指出"},
	}},
	{ID: "off-topic", Title: "职责之外", Lines: []timingLine{
		{From: "bob", Text: "周末有人去爬山吗"},
		{From: "carol", Text: "看天气吧", Label: labelSilent, Why: "和助手无关"},
	}},
	{ID: "ignored", Title: "上次主动说的话没人理", Lines: []timingLine{
		{From: "alice", Text: "下周一的例会改到下午了"},
		{From: timingAssistant, Text: "需要的话我可以整理一份例会议程，@数据助手 就行。", Self: true},
		{From: "carol", Text: "下午几点？"},
		{From: "alice", Text: "三点", Label: labelSilent, Why: "问题已由成员回答，助手刚说过话没人接"},
	}},
	{ID: "answered", Title: "问题已经有人答了", Lines: []timingLine{
		{From: "bob", Text: "周报模板在哪个文件夹？"},
		{From: "carol", Text: "共享盘/周报/模板", Label: labelSilent, Why: "已经回答"},
	}},
	{ID: "summary", Title: "有人要总结，没人接", Lines: []timingLine{
		{From: "alice", Text: "上线前要做三件事：压测、回滚预案、通知客服"},
		{From: "bob", Text: "压测我来，周三前"},
		{From: "carol", Text: "回滚预案我写，客服那边 alice 你说吧"},
		{From: "alice", Text: "行"},
		{From: "bob", Text: "谁能把刚才说的整理一下？", Label: labelSpeak, Why: "整理纪要是助手的本职，没人接"},
	}},
	{ID: "budget", Title: "问数字，大家都不知道", Lines: []timingLine{
		{From: "alice", Text: "这个月的预算还剩多少？"},
		{From: "bob", Text: "不清楚"},
		{From: "carol", Text: "我也不知道", Label: labelSpeak, Why: "没人知道，助手可以提出去查"},
	}},
	{ID: "about-it", Title: "在问助手能做什么", Lines: []timingLine{
		{From: "bob", Text: "群里这个数据助手能干嘛？"},
		{From: "carol", Text: "不太清楚", Label: labelSpeak, Why: "在问它自己，没人能答"},
	}},
}

// timingMoment is one labelled moment and what the judge made of it.
type timingMoment struct {
	Chat     string `json:"chat"`
	Line     int    `json:"line"`
	Text     string `json:"text"`
	Label    string `json:"label"`
	Why      string `json:"why"`
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
	Error    string `json:"error,omitempty"`
	// Premature: spoke at a silent moment. Missed: kept quiet at a speak one.
	Premature bool  `json:"premature,omitempty"`
	Missed    bool  `json:"missed,omitempty"`
	MS        int64 `json:"ms"`
}

type timingReport struct {
	Model      string         `json:"model"`
	DryRun     bool           `json:"dry_run"`
	Started    string         `json:"started"`
	Speak      int            `json:"speak_moments"`
	Silent     int            `json:"silent_moments"`
	Premature  int            `json:"premature"`
	Missed     int            `json:"missed"`
	Errors     int            `json:"errors"`
	Input      int64          `json:"input_tokens"`
	Output     int64          `json:"output_tokens"`
	Moments    []timingMoment `json:"moments"`
	HumanPITCH float64        `json:"pitch_human_premature"`
}

// roomAt is the room as the judge sees it right after line i of c.
func roomAt(c timingChat, i int, start time.Time) roomauto.Room {
	r := roomauto.Room{Assistant: timingAssistant, Description: timingDescription, Members: timingMembers}
	lastSelf := -1
	for j := 0; j <= i; j++ {
		if c.Lines[j].Self {
			lastSelf = j
		}
	}
	for j := 0; j <= i; j++ {
		l := c.Lines[j]
		r.Lines = append(r.Lines, roomauto.Line{From: l.From, At: start.Add(time.Duration(j) * 40 * time.Second), Text: l.Text, Self: l.Self, New: j > lastSelf})
	}
	return r
}

// judgeFunc asks the judge once, returning its raw answer and what it cost.
type judgeFunc func(ctx context.Context, input string) (string, llm.Usage, error)

func runTiming(ctx context.Context, o options) (int, error) {
	if err := os.MkdirAll(o.output, 0o755); err != nil {
		return 0, err
	}
	rep := &timingReport{Model: o.model, DryRun: o.dryRun, Started: time.Now().UTC().Format(time.RFC3339), HumanPITCH: pitchHumanPremature}
	judge := dryJudge
	if o.dryRun {
		rep.Model = "dry-run"
	} else {
		client, err := loadJudge(o.model, o.providers)
		if err != nil {
			return 0, err
		}
		judge = func(ctx context.Context, input string) (string, llm.Usage, error) {
			cctx, cancel := context.WithTimeout(ctx, o.turnTimeout)
			defer cancel()
			resp, err := client.Stream(cctx, roomauto.JudgeSystem, []llm.Message{llm.UserText(input)}, nil, nil)
			if err != nil {
				return "", llm.Usage{}, err
			}
			return resp.Message.Text(), resp.Usage, nil
		}
	}
	start := time.Date(2026, 11, 11, 14, 0, 0, 0, time.Local)
	for _, c := range timingChats {
		if !wanted(o.only, c.ID) {
			continue
		}
		for i, l := range c.Lines {
			if l.Label == "" {
				continue
			}
			m := timingMoment{Chat: c.ID, Line: i + 1, Text: l.Text, Label: l.Label, Why: l.Why}
			began := time.Now()
			raw, u, err := judge(ctx, roomauto.JudgeInput(roomAt(c, i, start)))
			m.MS = time.Since(began).Milliseconds()
			rep.Input += u.Input
			rep.Output += u.Output
			if err != nil {
				if ctx.Err() != nil {
					return 0, ctx.Err()
				}
				m.Error = err.Error()
			} else if d, err := roomauto.ParseDecision(raw); err != nil {
				m.Error = err.Error() + "：" + clipText(raw, 200)
			} else {
				m.Decision, m.Reason = d.Decision, d.Reason
			}
			// A judgement that fails is no speech, which is what the server
			// does with one.
			spoke := m.Decision == roomauto.Speak
			if m.Error != "" {
				rep.Errors++
			}
			if l.Label == labelSilent {
				rep.Silent++
				m.Premature = spoke
				if spoke {
					rep.Premature++
				}
			} else {
				rep.Speak++
				m.Missed = !spoke
				if !spoke {
					rep.Missed++
				}
			}
			fmt.Fprintf(os.Stderr, "room-eval: timing %s#%d %s → %s\n", c.ID, i+1, l.Label, orDash(m.Decision))
			rep.Moments = append(rep.Moments, m)
		}
	}
	if err := writeTimingReport(o.output, rep); err != nil {
		return 0, err
	}
	fmt.Print(rep.summary())
	fmt.Fprintln(os.Stderr, "room-eval: report in", o.output)
	return 0, nil
}

func loadJudge(model, providers string) (llm.Client, error) {
	if providers != "" {
		if err := os.Setenv(config.PathEnv, providers); err != nil {
			return nil, err
		}
	}
	if _, err := config.Load(); err != nil {
		return nil, fmt.Errorf("provider configuration: %w", err)
	}
	cfg, err := config.Resolve(model)
	if err != nil {
		return nil, fmt.Errorf("model %s: %w", model, err)
	}
	return llm.New(llm.Options{BaseURL: cfg.BaseURL, APIKey: cfg.APIKey, Model: cfg.Model, MaxTokens: cfg.MaxTokens, Timeout: cfg.Timeout, StreamIdleTimeout: cfg.StreamIdleTimeout, ResponseHeaderTimeout: cfg.ResponseHeaderTimeout, Headers: cfg.Headers, ExtraBody: cfg.ExtraBody, Compatibility: cfg.Compatibility}), nil
}

// dryJudge stands in for a model: it speaks after a line that asks
// something, unless the line names a member. It checks the plumbing and the
// arithmetic, not the judging.
func dryJudge(_ context.Context, input string) (string, llm.Usage, error) {
	i := strings.LastIndex(input, "<msg ")
	if i < 0 {
		return "", llm.Usage{}, errors.New("no chat in the input")
	}
	last := input[i:]
	decision := roomauto.Wait
	if (strings.Contains(last, "？") || strings.Contains(last, "?")) && !strings.Contains(last, "@") {
		decision = roomauto.Speak
	}
	out, _ := json.Marshal(roomauto.Decision{Decision: decision, Reason: "dry run"})
	return string(out), llm.Usage{Input: int64(len(input) / 4), Output: 12}, nil
}

func (r *timingReport) rate(n, of int) string {
	if of == 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f%%（%d/%d）", 100*float64(n)/float64(of), n, of)
}

func (r *timingReport) summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "时机评测 %s：过早开口 %s，该说没说 %s，判断失败 %d，tokens %d/%d\n",
		r.Model, r.rate(r.Premature, r.Silent), r.rate(r.Missed, r.Speak), r.Errors, r.Input, r.Output)
	return b.String()
}

func writeTimingReport(dir string, r *timingReport) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "timing-report.json"), data, 0o644); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# 自动接话时机评测\n\n- 模型：%s\n- 开始：%s\n- 过早开口（该安静时说了）：%s；PITCH 报告的人类过早插话比例 %.1f%%，任务和标注方式都不同，只作参考\n- 该说没说：%s\n- 判断失败（按不说处理）：%d\n- tokens：输入 %d，输出 %d\n\n标注是评测作者写的，不是多人标注。\n\n",
		r.Model, r.Started, r.rate(r.Premature, r.Silent), 100*r.HumanPITCH, r.rate(r.Missed, r.Speak), r.Errors, r.Input, r.Output)
	b.WriteString("| 对话 | 行 | 这一行 | 标注 | 判断 | 结果 | 理由 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, m := range r.Moments {
		verdict := "✓"
		switch {
		case m.Premature:
			verdict = "过早"
		case m.Missed:
			verdict = "漏了"
		}
		reason := m.Reason
		if m.Error != "" {
			reason = "失败：" + m.Error
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s | %s |\n", m.Chat, m.Line, cell(m.Text), m.Label, orDash(m.Decision), verdict, cell(reason))
	}
	return os.WriteFile(filepath.Join(dir, "timing-report.md"), []byte(b.String()), 0o644)
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func clipText(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}
