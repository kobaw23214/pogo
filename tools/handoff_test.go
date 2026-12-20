package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type handoffFixture struct {
	runner    *ShellJobRunner
	bash      *Bash
	cwd       string
	store     string
	started   chan ShellJobRecord
	completed chan ShellJobRecord
}

// newHandoffFixture is a session's bash tool with a job runner, the limit a
// foreground command gets, and the hooks a session would be told through.
func newHandoffFixture(t *testing.T, limit time.Duration) *handoffFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Bash process fixture requires a Unix shell")
	}
	f := &handoffFixture{
		cwd: t.TempDir(), store: filepath.Join(t.TempDir(), "jobs"),
		started: make(chan ShellJobRecord, 8), completed: make(chan ShellJobRecord, 8),
	}
	runner, err := NewShellJobRunner(context.Background(), f.store, ShellJobHooks{
		OnStart:    func(r ShellJobRecord) { f.started <- r },
		OnComplete: func(r ShellJobRecord) { f.completed <- r },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runner.Close)
	f.runner = runner
	f.bash = &Bash{Cwd: f.cwd, SpillDir: t.TempDir(), Timeout: limit, Jobs: runner}
	return f
}

func (f *handoffFixture) run(t *testing.T, command string, onPartial func(Partial)) (Result, error) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"command": command})
	return f.bash.ExecuteStreaming(context.Background(), raw, onPartial)
}

func (f *handoffFixture) release(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.cwd, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func awaitRecord(t *testing.T, ch <-chan ShellJobRecord, what string) ShellJobRecord {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return ShellJobRecord{}
	}
}

// waitsForRelease prints, then runs until the test creates the release file,
// then prints again. The marker file shows how many times the command started.
const waitsForRelease = `printf once >> marker; printf 'before\n'; while [ ! -f release ]; do sleep 0.01; done; printf 'after\n'`

// The case this exists for: a foreground command still running at its time
// limit is not killed. The same process becomes a background job whose log
// starts with what it had already printed, and its completion is reported.
func TestForegroundCommandAtItsTimeLimitIsHandedToTheBackground(t *testing.T) {
	f := newHandoffFixture(t, 150*time.Millisecond)
	var returned atomic.Bool
	var late atomic.Int64
	result, err := f.run(t, waitsForRelease, func(Partial) {
		if returned.Load() {
			late.Add(1)
		}
	})
	returned.Store(true)
	if err != nil {
		t.Fatalf("a handover is a receipt, not a failure: %v", err)
	}
	details, ok := result.Details.(BashDetails)
	if !ok || !details.Background || details.TaskID == "" || details.TimedOut || details.Status != "running" {
		t.Fatalf("expected a handover receipt, got %+v", result)
	}
	for _, want := range []string{"It was not stopped", details.TaskID, "Do not run the command again", "600 seconds"} {
		if !strings.Contains(result.Text, want) {
			t.Errorf("the receipt lacks %q: %s", want, result.Text)
		}
	}
	if started := awaitRecord(t, f.started, "the job's start"); started.TaskID != details.TaskID || !started.Background || started.Status != "running" {
		t.Fatalf("start record = %+v", started)
	}

	f.release(t)
	done := awaitRecord(t, f.completed, "the job's completion")
	if done.TaskID != details.TaskID || done.Status != "completed" || done.ExitCode == nil || *done.ExitCode != 0 {
		t.Fatalf("completion record = %+v", done)
	}
	out, err := f.runner.Output(details.TaskID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if out.Output != "before\nafter\n" {
		t.Errorf("the job's log = %q, want what the command printed before and after the handover", out.Output)
	}
	if marker, _ := os.ReadFile(filepath.Join(f.cwd, "marker")); string(marker) != "once" {
		t.Errorf("the command started %q, want once: a handover must not run it again", marker)
	}
	if n := late.Load(); n != 0 {
		t.Errorf("%d partial(s) reached the call after it returned", n)
	}
}

// A command that finishes in time is not a job and leaves nothing behind: no
// record, no log, no event. It returns what it always did.
func TestForegroundCommandThatFinishesInTimeIsNotAJob(t *testing.T) {
	f := newHandoffFixture(t, 30*time.Second)
	result, err := f.run(t, "printf 'hi\\n'", nil)
	if err != nil {
		t.Fatal(err)
	}
	details, ok := result.Details.(BashDetails)
	if !ok || details.Background || details.TaskID != "" || details.ExitCode != 0 || result.Text != "hi\n" {
		t.Fatalf("result = %+v", result)
	}
	if jobs := f.runner.List(false); len(jobs) != 0 {
		t.Errorf("jobs = %+v, want none", jobs)
	}
	entries, err := os.ReadDir(f.store)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") || strings.HasSuffix(e.Name(), ".log") {
			t.Errorf("the store holds %s after a command that was never a job", e.Name())
		}
	}
	select {
	case r := <-f.started:
		t.Errorf("a start was announced: %+v", r)
	default:
	}
}

// A failing command that finishes in time fails the way it always did.
func TestForegroundCommandFailureIsUnchanged(t *testing.T) {
	f := newHandoffFixture(t, 30*time.Second)
	result, err := f.run(t, "echo nope >&2; exit 3", nil)
	if err == nil || !strings.Contains(err.Error(), "Command exited with code 3") || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err = %v", err)
	}
	if details, ok := result.Details.(BashDetails); !ok || details.ExitCode != 3 || details.Background {
		t.Fatalf("details = %+v", result.Details)
	}
}

// With no room for another job the command ends the way it used to: stopped
// at its limit and reported as timed out.
func TestForegroundCommandWithNoRoomIsStoppedAtItsTimeLimit(t *testing.T) {
	f := newHandoffFixture(t, 200*time.Millisecond)
	for range maxShellJobs {
		raw, _ := json.Marshal(map[string]any{"command": "while [ ! -f release ]; do sleep 0.01; done", "run_in_background": true, "timeout": 30})
		if _, err := f.bash.ExecuteStreaming(context.Background(), raw, nil); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for f.runner.InFlight() < maxShellJobs {
		if time.Now().After(deadline) {
			t.Fatalf("only %d background jobs running", f.runner.InFlight())
		}
		time.Sleep(5 * time.Millisecond)
	}

	result, err := f.run(t, "printf 'started\\n'; sleep 30", nil)
	if err == nil || !strings.Contains(err.Error(), "Command timed out after") || !strings.Contains(err.Error(), "started") {
		t.Fatalf("err = %v, want the old timeout with the output so far", err)
	}
	if details, ok := result.Details.(BashDetails); !ok || !details.TimedOut || details.Background {
		t.Fatalf("details = %+v", result.Details)
	}
	if jobs := f.runner.List(false); len(jobs) != maxShellJobs {
		t.Errorf("jobs = %d, want the %d that were already there", len(jobs), maxShellJobs)
	}
	f.release(t)
}

// A command that was handed over still has a ceiling: it is stopped there and
// recorded as timed out.
func TestHandedOverCommandIsStoppedAtTheCeiling(t *testing.T) {
	old := handoffCeiling
	handoffCeiling = 600 * time.Millisecond
	t.Cleanup(func() { handoffCeiling = old })

	f := newHandoffFixture(t, 100*time.Millisecond)
	started := time.Now()
	result, err := f.run(t, "sleep 30", nil)
	if err != nil {
		t.Fatal(err)
	}
	details, ok := result.Details.(BashDetails)
	if !ok || !details.Background {
		t.Fatalf("expected a handover receipt, got %+v", result)
	}
	done := awaitRecord(t, f.completed, "the ceiling")
	if done.TaskID != details.TaskID || done.Status != "timed_out" {
		t.Fatalf("completion record = %+v", done)
	}
	if elapsed := time.Since(started); elapsed > 8*time.Second {
		t.Errorf("stopped after %s, want about the ceiling", elapsed)
	}
}

// A limit that already is the ceiling leaves nothing to hand over to.
func TestForegroundCommandAtTheCeilingIsStopped(t *testing.T) {
	old := handoffCeiling
	handoffCeiling = 150 * time.Millisecond
	t.Cleanup(func() { handoffCeiling = old })

	f := newHandoffFixture(t, 150*time.Millisecond)
	result, err := f.run(t, "sleep 30", nil)
	if err == nil || !strings.Contains(err.Error(), "Command timed out after") {
		t.Fatalf("err = %v", err)
	}
	if details, ok := result.Details.(BashDetails); !ok || !details.TimedOut || details.Background {
		t.Fatalf("details = %+v", result.Details)
	}
	if jobs := f.runner.List(false); len(jobs) != 0 {
		t.Errorf("jobs = %+v, want none", jobs)
	}
}

// Cancelling the call still stops a foreground command, and it is not a job.
func TestCancellingTheCallStopsAForegroundCommand(t *testing.T) {
	f := newHandoffFixture(t, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(150 * time.Millisecond); cancel() }()
	started := time.Now()
	raw, _ := json.Marshal(map[string]any{"command": "sleep 30"})
	_, err := f.bash.ExecuteStreaming(ctx, raw, nil)
	if err == nil || !strings.Contains(err.Error(), "Command aborted") {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 8*time.Second {
		t.Errorf("returned after %s", elapsed)
	}
	if jobs := f.runner.List(false); len(jobs) != 0 {
		t.Errorf("jobs = %+v, want none", jobs)
	}
}

// Once handed over it is a job like any other: shell_stop stops it.
func TestHandedOverCommandCanBeStopped(t *testing.T) {
	f := newHandoffFixture(t, 100*time.Millisecond)
	result, err := f.run(t, "sleep 30", nil)
	if err != nil {
		t.Fatal(err)
	}
	details := result.Details.(BashDetails)
	if err := f.runner.Stop(details.TaskID, ""); err != nil {
		t.Fatal(err)
	}
	if done := awaitRecord(t, f.completed, "the stop"); done.Status != "cancelled" {
		t.Fatalf("completion record = %+v", done)
	}
	if n := f.runner.InFlight(); n != 0 {
		t.Errorf("in flight = %d after the stop", n)
	}
}

// Output from before the handover is bounded: the newest part is kept and the
// rest is counted.
func TestOutputBeforeAHandoverIsBounded(t *testing.T) {
	var f foregroundRun
	chunk := []byte(strings.Repeat("x", 64<<10))
	total := 0
	for total < handoffKeepBytes+handoffKeepBytes/2 {
		if n, err := f.Write(chunk); err != nil || n != len(chunk) {
			t.Fatalf("Write = %d, %v", n, err)
		}
		total += len(chunk)
	}
	if len(f.pending) != handoffKeepBytes || f.dropped != int64(total-handoffKeepBytes) {
		t.Fatalf("kept %d, dropped %d of %d", len(f.pending), f.dropped, total)
	}
}

// The model is told which of the two a timeout is in this session.
func TestBashDescriptionSaysWhatATimeoutDoes(t *testing.T) {
	plain := (&Bash{}).Description()
	if !strings.Contains(plain, "A timeout terminates the process.") || strings.Contains(plain, "is not stopped") {
		t.Errorf("without a job runner: %s", plain)
	}
	f := newHandoffFixture(t, time.Second)
	managed := f.bash.Description()
	if !strings.Contains(managed, "A foreground command still running at its timeout is not stopped") ||
		!strings.Contains(managed, "600 seconds") || strings.Contains(managed, "A timeout terminates the process.") {
		t.Errorf("with a job runner: %s", managed)
	}
}
