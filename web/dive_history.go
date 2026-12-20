package web

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

// Older controllers kept tool and model durations on the individual messages.
// Reconstruct only consecutive computer turns on the loaded branch. On disk a
// tool request and its result were committed together at the end of the tool.
func legacyDive(messages []Message, results map[string]ToolResult) *session.DiveTiming {
	if len(messages) < 2 || len(messages) > 385 {
		return nil
	}
	head := messages[0]
	if head.RunID == "" || head.TS <= 0 || head.DiveTiming != nil || head.Steering || head.Origin == llm.OriginLoop {
		return nil
	}
	d := &session.DiveTiming{RunID: head.RunID, Legacy: true}
	var toolCount int
	for _, m := range messages[1:] {
		if m.Role != "assistant" || m.TS < head.TS || m.RunID != "" && m.RunID != head.RunID {
			return nil
		}
		var callID, kind string
		for _, b := range m.Content {
			if b.Type != llm.BlockToolUse {
				continue
			}
			if b.Name != tools.ComputerName || callID != "" || !strings.HasPrefix(b.ID, "cu_") {
				return nil
			}
			var args struct {
				Action string `json:"action"`
			}
			if json.Unmarshal(b.Input, &args) != nil {
				return nil
			}
			callID, kind = b.ID, diveToolKind(args.Action)
			toolCount++
		}
		result := results[callID]
		end := m.TS - head.TS
		if end < d.TotalMS || result.DurationMS < 0 {
			return nil
		}
		start := end - result.DurationMS
		if c := m.Call; c != nil && c.TotalMS > 0 {
			status := "accepted"
			if callID == "" {
				status = "finish"
			}
			d.Steps = append(d.Steps, session.DiveStep{
				Kind: "model", AtMS: max(0, start-c.TotalMS), DurationMS: c.TotalMS, Model: c.Model, CallID: callID, Status: status,
				HTTPAttempts: c.Attempts, AttemptMS: c.AttemptTotalMS, TTFBMS: c.TTFBMS, TTFTMS: c.TTFTMS,
				FirstOutputMS: c.FirstOutputMS, LastContentMS: c.LastContentMS, ThinkingMS: c.ThinkingMS, GenerationMS: c.GenerationMS,
				UsageReported: c.UsageReported || c.Usage != (llm.Usage{}), Input: c.Usage.Input, Output: c.Usage.Output,
				Reasoning: c.Usage.Reasoning, CacheRead: c.Usage.CacheRead})
		}
		if callID != "" {
			st := session.DiveStep{Kind: kind, AtMS: max(0, start), DurationMS: result.DurationMS, CallID: callID}
			if result.IsError {
				st.Status = "failed"
			}
			if result.DurationMS == 0 {
				d.Partial = true
			}
			d.Steps = append(d.Steps, st)
		}
		d.TotalMS = end
	}
	if toolCount == 0 || d.TotalMS == 0 || len(d.Steps) > 384 {
		return nil
	}
	return d
}

type diveGap struct {
	timing           *session.DiveTiming
	start, end, base int64
	model            string
}

// An old abandoned call (e.g. an expired observation) may have a meter
// entry but no assistant message. Account for it only when its entire
// interval fits a real gap, never by assigning unexplained time to the model.
func diveGaps(d *session.DiveTiming, base int64) []diveGap {
	var model string
	for _, v := range d.Steps {
		if v.Kind != "model" {
			continue
		}
		if model != "" && model != v.Model {
			return nil
		}
		model = v.Model
	}
	if model == "" {
		return nil
	}
	var gaps []diveGap
	var last int64
	for _, v := range d.Steps {
		if v.AtMS-last >= 100 {
			gaps = append(gaps, diveGap{d, base + last, base + v.AtMS, base, model})
		}
		last = max(last, v.AtMS+v.DurationMS)
	}
	return gaps
}

// Run before publishing a newly seeded hub. No desktop capture, model
// request or transcript write. At most one scan per relevant ledger day.
func (m *Manager) restoreDiveHistory(h *Hub, id string) {
	var gaps []diveGap
	for i := 0; i < len(h.msgs); {
		msg := &h.msgs[i]
		if msg.Role != "user" || msg.Steering || msg.DiveTiming != nil {
			i++
			continue
		}
		j := i + 1
		for j < len(h.msgs) && h.msgs[j].Role != "user" {
			j++
		}
		if d := legacyDive(h.msgs[i:j], h.results); d != nil {
			msg.DiveTiming = d
			gaps = append(gaps, diveGaps(d, msg.TS)...)
		}
		i = j
	}
	if len(gaps) == 0 || m.usage == nil || m.studio == nil {
		return
	}
	binding, ok := m.studio.binding(id)
	if !ok || binding.Agent.ID == "" || binding.Owner != nil && binding.Owner.IsRoom() {
		return
	}
	who := usageWho{Session: id, Agent: binding.Agent.ID}
	if binding.Owner != nil {
		who.Account = binding.Owner.SubjectID
	}
	m.usage.fillDiveGaps(who, gaps)
}

func (b *usageBook) fillDiveGaps(who usageWho, gaps []diveGap) {
	days := map[string][]diveGap{}
	for _, g := range gaps {
		// An abandoned request can cross midnight. The record belongs to the
		// day it ended. Do not traverse arbitrary ranges from imported timestamps.
		first, last := time.UnixMilli(g.start).Format(usageDayLayout), time.UnixMilli(g.end).Format(usageDayLayout)
		days[first] = append(days[first], g)
		if last != first {
			days[last] = append(days[last], g)
		}
	}
	if len(days) > usageKeepCallDays+1 {
		return
	}
	for day, group := range days {
		_ = readUsageCalls(usageCallsPath(b.dir, day), func(r usageRecord) {
			if r.Session != who.Session || r.Account != who.Account || r.Agent != who.Agent || r.Kind != "" || r.Child || r.Calls != 1 || r.MS <= 0 {
				return
			}
			for _, g := range group {
				if r.Model != g.model || r.At > g.end || r.At-r.MS < g.start || len(g.timing.Steps) >= 384 {
					continue
				}
				at := r.At - r.MS - g.base
				if slices.ContainsFunc(g.timing.Steps, func(v session.DiveStep) bool { return v.AtMS < at+r.MS && v.AtMS+v.DurationMS > at }) {
					return
				}
				step := session.DiveStep{Kind: "model", Status: "unattributed", Model: r.Model, AtMS: at, DurationMS: r.MS,
					UsageReported: r.Input != 0 || r.Output != 0, Input: r.Input, Output: r.Output, Reasoning: r.Reasoning, CacheRead: r.CacheRead}
				idx, _ := slices.BinarySearchFunc(g.timing.Steps, at, func(s session.DiveStep, t int64) int { return int(s.AtMS - t) })
				g.timing.Steps = slices.Insert(g.timing.Steps, idx, step)
				return
			}
		})
	}
}
