package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// The goal's judge (goal.go; docs/sota-agent-core-roadmap.md, item 14).
//
// After a round ends normally, the conversation's own model is asked, in a
// request of its own with no tools and no part of the conversation's
// context, whether the goal is met: it is given the goal and what the
// conversation has shown since the goal was set — people's words, the
// assistant's words, each tool call and its result — and answers with JSON.
// It only judges; it does not suggest fixes (a reviewer that pushed a weak
// model toward false fixes is why, 2026-11-14).

const goalJudgeTimeout = 2 * time.Minute

// goalEvidenceLimit bounds what the judge reads. Past it the oldest is left
// out, after the goal itself and the first round's opening.
const goalEvidenceLimit = 60_000 // runes

const goalJudgeSystemPrompt = `You judge whether an agent has met a goal. You are given the goal and what the conversation has shown since the goal was set: what people said, what the assistant said, and every tool call with its result.

Rules:
- Judge only from the evidence given. The assistant saying it is done, or that tests pass, is not evidence: the tool results are.
- The evidence must cover the requirement itself. A narrow check does not prove a broad claim; a passing test proves only what it tests.
- If the evidence is missing, partial, indirect or uncertain, the goal is not met.
- Do not suggest fixes and do not plan the next steps.

Answer with one JSON object and nothing else:
{"met": true or false, "reason": "one or two sentences on why, citing the evidence", "missing": "when not met: what the evidence does not show yet; empty when met"}
Write reason and missing in the language the goal is written in.`

// goalEvidence writes what the conversation has shown since the goal was set.
func goalEvidence(condition string, messages []llm.Message, since int) string {
	if since < 0 || since > len(messages) {
		since = 0
	}
	cut := func(s string, n int) string {
		s = strings.TrimSpace(s)
		if utf8.RuneCountInString(s) <= n {
			return s
		}
		r := []rune(s)
		return string(r[:n]) + " …(cut)"
	}
	var parts []string
	for _, m := range messages[since:] {
		for _, b := range m.Content {
			switch {
			case b.Type == llm.BlockText && m.Role == llm.RoleUser:
				if strings.HasPrefix(b.Text, "[pogo] Goal not met yet") {
					continue // the host's own continuation note
				}
				parts = append(parts, "PERSON: "+cut(b.Text, 4000))
			case b.Type == llm.BlockText && m.Role == llm.RoleAssistant:
				parts = append(parts, "ASSISTANT: "+cut(b.Text, 4000))
			case b.Type == llm.BlockToolUse:
				parts = append(parts, fmt.Sprintf("TOOL CALL %s %s", b.Name, cut(string(b.Input), 600)))
			case b.Type == llm.BlockToolResult:
				label := "TOOL RESULT"
				if b.IsError {
					label = "TOOL RESULT (error)"
				}
				parts = append(parts, label+": "+cut(b.Text, 3000))
			}
		}
	}
	head := "GOAL: " + condition + "\n\nEVIDENCE, oldest first:\n"
	total := utf8.RuneCountInString(head)
	keep := len(parts)
	for i := len(parts) - 1; i >= 0; i-- {
		n := utf8.RuneCountInString(parts[i]) + 2
		if total+n > goalEvidenceLimit && i < len(parts)-1 {
			break
		}
		total += n
		keep = i
	}
	body := parts[keep:]
	if keep > 0 {
		// The first entry is the goal's own opening; it stays.
		body = append([]string{parts[0], fmt.Sprintf("(… %d earlier entries left out …)", keep-1)}, body...)
	}
	return head + strings.Join(body, "\n\n")
}

// judgeGoal asks the conversation's model whether the goal is met. A reply
// that is not the JSON asked for is asked for once more; a second one is an
// error. The spend is recorded like a follow-up's (followups.go).
func (s *Session) judgeGoal(cfg config.Resolved, condition, evidence string) (GoalVerdict, llm.Usage, error) {
	var total llm.Usage
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		ctx, cancel := context.WithTimeout(s.sessCtxOrBackground(), goalJudgeTimeout)
		resp, err := s.client(cfg).Stream(ctx, goalJudgeSystemPrompt, []llm.Message{llm.UserText(evidence)}, nil, nil)
		cancel()
		total.Input += resp.Usage.Input
		total.Output += resp.Usage.Output
		total.CacheRead += resp.Usage.CacheRead
		total.Reasoning += resp.Usage.Reasoning
		if err != nil {
			lastErr = err
			if _, _, limited := llm.LimitOf(err); limited {
				break
			}
			continue
		}
		v, err := parseGoalVerdict(resp.Message.Text())
		if err == nil {
			v.At = time.Now().UnixMilli()
			s.recordGoalSpend(total)
			return v, total, nil
		}
		lastErr = err
	}
	s.recordGoalSpend(total)
	return GoalVerdict{}, total, lastErr
}

func (s *Session) sessCtxOrBackground() context.Context {
	if s.sessCtx != nil {
		return s.sessCtx
	}
	return context.Background()
}

func (s *Session) recordGoalSpend(u llm.Usage) {
	if u.Input == 0 && u.Output == 0 {
		return
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return
	}
	err := s.store.AppendStats(session.Stats{Usage: &session.UsageStats{
		Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, Reasoning: u.Reasoning,
	}})
	s.mu.Unlock()
	if err != nil {
		s.hub.Publish(Event{Type: EvError, Error: "failed to record the goal judge's usage: " + err.Error()})
	}
	s.hub.RecordSpend(u)
}

// parseGoalVerdict reads the judge's JSON: the first object in the reply,
// which must say met.
func parseGoalVerdict(text string) (GoalVerdict, error) {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return GoalVerdict{}, errors.New("the judge's reply has no JSON object")
	}
	var raw struct {
		Met     *bool  `json:"met"`
		Reason  string `json:"reason"`
		Missing string `json:"missing"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &raw); err != nil {
		return GoalVerdict{}, fmt.Errorf("the judge's reply is not the JSON asked for: %w", err)
	}
	if raw.Met == nil {
		return GoalVerdict{}, errors.New("the judge's reply does not say whether the goal is met")
	}
	trim := func(s string) string {
		s = strings.TrimSpace(s)
		if r := []rune(s); len(r) > 600 {
			s = string(r[:600]) + "…"
		}
		return s
	}
	return GoalVerdict{Met: *raw.Met, Reason: trim(raw.Reason), Missing: trim(raw.Missing)}, nil
}
