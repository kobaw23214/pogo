package webegress

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

const (
	// Entries kept in memory for each service: those a page shows.
	ringSize = 500
	// Entries of one service in one minute, and of all: a service that asks for
	// a new name every time could otherwise make the log as large as it likes.
	// More are added up without their target.
	keysPerService = 1000
	keysAtAll      = 20000
	// Senders it was not told about that a minute's line names.
	unknownShown = 8
	// What is kept in memory of a service that has had nothing logged.
	keepIdle = 48 * time.Hour
	// A day's file has its part of the room that the files have (-log-mib
	// over -log-days), and of that, each service's lines a share: past it, a
	// service's minutes are written as sums, past twice it not at all.
	sharesOfADay = 16
	dayLayout    = "2006-01-02"
	logSuffix    = ".jsonl"
	maxLine      = 1 << 20
)

// entryKey is what a log entry is about: what happens to the same target in
// the same way within a minute is one entry.
type entryKey struct {
	minute     int64 // Unix seconds of its start
	service    string
	generation int
	kind       string
	name       string
	address    string
	port       int
	allowed    bool
	reason     string
}

func minuteOf(t time.Time) int64 { return t.UTC().Truncate(time.Minute).Unix() }

func (k entryKey) entry() *api.LogEntry {
	return &api.LogEntry{
		At: time.Unix(k.minute, 0).UTC(), ServiceID: k.service, Generation: k.generation, Kind: k.kind,
		Name: k.name, Address: k.address, Port: k.port, Allowed: k.allowed, Reason: k.reason,
	}
}

// flow is a connection that is under way: its bytes are counted as they go,
// and taken into the log every minute and at its end.
type flow struct {
	out, in atomic.Int64
	// The rest is the logger's, under its lock.
	key             entryKey
	keyed           bool
	tookOut, tookIn int64
}

type hourSums struct{ allowed, denied, out, in int64 }

func (s *hourSums) add(e api.LogEntry) {
	if e.Allowed {
		s.allowed += int64(e.Count)
	} else {
		s.denied += int64(e.Count)
	}
	s.out += e.BytesOut
	s.in += e.BytesIn
}

// ring is a service's newest entries.
type ring struct {
	entries []api.LogEntry // the oldest at start
	start   int
	last    time.Time
}

func (r *ring) push(e api.LogEntry) {
	if len(r.entries) < ringSize {
		r.entries = append(r.entries, e)
	} else {
		r.entries[r.start] = e
		r.start = (r.start + 1) % ringSize
	}
	r.last = e.At
}

func (r *ring) newest(n int) []api.LogEntry {
	out := make([]api.LogEntry, 0, min(n, len(r.entries)))
	for i := len(r.entries) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, r.entries[(r.start+i)%len(r.entries)])
	}
	return out
}

// logger adds up what happens a minute at a time. A minute is written once it
// is over: into each service's newest entries and the hourly sums in memory,
// and onto the end of the day's file in the state directory.
type logger struct {
	dir      string
	keepDays int
	maxBytes int64
	minutes  io.Writer
	logf     func(string, ...any)

	mu      sync.Mutex
	current map[entryKey]*api.LogEntry // of the minutes that are not written yet
	keys    map[string]int             // of each service among them
	flows   map[*flow]struct{}
	unknown []string // senders it was not told about since the last minute's line
	rings   map[string]*ring
	hours   map[string]map[int64]*hourSums // by service, then the hour's start

	files   sync.Mutex // the rest is the files'
	file    *os.File
	fileDay string
	sizes   map[string]int64 // of each day's file
	fullDay string           // a day whose file has taken all its room
	trimmed string           // the day on which old files were last removed
	// What each service's lines took of the day last written to.
	sharesDay string
	shares    map[string]*share
}

// share is what a service's lines took of a day's file.
type share struct {
	bytes int64
	told  int // what the container's output was told: 1 past the share, 2 past twice it
}

func newLogger(dir string, keepDays int, maxBytes int64, minutes io.Writer, logf func(string, ...any), now time.Time) (*logger, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	l := &logger{
		dir: dir, keepDays: keepDays, maxBytes: maxBytes, minutes: minutes, logf: logf,
		current: map[entryKey]*api.LogEntry{}, keys: map[string]int{}, flows: map[*flow]struct{}{},
		rings: map[string]*ring{}, hours: map[string]map[int64]*hourSums{}, sizes: map[string]int64{}, shares: map[string]*share{},
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if day, ok := dayOf(e.Name()); ok && e.Type().IsRegular() {
			if info, err := e.Info(); err == nil {
				l.sizes[day] = info.Size()
			}
		}
	}
	today := now.UTC().Format(dayLayout)
	l.files.Lock()
	l.trim(now)
	// Files of a larger room than there is now.
	l.makeRoom(today)
	l.files.Unlock()
	taken := l.readBack(now)
	l.files.Lock()
	l.sharesDay = today
	for id, bytes := range taken {
		l.shares[id] = &share{bytes: bytes}
	}
	l.files.Unlock()
	return l, nil
}

func dayOf(name string) (string, bool) {
	day, ok := strings.CutSuffix(name, logSuffix)
	if !ok {
		return "", false
	}
	_, err := time.Parse(dayLayout, day)
	return day, err == nil
}

// entry is the entry of a key, made if there is none. Its caller holds l.mu.
func (l *logger) entry(k entryKey) *api.LogEntry {
	if e := l.current[k]; e != nil {
		return e
	}
	if l.keys[k.service] >= keysPerService || len(l.current) >= keysAtAll {
		k.name, k.address, k.port = "", "", 0
		if e := l.current[k]; e != nil {
			return e
		}
	}
	e := k.entry()
	l.current[k] = e
	l.keys[k.service]++
	return e
}

// add counts a connection or a question.
func (l *logger) add(k entryKey, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k.minute = minuteOf(now)
	l.entry(k).Count++
}

// unknownSender counts what came from an address that no service has. It is
// in the files and in the minute's line, as nobody's.
func (l *logger) unknownSender(k entryKey, from netip.Addr, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k.minute, k.service, k.generation = minuteOf(now), "", 0
	l.entry(k).Count++
	if text := from.String(); len(l.unknown) < unknownShown && !slices.Contains(l.unknown, text) {
		l.unknown = append(l.unknown, text)
	}
}

// open counts a connection that has begun, whose bytes are taken as they go.
func (l *logger) open(f *flow, k entryKey, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k.minute = minuteOf(now)
	f.key, f.keyed = k, true
	l.entry(k).Count++
	l.take(f, k.minute)
	l.flows[f] = struct{}{}
}

// close takes the last of a connection's bytes.
func (l *logger) close(f *flow, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if f.keyed {
		l.take(f, minuteOf(now))
	}
	delete(l.flows, f)
}

// take adds the bytes that a connection moved since they were last taken to
// its entry of a minute. Its caller holds l.mu.
func (l *logger) take(f *flow, minute int64) {
	out, in := f.out.Load(), f.in.Load()
	if out == f.tookOut && in == f.tookIn {
		return
	}
	k := f.key
	k.minute = max(minute, f.key.minute)
	e := l.entry(k)
	e.BytesOut += out - f.tookOut
	e.BytesIn += in - f.tookIn
	f.tookOut, f.tookIn = out, in
}

// flush writes the minutes that are over, or all at the end.
func (l *logger) flush(now time.Time, all bool) {
	cut := minuteOf(now)
	l.mu.Lock()
	// What connections under way moved belongs to the minute that is over.
	bytesAt := cut - 60
	if all {
		bytesAt = cut
	}
	for f := range l.flows {
		if f.keyed {
			l.take(f, bytesAt)
		}
	}
	var done []api.LogEntry
	for k, e := range l.current {
		if all || k.minute < cut {
			done = append(done, *e)
			delete(l.current, k)
		}
	}
	clear(l.keys)
	for k := range l.current {
		l.keys[k.service]++
	}
	unknown := l.unknown
	l.unknown = nil
	slices.SortFunc(done, compareEntries)
	for _, e := range done {
		if e.ServiceID != "" {
			l.keep(e)
		}
	}
	l.prune(now)
	l.mu.Unlock()
	l.store(done, now)
	l.report(done, unknown)
}

// shut writes all there is.
func (l *logger) shut(now time.Time) {
	l.flush(now, true)
	l.files.Lock()
	defer l.files.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

// compareEntries orders entries as they are written: by minute, then by what
// they are about.
func compareEntries(a, b api.LogEntry) int {
	return cmp.Or(
		a.At.Compare(b.At),
		strings.Compare(a.ServiceID, b.ServiceID),
		cmp.Compare(a.Generation, b.Generation),
		strings.Compare(a.Kind, b.Kind),
		compareBool(a.Allowed, b.Allowed),
		strings.Compare(a.Reason, b.Reason),
		strings.Compare(a.Name, b.Name),
		strings.Compare(a.Address, b.Address),
		cmp.Compare(a.Port, b.Port),
	)
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// keep puts an entry that is written among its service's newest and into
// its hour. Its caller holds l.mu.
func (l *logger) keep(e api.LogEntry) {
	r := l.rings[e.ServiceID]
	if r == nil {
		r = &ring{}
		l.rings[e.ServiceID] = r
	}
	r.push(e)
	hours := l.hours[e.ServiceID]
	if hours == nil {
		hours = map[int64]*hourSums{}
		l.hours[e.ServiceID] = hours
	}
	hour := e.At.UTC().Truncate(time.Hour).Unix()
	s := hours[hour]
	if s == nil {
		s = &hourSums{}
		hours[hour] = s
	}
	s.add(e)
}

// prune forgets hours that no page sums any more, and services that have had
// nothing logged for long. Its caller holds l.mu.
func (l *logger) prune(now time.Time) {
	oldest := now.UTC().Truncate(time.Hour).Add(-24 * time.Hour).Unix()
	for id, hours := range l.hours {
		maps.DeleteFunc(hours, func(hour int64, _ *hourSums) bool { return hour < oldest })
		if len(hours) == 0 {
			delete(l.hours, id)
		}
	}
	for id, r := range l.rings {
		if now.Sub(r.last) > keepIdle && l.hours[id] == nil {
			delete(l.rings, id)
		}
	}
}

// page is a service's newest entries, those of the minute under way first,
// and its sums of the last day.
func (l *logger) page(service string, limit int, now time.Time) api.LogPage {
	l.mu.Lock()
	defer l.mu.Unlock()
	live := map[entryKey]api.LogEntry{}
	for k, e := range l.current {
		if k.service == service {
			live[k] = *e
		}
	}
	// And what connections under way have moved since it was last taken.
	for f := range l.flows {
		if !f.keyed || f.key.service != service {
			continue
		}
		out, in := f.out.Load()-f.tookOut, f.in.Load()-f.tookIn
		if out == 0 && in == 0 {
			continue
		}
		k := f.key
		k.minute = max(minuteOf(now), f.key.minute)
		e, ok := live[k]
		if !ok {
			e = *k.entry()
		}
		e.BytesOut += out
		e.BytesIn += in
		live[k] = e
	}
	entries := slices.SortedFunc(maps.Values(live), func(a, b api.LogEntry) int { return compareEntries(b, a) })
	if len(entries) > limit {
		entries = entries[:limit]
	}
	if r := l.rings[service]; r != nil && len(entries) < limit {
		entries = append(entries, r.newest(limit-len(entries))...)
	}
	if entries == nil {
		entries = []api.LogEntry{}
	}
	// Whole hours: the sums are from the beginning of the hour a day ago.
	since := now.UTC().Truncate(time.Hour).Add(-24 * time.Hour)
	var sums hourSums
	for hour, s := range l.hours[service] {
		if hour >= since.Unix() {
			sums.allowed += s.allowed
			sums.denied += s.denied
			sums.out += s.out
			sums.in += s.in
		}
	}
	for _, e := range live {
		if !e.At.Before(since) {
			sums.add(e)
		}
	}
	return api.LogPage{Entries: entries, Summary: api.Summary{Since: since, Allowed: sums.allowed, Denied: sums.denied, BytesOut: sums.out, BytesIn: sums.in}}
}

// store appends what was written to the day files. A service's lines take a
// share of a day's file at most (sharesOfADay): past it, each minute of the
// service is written as its sums, without targets, and past twice it, not at
// all. What is in memory is not touched: pages still show it all. So no
// service fills a day for the others, nor has the days before it go.
func (l *logger) store(done []api.LogEntry, now time.Time) {
	l.files.Lock()
	defer l.files.Unlock()
	if today := now.UTC().Format(dayLayout); l.trimmed != today {
		l.trim(now)
	}
	most := l.dayRoom() / sharesOfADay
	var day string
	var buf []byte
	var sum *api.LogEntry // the sums being added up
	// The minute and service whose sums are written: all of them, once begun.
	var summing struct {
		at time.Time
		id string
	}
	line := func(e api.LogEntry) {
		data, err := json.Marshal(e)
		if err != nil {
			return
		}
		buf = append(append(buf, data...), '\n')
		l.shareOf(e.ServiceID).bytes += int64(len(data)) + 1
	}
	write := func() {
		if sum != nil {
			line(*sum)
			sum = nil
		}
		if len(buf) > 0 {
			l.append(day, buf)
			buf = buf[:0]
		}
	}
	for _, e := range done {
		if d := e.At.UTC().Format(dayLayout); d != day {
			write()
			day = d
			if l.sharesDay != day {
				l.sharesDay = day
				clear(l.shares)
			}
		}
		sh := l.shareOf(e.ServiceID)
		switch {
		case sh.bytes < most:
			if sum != nil {
				line(*sum)
				sum = nil
			}
			line(e)
		case summing.at.Equal(e.At) && summing.id == e.ServiceID, sh.bytes < 2*most:
			l.tell(sh, 1, e.ServiceID, day, "has taken its share of that day's log (%d KiB): the rest of that day, its minutes are written as their sums", most>>10)
			summing.at, summing.id = e.At, e.ServiceID
			if sum != nil && sum.At.Equal(e.At) && sum.ServiceID == e.ServiceID && sum.Generation == e.Generation && sum.Kind == e.Kind && sum.Allowed == e.Allowed {
				sum.Count += e.Count
				sum.BytesOut += e.BytesOut
				sum.BytesIn += e.BytesIn
				continue
			}
			if sum != nil {
				line(*sum)
			}
			sum = &api.LogEntry{At: e.At, ServiceID: e.ServiceID, Generation: e.Generation, Kind: e.Kind, Allowed: e.Allowed, Count: e.Count, BytesOut: e.BytesOut, BytesIn: e.BytesIn}
		default:
			l.tell(sh, 2, e.ServiceID, day, "has taken twice its share of that day's log (%d KiB): the rest of that day, nothing of it is written down", most>>10)
		}
	}
	write()
}

// shareOf is what a service's lines took of the day. Its caller holds
// l.files.
func (l *logger) shareOf(id string) *share {
	sh := l.shares[id]
	if sh == nil {
		sh = &share{}
		l.shares[id] = sh
	}
	return sh
}

// tell says once a day what became of a service's log.
func (l *logger) tell(sh *share, what int, id, day, format string, args ...any) {
	if sh.told >= what {
		return
	}
	sh.told = what
	if id == "" {
		id = "what came from addresses it was not told about"
	}
	l.logf("pogo-web-egress: on %s, %s "+format, append([]any{day, id}, args...)...)
}

// dayRoom is what a day's file may take.
func (l *logger) dayRoom() int64 {
	return l.maxBytes / int64(max(l.keepDays, 1))
}

// append adds to a day's file, as long as it has room. Its caller holds
// l.files.
func (l *logger) append(day string, data []byte) {
	if day == l.fullDay {
		return
	}
	if l.sizes[day]+int64(len(data)) > l.dayRoom() {
		l.fullDay = day
		l.logf("pogo-web-egress: the log of %s has taken all the room a day has (-log-mib over -log-days); the rest of that day is not written down", day)
		return
	}
	if l.file == nil || l.fileDay != day {
		if l.file != nil {
			_ = l.file.Close()
			l.file = nil
		}
		f, err := os.OpenFile(filepath.Join(l.dir, day+logSuffix), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			l.logf("pogo-web-egress: the log cannot be written: %v", err)
			return
		}
		l.file, l.fileDay = f, day
	}
	n, err := l.file.Write(data)
	l.sizes[day] += int64(n)
	if err != nil {
		l.logf("pogo-web-egress: the log cannot be written: %v", err)
	}
}

func (l *logger) total() int64 {
	var total int64
	for _, size := range l.sizes {
		total += size
	}
	return total
}

// makeRoom removes the oldest days' files, before a day, while the files
// take more than all the room: only at a start, with less room than they were
// written with. Writing never removes a day: each has its own room. Its caller
// holds l.files.
func (l *logger) makeRoom(day string) {
	for _, old := range slices.Sorted(maps.Keys(l.sizes)) {
		if l.total() <= l.maxBytes || old >= day {
			return
		}
		l.remove(old)
	}
}

// trim removes the files of days that are not kept. Its caller holds
// l.files.
func (l *logger) trim(now time.Time) {
	today := now.UTC()
	l.trimmed = today.Format(dayLayout)
	first := today.AddDate(0, 0, 1-l.keepDays).Format(dayLayout)
	for day := range l.sizes {
		if day < first {
			l.remove(day)
		}
	}
}

func (l *logger) remove(day string) {
	if l.fileDay == day && l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	if err := os.Remove(filepath.Join(l.dir, day+logSuffix)); err != nil && !os.IsNotExist(err) {
		l.logf("pogo-web-egress: an old log file cannot be removed: %v", err)
		return
	}
	delete(l.sizes, day)
}

// readBack takes yesterday's and today's entries back into memory, so that
// pages show the same after the gateway started again. It returns what each
// service's lines took of today's file.
func (l *logger) readBack(now time.Time) map[string]int64 {
	today := now.UTC()
	taken := map[string]int64{}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, day := range []time.Time{today.AddDate(0, 0, -1), today} {
		f, err := os.Open(filepath.Join(l.dir, day.Format(dayLayout)+logSuffix))
		if err != nil {
			continue
		}
		lines := bufio.NewScanner(f)
		lines.Buffer(make([]byte, 64<<10), maxLine)
		for lines.Scan() {
			var e api.LogEntry
			if json.Unmarshal(lines.Bytes(), &e) != nil {
				continue
			}
			if day.Equal(today) {
				taken[e.ServiceID] += int64(len(lines.Bytes())) + 1
			}
			if e.ServiceID == "" || e.At.IsZero() || e.At.After(now) {
				continue
			}
			e.At = e.At.UTC()
			l.keep(e)
		}
		if err := lines.Err(); err != nil {
			l.logf("pogo-web-egress: the log of %s was not read to its end: %v", day.Format(dayLayout), err)
		}
		_ = f.Close()
	}
	l.prune(now)
	return taken
}

// report writes a line for each minute with something in it, for whoever
// reads the container's output.
func (l *logger) report(done []api.LogEntry, unknown []string) {
	type sums struct{ allowed, denied int }
	per := map[int64]*sums{}
	for _, e := range done {
		if e.Count == 0 {
			continue
		}
		s := per[e.At.Unix()]
		if s == nil {
			s = &sums{}
			per[e.At.Unix()] = s
		}
		if e.Allowed {
			s.allowed += e.Count
		} else {
			s.denied += e.Count
		}
	}
	minutes := slices.Sorted(maps.Keys(per))
	for i, m := range minutes {
		line := fmt.Sprintf("pogo-web-egress: %s %d allowed, %d denied", time.Unix(m, 0).UTC().Format("2006-01-02 15:04Z"), per[m].allowed, per[m].denied)
		if i == len(minutes)-1 && len(unknown) > 0 {
			line += "; from addresses it was not told about: " + strings.Join(unknown, ", ")
		}
		_, _ = fmt.Fprintln(l.minutes, line)
	}
}
