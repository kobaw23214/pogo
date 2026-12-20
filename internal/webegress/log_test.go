package webegress

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

func newTestLogger(t *testing.T, dir string, c *clock, maxBytes int64) (*logger, *lines) {
	t.Helper()
	out := &lines{}
	l, err := newLogger(dir, 3, maxBytes, out, func(format string, args ...any) { t.Logf(format, args...) }, c.now())
	if err != nil {
		t.Fatal(err)
	}
	return l, out
}

func fileEntries(t *testing.T, path string) []api.LogEntry {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []api.LogEntry
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		var e api.LogEntry
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			t.Fatalf("%q: %v", lines.Text(), err)
		}
		out = append(out, e)
	}
	return out
}

// What happens to the same target in the same way within a minute is one
// entry; it is written once the minute is over, and shown at once.
func TestEntriesOfAMinute(t *testing.T) {
	dir := t.TempDir()
	c := newClock("2026-12-11T10:00:10Z")
	l, out := newTestLogger(t, dir, c, 1<<20)
	denied := entryKey{service: "svc_one", generation: 2, kind: api.KindTCP, name: "evil.example.net", address: "1.1.1.1", port: 443, reason: api.ReasonNotListed}
	l.add(denied, c.now())
	c.add(20 * time.Second)
	l.add(denied, c.now())
	other := denied
	other.port = 80
	l.add(other, c.now())
	l.add(entryKey{service: "svc_two", kind: api.KindDNS, name: "x.example", reason: api.ReasonName}, c.now())
	// A connection that goes on for minutes.
	f := &flow{}
	l.open(f, entryKey{service: "svc_one", generation: 2, kind: api.KindTCP, name: "api.example.com", address: "104.18.0.7", port: 443, allowed: true}, c.now())
	f.out.Add(100)
	f.in.Add(1000)
	page := l.page("svc_one", 10, c.now())
	if len(page.Entries) != 3 || page.Entries[0].BytesIn != 1000 || page.Summary.Allowed != 1 || page.Summary.Denied != 3 || page.Summary.BytesIn != 1000 {
		t.Fatalf("%+v", page)
	}
	if _, err := os.Stat(filepath.Join(dir, "2026-12-11.jsonl")); out.String() != "" || !os.IsNotExist(err) {
		t.Fatal("written before the minute is over")
	}
	c.add(time.Minute)
	l.flush(c.now(), false)
	f.out.Add(5)
	c.add(time.Minute)
	l.close(f, c.now())
	l.flush(c.now().Add(time.Minute), false)
	written := fileEntries(t, filepath.Join(dir, "2026-12-11.jsonl"))
	at := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	want := []api.LogEntry{
		{At: at, ServiceID: "svc_one", Generation: 2, Kind: api.KindTCP, Name: "evil.example.net", Address: "1.1.1.1", Port: 80, Reason: api.ReasonNotListed, Count: 1},
		{At: at, ServiceID: "svc_one", Generation: 2, Kind: api.KindTCP, Name: "evil.example.net", Address: "1.1.1.1", Port: 443, Reason: api.ReasonNotListed, Count: 2},
		{At: at, ServiceID: "svc_one", Generation: 2, Kind: api.KindTCP, Name: "api.example.com", Address: "104.18.0.7", Port: 443, Allowed: true, Count: 1, BytesOut: 100, BytesIn: 1000},
		{At: at, ServiceID: "svc_two", Kind: api.KindDNS, Name: "x.example", Reason: api.ReasonName, Count: 1},
		// What it moved later is in the minute it was moved in.
		{At: at.Add(2 * time.Minute), ServiceID: "svc_one", Generation: 2, Kind: api.KindTCP, Name: "api.example.com", Address: "104.18.0.7", Port: 443, Allowed: true, BytesOut: 5},
	}
	if !slices.Equal(written, want) {
		t.Fatalf("%+v", written)
	}
	if text := out.String(); text != "pogo-web-egress: 2026-12-11 10:00Z 1 allowed, 4 denied\n" {
		t.Errorf("%q", text)
	}
	page = l.page("svc_one", 10, c.now())
	if len(page.Entries) != 4 || page.Entries[0].BytesOut != 5 || page.Entries[3].Port != 80 {
		t.Errorf("not newest first: %+v", page.Entries)
	}
	if s := page.Summary; s.Allowed != 1 || s.Denied != 3 || s.BytesOut != 105 || s.BytesIn != 1000 || !s.Since.Equal(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("%+v", s)
	}
	if info, err := os.Stat(filepath.Join(dir, "2026-12-11.jsonl")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info, err)
	}
}

// A service that asks for a new name every time does not make the log as
// large as it likes.
func TestEntriesOfAMinuteAreBounded(t *testing.T) {
	c := newClock("2026-12-11T10:00:10Z")
	l, _ := newTestLogger(t, t.TempDir(), c, 1<<20)
	for i := range keysPerService + 500 {
		l.add(entryKey{service: "svc_one", kind: api.KindDNS, name: "n" + strconv.Itoa(i) + ".example", reason: api.ReasonName}, c.now())
	}
	l.mu.Lock()
	n := len(l.current)
	rest := l.current[entryKey{minute: minuteOf(c.now()), service: "svc_one", kind: api.KindDNS, reason: api.ReasonName}]
	l.mu.Unlock()
	page := l.page("svc_one", maxLogLimit, c.now())
	if n != keysPerService+1 || page.Summary.Denied != keysPerService+500 || rest == nil || rest.Count != 500 {
		t.Errorf("%d entries, %d denied, the rest %+v", n, page.Summary.Denied, rest)
	}
}

// The day files are kept for their days, each within its part of the room;
// and what a page shows comes back after a start.
func TestDayFiles(t *testing.T) {
	dir := t.TempDir()
	for day, size := range map[string]int{"2026-12-07": 10, "2026-12-08": 10, "2026-12-09": 300, "2026-12-10": 10} {
		os.WriteFile(filepath.Join(dir, day+".jsonl"), []byte(strings.Repeat("x", size)), 0o600)
	}
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("kept"), 0o600)
	yesterday, _ := json.Marshal(api.LogEntry{At: time.Date(2026, 12, 10, 23, 59, 0, 0, time.UTC), ServiceID: "svc_one", Kind: api.KindTCP, Address: "1.1.1.1", Port: 443, Allowed: true, Count: 3, BytesOut: 7})
	os.WriteFile(filepath.Join(dir, "2026-12-10.jsonl"), append(append(yesterday, '\n'), "nonsense\n"...), 0o600)
	c := newClock("2026-12-11T00:30:00Z")
	// Three days are kept: the 7th and the 8th go.
	l, _ := newTestLogger(t, dir, c, 1<<20)
	names := func() []string {
		entries, _ := os.ReadDir(dir)
		var out []string
		for _, e := range entries {
			out = append(out, e.Name())
		}
		return out
	}
	if got := names(); !slices.Equal(got, []string{"2026-12-09.jsonl", "2026-12-10.jsonl", "notes.txt"}) {
		t.Fatal(got)
	}
	page := l.page("svc_one", 10, c.now())
	if len(page.Entries) != 1 || page.Entries[0].Count != 3 || page.Summary.Allowed != 3 || page.Summary.BytesOut != 7 {
		t.Fatalf("%+v", page)
	}
	// Writing never has a day before go: a day has its own part of the room
	// (a third here, as three days are kept), and once that is taken, the
	// rest of the day is not written.
	var adding int64
	for i := range 4 {
		k := entryKey{service: "svc_one", kind: api.KindTCP, address: "1.1.1.1", port: 1 + i, reason: api.ReasonNotListed}
		l.add(k, c.now())
		k.minute = minuteOf(c.now())
		e := k.entry()
		e.Count = 1
		line, _ := json.Marshal(e)
		adding += int64(len(line)) + 1
	}
	l.maxBytes = 3 * sharesOfADay * adding
	l.flush(c.now().Add(time.Minute), false)
	if got := names(); !slices.Equal(got, []string{"2026-12-09.jsonl", "2026-12-10.jsonl", "2026-12-11.jsonl", "notes.txt"}) || len(fileEntries(t, filepath.Join(dir, "2026-12-11.jsonl"))) != 4 {
		t.Fatal(got)
	}
	l.maxBytes = 3 * (adding + 10)
	l.add(entryKey{service: "svc_two", kind: api.KindTCP, address: "1.1.1.1", port: 9, reason: api.ReasonNotListed}, c.now().Add(time.Minute))
	l.flush(c.now().Add(2*time.Minute), false)
	if got := names(); !slices.Equal(got, []string{"2026-12-09.jsonl", "2026-12-10.jsonl", "2026-12-11.jsonl", "notes.txt"}) || len(fileEntries(t, filepath.Join(dir, "2026-12-11.jsonl"))) != 4 || l.fullDay != "2026-12-11" {
		t.Fatal(got, l.fullDay)
	}
	// A start with less room than the files take has the oldest go.
	l.shut(c.now().Add(2 * time.Minute))
	info9, _ := os.Stat(filepath.Join(dir, "2026-12-09.jsonl"))
	var all int64
	for _, day := range []string{"2026-12-09", "2026-12-10", "2026-12-11"} {
		info, _ := os.Stat(filepath.Join(dir, day+".jsonl"))
		all += info.Size()
	}
	if smaller, _ := newTestLogger(t, dir, c, all-info9.Size()); smaller == nil {
		t.Fatal("no logger")
	}
	if got := names(); !slices.Equal(got, []string{"2026-12-10.jsonl", "2026-12-11.jsonl", "notes.txt"}) {
		t.Fatal(got)
	}
	// Another start reads today and yesterday back.
	c.add(24 * time.Hour)
	again, _ := newTestLogger(t, dir, c, 1<<20)
	page = again.page("svc_one", 10, c.now())
	if len(page.Entries) != 4 || page.Entries[0].Port != 4 || page.Summary.Denied != 4 || !page.Summary.Since.Equal(time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("%+v", page)
	}
	// The sums are of the hours of the last day only.
	c.add(time.Hour)
	if page := again.page("svc_one", 10, c.now()); page.Summary.Denied != 0 || len(page.Entries) != 4 || !page.Summary.Since.Equal(time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC)) {
		t.Errorf("%+v", page.Summary)
	}
}

func TestRingKeepsTheNewest(t *testing.T) {
	var r ring
	for i := range ringSize + 7 {
		r.push(api.LogEntry{Port: i})
	}
	got := r.newest(3)
	if len(r.entries) != ringSize || got[0].Port != ringSize+6 || got[2].Port != ringSize+4 || len(r.newest(10000)) != ringSize || r.newest(ringSize)[ringSize-1].Port != 7 {
		t.Errorf("%+v", got)
	}
}

func TestShutWritesAll(t *testing.T) {
	dir := t.TempDir()
	c := newClock("2026-12-11T10:00:10Z")
	l, out := newTestLogger(t, dir, c, 1<<20)
	f := &flow{}
	l.open(f, entryKey{service: "svc_one", kind: api.KindTCP, address: "1.1.1.1", port: 443, allowed: true}, c.now())
	f.in.Add(10)
	l.shut(c.now())
	if got := fileEntries(t, filepath.Join(dir, "2026-12-11.jsonl")); len(got) != 1 || got[0].BytesIn != 10 || got[0].Count != 1 {
		t.Errorf("%+v", got)
	}
	if !strings.Contains(out.String(), "1 allowed, 0 denied") {
		t.Errorf("%q", out.String())
	}
}

// A service's lines take a share of a day's file at most: past it, its
// minutes are written as their sums, without targets, and past twice it not
// at all. Another service's lines are written as ever, the days before are
// not touched, the container's output is told once of each, and pages still
// show it all. A start counts what today's file has (a review found one
// service could have all days go, and the rest of the day go unwritten for
// all, 2026-12-11).
func TestServiceShares(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "2026-12-10.jsonl"), []byte("{}\n"), 0o600)
	c := newClock("2026-12-11T10:00:10Z")
	told := &lines{}
	start := func() *logger {
		l, err := newLogger(dir, 3, 3*sharesOfADay*2000, &lines{}, func(format string, args ...any) { told.Write([]byte(fmt.Sprintf(format, args...) + "\n")) }, c.now())
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	l := start()
	most := l.dayRoom() / sharesOfADay
	if most != 2000 {
		t.Fatalf("a share of %d", most)
	}
	// The quiet service has a line every fourth minute: ten of 150 bytes or so.
	minute := func(l *logger, quiet bool) {
		for i := range 20 {
			l.add(entryKey{service: "svc_loud", kind: api.KindTCP, address: "1.1.1." + strconv.Itoa(i), port: 443, reason: api.ReasonNotListed}, c.now())
		}
		l.add(entryKey{service: "svc_loud", kind: api.KindDNS, name: "x.example", reason: api.ReasonName}, c.now())
		if quiet {
			l.add(entryKey{service: "svc_quiet", kind: api.KindTCP, address: "1.0.0.1", port: 443, allowed: true}, c.now())
		}
		c.add(time.Minute)
		l.flush(c.now(), false)
	}
	for i := range 40 {
		minute(l, i%4 == 0)
	}
	file := filepath.Join(dir, "2026-12-11.jsonl")
	entries := fileEntries(t, file)
	var loud, quiet int64
	var summed, targets, last int
	// A minute of the loud service that is written at all is written whole:
	// its targets, then the sums of the rest.
	counts := map[int64]map[string]int{}
	for _, e := range entries {
		line, _ := json.Marshal(e)
		switch e.ServiceID {
		case "svc_quiet":
			quiet++
			if e.Address != "1.0.0.1" {
				t.Errorf("%+v", e)
			}
		case "svc_loud":
			loud += int64(len(line)) + 1
			if e.Address == "" && e.Name == "" {
				summed++
				if e.Allowed || e.Reason != "" {
					t.Errorf("sums %+v", e)
				}
			} else {
				targets++
				if summed > 0 {
					t.Errorf("a target after sums: %+v", e)
				}
			}
			if counts[e.At.Unix()] == nil {
				counts[e.At.Unix()] = map[string]int{}
			}
			counts[e.At.Unix()][e.Kind] += e.Count
			last = max(last, e.At.Minute())
		}
	}
	for at, count := range counts {
		if count[api.KindTCP] != 20 || count[api.KindDNS] != 1 {
			t.Errorf("%v: %v", time.Unix(at, 0).UTC(), count)
		}
	}
	if quiet != 10 {
		t.Errorf("%d of the quiet service's minutes", quiet)
	}
	if loud < 2*most || loud > 2*most+200 || targets > int(most)/100 || summed < 10 || last > 30 {
		t.Errorf("the loud service took %d bytes, %d with targets, %d sums, until minute %d", loud, targets, summed, last)
	}
	if text := told.String(); strings.Count(text, "svc_loud has taken its share") != 1 || strings.Count(text, "svc_loud has taken twice its share") != 1 || strings.Contains(text, "svc_quiet") {
		t.Errorf("%q", text)
	}
	if page := l.page("svc_loud", 5, c.now()); page.Summary.Denied != 40*21 || page.Entries[0].Address == "" && page.Entries[0].Name == "" {
		t.Errorf("%+v", page)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "2026-12-10.jsonl")); string(data) != "{}\n" {
		t.Errorf("the day before: %q", data)
	}
	// After a start, what today's file has is counted.
	l.shut(c.now())
	l = start()
	minute(l, true)
	l.shut(c.now())
	again := fileEntries(t, file)
	if added := again[len(entries):]; len(added) != 1 || added[0].ServiceID != "svc_quiet" {
		t.Errorf("%+v", added)
	}
	// And the next day, a service has its share again.
	c.add(24 * time.Hour)
	l = start()
	minute(l, false)
	l.shut(c.now())
	targets = 0
	for _, e := range fileEntries(t, filepath.Join(dir, "2026-12-12.jsonl")) {
		if e.Address != "" {
			targets++
		}
	}
	if targets < 10 {
		t.Errorf("%d lines with targets", targets)
	}
}
