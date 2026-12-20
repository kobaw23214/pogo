package web

// The usage ledger (docs/parity-20261115.md, item 7).
//
// Every model call this server makes is written here as it returns, against
// the account and the Agent it was made for: conversation turns, compaction,
// the answer review, follow-up suggestions, memory work, image descriptions,
// generated starters and icons, and what subagent processes report back
// (usage_meter.go). The usage page reads it, and the line quotas count it
// (usage_api.go).
//
// Usage is also kept elsewhere, for other questions: a conversation's
// transcript holds its runs' totals and each reply's call record, and a room
// has its own ledger (room_audit.go). Those belong to one conversation and go
// with it when it is deleted. This one belongs to the server and stays: a
// line's quota was spent whether or not the conversation still exists.
//
// On disk, under <SessionDir>/.usage:
//
//	calls-2006-01-02.ndjson  one line per call, by the server's local day;
//	                         kept usageKeepCallDays days
//	days-2006-01.json        each closed day's sums by account, Agent, line
//	                         and model; kept
//	quotas.json              the windows an administrator set on lines
//	alerts.json              which of those windows have been reported past
//	                         usageWarnPercent, so a restart does not report
//	                         them again
//
// A day closes when a later day's first call arrives, or when the server
// starts on a later day. A write that fails is logged and the call it
// describes goes ahead: the ledger records spending, it never gates it.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	usageDayLayout   = "2006-01-02"
	usageMonthLayout = "2006-01"
	// usageKeepCallDays is how long a day's per-call file stays after the day
	// has been summed. The longest quota window is shorter.
	usageKeepCallDays = 35
	// usageMaxWindowHours is the longest quota window: a month of 31 days.
	usageMaxWindowHours = 31 * 24
	// usageWarnPercent is where a window is reported to the administrators;
	// it is reported again only after it has fallen below usageRearmPercent,
	// so a window hovering at the line does not report on every call.
	usageWarnPercent  = 80
	usageRearmPercent = 70
	// usageMaxQuotas bounds what one PUT may set.
	usageMaxQuotas = 64
)

// The three things a quota can count.
const (
	usageMetricRequests = "requests" // model calls
	usageMetricTokens   = "tokens"   // input plus output, as a room budget counts
	usageMetricCost     = "cost"     // in the unit the prices were declared in
)

// usageRecord is one line of a calls file: one model call, or what one
// subagent process reported for all of its calls.
//
// Account is the subject id of the owner (identity.Scope.SubjectID), empty on
// a single-user server; in a room it is whoever started the run. CacheRead is
// part of Input and Reasoning part of Output, as in llm.Usage. Cost is absent
// when the model declares no price, which is not the same as costing nothing.
//
// Kind says what a call was for, where that is known and is not a turn of a
// run: "recap", the line written about a run nobody was watching, or
// "side_question" (aside.go); "review", a review of the changes asked for by
// hand (code_review.go); "diagram_repair", a chart, diagram, formula or table
// of an answer written again (diagram_repair.go); "compact_from" or
// "compact_upto", the summary of the part of a conversation the person aimed
// a compaction at (compact_at.go). It is empty for every other call. It is on the call's own
// line only: a day's sums are not kept by it.
type usageRecord struct {
	At        int64    `json:"t"`
	Account   string   `json:"account,omitempty"`
	Agent     string   `json:"agent,omitempty"`
	Session   string   `json:"session,omitempty"`
	Line      string   `json:"line,omitempty"`
	Model     string   `json:"model,omitempty"`
	Kind      string   `json:"kind,omitempty"`
	Child     bool     `json:"child,omitempty"`
	Calls     int64    `json:"calls"`
	Input     int64    `json:"input,omitempty"`
	CacheRead int64    `json:"cache_read,omitempty"`
	Output    int64    `json:"output,omitempty"`
	Reasoning int64    `json:"reasoning,omitempty"`
	MS        int64    `json:"ms,omitempty"`
	Cost      *float64 `json:"cost,omitempty"`
}

// usageKey is what a day's sums are kept by.
type usageKey struct {
	Account, Agent, Line, Model string
}

// usageSum adds records up. PricedCalls says how many of Calls had a price,
// so a page can say when Cost covers only part of them; SubagentCalls is the
// part of Calls that subagent processes reported, which carry no timing and
// no cache figure.
type usageSum struct {
	Calls         int64   `json:"calls"`
	Input         int64   `json:"input"`
	CacheRead     int64   `json:"cache_read"`
	Output        int64   `json:"output"`
	Reasoning     int64   `json:"reasoning"`
	MS            int64   `json:"ms"`
	Cost          float64 `json:"cost"`
	PricedCalls   int64   `json:"priced_calls"`
	SubagentCalls int64   `json:"subagent_calls,omitempty"`
}

func (u *usageSum) add(r usageRecord) {
	u.Calls += r.Calls
	u.Input += r.Input
	u.CacheRead += r.CacheRead
	u.Output += r.Output
	u.Reasoning += r.Reasoning
	u.MS += r.MS
	if r.Cost != nil {
		u.Cost += *r.Cost
		u.PricedCalls += r.Calls
	}
	if r.Child {
		u.SubagentCalls += r.Calls
	}
}

func (u *usageSum) merge(o usageSum) {
	u.Calls += o.Calls
	u.Input += o.Input
	u.CacheRead += o.CacheRead
	u.Output += o.Output
	u.Reasoning += o.Reasoning
	u.MS += o.MS
	u.Cost += o.Cost
	u.PricedCalls += o.PricedCalls
	u.SubagentCalls += o.SubagentCalls
}

// usageDayRow is one key's sums for one day, as a month file and the usage
// page both have them.
type usageDayRow struct {
	Day     string `json:"day,omitempty"`
	Account string `json:"account,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Line    string `json:"line,omitempty"`
	Model   string `json:"model,omitempty"`
	usageSum
}

// usagePoint is a call as a quota window counts it.
type usagePoint struct {
	At     int64
	Calls  int64
	Tokens int64
	Cost   float64
}

// usageQuota is one window an administrator set on a line: at most Limit of
// Metric in any Hours hours.
type usageQuota struct {
	Line   string  `json:"line"`
	Hours  int     `json:"hours"`
	Metric string  `json:"metric"`
	Limit  float64 `json:"limit"`
}

// id names a window; a line has at most one window per length and metric.
func (q usageQuota) id() string { return fmt.Sprintf("%s/%dh/%s", q.Line, q.Hours, q.Metric) }

func (q usageQuota) validate() error {
	switch {
	case strings.TrimSpace(q.Line) == "" || len(q.Line) > 128:
		return errors.New("每条额度都要写线路")
	case q.Hours < 1 || q.Hours > usageMaxWindowHours:
		return fmt.Errorf("窗口要在 1 到 %d 小时之间", usageMaxWindowHours)
	case q.Metric != usageMetricRequests && q.Metric != usageMetricTokens && q.Metric != usageMetricCost:
		return errors.New("额度只能按 requests、tokens 或 cost 计")
	case math.IsNaN(q.Limit) || math.IsInf(q.Limit, 0) || q.Limit <= 0:
		return errors.New("额度要大于 0")
	}
	return nil
}

// usageWindow is a quota and where its window stands.
type usageWindow struct {
	ID string `json:"id"`
	usageQuota
	Used    float64 `json:"used"`
	Percent float64 `json:"percent"`
	// State is "ok", "warn" at usageWarnPercent or more, or "over" at 100.
	State string `json:"state"`
	// Since is when the window was reported past usageWarnPercent, while it
	// has not fallen back below usageRearmPercent.
	Since int64 `json:"since,omitempty"`
}

// usageAlert is a window that has just gone past usageWarnPercent.
type usageAlert struct {
	usageWindow
}

type usageBook struct {
	dir string
	now func() time.Time

	mu sync.Mutex
	// closed holds every summed day, live the day under way; a day is in
	// one of them, never both.
	closed map[string]map[usageKey]usageSum
	today  string
	live   map[usageKey]*usageSum
	file   *os.File
	// recent is each line's calls over the longest window, oldest first.
	recent map[string][]usagePoint
	quotas []usageQuota
	alerts map[string]int64
	notify func(usageAlert)
	// failed is the last write error, logged once until a write succeeds.
	failed string
}

func usageCallsPath(dir, day string) string { return filepath.Join(dir, "calls-"+day+".ndjson") }
func usageMonthPath(dir, month string) string {
	return filepath.Join(dir, "days-"+month+".json")
}

// openUsageBook loads the ledger in dir, summing any day the server was not
// running to close, and opens today's file. now is the clock; tests pass
// their own.
func openUsageBook(dir string, now func() time.Time) (*usageBook, error) {
	if now == nil {
		now = time.Now
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	b := &usageBook{
		dir: dir, now: now,
		closed: map[string]map[usageKey]usageSum{},
		live:   map[usageKey]*usageSum{},
		recent: map[string][]usagePoint{},
		alerts: map[string]int64{},
	}
	if err := readJSONIfPresent(filepath.Join(dir, "quotas.json"), &b.quotas); err != nil {
		return nil, fmt.Errorf("usage quotas: %w", err)
	}
	if err := readJSONIfPresent(filepath.Join(dir, "alerts.json"), &b.alerts); err != nil {
		return nil, fmt.Errorf("usage alerts: %w", err)
	}
	if b.alerts == nil {
		b.alerts = map[string]int64{}
	}
	months, _ := filepath.Glob(filepath.Join(dir, "days-*.json"))
	for _, path := range months {
		var days map[string][]usageDayRow
		if err := readJSONIfPresent(path, &days); err != nil {
			return nil, fmt.Errorf("usage %s: %w", filepath.Base(path), err)
		}
		for day, rows := range days {
			sums := map[usageKey]usageSum{}
			for _, row := range rows {
				k := usageKey{row.Account, row.Agent, row.Line, row.Model}
				s := sums[k]
				s.merge(row.usageSum)
				sums[k] = s
			}
			b.closed[day] = sums
		}
	}
	t := now()
	b.today = t.Format(usageDayLayout)
	cutoff := t.Add(-usageMaxWindowHours * time.Hour).UnixMilli()
	files, _ := filepath.Glob(filepath.Join(dir, "calls-*.ndjson"))
	sort.Strings(files)
	dirtyMonths := map[string]bool{}
	for _, path := range files {
		day := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "calls-"), ".ndjson")
		if _, err := time.Parse(usageDayLayout, day); err != nil {
			continue
		}
		_, summed := b.closed[day]
		// Today is always summed from its file, which is the whole record of
		// it; a sum of today in a month file is from a clock that went back.
		summed = summed && day != b.today
		sums := map[usageKey]*usageSum{}
		err := readUsageCalls(path, func(r usageRecord) {
			if r.At >= cutoff {
				b.recent[r.Line] = append(b.recent[r.Line], usagePointOf(r))
			}
			if summed {
				return
			}
			k := usageKey{r.Account, r.Agent, r.Line, r.Model}
			if sums[k] == nil {
				sums[k] = &usageSum{}
			}
			sums[k].add(r)
		})
		if err != nil {
			return nil, fmt.Errorf("usage %s: %w", filepath.Base(path), err)
		}
		switch {
		case day == b.today:
			b.live = sums
		case !summed:
			b.closed[day] = flattenUsage(sums)
			dirtyMonths[day[:7]] = true
		}
	}
	if _, ok := b.closed[b.today]; ok {
		delete(b.closed, b.today)
		dirtyMonths[b.today[:7]] = true
	}
	for line := range b.recent {
		sort.Slice(b.recent[line], func(i, j int) bool { return b.recent[line][i].At < b.recent[line][j].At })
	}
	for month := range dirtyMonths {
		if err := b.saveMonthLocked(month); err != nil {
			return nil, err
		}
	}
	b.pruneCallsLocked(t)
	if err := b.openTodayLocked(); err != nil {
		return nil, err
	}
	return b, nil
}

func readJSONIfPresent(path string, into any) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// readUsageCalls reads a calls file. A torn last line, from a write the
// process did not finish, is skipped like any line that does not parse.
func readUsageCalls(path string, each func(usageRecord)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var r usageRecord
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		each(r)
	}
	return sc.Err()
}

func usagePointOf(r usageRecord) usagePoint {
	p := usagePoint{At: r.At, Calls: r.Calls, Tokens: r.Input + r.Output}
	if r.Cost != nil {
		p.Cost = *r.Cost
	}
	return p
}

func flattenUsage(sums map[usageKey]*usageSum) map[usageKey]usageSum {
	out := make(map[usageKey]usageSum, len(sums))
	for k, s := range sums {
		out[k] = *s
	}
	return out
}

func (b *usageBook) openTodayLocked() error {
	f, err := os.OpenFile(usageCallsPath(b.dir, b.today), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	b.file = f
	return nil
}

// saveMonthLocked rewrites a month file from the closed days in it.
func (b *usageBook) saveMonthLocked(month string) error {
	days := map[string][]usageDayRow{}
	for day, sums := range b.closed {
		if !strings.HasPrefix(day, month) {
			continue
		}
		rows := make([]usageDayRow, 0, len(sums))
		for k, s := range sums {
			rows = append(rows, usageDayRow{Account: k.Account, Agent: k.Agent, Line: k.Line, Model: k.Model, usageSum: s})
		}
		sortUsageRows(rows)
		days[day] = rows
	}
	raw, err := json.Marshal(days)
	if err != nil {
		return err
	}
	return writePrivateFileAtomic(usageMonthPath(b.dir, month), raw)
}

// pruneCallsLocked removes per-call files of summed days older than
// usageKeepCallDays, and calls older than the longest window from memory.
func (b *usageBook) pruneCallsLocked(now time.Time) {
	keep := now.AddDate(0, 0, -usageKeepCallDays).Format(usageDayLayout)
	files, _ := filepath.Glob(filepath.Join(b.dir, "calls-*.ndjson"))
	for _, path := range files {
		day := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "calls-"), ".ndjson")
		if _, summed := b.closed[day]; summed && day < keep {
			_ = os.Remove(path)
		}
	}
	cutoff := now.Add(-usageMaxWindowHours * time.Hour).UnixMilli()
	for line, points := range b.recent {
		i := sort.Search(len(points), func(i int) bool { return points[i].At >= cutoff })
		if i == len(points) {
			delete(b.recent, line)
		} else if i > 0 {
			b.recent[line] = append([]usagePoint(nil), points[i:]...)
		}
	}
}

// rollLocked closes the day under way and opens day.
func (b *usageBook) rollLocked(day string, now time.Time) {
	if b.file != nil {
		_ = b.file.Close()
		b.file = nil
	}
	closing := b.today
	if len(b.live) > 0 {
		b.closed[closing] = flattenUsage(b.live)
	} else if _, ok := b.closed[closing]; !ok {
		b.closed[closing] = map[usageKey]usageSum{}
	}
	if err := b.saveMonthLocked(closing[:7]); err != nil {
		b.reportLocked(err)
	}
	b.today = day
	b.live = map[usageKey]*usageSum{}
	// A clock that went back to a day already closed reopens it.
	if sums, ok := b.closed[day]; ok {
		delete(b.closed, day)
		for k, s := range sums {
			s := s
			b.live[k] = &s
		}
	}
	b.pruneCallsLocked(now)
	if err := b.openTodayLocked(); err != nil {
		b.reportLocked(err)
	}
}

func (b *usageBook) reportLocked(err error) {
	if err == nil {
		b.failed = ""
		return
	}
	if msg := err.Error(); msg != b.failed {
		b.failed = msg
		fmt.Fprintf(os.Stderr, "usage ledger: %v\n", err)
	}
}

// record writes one call and counts it. It never fails the call it records.
func (b *usageBook) record(r usageRecord) {
	if b == nil || (r.Calls == 0 && r.Input == 0 && r.Output == 0) {
		return
	}
	// The clock is read under the lock so that each line's calls stay in
	// time order, which the window sums rely on.
	b.mu.Lock()
	now := b.now()
	r.At = now.UnixMilli()
	day := now.Format(usageDayLayout)
	raw, _ := json.Marshal(r)
	if day != b.today {
		b.rollLocked(day, now)
	}
	if b.file != nil {
		_, err := b.file.Write(append(raw, '\n'))
		b.reportLocked(err)
	}
	k := usageKey{r.Account, r.Agent, r.Line, r.Model}
	if b.live[k] == nil {
		b.live[k] = &usageSum{}
	}
	b.live[k].add(r)
	point := usagePointOf(r)
	b.recent[r.Line] = append(b.recent[r.Line], point)
	fire := b.checkLocked(r.Line, now, point)
	notify := b.notify
	b.mu.Unlock()
	if notify != nil {
		for _, a := range fire {
			notify(a)
		}
	}
}

// usedLocked is what a window has counted up to now.
func (b *usageBook) usedLocked(q usageQuota, now time.Time) float64 {
	start := now.Add(-time.Duration(q.Hours) * time.Hour).UnixMilli()
	points := b.recent[q.Line]
	i := sort.Search(len(points), func(i int) bool { return points[i].At > start })
	var used float64
	for _, p := range points[i:] {
		used += pointMetric(p, q.Metric)
	}
	return used
}

func pointMetric(p usagePoint, metric string) float64 {
	switch metric {
	case usageMetricRequests:
		return float64(p.Calls)
	case usageMetricTokens:
		return float64(p.Tokens)
	default:
		return p.Cost
	}
}

// checkLocked looks at line's windows after a call (just, already counted)
// and returns those that have gone past the warning line with it. A window
// that had fallen below the re-arm line before this call is re-armed first,
// so a single large call can both re-arm and report it.
func (b *usageBook) checkLocked(line string, now time.Time, just usagePoint) []usageAlert {
	var fire []usageAlert
	changed := false
	for _, q := range b.quotas {
		if q.Line != line {
			continue
		}
		used := b.usedLocked(q, now)
		id := q.id()
		if _, on := b.alerts[id]; on && (used-pointMetric(just, q.Metric))/q.Limit*100 < usageRearmPercent {
			delete(b.alerts, id)
			changed = true
		}
		if _, on := b.alerts[id]; on || used/q.Limit*100 < usageWarnPercent {
			continue
		}
		b.alerts[id] = now.UnixMilli()
		changed = true
		fire = append(fire, usageAlert{b.windowLocked(q, used)})
	}
	if changed {
		b.saveAlertsLocked()
	}
	return fire
}

func (b *usageBook) windowLocked(q usageQuota, used float64) usageWindow {
	w := usageWindow{ID: q.id(), usageQuota: q, Used: used}
	w.Percent = math.Round(used/q.Limit*1000) / 10
	switch {
	case used >= q.Limit:
		w.State = "over"
	case used/q.Limit*100 >= usageWarnPercent:
		w.State = "warn"
	default:
		w.State = "ok"
	}
	w.Since = b.alerts[w.ID]
	return w
}

func (b *usageBook) saveAlertsLocked() {
	raw, err := json.Marshal(b.alerts)
	if err == nil {
		err = writePrivateFileAtomic(filepath.Join(b.dir, "alerts.json"), raw)
	}
	b.reportLocked(err)
}

// setNotify names who is told when a window goes past the warning line.
func (b *usageBook) setNotify(f func(usageAlert)) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.notify = f
	b.mu.Unlock()
}

// setQuotas replaces every quota. Alerts of windows that no longer exist
// are dropped; those of windows that remain are kept, so setting the same
// list again reports nothing again.
func (b *usageBook) setQuotas(quotas []usageQuota) error {
	if len(quotas) > usageMaxQuotas {
		return fmt.Errorf("最多 %d 条额度", usageMaxQuotas)
	}
	seen := map[string]bool{}
	clean := make([]usageQuota, 0, len(quotas))
	for _, q := range quotas {
		q.Line = strings.TrimSpace(q.Line)
		if err := q.validate(); err != nil {
			return err
		}
		if seen[q.id()] {
			return fmt.Errorf("同一条线路、同样长的窗口、同一种计法只能有一条额度：%s", q.id())
		}
		seen[q.id()] = true
		clean = append(clean, q)
	}
	sort.SliceStable(clean, func(i, j int) bool {
		if clean[i].Line != clean[j].Line {
			return clean[i].Line < clean[j].Line
		}
		return clean[i].Hours < clean[j].Hours
	})
	raw, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := writePrivateFileAtomic(filepath.Join(b.dir, "quotas.json"), raw); err != nil {
		return err
	}
	b.quotas = clean
	for id := range b.alerts {
		if !seen[id] {
			delete(b.alerts, id)
		}
	}
	b.saveAlertsLocked()
	return nil
}

// windows reports every quota's window as it stands now, re-arming those
// that have fallen below the re-arm line since the last call on their line.
func (b *usageBook) windows() []usageWindow {
	if b == nil {
		return nil
	}
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]usageWindow, 0, len(b.quotas))
	changed := false
	for _, q := range b.quotas {
		used := b.usedLocked(q, now)
		if _, on := b.alerts[q.id()]; on && used/q.Limit*100 < usageRearmPercent {
			delete(b.alerts, q.id())
			changed = true
		}
		out = append(out, b.windowLocked(q, used))
	}
	if changed {
		b.saveAlertsLocked()
	}
	return out
}

// linesSeen lists the lines that have calls within the longest window.
func (b *usageBook) linesSeen() []string {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, 0, len(b.recent))
	for line, points := range b.recent {
		if line != "" && len(points) > 0 {
			out = append(out, line)
		}
	}
	sort.Strings(out)
	return out
}

// rows returns the sums of the days from..to (inclusive, YYYY-MM-DD) whose
// keys keep accepts, newest day first.
func (b *usageBook) rows(from, to string, keep func(usageKey) bool) []usageDayRow {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []usageDayRow
	add := func(day string, k usageKey, s usageSum) {
		if keep != nil && !keep(k) {
			return
		}
		out = append(out, usageDayRow{Day: day, Account: k.Account, Agent: k.Agent, Line: k.Line, Model: k.Model, usageSum: s})
	}
	for day, sums := range b.closed {
		if day < from || day > to {
			continue
		}
		for k, s := range sums {
			add(day, k, s)
		}
	}
	if b.today >= from && b.today <= to {
		for k, s := range b.live {
			add(b.today, k, *s)
		}
	}
	sortUsageRows(out)
	return out
}

func sortUsageRows(rows []usageDayRow) {
	sort.Slice(rows, func(i, j int) bool {
		a, c := rows[i], rows[j]
		if a.Day != c.Day {
			return a.Day > c.Day
		}
		if a.Account != c.Account {
			return a.Account < c.Account
		}
		if a.Agent != c.Agent {
			return a.Agent < c.Agent
		}
		if a.Line != c.Line {
			return a.Line < c.Line
		}
		return a.Model < c.Model
	})
}

// quotaList is a copy of the quotas.
func (b *usageBook) quotaList() []usageQuota {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]usageQuota(nil), b.quotas...)
}

// todayDay is the day under way, as the ledger counts days.
func (b *usageBook) todayDay() string {
	return b.now().Format(usageDayLayout)
}

func (b *usageBook) close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.file != nil {
		_ = b.file.Close()
		b.file = nil
	}
}
