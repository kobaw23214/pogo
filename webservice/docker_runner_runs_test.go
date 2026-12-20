package webservice

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// runsStatus is the status.json of a supervisor that noted when its runs began.
func runsStatus(state string, starts ...time.Time) string {
	seconds := make([]string, len(starts))
	for i, at := range starts {
		seconds[i] = strconv.FormatFloat(float64(at.UnixMicro())/1e6, 'f', 6, 64)
	}
	return `{"state":"` + state + `","restarts":` + strconv.Itoa(max(0, len(starts)-1)) + `,"failures":[],"exit_code":1,"exit_reason":"exit","starts":[` + strings.Join(seconds, ",") + `]}`
}

func (f *fakeDocker) setLog(lines ...fakeLogLine) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logLines = lines
}

func startedNear(page LogPage, at time.Time) bool {
	return page.StartedAt != nil && page.StartedAt.Sub(at).Abs() <= time.Microsecond
}

// A run begins where the supervisor says it did, by Docker's stamps: what the
// application prints, the supervisor's own words included, divides nothing.
func TestAServicesLogIsReadARunAtATime(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	first := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	second := first.Add(10 * time.Second)
	f.setStatus(name, runsStatus("running", first, second))
	f.setLog(
		fakeLogLine{first.Add(-time.Second), "a run older than both\n"},
		fakeLogLine{first.Add(time.Millisecond), "first run\n"},
		fakeLogLine{first.Add(2 * time.Millisecond), "pogo: the application exited with code 1; starting it again in 1 s\n"},
		fakeLogLine{first.Add(3 * time.Millisecond), "Traceback: boom\n"},
		fakeLogLine{second, "second run\n"},
	)
	ctx := context.Background()
	page, err := r.Logs(ctx, rec, "", 64<<10)
	if err != nil || page.Text != "second run\n" || page.Run != LogRunCurrent || !page.HasPrevious || page.EOF || page.Generation != 1 || !startedNear(page, second) {
		t.Fatalf("current run %+v %v", page, err)
	}
	previous, err := r.RunLogs(ctx, rec, LogRunPrevious, "", 64<<10)
	if err != nil || previous.Text != "first run\npogo: the application exited with code 1; starting it again in 1 s\nTraceback: boom\n" || previous.Run != LogRunPrevious || !previous.EOF || previous.HasPrevious || !startedNear(previous, first) {
		t.Fatalf("previous run %+v %v", previous, err)
	}
	if _, err := r.RunLogs(ctx, rec, "older", "", 64); err == nil {
		t.Fatal("a run other than the current one and the one before")
	}
	// A cursor reads on in its own run. Once another has begun it is refused,
	// and the reader starts again from the new run's first line.
	part, err := r.Logs(ctx, rec, "", 4)
	if err != nil || part.Text != "seco" {
		t.Fatalf("%+v %v", part, err)
	}
	if rest, err := r.Logs(ctx, rec, part.NextCursor, 64); err != nil || rest.Text != "nd run\n" {
		t.Fatalf("%+v %v", rest, err)
	}
	third := second.Add(10 * time.Second)
	f.setStatus(name, runsStatus("running", second, third))
	f.setLog(fakeLogLine{second, "second run\n"}, fakeLogLine{third.Add(time.Millisecond), "third run\n"})
	_, err = r.Logs(ctx, rec, part.NextCursor, 64)
	requireCode(t, err, "INVALID_LOG_CURSOR")
	if page, err = r.Logs(ctx, rec, "", 64); err != nil || page.Text != "third run\n" {
		t.Fatalf("%+v %v", page, err)
	}
	if previous, err = r.RunLogs(ctx, rec, LogRunPrevious, "", 64); err != nil || previous.Text != "second run\n" {
		t.Fatalf("%+v %v", previous, err)
	}
}

// A container whose supervisor notes no runs, or one run, is read as before:
// all of its log is the current run.
func TestALogWithoutRunsIsOneRun(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	began := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	for _, status := range []string{"", `{"state":"running","restarts":0,"failures":[],"exit_code":0,"exit_reason":""}`, runsStatus("running", began)} {
		f.setStatus(name, status)
		f.setLog(fakeLogLine{began.Add(-time.Second), "early\n"}, fakeLogLine{began.Add(time.Second), "late\n"})
		page, err := r.Logs(context.Background(), rec, "", 64)
		if err != nil || page.Text != "early\nlate\n" || page.HasPrevious {
			t.Fatalf("%s: %+v %v", status, page, err)
		}
		if status != "" && strings.Contains(status, `"starts"`) != startedNear(page, began) {
			t.Fatalf("%s: started %v", status, page.StartedAt)
		}
		_, err = r.RunLogs(context.Background(), rec, LogRunPrevious, "", 64)
		requireCode(t, err, "LOG_UNAVAILABLE")
	}
}

// A generation that stops leaves its last two runs, in a log that a runner
// from before runs reads as the generation's whole log.
func TestAStoppedServiceKeepsItsLastTwoRuns(t *testing.T) {
	r, f := newServiceRunner(t)
	rec := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(rec)
	second := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	third := second.Add(time.Minute)
	f.setStatus(name, runsStatus("gave-up", second, third))
	f.setLog(
		fakeLogLine{second.Add(-time.Minute), "run one\n"},
		fakeLogLine{second.Add(time.Millisecond), "run two\n"},
		fakeLogLine{third.Add(time.Millisecond), "run three\npogo: not starting it again\n"},
	)
	ctx := context.Background()
	if err := r.Stop(ctx, rec); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(r.logPath(rec))
	if err != nil {
		t.Fatal(err)
	}
	var before struct {
		Labels  map[string]string `json:"labels"`
		SavedAt time.Time         `json:"saved_at"`
		Text    []byte            `json:"text"`
	}
	if err := json.Unmarshal(data, &before); err != nil || string(before.Text) != "run two\nrun three\npogo: not starting it again\n" || !matchLabels(before.Labels, r.labels(rec, true)) {
		t.Fatalf("as a runner from before runs reads it: %+v %v", before, err)
	}
	page, err := r.Logs(ctx, rec, "", 64<<10)
	if err != nil || page.Text != "run three\npogo: not starting it again\n" || !page.EOF || !page.HasPrevious || !startedNear(page, third) {
		t.Fatalf("current run %+v %v", page, err)
	}
	previous, err := r.RunLogs(ctx, rec, LogRunPrevious, "", 64<<10)
	if err != nil || previous.Text != "run two\n" || !previous.EOF || previous.Generation != 1 || !startedNear(previous, second) {
		t.Fatalf("previous run %+v %v", previous, err)
	}
}

// The latest run is kept whole as far as it fits, and of the one before, as
// much of its end as fits beside it, so that the log is as large as a
// generation's ever was.
func TestTheRunsKeptOfAGenerationFitWhereItsLogDid(t *testing.T) {
	r, _ := newFakeDocker(t)
	rec := runnerRecord()
	earlier, latest := strings.Repeat("e", 300)+"end of the run before\n", strings.Repeat("l", maxRuntimeLog-10)
	if err := r.saveStoppedRuns(rec, []logRun{{Text: []byte(earlier)}, {Text: []byte(latest)}}); err != nil {
		t.Fatal(err)
	}
	log, err := readStoppedLog(r.logPath(rec), r.labels(rec, true))
	if err != nil || len(log.Text) != maxRuntimeLog {
		t.Fatalf("%d %v", len(log.Text), err)
	}
	runs := log.runs()
	if len(runs) != 2 || string(runs[0].Text) != earlier[len(earlier)-10:] || !runs[0].Cut || string(runs[1].Text) != latest || runs[1].Cut {
		t.Fatalf("%q %v %d %v", runs[0].Text, runs[0].Cut, len(runs[1].Text), runs[1].Cut)
	}
	previous, err := r.RunLogs(context.Background(), rec, LogRunPrevious, "", 64)
	if err != nil || !previous.Truncated {
		t.Fatalf("a run that was cut does not say so: %+v %v", previous, err)
	}
}

// The run before the first of a generation is the last of the one before it;
// older ones go once they cannot be that any more.
func TestTheRunBeforeANewGenerationIsTheLastOfTheOneBefore(t *testing.T) {
	r, f := newFakeDocker(t)
	ctx := context.Background()
	launch := func(generation int) Record {
		t.Helper()
		rec := runnerRecord()
		rec.Generation = generation
		instance, err := r.Start(ctx, Launch{Record: rec, Archive: projectTar(t, "app.py", "print(1)", tar.TypeReg)})
		if err != nil {
			t.Fatal(err)
		}
		rec.Instance = instance
		return rec
	}
	stop := func(rec Record, output string) {
		t.Helper()
		f.mu.Lock()
		f.log = output
		f.mu.Unlock()
		if err := r.Stop(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	one := launch(1)
	if page, err := r.Logs(ctx, one, "", 64); err != nil || page.HasPrevious {
		t.Fatalf("%+v %v", page, err)
	}
	_, err := r.RunLogs(ctx, one, LogRunPrevious, "", 64)
	requireCode(t, err, "LOG_UNAVAILABLE")
	stop(one, "generation one\n")

	two := launch(2)
	f.mu.Lock()
	f.log = "generation two\n"
	f.mu.Unlock()
	page, err := r.Logs(ctx, two, "", 64)
	if err != nil || page.Text != "generation two\n" || !page.HasPrevious || page.Generation != 2 {
		t.Fatalf("%+v %v", page, err)
	}
	previous, err := r.RunLogs(ctx, two, LogRunPrevious, "", 64)
	if err != nil || previous.Text != "generation one\n" || previous.Generation != 1 || !previous.EOF {
		t.Fatalf("%+v %v", previous, err)
	}
	stop(two, "generation two\n")

	three := launch(3)
	if _, err := os.Stat(r.logPath(one)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the log of generation one is kept although it cannot be the run before: %v", err)
	}
	if previous, err = r.RunLogs(ctx, three, LogRunPrevious, "", 64); err != nil || previous.Text != "generation two\n" || previous.Generation != 2 {
		t.Fatalf("%+v %v", previous, err)
	}
	// Of a generation that never got as far as its container, the run before
	// is still the last of the one before.
	stop(three, "generation three\n")
	four := runnerRecord()
	four.Generation = 4
	if previous, err = r.RunLogs(ctx, four, LogRunPrevious, "", 64); err != nil || previous.Text != "generation three\n" || previous.Generation != 3 {
		t.Fatalf("%+v %v", previous, err)
	}
	_, err = r.Logs(ctx, four, "", 64)
	requireCode(t, err, "LOG_UNAVAILABLE")

	// What has expired is the run before no more, and goes.
	expire := func(rec Record) {
		t.Helper()
		log, err := openStoppedLog(r.logPath(rec))
		if err != nil {
			t.Fatal(err)
		}
		log.SavedAt = time.Now().Add(-stoppedLogKept - time.Minute)
		if err := r.writeStoppedLog(r.logPath(rec), log); err != nil {
			t.Fatal(err)
		}
	}
	expire(three)
	if page, err = r.Logs(ctx, launch(4), "", 64); err != nil || page.HasPrevious {
		t.Fatalf("an expired run is offered: %+v %v", page, err)
	}
	if _, err := os.Stat(r.logPath(three)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an expired log stays: %v", err)
	}
	if _, err := os.Stat(r.logPath(two)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an old log stays: %v", err)
	}
}

// Of an earlier generation only its last run is kept, and only while it can
// still be the run before: not once the generation after it had two.
func TestAnEarlierGenerationsLogGoesOnceItCannotBeTheRunBefore(t *testing.T) {
	r, f := newServiceRunner(t)
	ctx := context.Background()
	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	one := startLoopback(t, r, restartingRecord())
	name, _, _, _, _ := r.names(one)
	f.setStatus(name, runsStatus("running", base, base.Add(time.Minute)))
	f.setLog(fakeLogLine{base, "one, first\n"}, fakeLogLine{base.Add(time.Minute), "one, second\n"})
	if err := r.Stop(ctx, one); err != nil {
		t.Fatal(err)
	}
	kept, err := openStoppedLog(r.logPath(one))
	if err != nil || len(kept.Runs) != 2 {
		t.Fatalf("%+v %v", kept, err)
	}

	next := restartingRecord()
	next.Generation = 2
	two := startLoopback(t, r, next)
	trimmed, err := openStoppedLog(r.logPath(one))
	if err != nil || string(trimmed.Text) != "one, second\n" || len(trimmed.Runs) != 1 || !trimmed.SavedAt.Equal(kept.SavedAt) || !startedNear(LogPage{StartedAt: &trimmed.Runs[0].StartedAt}, base.Add(time.Minute)) {
		t.Fatalf("what may be the run before: %+v %v", trimmed, err)
	}
	name, _, _, _, _ = r.names(two)
	f.setStatus(name, runsStatus("running", base.Add(2*time.Minute)))
	f.setLog(fakeLogLine{base.Add(2 * time.Minute), "two, first\n"})
	page, err := r.Logs(ctx, two, "", 64)
	if err != nil || page.Text != "two, first\n" || !page.HasPrevious {
		t.Fatalf("%+v %v", page, err)
	}
	if previous, err := r.RunLogs(ctx, two, LogRunPrevious, "", 64); err != nil || previous.Text != "one, second\n" || previous.Generation != 1 {
		t.Fatalf("%+v %v", previous, err)
	}

	// The supervisor started it again: the run before is in this generation.
	f.setStatus(name, runsStatus("running", base.Add(2*time.Minute), base.Add(3*time.Minute)))
	f.setLog(fakeLogLine{base.Add(2 * time.Minute), "two, first\n"}, fakeLogLine{base.Add(3 * time.Minute), "two, second\n"})
	if page, err = r.Logs(ctx, two, "", 64); err != nil || page.Text != "two, second\n" || !page.HasPrevious {
		t.Fatalf("%+v %v", page, err)
	}
	if previous, err := r.RunLogs(ctx, two, LogRunPrevious, "", 64); err != nil || previous.Text != "two, first\n" || previous.Generation != 2 {
		t.Fatalf("%+v %v", previous, err)
	}
	if _, err := os.Stat(r.logPath(one)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the log of generation one stays: %v", err)
	}
}

// A log kept before runs were told apart is one run, without a start.
func TestALogKeptBeforeRunsIsOneRun(t *testing.T) {
	r, _ := newFakeDocker(t)
	rec := runnerRecord()
	old, _ := json.Marshal(map[string]any{"labels": r.labels(rec, true), "saved_at": time.Now().Add(-time.Hour), "text": []byte("all of it\n")})
	if err := os.WriteFile(r.logPath(rec), old, 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	page, err := r.Logs(ctx, rec, "", 64)
	if err != nil || page.Text != "all of it\n" || page.StartedAt != nil || !page.EOF || page.HasPrevious {
		t.Fatalf("%+v %v", page, err)
	}
	next := rec
	next.Generation = 2
	if previous, err := r.RunLogs(ctx, next, LogRunPrevious, "", 64); err != nil || previous.Text != "all of it\n" || previous.Generation != 1 {
		t.Fatalf("%+v %v", previous, err)
	}
	// Nor is a log taken for another service's, or for another generation's.
	other := rec
	other.ServiceID = "service-two"
	other.Generation = 2
	_, err = r.RunLogs(ctx, other, LogRunPrevious, "", 64)
	requireCode(t, err, "LOG_UNAVAILABLE")
}

// Times that cannot be when runs began cost only the telling apart of runs,
// not the rest of what the supervisor says.
func TestOnlyTheStartsASupervisorCouldHaveNotedAreTaken(t *testing.T) {
	for starts, want := range map[string][]float64{
		``:                     nil,
		`,"starts":[]`:         nil,
		`,"starts":[1.5]`:      {1.5},
		`,"starts":[1.5,2.25]`: {1.5, 2.25},
		`,"starts":[1.5,1.5]`:  {1.5, 1.5},
		`,"starts":[1764835200.123456,1764835260.5]`: {1764835200.123456, 1764835260.5},
		`,"starts":[2.25,1.5]`:                       nil,
		`,"starts":[1,2,3]`:                          nil,
		`,"starts":[-1]`:                             nil,
		`,"starts":[0]`:                              nil,
		`,"starts":[1e12]`:                           nil,
	} {
		status, err := parseSupervisorStatus([]byte(`{"state":"running","restarts":1,"failures":[],"exit_code":0,"exit_reason":""` + starts + `}`))
		if err != nil || status.Restarts != 1 || status.State != "running" {
			t.Fatalf("%s: %+v %v", starts, status, err)
		}
		if !slices.Equal(status.Starts, want) {
			t.Errorf("%s: %v, want %v", starts, status.Starts, want)
		}
	}
}

// The supervisor notes when each run began before it starts anything, and
// keeps the last two.
func TestServiceSupervisorNotesWhenEachRunBegan(t *testing.T) {
	s := newSupervised(t, supervisorOptions{argv: application(t, "out(time.time())\nsys.exit(1)"), config: map[string]any{"restart": "on-failure"}})
	s.wait("giving up", func() bool { return s.status().State == "gave-up" })
	var ran []float64
	for _, field := range strings.Fields(s.read("workspace/out")) {
		at, err := strconv.ParseFloat(field, 64)
		if err != nil {
			t.Fatal(err)
		}
		ran = append(ran, at)
	}
	starts := s.status().Starts
	if len(ran) != 5 || len(starts) != 2 || !(starts[0] <= ran[3] && ran[3] < starts[1] && starts[1] <= ran[4]) {
		t.Fatalf("runs began at %v, noted %v", ran, starts)
	}
	s.stop()
}

// One that comes after it goes on from the runs its predecessor noted.
func TestServiceSupervisorGoesOnFromTheRunsNotedBeforeIt(t *testing.T) {
	for name, tc := range map[string]struct {
		status string
		kept   []float64
	}{
		"noted":     {`{"state":"waiting","restarts":1,"failures":[],"exit_code":1,"exit_reason":"exit","starts":[100.5,200.25]}`, []float64{200.25}},
		"not noted": {`{"state":"waiting","restarts":1,"failures":[],"exit_code":1,"exit_reason":"exit"}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			before := float64(time.Now().UnixMicro()) / 1e6
			s := newSupervised(t, supervisorOptions{argv: application(t, "out('up')\ntime.sleep(60)"), config: map[string]any{"restart": "on-failure"}, status: tc.status})
			s.wait("its start", func() bool { return s.read("workspace/out") != "" && s.status().State == "running" })
			starts := s.status().Starts
			if len(starts) != len(tc.kept)+1 || len(tc.kept) > 0 && starts[0] != tc.kept[0] || starts[len(starts)-1] < before {
				t.Fatalf("noted %v", starts)
			}
			s.stop()
		})
	}
}

// What logs sent before runs is sent as it was; the run before is asked for by
// name, of a runner that knows it.
func TestRunnerRPCAsksForTheRunBeforeOnlyByName(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		_, _ = io.WriteString(w, `{"result":{"generation":1,"text":"x","run":"previous","has_previous":true}}`)
	}))
	defer server.Close()
	client, _ := NewRunnerRPCClient(server.URL, strings.Repeat("g", 32))
	rec := runnerRecord()
	if _, err := client.RunLogs(context.Background(), rec, LogRunCurrent, "c", 5); err != nil || body != `{"record":`+mustJSON(t, rec)+`,"cursor":"c","limit":5}` {
		t.Errorf("%s %v", body, err)
	}
	page, err := client.RunLogs(context.Background(), rec, LogRunPrevious, "", 5)
	if err != nil || body != `{"record":`+mustJSON(t, rec)+`,"limit":5,"run":"previous"}` || page.Run != LogRunPrevious || !page.HasPrevious {
		t.Errorf("%s %+v %v", body, page, err)
	}
}

// runLogRunner is a runner that tells runs apart, and says which it was asked.
type runLogRunner struct {
	*memoryRunner
	asked string
}

func (r *runLogRunner) RunLogs(_ context.Context, rec Record, which, _ string, _ int) (LogPage, error) {
	r.asked = which
	return LogPage{Generation: rec.Generation, Text: which + " run", Run: which}, nil
}

func TestRunnerRPCServesTheRunBefore(t *testing.T) {
	runs := &runLogRunner{memoryRunner: newMemoryRunner()}
	client, _, _ := buildRPC(t, runs)
	page, err := client.RunLogs(context.Background(), runnerRecord(), LogRunPrevious, "", 64)
	if err != nil || runs.asked != LogRunPrevious || page.Text != "previous run" {
		t.Fatalf("%+v %v asked %q", page, err, runs.asked)
	}
	// A runner that does not tell them apart refuses rather than answer with another.
	plain, _, _ := buildRPC(t, newMemoryRunner())
	_, err = plain.RunLogs(context.Background(), runnerRecord(), LogRunPrevious, "", 64)
	requireCode(t, err, "INVALID_REQUEST")
	if page, err := plain.RunLogs(context.Background(), runnerRecord(), LogRunCurrent, "", 64); err != nil || page.Text != "fixture output" {
		t.Fatalf("%+v %v", page, err)
	}
}

// runCapabilityRunner is a runner of the contract that tells runs apart.
type runCapabilityRunner struct {
	*capabilityRunner
	asked string
}

func (r *runCapabilityRunner) RunLogs(_ context.Context, rec Record, which, _ string, _ int) (LogPage, error) {
	r.cmu.Lock()
	r.asked = which
	r.cmu.Unlock()
	return LogPage{Generation: rec.Generation, Text: which + " run", Run: which}, nil
}

func logPageOf(t *testing.T, raw []byte) LogPage {
	t.Helper()
	var page LogPage
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	return page
}

// The run before is asked of a runner that keeps it.
func TestTheRunBeforeIsAskedOfARunnerThatKeepsIt(t *testing.T) {
	var runs *runCapabilityRunner
	m, s, _, _ := contractFixture(t, func(o *Options) {
		inner := o.Runner.(*capabilityRunner)
		inner.caps.Features = append(slices.Clone(inner.caps.Features), FeatureLogRuns)
		runs = &runCapabilityRunner{capabilityRunner: inner}
		o.Runner = runs
	})
	r := startReady(t, m, s, startRequest("op-runs", "runs"))
	ctx := context.Background()
	raw, err := m.Execute(ctx, s, Request{Action: "logs", ServiceID: r.ServiceID, Previous: true})
	if page := logPageOf(t, raw); err != nil || page.Run != LogRunPrevious || page.Text != "previous run" || runs.asked != LogRunPrevious {
		t.Fatalf("%s %v asked %q", raw, err, runs.asked)
	}
	raw, err = m.Execute(ctx, s, Request{Action: "logs", ServiceID: r.ServiceID})
	if page := logPageOf(t, raw); err != nil || page.Text != "fixture output" {
		t.Fatalf("the current run is read as it always was: %s %v", raw, err)
	}
}

// A runner that does not tell runs apart has as the run before the generation
// before, as the service pages always had.
func TestTheRunBeforeIsTheGenerationBeforeWhereRunsAreNotToldApart(t *testing.T) {
	m, s, _, _ := managerFixture(t)
	ctx := context.Background()
	b, err := m.Execute(ctx, s, startRequest("op-before", "before"))
	if err != nil {
		t.Fatal(err)
	}
	r := waitManager(t, m, s, decodeRecord(t, b).ServiceID, "ready")
	_, err = m.Execute(ctx, s, Request{Action: "logs", ServiceID: r.ServiceID, Previous: true})
	requireCode(t, err, "LOG_UNAVAILABLE")
	if _, err = m.Execute(ctx, s, Request{Action: "restart", OperationID: "op-again", ServiceID: r.ServiceID}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for r.Generation != 2 && time.Now().Before(deadline) {
		r = waitManager(t, m, s, r.ServiceID, "ready")
	}
	raw, err := m.Execute(ctx, s, Request{Action: "logs", ServiceID: r.ServiceID, Previous: true})
	if page := logPageOf(t, raw); err != nil || r.Generation != 2 || page.Generation != 1 {
		t.Fatalf("%s %v generation %d", raw, err, r.Generation)
	}
}
