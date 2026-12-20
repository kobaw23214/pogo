package web

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Requests the user made again and again over the report's period
// (docs/work-report.md, phase four): what could become a Skill of the Agent
// they were made to, so that next time one sentence does. The host finds
// them; the assistant only suggests, and the suggestion's link puts a
// request in that Agent's box (docs/prompt-links.md), which the user reads
// and sends or not. Nothing is made for them.
//
// Two requests are the same one when their letters are, numbers, dates,
// spaces and punctuation aside ("整理 12-01 的日报", "整理今天的日报"), or when
// their pairs of letters mostly are: most of the two's together, or nearly
// all of the shorter one's ("帮我整理一下日报" is "整理日报" asked politely).
// A request is repeated when it was made on two days or more, or in three
// conversations or more; one made twice in an afternoon is a retry, not a
// habit.

const (
	// activityAsksKept is how many requests of one conversation are kept for
	// finding repeats.
	activityAsksKept = 40
	// repeatMinRunes: shorter requests ("继续", "好的", "再来一次") repeat by
	// nature and say nothing.
	repeatMinRunes = 6
	// repeatShared is the share of the two's pairs of letters that two
	// wordings of one request have in common; repeatContained the share of
	// the shorter one's, when it is at least half as long as the other.
	repeatShared    = 0.6
	repeatContained = 0.8
	// repeatsListed is how many repeated requests the facts list.
	repeatsListed = 5
)

// activityAsk is one request a conversation was sent in the period.
type activityAsk struct {
	text string
	at   int64
}

// activityRepeat is one request made again and again.
type activityRepeat struct {
	text          string // its newest wording
	times         int
	days          int
	conversations []activityConversation // newest first, at most three
	allConvs      int
	agentID       string // the Agent it was made to most
	agentName     string
	newest        int64
}

// dateWords are the words for days and weeks that change from one asking to
// the next; English ones as whole words.
var (
	dateWordsZh = []string{"今天", "昨天", "明天", "前天", "后天", "今日", "昨日", "明日", "本周", "上周", "下周", "这周", "本月", "上月", "这个月", "上个月"}
	dateWordsEn = regexp.MustCompile(`\b(today|yesterday|tomorrow|(this|last|next) (week|month))\b`)
)

// repeatKey is a request's letters, lower case, without its dates: what two
// wordings of one request have in common.
func repeatKey(text string) string {
	text = dateWordsEn.ReplaceAllString(strings.ToLower(text), " ")
	for _, w := range dateWordsZh {
		text = strings.ReplaceAll(text, w, " ")
	}
	var b strings.Builder
	for _, r := range text {
		if unicode.IsLetter(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// letterPairs is the set of a key's neighbouring letters.
func letterPairs(key string) map[string]bool {
	runes := []rune(key)
	pairs := make(map[string]bool, len(runes))
	for i := 0; i+1 < len(runes); i++ {
		pairs[string(runes[i:i+2])] = true
	}
	return pairs
}

func similarPairs(a, b map[string]bool) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	shared := 0
	for p := range a {
		if b[p] {
			shared++
		}
	}
	short, long := min(len(a), len(b)), max(len(a), len(b))
	return float64(shared)/float64(len(a)+len(b)-shared) >= repeatShared ||
		2*short >= long && float64(shared)/float64(short) >= repeatContained
}

// repeatedRequests finds the requests made again and again in the opened
// conversations, the most made first.
func repeatedRequests(convs []activityConversation) []activityRepeat {
	type ask struct {
		activityAsk
		conv int
	}
	byKey := map[string][]ask{}
	var keys []string
	for i, c := range convs {
		for _, a := range c.asks {
			key := repeatKey(a.text)
			if len([]rune(key)) < repeatMinRunes || strings.HasPrefix(strings.TrimSpace(a.text), "/") {
				continue
			}
			if byKey[key] == nil {
				keys = append(keys, key)
			}
			byKey[key] = append(byKey[key], ask{a, i})
		}
	}
	// Wordings that share most of their pairs of letters are one request.
	parent := make([]int, len(keys))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	pairs := make([]map[string]bool, len(keys))
	for i, k := range keys {
		pairs[i] = letterPairs(k)
	}
	for i := range keys {
		for j := i + 1; j < len(keys); j++ {
			if find(i) != find(j) && similarPairs(pairs[i], pairs[j]) {
				parent[find(j)] = find(i)
			}
		}
	}
	groups := map[int][]ask{}
	var roots []int
	for i, k := range keys {
		r := find(i)
		if groups[r] == nil {
			roots = append(roots, r)
		}
		groups[r] = append(groups[r], byKey[k]...)
	}

	var out []activityRepeat
	for _, r := range roots {
		asks := groups[r]
		days, seen, perAgent := map[string]bool{}, map[int]bool{}, map[string]int{}
		rep := activityRepeat{times: len(asks)}
		var order []int
		for _, a := range asks {
			days[assistantDay(a.at)] = true
			c := convs[a.conv]
			perAgent[c.AgentID]++
			if !seen[a.conv] {
				seen[a.conv] = true
				order = append(order, a.conv)
			}
			if a.at >= rep.newest {
				rep.newest, rep.text = a.at, a.text
			}
		}
		rep.days, rep.allConvs = len(days), len(order)
		if rep.days < 2 && rep.allConvs < 3 {
			continue
		}
		sort.SliceStable(order, func(i, j int) bool { return convs[order[i]].Updated > convs[order[j]].Updated })
		for _, i := range order[:min(len(order), 3)] {
			rep.conversations = append(rep.conversations, convs[i])
		}
		most := -1
		for _, i := range order {
			c := convs[i]
			if n := perAgent[c.AgentID]; n > most {
				most, rep.agentID, rep.agentName = n, c.AgentID, c.AgentName
			}
		}
		out = append(out, rep)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].times != out[j].times {
			return out[i].times > out[j].times
		}
		return out[i].newest > out[j].newest
	})
	return out[:min(len(out), repeatsListed)]
}

// promptLink is a link to an Agent's page with words put in its box and not
// sent (web/ui/src/agent/promptLink.ts).
func promptLink(agentID, text string) string {
	q := url.Values{}
	q.Set("prompt", text)
	return "/a/" + url.PathEscape(agentID) + "?" + q.Encode()
}

// skillRequest is what the suggestion's link puts in the Agent's box: the
// host's words, in Chinese like the other words the host writes into a
// conversation (workBriefFor), around the user's own request.
func skillRequest(text string) string {
	return "我最近反复让你做这件事：“" + clipText(oneLine(text), 200) + "”。请把做法整理成一个技能，以后一句话就能用。"
}

// writeRepeatedRequests adds the repeated requests to a report's facts.
func writeRepeatedRequests(b *strings.Builder, repeats []activityRepeat) {
	if len(repeats) == 0 {
		return
	}
	b.WriteString("\n## Requests made again and again\n")
	for _, r := range repeats {
		fmt.Fprintf(b, "- %s · %s on %s, in %s", quotedLine(r.text, activityReportRequest), plural(r.times, "time"), plural(r.days, "day"), plural(r.allConvs, "conversation"))
		if r.agentName != "" {
			b.WriteString(" with " + r.agentName)
		}
		links := make([]string, len(r.conversations))
		for i, c := range r.conversations {
			links[i] = conversationLink(c.AgentID, c.ID)
		}
		b.WriteString(" · conversations: " + strings.Join(links, ", "))
		if r.agentID != "" {
			fmt.Fprintf(b, " · to make it a Skill of %s: %s", strconv.Quote(r.agentName), promptLink(r.agentID, skillRequest(r.text)))
		}
		b.WriteString("\n")
	}
}
