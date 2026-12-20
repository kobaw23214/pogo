package webservice

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// numberedLines are a run's messages "line 1" to "line n", a millisecond apart
// from when it began.
func numberedLines(began time.Time, from, n int) []fakeLogLine {
	lines := make([]fakeLogLine, 0, n)
	for i := from; i < from+n; i++ {
		lines = append(lines, fakeLogLine{began.Add(time.Duration(i) * time.Millisecond), fmt.Sprintf("line %d\n", i)})
	}
	return lines
}

// readBack reads a run from first back to its beginning, read.Lines at a time,
// and says what it read, oldest first, and how many pages that took.
func readBack(t *testing.T, r *DockerRunner, rec Record, first LogPage, read LogRead) (string, int) {
	t.Helper()
	text, pages := first.Text, 1
	for before := first.BeforeCursor; before != ""; pages++ {
		read.Before = before
		page, err := r.ReadLogs(context.Background(), rec, read)
		if err != nil || !page.Tail || page.FromCursor == "" || len(page.Text) > read.Limit || !utf8.ValidString(page.Text) {
			t.Fatalf("page %d: %+v %v", pages+1, page, err)
		}
		if page.BeforeCursor != "" && page.BeforeCursor != page.FromCursor {
			t.Fatalf("before %q from %q", page.BeforeCursor, page.FromCursor)
		}
		text, before = page.Text+text, page.BeforeCursor
		if pages > 100 {
			t.Fatal("it never reaches the beginning")
		}
	}
	return text, pages
}

// A run is read from its end, some lines at a time and back from there to its
// beginning; what it prints next follows the end.
func TestARunIsReadFromItsEnd(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	began := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	f.setStatus(name, runsStatus("running", began))
	lines := numberedLines(began, 1, 10)
	f.setLog(lines...)
	ctx := context.Background()
	last, err := r.ReadLogs(ctx, rec, LogRead{Run: LogRunCurrent, Lines: 3, Limit: 64 << 10})
	if err != nil || last.Text != "line 8\nline 9\nline 10\n" || !last.Tail || last.EOF || last.Run != LogRunCurrent || !startedNear(last, began) || last.Truncated {
		t.Fatalf("%+v %v", last, err)
	}
	if last.BeforeCursor == "" || last.FromCursor != last.BeforeCursor || last.NextCursor == "" {
		t.Fatalf("cursors %+v", last)
	}
	whole, pages := readBack(t, r, rec, last, LogRead{Run: LogRunCurrent, Lines: 3, Limit: 64 << 10})
	if want := "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\nline 9\nline 10\n"; whole != want || pages != 4 {
		t.Fatalf("%d pages: %q", pages, whole)
	}
	// What follows the end: nothing yet, then what was printed, from where it was.
	next, err := r.ReadLogs(ctx, rec, LogRead{Run: LogRunCurrent, Lines: 3, Cursor: last.NextCursor, Limit: 64 << 10})
	if err != nil || next.Text != "" || next.FromCursor != last.NextCursor || !next.Tail || next.EOF {
		t.Fatalf("%+v %v", next, err)
	}
	f.setLog(append(slices.Clone(lines), numberedLines(began, 11, 1)...)...)
	more, err := r.ReadLogs(ctx, rec, LogRead{Run: LogRunCurrent, Lines: 3, Cursor: last.NextCursor, Limit: 64 << 10})
	if err != nil || more.Text != "line 11\n" || more.FromCursor != last.NextCursor || more.BeforeCursor != last.NextCursor {
		t.Fatalf("%+v %v", more, err)
	}
	// More than a page followed: the end instead, which does not begin where
	// the reader was.
	start, err := r.ReadLogs(ctx, rec, LogRead{Run: LogRunCurrent, Lines: 100, Limit: 64 << 10})
	if err != nil || start.BeforeCursor != "" || !strings.HasPrefix(start.Text, "line 1\n") {
		t.Fatalf("%+v %v", start, err)
	}
	jump, err := r.ReadLogs(ctx, rec, LogRead{Run: LogRunCurrent, Lines: 2, Cursor: start.FromCursor, Limit: 16})
	if err != nil || jump.Text != "line 10\nline 11\n" || jump.FromCursor == start.FromCursor || jump.BeforeCursor != jump.FromCursor {
		t.Fatalf("%+v %v", jump, err)
	}
	// Without lines it is read from the beginning as it always was, and the
	// page says nothing of the end.
	page, err := r.Logs(ctx, rec, "", 64<<10)
	if err != nil || !strings.HasPrefix(page.Text, "line 1\n") || page.Tail || page.BeforeCursor != "" {
		t.Fatalf("%+v %v", page, err)
	}
	if b, _ := json.Marshal(page); strings.Contains(string(b), `"tail"`) || strings.Contains(string(b), `"before_cursor"`) {
		t.Fatalf("a page read as before says more: %s", b)
	}
}

// A page read from the end is at most as long as asked: a line longer than
// that is shown from where what fits begins, never inside a character, and
// read back it is whole again.
func TestTheEndOfARunFitsItsPage(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	began := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	f.setStatus(name, runsStatus("running", began))
	long := "first\n" + strings.Repeat("长", 30) + "\nlast without its end"
	f.setLog(fakeLogLine{began.Add(time.Millisecond), long})
	read := LogRead{Run: LogRunCurrent, Lines: 5, Limit: 20}
	last, err := r.ReadLogs(context.Background(), rec, read)
	if err != nil || last.Text != "last without its end" || last.BeforeCursor == "" {
		t.Fatalf("%+v %v", last, err)
	}
	whole, pages := readBack(t, r, rec, last, read)
	if whole != long || pages < 5 {
		t.Fatalf("%d pages: %q", pages, whole)
	}
}

// From the end a cursor of a run that is no longer as it was is refused, and
// the reader reads the end again; read from the beginning it starts there
// again, as it always did. Of another run it is refused either way.
func TestFromTheEndACursorOfWhatIsGoneIsRefused(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	began := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	f.setStatus(name, runsStatus("running", began))
	f.setLog(numberedLines(began, 1, 20)...)
	ctx := context.Background()
	last, err := r.ReadLogs(ctx, rec, LogRead{Run: LogRunCurrent, Lines: 5, Limit: 64 << 10})
	if err != nil || last.BeforeCursor == "" {
		t.Fatalf("%+v %v", last, err)
	}
	// Docker let the beginning go (a log file that grew too large starts anew).
	f.setLog(numberedLines(began, 15, 10)...)
	for _, read := range []LogRead{{Before: last.BeforeCursor}, {Cursor: last.NextCursor}} {
		read.Run, read.Lines, read.Limit = LogRunCurrent, 5, 64<<10
		_, err := r.ReadLogs(ctx, rec, read)
		requireCode(t, err, "INVALID_LOG_CURSOR")
	}
	if page, err := r.Logs(ctx, rec, last.NextCursor, 64<<10); err != nil || !page.Truncated || !strings.HasPrefix(page.Text, "line 15\n") {
		t.Fatalf("read from the beginning: %+v %v", page, err)
	}
	// Another run began.
	second := began.Add(time.Minute)
	f.setStatus(name, runsStatus("running", began, second))
	f.setLog(append(numberedLines(began, 15, 10), numberedLines(second, 1, 2)...)...)
	fresh, err := r.ReadLogs(ctx, rec, LogRead{Run: LogRunCurrent, Lines: 5, Limit: 64 << 10})
	if err != nil || fresh.Text != "line 1\nline 2\n" || fresh.BeforeCursor != "" || !fresh.HasPrevious {
		t.Fatalf("%+v %v", fresh, err)
	}
	f.setStatus(name, runsStatus("running", second, second.Add(time.Minute)))
	f.setLog(append(numberedLines(second, 1, 2), numberedLines(second.Add(time.Minute), 1, 1)...)...)
	for _, read := range []LogRead{{Before: fresh.NextCursor, Lines: 5}, {Cursor: fresh.NextCursor, Lines: 5}, {Cursor: fresh.NextCursor}} {
		read.Run, read.Limit = LogRunCurrent, 64<<10
		_, err := r.ReadLogs(ctx, rec, read)
		requireCode(t, err, "INVALID_LOG_CURSOR")
	}
}

// The run before is read from its end too; it is over, so its end is the end.
func TestTheRunBeforeIsReadFromItsEnd(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	first := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	second := first.Add(10 * time.Second)
	f.setStatus(name, runsStatus("running", first, second))
	f.setLog(append(numberedLines(first, 1, 6), numberedLines(second, 1, 2)...)...)
	read := LogRead{Run: LogRunPrevious, Lines: 4, Limit: 64 << 10}
	last, err := r.ReadLogs(context.Background(), rec, read)
	if err != nil || last.Text != "line 3\nline 4\nline 5\nline 6\n" || !last.EOF || last.Run != LogRunPrevious || !startedNear(last, first) {
		t.Fatalf("%+v %v", last, err)
	}
	if whole, pages := readBack(t, r, rec, last, read); whole != "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\n" || pages != 2 {
		t.Fatalf("%d pages: %q", pages, whole)
	}
}

// A run that has printed less than its cursors' stamp covers keeps them as it
// grows: read from the beginning, it goes on where it was, and does not start
// over as if its beginning had been let go (it did until 2026-12-05).
func TestAShortLogGoesOnWhereItWas(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	f.setStatus(name, "")
	ctx := context.Background()
	cursor := ""
	for _, printed := range []string{"", "hi\n", "hi\nthere\n", "hi\nthere\n" + strings.Repeat("x", 100) + "\n"} {
		f.mu.Lock()
		f.log, f.logLines = printed, nil
		f.mu.Unlock()
		page, err := r.Logs(ctx, rec, cursor, 64<<10)
		if err != nil || page.Truncated || cursor != "" && !strings.HasSuffix(printed, page.Text) {
			t.Fatalf("after %q: %+v %v", printed, page, err)
		}
		tail, err := r.ReadLogs(ctx, rec, LogRead{Run: LogRunCurrent, Lines: 10, Cursor: cursor, Limit: 64 << 10})
		if err != nil || tail.Truncated || tail.Text != page.Text || tail.FromCursor != cursor && cursor != "" {
			t.Fatalf("from the end after %q: %+v %v", printed, tail, err)
		}
		cursor = page.NextCursor
	}
}

// What no runner reads is refused before anything is read.
func TestALogReadThatMakesNoSenseIsRefused(t *testing.T) {
	r, _ := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	for _, read := range []LogRead{{Lines: -1}, {Lines: MaxLogTailLines + 1}, {Before: "x"}, {Lines: 5, Before: "x", Cursor: "y"}} {
		read.Run = LogRunCurrent
		_, err := r.ReadLogs(context.Background(), rec, read)
		requireCode(t, err, "INVALID_ARGUMENT")
	}
}

// Over the runner's control API, as the host reaches it: the runner says it
// reads a log from its end, and does, back to the run's beginning; what was
// asked before is answered as it was.
func TestTheRunnersControlAPIReadsALogFromItsEnd(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	began := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	f.setStatus(name, runsStatus("running", began))
	f.setLog(numberedLines(began, 1, 7)...)
	client, _, _ := buildRPC(t, r)
	ctx := context.Background()
	caps, err := client.Capabilities(ctx)
	if err != nil || !slices.Contains(caps.Features, FeatureLogTail) || !slices.Contains(caps.Features, FeatureLogRuns) {
		t.Fatalf("%v %v", caps.Features, err)
	}
	read := LogRead{Run: LogRunCurrent, Lines: 3, Limit: 64 << 10}
	last, err := client.ReadLogs(ctx, rec, read)
	if err != nil || last.Text != "line 5\nline 6\nline 7\n" || !last.Tail || last.BeforeCursor == "" {
		t.Fatalf("%+v %v", last, err)
	}
	text := last.Text
	for before := last.BeforeCursor; before != ""; {
		read.Before = before
		page, err := client.ReadLogs(ctx, rec, read)
		if err != nil {
			t.Fatal(err)
		}
		text, before = page.Text+text, page.BeforeCursor
	}
	if text != "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\n" {
		t.Fatalf("%q", text)
	}
	if page, err := client.Logs(ctx, rec, "", 64<<10); err != nil || page.Text != text || page.Tail {
		t.Fatalf("read from the beginning: %+v %v", page, err)
	}
}

// tailRunner is a runner that reads a log from its end, and says what it was
// asked.
type tailRunner struct {
	*memoryRunner
	asked LogRead
}

func (r *tailRunner) ReadLogs(_ context.Context, rec Record, read LogRead) (LogPage, error) {
	r.asked = read
	return LogPage{Generation: rec.Generation, Text: "the end", Run: read.Run, Tail: true, FromCursor: "f", BeforeCursor: "f"}, nil
}

// Lines and before go only to a runner that reads a log from its end; what was
// sent before is sent as it was.
func TestRunnerRPCReadsFromTheEndOnlyOfARunnerThatCan(t *testing.T) {
	tail := &tailRunner{memoryRunner: newMemoryRunner()}
	client, _, _ := buildRPC(t, tail)
	page, err := client.ReadLogs(context.Background(), runnerRecord(), LogRead{Run: LogRunCurrent, Lines: 200, Before: "b", Limit: 64})
	if err != nil || !page.Tail || page.Text != "the end" || tail.asked != (LogRead{Run: LogRunCurrent, Lines: 200, Before: "b", Limit: 64}) {
		t.Fatalf("%+v %v asked %+v", page, err, tail.asked)
	}
	if _, err := client.ReadLogs(context.Background(), runnerRecord(), LogRead{Run: LogRunPrevious, Lines: 3, Cursor: "c", Limit: 64}); err != nil || tail.asked != (LogRead{Run: LogRunPrevious, Lines: 3, Cursor: "c", Limit: 64}) {
		t.Fatalf("%v asked %+v", err, tail.asked)
	}
	plain, _, _ := buildRPC(t, newMemoryRunner())
	_, err = plain.ReadLogs(context.Background(), runnerRecord(), LogRead{Run: LogRunCurrent, Lines: 200, Limit: 64})
	requireCode(t, err, "INVALID_REQUEST")
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		_, _ = io.WriteString(w, `{"result":{"generation":1,"text":"x"}}`)
	}))
	defer server.Close()
	sender, _ := NewRunnerRPCClient(server.URL, strings.Repeat("g", 32))
	rec := runnerRecord()
	if _, err := sender.ReadLogs(context.Background(), rec, LogRead{Run: LogRunCurrent, Cursor: "c", Limit: 5}); err != nil || body != `{"record":`+mustJSON(t, rec)+`,"cursor":"c","limit":5}` {
		t.Errorf("%s %v", body, err)
	}
	if _, err := sender.ReadLogs(context.Background(), rec, LogRead{Run: LogRunPrevious, Before: "b", Lines: 200, Limit: 5}); err != nil || body != `{"record":`+mustJSON(t, rec)+`,"limit":5,"run":"previous","lines":200,"before":"b"}` {
		t.Errorf("%s %v", body, err)
	}
}

// tailCapabilityRunner is a runner of the contract that reads a log from its
// end, and says what it was asked.
type tailCapabilityRunner struct {
	*runCapabilityRunner
	read  LogRead
	reads int
}

func (r *tailCapabilityRunner) ReadLogs(_ context.Context, rec Record, read LogRead) (LogPage, error) {
	r.cmu.Lock()
	r.read, r.reads = read, r.reads+1
	r.cmu.Unlock()
	return LogPage{Generation: rec.Generation, Text: read.Run + " end", Run: read.Run, Tail: true}, nil
}

// The owner's pages read a log from its end where the runner says it can, and
// from its beginning where it does not; no lines before a cursor are made up.
func TestALogIsReadFromItsEndWhereTheRunnerCan(t *testing.T) {
	for _, offered := range []bool{true, false} {
		t.Run(fmt.Sprint(offered), func(t *testing.T) {
			var tail *tailCapabilityRunner
			m, s, _, _ := contractFixture(t, func(o *Options) {
				inner := o.Runner.(*capabilityRunner)
				inner.caps.Features = append(slices.Clone(inner.caps.Features), FeatureLogRuns)
				if offered {
					inner.caps.Features = append(inner.caps.Features, FeatureLogTail)
				}
				tail = &tailCapabilityRunner{runCapabilityRunner: &runCapabilityRunner{capabilityRunner: inner}}
				o.Runner = tail
			})
			r := startReady(t, m, s, startRequest("op-tail", "tail"))
			ctx := context.Background()
			raw, err := m.Execute(ctx, s, Request{Action: "logs", ServiceID: r.ServiceID, TailLines: 200})
			page := logPageOf(t, raw)
			if offered && (err != nil || page.Text != "current end" || !page.Tail || tail.read != (LogRead{Run: LogRunCurrent, Lines: 200, Limit: 16384})) {
				t.Fatalf("%s %v read %+v", raw, err, tail.read)
			}
			if !offered && (err != nil || page.Text != "fixture output" || page.Tail || tail.reads != 0) {
				t.Fatalf("read from the beginning: %s %v", raw, err)
			}
			raw, err = m.Execute(ctx, s, Request{Action: "logs", ServiceID: r.ServiceID, TailLines: 50, Before: "b", Previous: true, LimitBytes: 4096})
			if offered && (err != nil || logPageOf(t, raw).Text != "previous end" || tail.read != (LogRead{Run: LogRunPrevious, Lines: 50, Before: "b", Limit: 4096})) {
				t.Fatalf("%s %v read %+v", raw, err, tail.read)
			}
			if !offered {
				requireCode(t, err, "INVALID_LOG_CURSOR")
			}
			// Read as the tool reads it, it is what it always was.
			raw, err = m.Execute(ctx, s, Request{Action: "logs", ServiceID: r.ServiceID, Cursor: "c"})
			if page := logPageOf(t, raw); err != nil || page.Text != "fixture output" || page.Tail {
				t.Fatalf("%s %v", raw, err)
			}
			for _, q := range []Request{{TailLines: -1}, {TailLines: MaxLogTailLines + 1}, {Before: "b"}, {TailLines: 5, Before: "b", Cursor: "c"}} {
				q.Action, q.ServiceID = "logs", r.ServiceID
				_, err := m.Execute(ctx, s, q)
				requireCode(t, err, "INVALID_ARGUMENT")
			}
		})
	}
}
