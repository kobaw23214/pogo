package web

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/schedule"
	"github.com/yosukeno/pogo/sentinel"
	"github.com/yosukeno/pogo/taskqueue"
	"github.com/yosukeno/pogo/webunit"
)

// What stands now (docs/work-report.md): the part of a report whose period
// runs to today that says where things are, so the user knows where to start.
// It was the daily brief (phase three, activity_report's kind "brief") until
// 2026-12-04, when the brief became part of the report:
//
//   - waiting for the user: conversations stopped at an approval or a
//     question (a scheduled run's too), work items whose Agent reported that
//     it needs the user's decision, workflow runs at a confirmation step, and
//     what Agents asked of the user's Web services while nobody could be
//     asked;
//   - not working: scheduled tasks and watches whose latest run failed or
//     that the host paused after failing, workflows in use whose latest run
//     failed, work items an Agent could not finish, Web services that gave up;
//   - the results of scheduled tasks and watches not looked at yet;
//   - the model quota windows, as far used as the usage page shows any
//     account: a share, never the amounts;
//   - the scheduled tasks due later today.
//
// It opens no transcript. Everything is the owner's, read the way the
// report's sources read it, and the assistant's own conversations and
// scheduled tasks are left out as they are there.

const (
	// nowListed is how many lines one of these lists shows.
	nowListed = 20
	// nowStale is how long ago a latest run may have failed and still be
	// news: a task left failing for longer is the task center's to show.
	nowStale = 7 * 24 * time.Hour
)

// nowLine is one line of a list, with the time it is ordered by.
type nowLine struct {
	at   int64
	text string
}

// nowFacts is what stands now.
type nowFacts struct {
	waiting []nowLine // newest first
	broken  []nowLine // newest first
	// unread is the scheduled tasks' and watches' results the account has
	// not looked at in the task center (task_inbox.go), newest first.
	unread []nowLine
	quota  []usageWindow
	today  []nowLine // soonest first
}

// standing gathers what stands now for the owner, or for one of their Agents.
func (b *superReportBackend) standing(ctx context.Context, convs []superConversation, db *taskqueue.Store, agentID, agentName string, now time.Time) nowFacts {
	var f nowFacts
	busy := b.m.BusyIDs()
	agents := b.m.superConversationAgents(convs, b.owner)
	runs := b.ownerTaskRuns(db, agentID)
	jobs := b.ownerJobs(agentID)

	// What waits for the user. A conversation is listed once, whichever way
	// it is reached.
	listed := map[string]bool{}
	for _, c := range convs {
		if agentID != "" && c.AgentID != agentID {
			continue
		}
		state := b.m.conversationLiveState(c.ID, busy)
		if !strings.HasPrefix(state, "waiting") {
			continue
		}
		listed[c.ID] = true
		line := fmt.Sprintf("conversation · %s — %s · %s · last active %s", c.AgentName, conversationLabel(c.assistantConversation), state, assistantMinute(c.Updated))
		if c.WorkID != "" {
			line += " · work item " + c.WorkID
		}
		f.waiting = append(f.waiting, nowLine{c.Updated, line + " · link " + conversationLink(c.AgentID, c.ID)})
	}
	for _, run := range runs {
		if run.Status != taskqueue.Running || run.SessionID == "" || listed[run.SessionID] {
			continue
		}
		state := b.m.conversationLiveState(run.SessionID, busy)
		if !strings.HasPrefix(state, "waiting") {
			continue
		}
		listed[run.SessionID] = true
		f.waiting = append(f.waiting, nowLine{run.CreatedAt, fmt.Sprintf("%s %s · %s · its run is %s · started %s%s",
			taskKind(run.Source), runTitle(run), b.agentName(run.AgentID), state, assistantMinute(run.CreatedAt), linkPart(taskRunLink(run)))})
	}
	items, stuck := b.waitingItems(agentID, listed)
	f.waiting = append(f.waiting, items...)
	flowsWaiting, flowsBroken := b.workflowsNow(db, agents, agentID, now)
	f.waiting = append(f.waiting, flowsWaiting...)
	sitesWaiting, sitesBroken := b.webServicesNow(ctx, agentID, agentName, now)
	f.waiting = append(f.waiting, sitesWaiting...)
	newestFirst(f.waiting)

	// What is not working.
	f.broken = append(b.brokenTasks(jobs, runs, agentID, now), stuck...)
	f.broken = append(f.broken, flowsBroken...)
	f.broken = append(f.broken, sitesBroken...)
	newestFirst(f.broken)

	f.unread = b.unreadResults(runs)
	if b.m.usage != nil {
		f.quota = b.m.usage.windows()
	}
	f.today = dueToday(jobs, now, b.agentName)
	return f
}

func (b *superReportBackend) agentName(id string) string {
	if a, ok := b.m.studio.get(id); ok && a.Name != "" {
		return a.Name
	}
	return id
}

func newestFirst(lines []nowLine) {
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].at > lines[j].at })
}

func taskKind(source string) string {
	if source == "sentinel" {
		return "watch"
	}
	return "scheduled task"
}

func runTitle(run taskqueue.Run) string {
	title := run.Title
	if strings.TrimSpace(title) == "" {
		title = run.SourceID
	}
	return strconv.Quote(clipText(oneLine(title), 80))
}

func linkPart(link string) string {
	if link == "" {
		return ""
	}
	return " · link " + link
}

func errorPart(err string) string {
	if e := oneLine(err); e != "" {
		return ": error " + quotedLine(e, 160)
	}
	return ""
}

// failedRun is a run that ended without doing its work: what the task
// center marks for attention.
func failedRun(status string) bool {
	return status == taskqueue.Failed || status == taskqueue.Interrupted
}

// ownerTaskRuns is the execution queue's runs of the owner's scheduled tasks
// and watches, as periodTaskRuns takes them, of every time.
func (b *superReportBackend) ownerTaskRuns(db *taskqueue.Store, agentID string) []taskqueue.Run {
	if db == nil {
		return nil
	}
	owner := sessionResultOwnerKey(b.owner)
	rows, err := db.List(taskqueue.Filter{OwnerID: owner, AgentID: agentID})
	if err != nil {
		return nil
	}
	out := rows[:0]
	for _, run := range rows {
		if run.OwnerID != owner || run.WorkflowID != "" || run.AgentID == "" || run.Source != "schedule" && run.Source != "sentinel" || run.TaskID != run.Source+":"+run.SourceID {
			continue
		}
		if b.m.studio.isSuper(run.AgentID) {
			continue
		}
		out = append(out, run)
	}
	return out
}

// ownerJobs is the owner's scheduled tasks on their Agents, as the task
// center lists them for the same account, without the assistant's own.
func (b *superReportBackend) ownerJobs(agentID string) []schedule.Job {
	jobs, err := schedule.NewStore(schedule.DefaultDir()).Load()
	if err != nil {
		return nil
	}
	owner := sessionResultOwnerKey(b.owner)
	var out []schedule.Job
	for _, j := range jobs {
		if j.AgentID == "" || j.WorkflowID != "" || j.Owner != nil && !j.Owner.Valid() || sessionResultOwnerKey(j.Owner) != owner {
			continue
		}
		if b.m.studio.isSuper(j.AgentID) || agentID != "" && j.AgentID != agentID {
			continue
		}
		out = append(out, j)
	}
	return out
}

// ownerWatches is the owner's watches, as the task center lists them.
func (b *superReportBackend) ownerWatches(agentID string) []sentinel.Watch {
	if b.m.sentinels == nil {
		return nil
	}
	db, err := b.m.sentinels.database(false)
	if err != nil || db == nil {
		return nil
	}
	watches, err := db.List(sessionResultOwnerKey(b.owner), agentID)
	if err != nil {
		return nil
	}
	out := watches[:0]
	for _, w := range watches {
		if w.Spec.AgentID != "" && !b.m.studio.isSuper(w.Spec.AgentID) {
			out = append(out, w)
		}
	}
	return out
}

// brokenTasks is the owner's scheduled tasks and watches that are not doing
// their work: the latest run failed within nowStale, or the host paused
// the task after it failed too often, or the watch itself is in error or no
// longer bound to its account, as the task center has it. A task the user
// paused or that has run out is not listed: nothing is wrong.
func (b *superReportBackend) brokenTasks(jobs []schedule.Job, runs []taskqueue.Run, agentID string, now time.Time) []nowLine {
	latest := map[string]taskqueue.Run{}
	for _, run := range runs {
		if prev, ok := latest[run.TaskID]; !ok || run.CreatedAt > prev.CreatedAt || run.CreatedAt == prev.CreatedAt && run.ID > prev.ID {
			latest[run.TaskID] = run
		}
	}
	recent := func(ms int64) bool { return ms > 0 && now.Sub(time.UnixMilli(ms)) <= nowStale }
	var out []nowLine
	for _, j := range jobs {
		if j.ExpiresAt != "" && taskCenterExpired(j.ExpiresAt) {
			continue
		}
		title := j.Title
		if strings.TrimSpace(title) == "" {
			title = j.ID
		}
		head := fmt.Sprintf("scheduled task %s · %s", strconv.Quote(clipText(oneLine(title), 80)), b.agentName(j.AgentID))
		run, ran := latest["schedule:"+j.ID]
		lastAt := j.LastRunAt.UnixMilli()
		switch {
		case !j.Enabled && j.ConsecutiveFailures >= schedule.MaxConsecutiveFailures:
			out = append(out, nowLine{lastAt, fmt.Sprintf("%s · paused by the host after %d failed runs in a row, the last %s%s", head, j.ConsecutiveFailures, assistantMinute(lastAt), linkPart(taskRunLink(run)))})
		case !j.Enabled:
		case ran && failedRun(run.Status) && !run.CancelRequested && recent(run.CreatedAt):
			out = append(out, nowLine{run.CreatedAt, fmt.Sprintf("%s · its latest run %s %s%s%s", head, run.Status, assistantMinute(run.CreatedAt), errorPart(run.Error), linkPart(taskRunLink(run)))})
		case !ran && j.LastRunStatus == "error" && recent(lastAt):
			out = append(out, nowLine{lastAt, fmt.Sprintf("%s · its latest run failed %s", head, assistantMinute(lastAt))})
		}
	}
	nowMs := now.UnixMilli()
	for _, w := range b.ownerWatches(agentID) {
		if !w.Spec.Enabled || w.Spec.Expired(nowMs) {
			continue
		}
		title := w.Spec.Title
		if strings.TrimSpace(title) == "" {
			title = w.Spec.ID
		}
		head := fmt.Sprintf("watch %s · %s", strconv.Quote(clipText(oneLine(title), 80)), b.agentName(w.Spec.AgentID))
		run, ran := latest["sentinel:"+w.Spec.ID]
		// The task center asks whether the watch's account binding still
		// holds; one that does not is blocked, whatever it last said.
		_, unbound := b.m.sentinels.authorized(w.Spec)
		switch {
		case unbound != nil:
			out = append(out, nowLine{nowMs, fmt.Sprintf("%s · blocked: its account binding no longer holds%s", head, errorPart(unbound.Error()))})
		case w.Status == "error" || w.Status == "blocked":
			at := nowMs
			if ran {
				at = run.CreatedAt
			}
			out = append(out, nowLine{at, fmt.Sprintf("%s · %s%s%s", head, w.Status, errorPart(w.Error), linkPart(taskRunLink(run)))})
		case ran && failedRun(run.Status) && !run.CancelRequested && recent(run.CreatedAt):
			out = append(out, nowLine{run.CreatedAt, fmt.Sprintf("%s · its latest run %s %s%s%s", head, run.Status, assistantMinute(run.CreatedAt), errorPart(run.Error), linkPart(taskRunLink(run)))})
		}
	}
	return out
}

// unreadResults is the runs of the owner's scheduled tasks and watches that
// it has not looked at in the task center: what its inbox says is news.
func (b *superReportBackend) unreadResults(runs []taskqueue.Run) []nowLine {
	taskInboxMu.Lock()
	in, err := b.m.loadTaskInboxLocked(b.owner)
	taskInboxMu.Unlock()
	if err != nil {
		return nil
	}
	var out []nowLine
	for _, run := range runs {
		if !in.unread(run) {
			continue
		}
		ended := run.FinishedAt
		if ended == 0 {
			ended = run.CreatedAt
		}
		out = append(out, nowLine{ended, fmt.Sprintf("%s %s · %s · %s %s%s", taskKind(run.Source), runTitle(run), b.agentName(run.AgentID), run.Status, assistantMinute(ended), linkPart(taskRunLink(run)))})
	}
	newestFirst(out)
	return out
}

// waitingItems is the work board's open items whose Agent last reported that
// it needs the user's decision (waiting) or could not finish (stuck), unless
// their conversation is listed as waiting already.
func (b *superReportBackend) waitingItems(agentID string, listed map[string]bool) (waiting, stuck []nowLine) {
	superLedgerMu.Lock()
	l, err := b.m.loadSuperLedgerLocked(b.owner)
	superLedgerMu.Unlock()
	if err != nil {
		return nil, nil
	}
	for _, it := range l.Items {
		r := it.LastReport
		if it.State != "open" || r == nil || agentID != "" && it.AgentID != agentID || listed[it.WorkerSessionID] {
			continue
		}
		if r.Status != "needs_user" && r.Status != "blocked" {
			continue
		}
		at := ledgerMillis(r.At)
		if at == 0 {
			at = ledgerMillis(it.UpdatedAt)
		}
		what := "needs the user's decision"
		if r.Status == "blocked" {
			what = "could not finish"
		}
		line := fmt.Sprintf("work item %s · %s · %s · its Agent reported %s that it %s", it.ID, it.AgentName, strconv.Quote(clipText(oneLine(it.Title), 80)), assistantMinute(at), what)
		if s := strings.TrimSpace(r.Summary); s != "" {
			line += ": " + quotedLine(s, activityReportItemNote)
		}
		if it.WorkerSessionID != "" && it.AgentID != "" {
			line += " · link " + conversationLink(it.AgentID, it.WorkerSessionID)
		}
		if r.Status == "blocked" {
			stuck = append(stuck, nowLine{at, line})
		} else {
			waiting = append(waiting, nowLine{at, line})
		}
	}
	return waiting, stuck
}

// workflowsNow is the owner's workflow runs at a confirmation step
// (waiting), and the workflows in use whose latest run, trials aside, failed
// within nowStale (broken). Event runs the owner may not see are not read,
// as in periodWorkflowRuns.
func (b *superReportBackend) workflowsNow(db *taskqueue.Store, agents []studioAgent, agentID string, now time.Time) (waiting, broken []nowLine) {
	if db == nil {
		return nil, nil
	}
	owner := sessionResultOwnerKey(b.owner)
	for _, a := range agents {
		if agentID != "" && a.ID != agentID || b.m.studio.isSuper(a.ID) {
			continue
		}
		defs, err := db.AWList(owner, a.ID)
		if err != nil {
			continue
		}
		for _, d := range defs {
			if d.Deleted {
				continue
			}
			runs, err := db.AWRuns(owner, a.ID, d.ID)
			if err != nil {
				continue
			}
			allowed := func(id string) bool { return b.m.eventRunAllowed(db, b.owner, id, false) == nil }
			w, br := workflowNowLines(a, d, runs, allowed, now)
			waiting, broken = append(waiting, w...), append(broken, br...)
		}
	}
	return waiting, broken
}

// workflowNowLines judges one workflow's runs, newest first: each run at
// a confirmation step waits for the user, and the newest run that ended,
// trials aside, is the workflow not working when it failed within
// nowStale while the workflow is in use. allowed says which runs the owner
// may see.
func workflowNowLines(a studioAgent, d af.Definition, runs []af.Run, allowed func(string) bool, now time.Time) (waiting, broken []nowLine) {
	name := strconv.Quote(clipText(oneLine(d.Name), 80))
	judged := false
	for _, r := range runs {
		if !allowed(r.ID) {
			continue
		}
		if r.Status == af.WaitingConfirmation && !r.CancelRequested {
			line := fmt.Sprintf("workflow %s · %s · a run waits for the user's confirmation, since %s", name, a.Name, assistantMinute(r.UpdatedAt))
			if r.Trial {
				line += " (a trial run)"
			}
			if r.SourceSessionID != "" {
				line += " · confirm it in the conversation it was started from: link " + conversationLink(a.ID, r.SourceSessionID)
			} else {
				line += " · confirm it in the Agent's workflow panel"
			}
			waiting = append(waiting, nowLine{r.UpdatedAt, line})
			continue
		}
		if judged || r.Trial || r.Status == af.Queued || r.Status == af.Running {
			continue
		}
		judged = true
		inUse := d.EnabledVersion != "" && !d.Archived && !d.Deleted
		if inUse && failedRun(r.Status) && !r.CancelRequested && now.Sub(time.UnixMilli(r.CreatedAt)) <= nowStale {
			broken = append(broken, nowLine{r.CreatedAt, fmt.Sprintf("workflow %s · %s · its latest run %s %s%s", name, a.Name, r.Status, assistantMinute(r.CreatedAt), errorPart(r.Error))})
		}
	}
	return waiting, broken
}

// webServicesNow is what waits for the owner's decision on their Web
// services, kept while nobody could be asked (a version an Agent proposed,
// something an Agent asked for), and the services that gave up running.
func (b *superReportBackend) webServicesNow(ctx context.Context, agentID, agentName string, now time.Time) (waiting, broken []nowLine) {
	if b.m.cfg.WebServices == nil {
		return nil, nil
	}
	host := webunit.Of(b.m.cfg.WebServices)
	if host == nil {
		return nil, nil
	}
	owner := sessionResultOwnerKey(b.owner)
	var only *string
	if agentID != "" {
		only = &agentID
	}
	if notices, err := host.WaitingNotices(ctx, owner, only); err == nil {
		for _, n := range notices {
			head := fmt.Sprintf("Web service %s · %s", strconv.Quote(clipText(oneLine(n.Name), 80)), b.agentName(n.Agent))
			at := n.At.UnixMilli()
			switch n.Kind {
			case webunit.NoticeProposed:
				label := n.VersionLabel
				if label == "" {
					label = "#" + strconv.Itoa(n.Version)
				}
				waiting = append(waiting, nowLine{at, fmt.Sprintf("%s · its Agent proposed version %s to put into use, %s; the user says yes or no in the service's panel", head, label, assistantMinute(at))})
			default:
				waiting = append(waiting, nowLine{at, fmt.Sprintf("%s · its Agent asked the user to %s, %s; the user decides in the service's panel", head, askWords(n.Ask), assistantMinute(at))})
			}
		}
	}
	views, err := host.Units(ctx, owner, nil)
	if err != nil {
		return waiting, nil
	}
	for _, v := range views {
		if agentID != "" && v.Agent != agentID && v.Agent != agentName {
			continue
		}
		if v.Busy || v.State != "failed" && v.State != "interrupted" {
			continue
		}
		line := fmt.Sprintf("Web service %s · %s · gave up running (%s)", strconv.Quote(clipText(oneLine(v.Name), 80)), b.agentName(v.Agent), v.State)
		if e := v.LastError; e != nil && strings.TrimSpace(e.Message) != "" {
			line += ": error " + quotedLine(e.Message, 160)
		}
		if v.CurrentVersionLabel != "" {
			line += " · version in use " + v.CurrentVersionLabel
		}
		broken = append(broken, nowLine{now.UnixMilli(), line})
	}
	return waiting, broken
}

// askWords is what an Agent asked the user to do to a service while nobody
// could be asked. Only these kinds are kept for the owner (keptKinds): the
// management ones are asked on a card or not at all.
func askWords(kind string) string {
	switch kind {
	case webunit.AskCreate:
		return "make it"
	case webunit.AskStart:
		return "start it"
	case webunit.AskStop:
		return "stop it"
	case webunit.AskRestart:
		return "restart it"
	case webunit.AskActivate:
		return "put another version of it into use"
	case webunit.AskRename:
		return "rename it"
	case webunit.AskConfigure:
		return "change its settings"
	case webunit.AskSecret:
		return "fill in one of its secrets"
	}
	return "act on it (" + kind + ")"
}

// dueToday is the scheduled tasks that fire later today, soonest first, at
// the time the scheduler would fire them. A fire the scheduler still owes
// from before now is not "later": the one after now is.
func dueToday(jobs []schedule.Job, now time.Time, name func(string) string) []nowLine {
	local := now.In(time.Local)
	end := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, time.Local)
	var out []nowLine
	for _, j := range jobs {
		next := nextFire(j, now)
		if next != nil && !next.After(now) {
			next = schedule.NextRun(j, now)
		}
		if next == nil || !next.After(now) || !next.Before(end) {
			continue
		}
		title := j.Title
		if strings.TrimSpace(title) == "" {
			title = j.ID
		}
		out = append(out, nowLine{next.UnixMilli(), fmt.Sprintf("%s · scheduled task %s · %s", next.In(time.Local).Format("15:04"), strconv.Quote(clipText(oneLine(title), 80)), name(j.AgentID))})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at < out[j].at })
	return out
}

func writeNowList(b *strings.Builder, lines []nowLine, none string) {
	if len(lines) == 0 {
		b.WriteString("- " + none + "\n")
		return
	}
	for _, l := range lines[:min(len(lines), nowListed)] {
		b.WriteString("- " + l.text + "\n")
	}
	if rest := len(lines) - nowListed; rest > 0 {
		fmt.Fprintf(b, "- and %d more\n", rest)
	}
}

// standingWriting is how the report's writing instructions take what
// stands now.
const standingWriting = "what stands now: what waits for the user, one line each with what they need to do and its link; " +
	"what is not working, plainly, with the error in a few words; the results not looked at yet in a line, how many and the newest with its link; " +
	"the quotas in a line, saying which are past the warning line or used up; and what is due later today; leave out a part that has nothing"

// writeStanding writes what stands now into a report's facts.
func writeStanding(b *strings.Builder, f nowFacts) {
	fmt.Fprintf(b, "## Waiting for the user now: %d\n", len(f.waiting))
	writeNowList(b, f.waiting, "Nothing waits for the user.")

	fmt.Fprintf(b, "\n## Not working now: %d\n", len(f.broken))
	writeNowList(b, f.broken, "Nothing is failing: every scheduled task, watch, workflow in use and Web service did its work the last time.")

	if len(f.unread) > 0 {
		fmt.Fprintf(b, "\n## Results not looked at yet: %d\n", len(f.unread))
		writeNowList(b, f.unread, "")
	}

	if len(f.quota) > 0 {
		b.WriteString("\n## Model quotas now\n")
		for _, w := range f.quota {
			state := "fine"
			switch w.State {
			case "warn":
				state = "past the warning line"
			case "over":
				state = "used up"
			}
			fmt.Fprintf(b, "- line %s: the %dh window by %s is %.1f%% used, %s\n", strconv.Quote(w.Line), w.Hours, w.Metric, w.Percent, state)
		}
	}

	if len(f.today) > 0 {
		b.WriteString("\n## Due later today\n")
		writeNowList(b, f.today, "")
	}
}
