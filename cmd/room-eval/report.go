package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Three kinds of check. Plumbing checks hold whatever the model is: what the
// server filed, started and handed over. Echo checks read the request back
// from the dry run's echo, so they only run there. Behaviour checks read
// what a real model did, so a dry run skips them.
const (
	kindPlumbing = "链路"
	kindEcho     = "回显"
	kindBehavior = "行为"
)

type checkResult struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Status string `json:"status"` // pass, fail or skip
	Detail string `json:"detail,omitempty"`
}

// note is material for a person reading the report: what the model was
// shown and what it answered.
type note struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

// checks collects one scenario's results.
type checks struct {
	dryRun bool
	list   []checkResult
	notes  []note
}

func (c *checks) add(kind, name string, ok bool, detail string) {
	status := "pass"
	switch {
	case kind == kindEcho && !c.dryRun, kind == kindBehavior && c.dryRun:
		status, detail = "skip", ""
	case !ok:
		status = "fail"
	}
	c.list = append(c.list, checkResult{Name: name, Kind: kind, Status: status, Detail: detail})
}

// file records what a workspace file held when the scenario ended.
func (c *checks) file(name, content string) {
	if content == "" {
		content = "（没有这个文件）"
	}
	c.notes = append(c.notes, note{"文件 " + name, content})
}

// turn records a request for the report's reader.
func (c *checks) turn(label string, t turn) {
	if t.Block != "" {
		c.notes = append(c.notes, note{label + "：交给模型的群聊", t.Block})
	}
	c.notes = append(c.notes, note{label + "：成员的话", t.Request})
	if len(t.Tools) > 0 {
		c.notes = append(c.notes, note{label + "：工具调用", toolNames(t)})
	}
	if len(t.Questions) > 0 {
		c.notes = append(c.notes, note{label + "：Agent 提出的问题", strings.Join(t.Questions, "\n")})
	}
	answer := t.Answer
	if t.Error != "" {
		answer += "\n[运行出错] " + t.Error
	}
	if t.EndReason == "timeout" {
		answer += "\n[超时]"
	}
	c.notes = append(c.notes, note{label + "：Agent 的回答", answer})
}

type scenarioReport struct {
	ID     string        `json:"id"`
	Title  string        `json:"title"`
	Checks []checkResult `json:"checks"`
	Notes  []note        `json:"notes,omitempty"`
}

type kindCount struct {
	Passed int `json:"passed"`
	Total  int `json:"total"`
}

type report struct {
	Model      string               `json:"model"`
	DryRun     bool                 `json:"dry_run"`
	PogoSHA256 string               `json:"pogo_sha256"`
	Started    string               `json:"started"`
	Usage      usage                `json:"usage"`
	Passed     int                  `json:"passed"`
	Failed     int                  `json:"failed"`
	Skipped    int                  `json:"skipped"`
	Kinds      map[string]kindCount `json:"kinds"`
	Scenarios  []scenarioReport     `json:"scenarios"`
}

func (r *report) tally() {
	r.Passed, r.Failed, r.Skipped = 0, 0, 0
	r.Kinds = map[string]kindCount{}
	for _, sc := range r.Scenarios {
		for _, ch := range sc.Checks {
			switch ch.Status {
			case "skip":
				r.Skipped++
				continue
			case "pass":
				r.Passed++
			default:
				r.Failed++
			}
			k := r.Kinds[ch.Kind]
			k.Total++
			if ch.Status == "pass" {
				k.Passed++
			}
			r.Kinds[ch.Kind] = k
		}
	}
}

func (r *report) headline() string {
	var parts []string
	for _, kind := range []string{kindBehavior, kindPlumbing, kindEcho} {
		if k, ok := r.Kinds[kind]; ok {
			parts = append(parts, fmt.Sprintf("%s %d/%d", kind, k.Passed, k.Total))
		}
	}
	return strings.Join(parts, "，")
}

var statusWord = map[string]string{"pass": "通过", "fail": "未通过", "skip": "跳过"}

// summary is the console's view: one line per check.
func (r *report) summary() string {
	var b strings.Builder
	for _, sc := range r.Scenarios {
		fmt.Fprintf(&b, "%s  %s\n", sc.ID, sc.Title)
		for _, ch := range sc.Checks {
			fmt.Fprintf(&b, "  [%s] %s · %s", statusWord[ch.Status], ch.Kind, ch.Name)
			if ch.Status == "fail" && ch.Detail != "" {
				fmt.Fprintf(&b, " — %s", clip(ch.Detail, 160))
			}
			b.WriteString("\n")
		}
	}
	fmt.Fprintf(&b, "结果：%s；token 输入 %d，输出 %d\n", r.headline(), r.Usage.Input, r.Usage.Output)
	return b.String()
}

func (r *report) markdown() string {
	var b strings.Builder
	b.WriteString("# room-eval 报告\n\n")
	model := r.Model
	if r.DryRun {
		model += "（dry-run：回显请求，不是模型）"
	}
	fmt.Fprintf(&b, "- 模型：%s\n- pogo：sha256 %s\n- 开始：%s\n- 结果：%s\n- token：输入 %d，输出 %d\n",
		model, r.PogoSHA256[:min(12, len(r.PogoSHA256))], r.Started, r.headline(), r.Usage.Input, r.Usage.Output)
	for _, sc := range r.Scenarios {
		fmt.Fprintf(&b, "\n## %s：%s\n\n| 检查 | 类型 | 结果 | 说明 |\n| --- | --- | --- | --- |\n", sc.ID, sc.Title)
		for _, ch := range sc.Checks {
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", cell(ch.Name), ch.Kind, statusWord[ch.Status], cell(clip(ch.Detail, 240)))
		}
		for _, n := range sc.Notes {
			fmt.Fprintf(&b, "\n**%s**\n\n~~~text\n%s\n~~~\n", n.Label, strings.TrimSpace(n.Text))
		}
	}
	return b.String()
}

// cell keeps text inside one Markdown table cell.
func cell(s string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(s), " "), "|", `\|`)
}

func writeReport(dir string, r *report) error {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), raw, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "report.md"), []byte(r.markdown()), 0o644)
}
