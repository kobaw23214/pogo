package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/tools"
)

func repeatConv(id, agentID, agent string, updated int64, asks ...activityAsk) activityConversation {
	return activityConversation{superConversation: superConversation{assistantConversation: assistantConversation{ID: id, Title: id, Created: updated, Updated: updated}, AgentID: agentID, AgentName: agent},
		read: true, requests: len(asks), asks: asks}
}

// A request made again and again is one made on two days or more, or in
// three conversations or more, its wordings taken together; a retry in one
// afternoon, a short word and a command are not.
func TestRepeatedRequestsAreTheHabitsNotTheRetries(t *testing.T) {
	at := func(day, hour int) int64 { return time.Date(2026, 12, day, hour, 0, 0, 0, time.Local).UnixMilli() }
	ask := func(text string, ms int64) activityAsk { return activityAsk{text: text, at: ms} }
	convs := []activityConversation{
		repeatConv("c1", "ag_w", "写作", at(1, 10), ask("整理 12-01 的日报，发给我", at(1, 9)), ask("继续", at(1, 10))),
		repeatConv("c2", "ag_w", "写作", at(2, 10), ask("整理今天的日报,发给我", at(2, 9)), ask("继续", at(2, 10))),
		repeatConv("c3", "ag_w", "写作", at(3, 10), ask("帮我整理一下 12-03 的日报，发给我", at(3, 9))),
		repeatConv("c4", "ag_r", "研究", at(3, 11), ask("查一下天坛的门票价格", at(3, 11)), ask("查一下天坛的门票价格", at(3, 11))),
		repeatConv("c5", "ag_r", "研究", at(3, 12), ask("把这段话翻译成英文", at(3, 12))),
		repeatConv("c6", "ag_r", "研究", at(3, 13), ask("把这段话翻译成英文", at(3, 13))),
		repeatConv("c7", "ag_w", "写作", at(3, 14), ask("把这段话翻译成英文", at(3, 14))),
		repeatConv("c8", "ag_w", "写作", at(2, 14), ask("/skill:docs 整理成文档", at(2, 14)), ask("/skill:docs 整理成文档", at(3, 14))),
		repeatConv("c9", "ag_r", "研究", at(2, 15), ask("帮我查一下明天的天气", at(2, 15)), ask("帮我看一下明天的会议", at(3, 15))),
	}
	reps := repeatedRequests(convs)
	if len(reps) != 2 {
		t.Fatalf("repeats = %+v", reps)
	}
	// Made as often, the one made last comes first.
	translate, daily := reps[0], reps[1]
	if daily.times != 3 || daily.days != 3 || daily.allConvs != 3 || daily.agentID != "ag_w" || daily.text != "帮我整理一下 12-03 的日报，发给我" {
		t.Errorf("the daily report = %+v", daily)
	}
	if len(daily.conversations) != 3 || daily.conversations[0].ID != "c3" {
		t.Errorf("its conversations, newest first: %+v", daily.conversations)
	}
	// Three conversations on one day; made to 研究 twice, so it is 研究's.
	if translate.times != 3 || translate.days != 1 || translate.allConvs != 3 || translate.agentID != "ag_r" {
		t.Errorf("the translation = %+v", translate)
	}

	var b strings.Builder
	writeRepeatedRequests(&b, reps)
	text := b.String()
	for _, want := range []string{
		"## Requests made again and again\n",
		`- "把这段话翻译成英文" · 3 times on 1 day, in 3 conversations with 研究 · conversations: /a/ag_w?c=c7, /a/ag_r?c=c6, /a/ag_r?c=c5 · to make it a Skill of "研究": /a/ag_r?prompt=`,
		`- "帮我整理一下 12-03 的日报，发给我" · 3 times on 3 days, in 3 conversations with 写作 · conversations: /a/ag_w?c=c3, /a/ag_w?c=c2, /a/ag_w?c=c1 · to make it a Skill of "写作": /a/ag_w?prompt=`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the facts lack %q:\n%s", want, text)
		}
	}
	link := text[strings.Index(text, "/a/ag_w?prompt="):]
	link = link[:strings.IndexAny(link, " \n")]
	u, err := url.Parse(link)
	if err != nil || u.Query().Get("prompt") != skillRequest(daily.text) || !strings.Contains(u.Query().Get("prompt"), "“帮我整理一下 12-03 的日报，发给我”") {
		t.Errorf("the skill link %q: %v", link, err)
	}
}

// In the report: the section and the way to suggest, only when there are
// repeats.
func TestActivityReportSuggestsSkillsForRepeatedRequests(t *testing.T) {
	from, to := dayBounds("2026-11-30", "2026-12-03")
	at := func(day int) int64 { return time.Date(2026, 12, day, 9, 0, 0, 0, time.Local).UnixMilli() }
	f := activityFacts{req: tools.ActivityReportRequest{Since: "2026-11-30", Until: "2026-12-03"}, all: 3, from: from, to: to, now: time.Now(),
		convs: []activityConversation{
			repeatConv("c1", "ag_w", "写作", at(1), activityAsk{text: "整理今天的日报发给团队", at: at(1)}),
			repeatConv("c2", "ag_w", "写作", at(2), activityAsk{text: "整理今天的日报发给团队", at: at(2)}),
		}}
	text := renderActivityReport(f)
	if !strings.Contains(text, "## Requests made again and again\n- \"整理今天的日报发给团队\" · 2 times on 2 days") ||
		!strings.Contains(text, "End with a short suggestion for each request made again and again") {
		t.Errorf("a report with a repeat:\n%s", text)
	}
	f.convs = f.convs[:1]
	if text := renderActivityReport(f); strings.Contains(text, "again and again") {
		t.Errorf("a report without one:\n%s", text)
	}
}
