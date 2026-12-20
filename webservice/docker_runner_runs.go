package webservice

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// A service's output is read a run at a time (FeatureLogRuns). A run is what
// the application printed from one start until it stopped or was started
// again: every generation begins one, and so does every start its service
// supervisor makes after the application ended, after Docker started the
// container again, or once an expired lease was renewed. Of a service the
// runner keeps the current run and the one before it, nothing older; a log
// that a generation left when it stopped is kept for seven days at most, as it
// always was.

// Which run of a service a log page is of.
const (
	LogRunCurrent  = "current"
	LogRunPrevious = "previous"
)

// stoppedLogKept is how long the log of a generation that stopped is kept.
const stoppedLogKept = 7 * 24 * time.Hour

// runStartSlack: a message stamped less than this before a run began is the
// run's. When it began is known to a microsecond or so, through a number of
// seconds; the run before it ended a second or more earlier, as the supervisor
// waits at least that long before it starts the application again.
const runStartSlack = time.Millisecond

// logRun is the output of one run as it may leave the runner.
type logRun struct {
	Text      []byte
	StartedAt time.Time // zero where it is not known
	Cut       bool      // its beginning was left out beyond what its length says
}

// stoppedLog is what a generation printed, kept when it stopped: the last two
// of its runs at most.
type stoppedLog struct {
	Labels  map[string]string `json:"labels"`
	SavedAt time.Time         `json:"saved_at"`
	Text    []byte            `json:"text"`
	// Runs divide Text into the runs it holds, oldest first. A log kept before
	// runs were told apart has none, and is one run; a runner from before them
	// shows all of Text, as it did.
	Runs []stoppedRun `json:"runs,omitempty"`
}

type stoppedRun struct {
	Offset    int       `json:"offset"`
	StartedAt time.Time `json:"started_at,omitzero"`
	Cut       bool      `json:"cut,omitempty"`
}

func (l stoppedLog) validRuns() bool {
	if len(l.Runs) > 2 || len(l.Runs) > 0 && l.Runs[0].Offset != 0 {
		return false
	}
	for i, run := range l.Runs {
		if run.Offset > len(l.Text) || i > 0 && run.Offset < l.Runs[i-1].Offset {
			return false
		}
	}
	return true
}

func (l stoppedLog) runs() []logRun {
	if len(l.Runs) == 0 {
		return []logRun{{Text: l.Text}}
	}
	out := make([]logRun, len(l.Runs))
	for i, run := range l.Runs {
		end := len(l.Text)
		if i+1 < len(l.Runs) {
			end = l.Runs[i+1].Offset
		}
		out[i] = logRun{Text: l.Text[run.Offset:end], StartedAt: run.StartedAt, Cut: run.Cut}
	}
	return out
}

// Logs is a page of the current run of rec's generation.
func (r *DockerRunner) Logs(ctx context.Context, rec Record, cursor string, limit int) (LogPage, error) {
	return r.RunLogs(ctx, rec, LogRunCurrent, cursor, limit)
}

// RunLogs is a page of one run of rec's service: the current run of rec's
// generation, which is its latest, or the run before that, in the same
// generation or the last of the newest generation before it that left a log.
func (r *DockerRunner) RunLogs(ctx context.Context, rec Record, which, cursor string, limit int) (LogPage, error) {
	return r.ReadLogs(ctx, rec, LogRead{Run: which, Cursor: cursor, Limit: limit})
}

// ReadLogs is a page of one run of rec's service, as RunLogs names it, from a
// cursor on or from the run's end (LogRead).
func (r *DockerRunner) ReadLogs(ctx context.Context, rec Record, read LogRead) (LogPage, error) {
	which, limit := read.Run, read.Limit
	if limit == 0 {
		limit = 16 << 10
	}
	if limit < 1 || limit > 64<<10 {
		return LogPage{}, Fail("INVALID_LOG_CURSOR", "invalid log page limit")
	}
	if which != LogRunCurrent && which != LogRunPrevious {
		return LogPage{}, Fail("INVALID_ARGUMENT", "a run is current or previous")
	}
	if err := read.check(); err != nil {
		return LogPage{}, err
	}
	if err := r.validate(rec); err != nil {
		return LogPage{}, err
	}
	var runs []logRun
	running := false
	c, inspectErr := r.inspect(ctx, rec)
	switch {
	case statusIs(inspectErr, 404):
		var err error
		// Of a generation that left none, the run before is still an earlier one's.
		if runs, err = r.loadStoppedRuns(rec); err != nil && which == LogRunCurrent {
			return LogPage{}, err
		}
	case inspectErr != nil:
		return LogPage{}, inspectErr
	default:
		var err error
		if runs, err = r.containerRuns(ctx, rec, c); err != nil {
			return LogPage{}, err
		}
		running = c.State.Running
		if len(runs) > 1 {
			// Nothing of an earlier generation can be the run before any more.
			if err := r.pruneRunLogs(rec, true); err != nil {
				r.logOnce("prune runs "+rec.ServiceID, "web runner: earlier logs of %s were not removed: %v", rec.ServiceID, err)
			}
		}
	}
	page := LogPage{Generation: rec.Generation, Run: which}
	var run logRun
	switch {
	case which == LogRunCurrent:
		run = runs[len(runs)-1]
		page.HasPrevious = len(runs) > 1 || r.hasEarlierRun(rec)
	case len(runs) > 1:
		run, running = runs[len(runs)-2], false
	default:
		earlier, generation, ok := r.earlierRun(rec)
		if !ok {
			return LogPage{}, Fail("LOG_UNAVAILABLE", "no run before the current one is kept")
		}
		run, running, page.Generation = earlier, false, generation
	}
	if !run.StartedAt.IsZero() {
		started := run.StartedAt
		page.StartedAt = &started
	}
	// A cursor reads on in its own run only: once another has begun, the
	// reader starts again from its first line.
	began := int64(0)
	if !run.StartedAt.IsZero() {
		began = run.StartedAt.UnixNano()
	}
	scope := digestID(rec.ServiceID + ":" + strconv.Itoa(page.Generation) + ":" + which + ":" + strconv.FormatInt(began, 10))[:16]
	return logPage(page, run, running, scope, read, limit)
}

// check refuses what no runner reads: lines out of bounds, before without
// lines, before and cursor together.
func (read LogRead) check() error {
	switch {
	case read.Lines < 0 || read.Lines > MaxLogTailLines:
		return Fail("INVALID_ARGUMENT", "lines must be 1 to "+strconv.Itoa(MaxLogTailLines))
	case read.Before != "" && read.Lines == 0:
		return Fail("INVALID_ARGUMENT", "before reads lines from the end")
	case read.Before != "" && read.Cursor != "":
		return Fail("INVALID_ARGUMENT", "before and cursor do not go together")
	}
	return nil
}

// logPage is the part of a run's text that read asks for, on page, which
// already says what run it is. scope is what the run's cursors carry, and
// running whether it may still grow.
func logPage(page LogPage, run logRun, running bool, scope string, read LogRead, limit int) (LogPage, error) {
	text := run.Text
	truncated := run.Cut || len(text) >= maxRuntimeLog
	cursorAt := func(offset int) string {
		return base64.RawURLEncoding.EncodeToString([]byte(scope + ":" + logStamp(text, offset) + ":" + strconv.Itoa(offset)))
	}
	if read.Lines == 0 {
		// From a cursor on, as a log was always read: a cursor of a run that no
		// longer begins as it did reads it again from its beginning.
		offset := 0
		if read.Cursor != "" {
			at, kept, err := cursorOffset(read.Cursor, scope, text)
			if err != nil {
				return LogPage{}, err
			}
			if offset = at; !kept {
				offset, truncated = 0, true
			}
		}
		end := min(offset+limit, len(text))
		if end < len(text) && bytes.Contains(text, []byte(secretMask)) {
			// Do not break a mask in the middle of a character.
			whole := end
			for whole > offset && !utf8.RuneStart(text[whole]) {
				whole--
			}
			if whole > offset {
				end = whole
			}
		}
		page.FromCursor = read.Cursor
		page.NextCursor = cursorAt(end)
		page.Text, page.Truncated, page.EOF = string(text[offset:end]), truncated, !running && end == len(text)
		return page, nil
	}
	// From the end (FeatureLogTail): what was read stays where it is, or the
	// reader is told to read the end again.
	strict := func(cursor string) (int, error) {
		at, kept, err := cursorOffset(cursor, scope, text)
		if err == nil && !kept {
			err = Fail("INVALID_LOG_CURSOR", "the log no longer begins where it did: read its end again")
		}
		return at, err
	}
	page.Tail, page.Truncated = true, truncated
	start, end := 0, len(text)
	switch {
	case read.Before != "":
		var err error
		if end, err = strict(read.Before); err != nil {
			return LogPage{}, err
		}
	case read.Cursor != "":
		offset, err := strict(read.Cursor)
		if err != nil {
			return LogPage{}, err
		}
		if len(text)-offset <= limit {
			// What followed, as it fits on a page.
			page.FromCursor, page.NextCursor = read.Cursor, cursorAt(len(text))
			if offset > 0 {
				page.BeforeCursor = read.Cursor
			}
			page.Text, page.EOF = string(text[offset:]), !running
			return page, nil
		}
		// More followed than a page holds: the end instead, which the reader
		// tells from what follows by where it begins.
	}
	start = tailStart(text, end, read.Lines, limit)
	page.FromCursor, page.NextCursor = cursorAt(start), cursorAt(end)
	if start > 0 {
		page.BeforeCursor = page.FromCursor
	}
	page.Text, page.EOF = string(text[start:end]), !running && end == len(text)
	return page, nil
}

// cursorOffset is where in text a cursor of the run scope names is, and
// whether the run still begins there as it did when the cursor was given.
func cursorOffset(cursor, scope string, text []byte) (int, bool, error) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	parts := strings.Split(string(b), ":")
	if err != nil || len(parts) != 3 || parts[0] != scope {
		return 0, false, Fail("INVALID_LOG_CURSOR", "cursor belongs to another run: read again without it")
	}
	offset, err := strconv.Atoi(parts[2])
	if err != nil || offset < 0 {
		return 0, false, Fail("INVALID_LOG_CURSOR", "invalid cursor")
	}
	return offset, offset <= len(text) && parts[1] == logStamp(text, offset), nil
}

// logStamp is what a cursor at offset says the run began with: its first 64
// bytes, or fewer where offset is nearer its beginning, so that a run that
// grows keeps the cursors it gave while a run whose beginning was let go does
// not. (Until 2026-12-05 it was the first 64 bytes of the text as it was then,
// which a run shorter than that changed by growing.)
func logStamp(text []byte, offset int) string {
	return digestID(string(text[:min(64, offset)]))[:16]
}

// tailStart is where the last lines of text[:end] begin: at most lines of
// them, in at most limit bytes. A line longer than that is shown from where
// what fits begins, never inside a character.
func tailStart(text []byte, end, lines, limit int) int {
	start := end
	for n := 0; n < lines && start > 0; n++ {
		start = bytes.LastIndexByte(text[:start-1], '\n') + 1
	}
	if end-start <= limit {
		return start
	}
	start = end - limit
	if i := bytes.IndexByte(text[start:end], '\n'); i >= 0 && start+i+1 < end {
		return start + i + 1
	}
	for start < end && !utf8.RuneStart(text[start]) {
		start++
	}
	return start
}

// containerRuns is what a container printed, as runs, oldest first: the last
// two, where its supervisor noted when they began, else all of it as one.
func (r *DockerRunner) containerRuns(ctx context.Context, rec Record, c dockerContainer) ([]logRun, error) {
	starts := r.runStarts(ctx, rec, c)
	if len(starts) < 2 {
		// One run: the log is read as it always was.
		text, err := r.runtimeLog(ctx, rec, c)
		if err != nil {
			return nil, err
		}
		run := logRun{Text: text, StartedAt: containerStarted(c)}
		if len(starts) == 1 {
			run.StartedAt = starts[0]
		}
		return []logRun{run}, nil
	}
	hidden, err := r.hiddenTexts(ctx, rec, c)
	if err != nil {
		return nil, err
	}
	frames, err := r.readStampedDockerLog(ctx, rec)
	if err != nil {
		return nil, err
	}
	var before, current []byte
	for _, f := range frames {
		if !f.at.Before(starts[1].Add(-runStartSlack)) {
			current = append(current, f.text...)
		} else if !f.at.Before(starts[0].Add(-runStartSlack)) {
			before = append(before, f.text...)
		}
	}
	// Masked before they are cut, so that no secret is cut in two. The run
	// before is over; the current one may still print the rest of a secret.
	return []logRun{boundedRun(maskSecrets(before, hidden, true), starts[0]), boundedRun(maskSecrets(current, hidden, !c.State.Running), starts[1])}, nil
}

func boundedRun(text []byte, started time.Time) logRun {
	if len(text) > maxRuntimeLog {
		text = text[len(text)-maxRuntimeLog:]
	}
	return logRun{Text: append([]byte(nil), text...), StartedAt: started}
}

// runStarts are when the last two runs in a container began, oldest first, as
// its service supervisor noted them; none where it notes none, as the
// supervisor for websites does not, nor one from before runs were told apart.
// Where they cannot be read the log is one run: that is no reason to show
// nothing, nor to keep a service from stopping.
func (r *DockerRunner) runStarts(ctx context.Context, rec Record, c dockerContainer) []time.Time {
	if c.Config.Labels[supervisorLabel] == "" {
		return nil
	}
	bounded, cancel := context.WithTimeout(ctx, serviceTimeout)
	defer cancel()
	name, _, _, _, _ := r.names(rec)
	data, err := r.controlFile(bounded, name, statusFile, maxStatusFile)
	if err != nil {
		return nil
	}
	status, err := parseSupervisorStatus(data)
	if err != nil {
		return nil
	}
	starts := make([]time.Time, len(status.Starts))
	for i, at := range status.Starts {
		seconds, fraction := math.Modf(at)
		starts[i] = time.Unix(int64(seconds), int64(math.Round(fraction*1e9))).UTC()
	}
	return starts
}

// containerStarted is when Docker last started a container, where it says.
func containerStarted(c dockerContainer) time.Time {
	at, err := time.Parse(time.RFC3339Nano, c.State.StartedAt)
	if err != nil || at.Year() < 2000 {
		return time.Time{}
	}
	return at.UTC()
}

// stampedFrame is one message of a container's log with when Docker received it.
type stampedFrame struct {
	at   time.Time
	text []byte
}

// readStampedDockerLog is a container's log a message at a time, each with
// Docker's stamp. A message that Docker sends without one, as it does its own
// errors, is taken to be as late as the one before it.
func (r *DockerRunner) readStampedDockerLog(ctx context.Context, rec Record) ([]stampedFrame, error) {
	name, _, _, _, _ := r.names(rec)
	res, err := r.raw(ctx, "GET", "/containers/"+name+"/logs?stdout=1&stderr=1&tail=all&timestamps=1", nil, "")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 12<<20))
	if err != nil {
		return nil, err
	}
	var frames []stampedFrame
	var last time.Time
	for len(raw) > 0 {
		if len(raw) < 8 {
			return nil, Fail("LOG_UNAVAILABLE", "invalid Docker log stream")
		}
		n := int(binary.BigEndian.Uint32(raw[4:8]))
		if n < 0 || n > len(raw)-8 {
			return nil, Fail("LOG_UNAVAILABLE", "invalid Docker log frame")
		}
		payload := raw[8 : 8+n]
		raw = raw[8+n:]
		if stamp, text, ok := bytes.Cut(payload, []byte(" ")); ok {
			if at, err := time.Parse(time.RFC3339Nano, string(stamp)); err == nil {
				last, payload = at, text
			}
		}
		frames = append(frames, stampedFrame{at: last, text: payload})
	}
	return frames, nil
}

func (r *DockerRunner) logPath(rec Record) string {
	name, _, _, _, _ := r.names(rec)
	return filepath.Join(r.opts.StateDir, name+".log.json")
}

// saveStoppedRuns keeps the last two runs of a generation that stopped,
// within what the log of one generation always held: the latest as far as it
// fits, and of the one before as much of its end as fits beside it.
func (r *DockerRunner) saveStoppedRuns(rec Record, runs []logRun) error {
	if len(runs) > 2 {
		runs = runs[len(runs)-2:]
	}
	kept, room := make([]logRun, len(runs)), maxRuntimeLog
	for i := len(runs) - 1; i >= 0; i-- {
		run := runs[i]
		if len(run.Text) > room {
			run.Text, run.Cut = run.Text[len(run.Text)-room:], true
		}
		room -= len(run.Text)
		kept[i] = run
	}
	log := stoppedLog{Labels: r.labels(rec, true), SavedAt: time.Now()}
	for _, run := range kept {
		log.Runs = append(log.Runs, stoppedRun{Offset: len(log.Text), StartedAt: run.StartedAt, Cut: run.Cut})
		log.Text = append(log.Text, run.Text...)
	}
	return r.writeStoppedLog(r.logPath(rec), log)
}

func (r *DockerRunner) writeStoppedLog(path string, log stoppedLog) error {
	b, err := json.Marshal(log)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(r.opts.StateDir, ".log-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loadStoppedRuns are the runs kept of rec's generation, which stopped.
func (r *DockerRunner) loadStoppedRuns(rec Record) ([]logRun, error) {
	log, err := readStoppedLog(r.logPath(rec), r.labels(rec, true))
	if err != nil {
		return nil, err
	}
	return log.runs(), nil
}

// openStoppedLog reads a log that a generation left, as it is: whose it is,
// and whether it is too old, are for the caller to judge.
func openStoppedLog(path string) (stoppedLog, error) {
	f, err := os.Open(path)
	if err != nil {
		return stoppedLog{}, Fail("LOG_UNAVAILABLE", "runtime log is unavailable")
	}
	defer f.Close()
	var log stoppedLog
	if json.NewDecoder(io.LimitReader(f, 15<<20)).Decode(&log) != nil || len(log.Text) > maxRuntimeLog || !log.validRuns() {
		return stoppedLog{}, Fail("LOG_UNAVAILABLE", "runtime log metadata is invalid")
	}
	return log, nil
}

func readStoppedLog(path string, labels map[string]string) (stoppedLog, error) {
	log, err := openStoppedLog(path)
	if err != nil {
		return stoppedLog{}, err
	}
	if !matchLabels(log.Labels, labels) {
		return stoppedLog{}, Fail("LOG_UNAVAILABLE", "runtime log metadata is invalid")
	}
	if time.Since(log.SavedAt) > stoppedLogKept {
		return stoppedLog{}, Fail("LOG_UNAVAILABLE", "runtime log has expired")
	}
	return log, nil
}

// stoppedLogHead is what a log that a generation left says of itself before
// its text: whose it is and when it was kept. It reads no further.
func stoppedLogHead(path string) (map[string]string, time.Time, error) {
	invalid := Fail("LOG_UNAVAILABLE", "runtime log metadata is invalid")
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, Fail("LOG_UNAVAILABLE", "runtime log is unavailable")
	}
	defer f.Close()
	decoder := json.NewDecoder(io.LimitReader(f, 15<<20))
	if open, err := decoder.Token(); err != nil || open != json.Delim('{') {
		return nil, time.Time{}, invalid
	}
	var labels map[string]string
	var saved time.Time
	for decoder.More() && (labels == nil || saved.IsZero()) {
		key, err := decoder.Token()
		if err != nil {
			return nil, time.Time{}, invalid
		}
		switch key {
		case "labels":
			err = decoder.Decode(&labels)
		case "saved_at":
			err = decoder.Decode(&saved)
		default:
			err = decoder.Decode(new(json.RawMessage))
		}
		if err != nil {
			return nil, time.Time{}, invalid
		}
	}
	if labels == nil || saved.IsZero() {
		return nil, time.Time{}, invalid
	}
	return labels, saved, nil
}

// earlierLogs are the logs that generations of rec's service before rec's
// left, by generation.
func (r *DockerRunner) earlierLogs(rec Record) (map[int]string, error) {
	name, _, _, _, _ := r.names(rec)
	prefix := strings.TrimSuffix(name, "-g"+strconv.Itoa(rec.Generation)) + "-g"
	entries, err := os.ReadDir(r.opts.StateDir)
	if err != nil {
		return nil, err
	}
	found := map[int]string{}
	for _, entry := range entries {
		number, ok := strings.CutSuffix(strings.TrimPrefix(entry.Name(), prefix), ".log.json")
		generation, err := strconv.Atoi(number)
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), prefix) || !ok || err != nil || generation < 1 || generation >= rec.Generation || strconv.Itoa(generation) != number {
			continue
		}
		found[generation] = filepath.Join(r.opts.StateDir, entry.Name())
	}
	return found, nil
}

// serviceLogLabels are the labels of the log that generation n of rec's
// service left.
func (r *DockerRunner) serviceLogLabels(rec Record, n int) map[string]string {
	labels := r.labels(rec, false)
	labels["pogo.web.generation"] = strconv.Itoa(n)
	return labels
}

// earlierRun is the last run of the newest generation before rec's that left
// a log, and that generation; false when there is none, or none any more.
func (r *DockerRunner) earlierRun(rec Record) (logRun, int, bool) {
	logs, err := r.earlierLogs(rec)
	if err != nil || len(logs) == 0 {
		return logRun{}, 0, false
	}
	newest := slices.Max(slices.Collect(maps.Keys(logs)))
	log, err := readStoppedLog(logs[newest], r.serviceLogLabels(rec, newest))
	if err != nil {
		return logRun{}, 0, false
	}
	runs := log.runs()
	return runs[len(runs)-1], newest, true
}

// hasEarlierRun says, without reading any log's text, whether earlierRun has
// one.
func (r *DockerRunner) hasEarlierRun(rec Record) bool {
	logs, err := r.earlierLogs(rec)
	if err != nil || len(logs) == 0 {
		return false
	}
	newest := slices.Max(slices.Collect(maps.Keys(logs)))
	labels, saved, err := stoppedLogHead(logs[newest])
	return err == nil && matchLabels(labels, r.serviceLogLabels(rec, newest)) && time.Since(saved) <= stoppedLogKept
}

// pruneRunLogs removes of what earlier generations of rec's service left all
// that can no longer be the run before rec's current one: everything once
// rec's generation has had two runs, else all but the last run of the newest.
// What is not the service's own by its labels, or cannot be read, it leaves.
func (r *DockerRunner) pruneRunLogs(rec Record, twoRuns bool) error {
	logs, err := r.earlierLogs(rec)
	if err != nil || len(logs) == 0 {
		return err
	}
	keep := 0
	if !twoRuns {
		keep = slices.Max(slices.Collect(maps.Keys(logs)))
	}
	var failures []error
	for generation, path := range logs {
		log, err := openStoppedLog(path)
		if err != nil || !matchLabels(log.Labels, r.serviceLogLabels(rec, generation)) {
			continue
		}
		if generation != keep || time.Since(log.SavedAt) > stoppedLogKept {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				failures = append(failures, err)
			}
			continue
		}
		if runs := log.runs(); len(runs) > 1 {
			last := runs[len(runs)-1]
			// Kept since it was, not since now.
			log.Text, log.Runs = last.Text, []stoppedRun{{StartedAt: last.StartedAt, Cut: last.Cut}}
			if err := r.writeStoppedLog(path, log); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}
