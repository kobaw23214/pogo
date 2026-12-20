package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/taskqueue"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webunit"
)

// The activity report's other sources, phase two (docs/work-report.md): what
// ran or changed in the period besides conversations. Each is read the way
// its own page reads it for the same account, and never wider:
//
//   - scheduled tasks and watches: the execution queue's runs of the owner
//     (the task center's), without workflow segments and without the
//     assistant's own scheduled report;
//   - workflow runs: the owner's workflows of each of their Agents, as the
//     assistant mode's workflow list reads them, event runs only when the
//     owner may see them;
//   - Web services: the owner's own units and their versions;
//   - model usage: the usage ledger's days for the owner's account.

// taskDB is the execution queue's store, or nil on a host that never
// opened it.
func (b *superReportBackend) taskDB() *taskqueue.Store {
	if b.m.taskRuns == nil {
		return nil
	}
	db, err := b.m.taskRuns.database(false)
	if err != nil {
		return nil
	}
	return db
}

// runStatusOrder is the order runs are counted in: how they ended, then
// what is still going.
var runStatusOrder = []string{
	taskqueue.Completed, taskqueue.Failed, taskqueue.Interrupted, taskqueue.Cancelled,
	af.Skipped, af.WaitingConfirmation, taskqueue.Running, taskqueue.Queued,
}

// statusCounts says how many runs are in which state, "2 completed, 1 failed".
func statusCounts(counts map[string]int) string {
	var parts, rest []string
	for _, s := range runStatusOrder {
		if n := counts[s]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, s))
		}
	}
	for s, n := range counts {
		if n > 0 && !slices.Contains(runStatusOrder, s) {
			rest = append(rest, fmt.Sprintf("%d %s", n, s))
		}
	}
	sort.Strings(rest)
	return strings.Join(append(parts, rest...), ", ")
}

// --- scheduled tasks and watches -------------------------------------------------

// activityTask is one scheduled task or watch with runs in the period.
type activityTask struct {
	run    taskqueue.Run // the newest of them
	agent  string        // its Agent's name
	counts map[string]int
	total  int
}

func (b *superReportBackend) periodTaskRuns(db *taskqueue.Store, agentID string, from, to int64) []*activityTask {
	if db == nil {
		return nil
	}
	owner := sessionResultOwnerKey(b.owner)
	rows, err := db.List(taskqueue.Filter{OwnerID: owner, AgentID: agentID})
	if err != nil {
		return nil
	}
	byTask := map[string]*activityTask{}
	var out []*activityTask
	for _, run := range rows {
		if run.OwnerID != owner || run.WorkflowID != "" || run.AgentID == "" || run.Source != "schedule" && run.Source != "sentinel" || run.TaskID != run.Source+":"+run.SourceID {
			continue
		}
		if b.m.studio.isSuper(run.AgentID) || run.CreatedAt < from || run.CreatedAt > to {
			continue
		}
		t := byTask[run.TaskID]
		if t == nil {
			t = &activityTask{run: run, counts: map[string]int{}}
			if a, ok := b.m.studio.get(run.AgentID); ok {
				t.agent = a.Name
			}
			byTask[run.TaskID] = t
			out = append(out, t)
		}
		t.counts[run.Status]++
		t.total++
		if run.CreatedAt > t.run.CreatedAt || run.CreatedAt == t.run.CreatedAt && run.ID > t.run.ID {
			t.run = run
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].run.CreatedAt > out[j].run.CreatedAt })
	return out
}

// taskRunLink is where the task center opens a run's conversation.
func taskRunLink(run taskqueue.Run) string {
	if run.SessionID == "" || run.AgentID == "" {
		return ""
	}
	if run.Source == "sentinel" {
		return "/manage/agents/" + url.PathEscape(run.AgentID) + "/chat?c=" + url.QueryEscape(run.SessionID)
	}
	return scheduleResultURL(run.AgentID, run.SessionID)
}

// --- workflow runs ---------------------------------------------------------------

// activityFlow is one workflow with runs in the period. Trial runs are
// counted apart: they try a draft, they are not the workflow at work.
type activityFlow struct {
	name   string
	agent  string
	counts map[string]int
	total  int
	trials int
	latest af.Run
}

func (b *superReportBackend) periodWorkflowRuns(db *taskqueue.Store, agents []studioAgent, agentID string, from, to int64) []*activityFlow {
	if db == nil {
		return nil
	}
	owner := sessionResultOwnerKey(b.owner)
	var out []*activityFlow
	for _, a := range agents {
		if agentID != "" && a.ID != agentID || b.m.studio.isSuper(a.ID) {
			continue
		}
		defs, err := db.AWList(owner, a.ID)
		if err != nil {
			continue
		}
		for _, d := range defs {
			runs, err := db.AWRuns(owner, a.ID, d.ID)
			if err != nil {
				continue
			}
			var w *activityFlow
			for _, r := range runs { // newest first
				if r.CreatedAt < from || r.CreatedAt > to || b.m.eventRunAllowed(db, b.owner, r.ID, false) != nil {
					continue
				}
				if w == nil {
					w = &activityFlow{name: d.Name, agent: a.Name, counts: map[string]int{}, latest: r}
				}
				if r.Trial {
					w.trials++
					continue
				}
				w.counts[r.Status]++
				w.total++
			}
			if w != nil {
				out = append(out, w)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].latest.CreatedAt > out[j].latest.CreatedAt })
	return out
}

// --- Web services ----------------------------------------------------------------

// activitySite is one of the owner's Web services with versions made in the
// period.
type activitySite struct {
	name    string
	agent   string
	labels  []string // every new version, oldest first; the facts list the newest few
	failed  int      // of them, how many failed to go into use
	current string   // the version in use now
	state   string
}

func (b *superReportBackend) periodWebVersions(ctx context.Context, agentID, agentName string, from, to int64) []activitySite {
	if b.m.cfg.WebServices == nil {
		return nil
	}
	host := webunit.Of(b.m.cfg.WebServices)
	if host == nil {
		return nil
	}
	owner := sessionResultOwnerKey(b.owner)
	views, err := host.Units(ctx, owner, nil)
	if err != nil {
		return nil
	}
	var out []activitySite
	for _, v := range views {
		if agentID != "" && v.Agent != agentID && v.Agent != agentName {
			continue
		}
		// Every version, whole or only its record (webunit/records.go).
		_, history, err := host.History(ctx, owner, v.ID)
		if err != nil {
			continue
		}
		site := activitySite{name: v.Name, agent: v.Agent, current: v.CurrentVersionLabel, state: v.State}
		if a, ok := b.m.studio.get(v.Agent); ok {
			site.agent = a.Name
		}
		type made struct {
			entry  webunit.Entry
			stored webunit.Stored
		}
		news := make([]made, 0, len(history))
		for _, e := range history {
			if stored, ok := e.Stored(); ok && stored.CreatedAt.UnixMilli() >= from && stored.CreatedAt.UnixMilli() <= to {
				news = append(news, made{e, stored})
			}
		}
		sort.SliceStable(news, func(i, j int) bool {
			x, y := news[i], news[j]
			return x.stored.CreatedAt.Before(y.stored.CreatedAt) || x.stored.CreatedAt.Equal(y.stored.CreatedAt) && x.entry.Number < y.entry.Number
		})
		for _, one := range news {
			label := one.entry.Label
			if label == "" {
				label = "#" + strconv.Itoa(one.entry.Number)
			}
			site.labels = append(site.labels, label)
			if o := one.stored.Outcome; o != nil && (o.State == "failed" || o.State == "rolled-back") {
				site.failed++
			}
		}
		if len(site.labels) > 0 {
			out = append(out, site)
		}
	}
	return out
}

// --- model usage -----------------------------------------------------------------

type activityUsage struct {
	total  usageSum
	agents []activityAgentUsage // the most calls first
	byDay  map[string]usageSum  // by YYYY-MM-DD
}

type activityAgentUsage struct {
	name string
	sum  usageSum
}

// periodUsage is the owner's model usage over the period's days, as the usage
// page counts it for the same account: the account's subject on a server
// with accounts, the one unnamed account otherwise.
func (b *superReportBackend) periodUsage(since, until, agentID string) activityUsage {
	var u activityUsage
	if b.m.usage == nil {
		return u
	}
	account := ""
	if b.owner != nil {
		account = b.owner.SubjectID
	}
	per := map[string]*usageSum{}
	u.byDay = map[string]usageSum{}
	for _, row := range b.m.usage.rows(since, until, func(k usageKey) bool { return k.Account == account && (agentID == "" || k.Agent == agentID) }) {
		u.total.merge(row.usageSum)
		day := u.byDay[row.Day]
		day.merge(row.usageSum)
		u.byDay[row.Day] = day
		sum := per[row.Agent]
		if sum == nil {
			sum = &usageSum{}
			per[row.Agent] = sum
		}
		sum.merge(row.usageSum)
	}
	for id, sum := range per {
		name := id
		if a, ok := b.m.studio.get(id); ok {
			name = a.Name
		} else if id == "" {
			name = "(no Agent)"
		}
		u.agents = append(u.agents, activityAgentUsage{name: name, sum: *sum})
	}
	sort.SliceStable(u.agents, func(i, j int) bool {
		if u.agents[i].sum.Calls != u.agents[j].sum.Calls {
			return u.agents[i].sum.Calls > u.agents[j].sum.Calls
		}
		return u.agents[i].name < u.agents[j].name
	})
	return u
}

// --- rendering -------------------------------------------------------------------

// writeActivityTotals adds the other sources' lines to the totals.
func writeActivityTotals(b *strings.Builder, f activityFacts) {
	if len(f.tasks) > 0 {
		total, counts := 0, map[string]int{}
		for _, t := range f.tasks {
			total += t.total
			for s, n := range t.counts {
				counts[s] += n
			}
		}
		fmt.Fprintf(b, "- Scheduled tasks and watches: %s in %s (%s).\n", plural(total, "run"), plural(len(f.tasks), "task"), statusCounts(counts))
	}
	if len(f.flows) > 0 {
		total, trials, counts := 0, 0, map[string]int{}
		for _, w := range f.flows {
			total, trials = total+w.total, trials+w.trials
			for s, n := range w.counts {
				counts[s] += n
			}
		}
		fmt.Fprintf(b, "- Workflow runs: %d in %s", total, plural(len(f.flows), "workflow"))
		if total > 0 {
			fmt.Fprintf(b, " (%s)", statusCounts(counts))
		}
		if trials > 0 {
			fmt.Fprintf(b, ", and %s", plural(trials, "trial run"))
		}
		b.WriteString(".\n")
	}
	if len(f.sites) > 0 {
		versions, failed := 0, 0
		for _, s := range f.sites {
			versions, failed = versions+len(s.labels), failed+s.failed
		}
		fmt.Fprintf(b, "- Web services: %s in %s", plural(versions, "new version"), plural(len(f.sites), "service"))
		if failed > 0 {
			fmt.Fprintf(b, "; %d of them failed to go into use", failed)
		}
		b.WriteString(".\n")
	}
	if u := f.usage.total; u.Calls > 0 {
		fmt.Fprintf(b, "- Model usage: %s; %s input tokens, %s read from cache, %s output tokens", plural(int(u.Calls), "call"), commize(u.Input), commize(u.CacheRead), commize(u.Output))
		if u.PricedCalls > 0 {
			fmt.Fprintf(b, "; cost %.2f in the unit the models are priced in, for %d of the calls", u.Cost, u.PricedCalls)
		}
		b.WriteString(".\n")
	}
}

// writeActivitySections adds a section for each of the other sources that
// has anything in the period.
func writeActivitySections(b *strings.Builder, f activityFacts) {
	if len(f.tasks) > 0 {
		b.WriteString("\n## Scheduled tasks and watches that ran\n")
		for _, t := range f.tasks {
			kind := "scheduled task"
			if t.run.Source == "sentinel" {
				kind = "watch"
			}
			title := t.run.Title
			if strings.TrimSpace(title) == "" {
				title = t.run.SourceID
			}
			fmt.Fprintf(b, "- %s · %s · %s · %s (%s) · latest %s, %s", strconv.Quote(clipText(oneLine(title), 80)), kind, t.agent,
				plural(t.total, "run"), statusCounts(t.counts), assistantMinute(t.run.CreatedAt), t.run.Status)
			if link := taskRunLink(t.run); link != "" {
				b.WriteString(" · link " + link)
			}
			if e := oneLine(t.run.Error); e != "" {
				b.WriteString(" · error " + quotedLine(e, 120))
			} else if s := oneLine(t.run.Summary); s != "" {
				b.WriteString(" · " + quotedLine(s, 120))
			}
			b.WriteString("\n")
		}
	}
	if len(f.flows) > 0 {
		b.WriteString("\n## Workflow runs\n")
		for _, w := range f.flows {
			fmt.Fprintf(b, "- %s · %s · ", strconv.Quote(clipText(oneLine(w.name), 80)), w.agent)
			if w.total > 0 {
				fmt.Fprintf(b, "%s (%s)", plural(w.total, "run"), statusCounts(w.counts))
			} else {
				b.WriteString("no runs")
			}
			if w.trials > 0 {
				fmt.Fprintf(b, ", %s", plural(w.trials, "trial run"))
			}
			fmt.Fprintf(b, " · latest %s, %s", assistantMinute(w.latest.CreatedAt), w.latest.Status)
			if w.latest.Trial {
				b.WriteString(" (trial)")
			}
			if e := oneLine(w.latest.Error); e != "" {
				b.WriteString(" · error " + quotedLine(e, 120))
			}
			b.WriteString("\n")
		}
	}
	if len(f.sites) > 0 {
		b.WriteString("\n## Web services with new versions\n")
		for _, s := range f.sites {
			fmt.Fprintf(b, "- %s", strconv.Quote(clipText(oneLine(s.name), 80)))
			if s.agent != "" {
				b.WriteString(" · " + s.agent)
			}
			// An Agent may store hundreds in a month, most of them kept
			// only as records: the line says how many, so the number is
			// copied rather than counted, lists the newest, still oldest
			// first, and says how many came before them.
			shown := s.labels[max(len(s.labels)-activityReportVersions, 0):]
			fmt.Fprintf(b, " · %s: %s", plural(len(s.labels), "new version"), strings.Join(shown, ", "))
			if rest := len(s.labels) - len(shown); rest > 0 {
				fmt.Fprintf(b, " and %d earlier", rest)
			}
			if s.failed > 0 {
				fmt.Fprintf(b, " · %d of them failed to go into use", s.failed)
			}
			if s.current != "" {
				b.WriteString(" · in use now " + s.current)
			}
			if s.state != "" {
				b.WriteString(" · " + s.state)
			}
			b.WriteString("\n")
		}
	}
	if chart := usageChart(f.req.Since, f.req.Until, f.usage.byDay); chart != "" {
		b.WriteString("\n## Model calls by day, a chart to copy as it is\n```echarts\n" + chart + "\n```\n")
	}
	if len(f.usage.agents) > 1 {
		b.WriteString("\n## Model usage by Agent\n")
		for _, a := range f.usage.agents[:min(len(f.usage.agents), 8)] {
			fmt.Fprintf(b, "- %s: %s; %s input, %s output tokens", a.name, plural(int(a.sum.Calls), "call"), commize(a.sum.Input), commize(a.sum.Output))
			if a.sum.PricedCalls > 0 {
				fmt.Fprintf(b, "; cost %.2f", a.sum.Cost)
			}
			b.WriteString("\n")
		}
	}
}

// usageChart is the period's model calls by day as an ECharts option, for a
// report to show as it is (MarkdownView renders an echarts block): every day
// of the period, the ones without calls too. Empty for one day, or for a
// period without calls.
func usageChart(since, until string, byDay map[string]usageSum) string {
	from, err1 := time.ParseInLocation("2006-01-02", since, time.Local)
	to, err2 := time.ParseInLocation("2006-01-02", until, time.Local)
	if err1 != nil || err2 != nil || !to.After(from) {
		return ""
	}
	var days []string
	var calls []int64
	total := int64(0)
	for d := from; !d.After(to) && len(days) <= tools.MaxActivityReportDays; d = d.AddDate(0, 0, 1) {
		days = append(days, d.Format("01-02"))
		n := byDay[d.Format("2006-01-02")].Calls
		calls = append(calls, n)
		total += n
	}
	if total == 0 {
		return ""
	}
	raw, err := json.Marshal(map[string]any{
		"tooltip": map[string]any{"trigger": "axis"},
		"grid":    map[string]any{"left": 40, "right": 16, "top": 24, "bottom": 32},
		"xAxis":   map[string]any{"type": "category", "data": days},
		"yAxis":   map[string]any{"type": "value", "minInterval": 1},
		"series":  []any{map[string]any{"type": "bar", "data": calls}},
	})
	if err != nil {
		return ""
	}
	return string(raw)
}
