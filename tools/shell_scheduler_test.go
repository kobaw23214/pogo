package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestShellSchedulerSharesLimitsAndFairness(t *testing.T) {
	s := NewShellScheduler(ShellSchedulerConfig{Global: 2, User: 1, Session: 1, Queue: 3})
	first, err := s.acquire(context.Background(), "alice", "one")
	if err != nil {
		t.Fatal(err)
	}
	second := make(chan func(), 1)
	secondErr := make(chan error, 1)
	go func() {
		release, err := s.acquire(context.Background(), "alice", "two")
		if err != nil {
			secondErr <- err
			return
		}
		second <- release
	}()
	third, err := s.acquire(context.Background(), "bob", "three")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-second:
		t.Fatal("second task for the same user bypassed the user quota")
	default:
	}
	third()
	select {
	case <-second:
		t.Fatal("a queued task started before the user's running task finished")
	default:
	}
	first()
	select {
	case release := <-second:
		release()
	case err := <-secondErr:
		t.Fatal(err)
	case <-time.After(time.Second):
		t.Fatal("queued task was not admitted after a release")
	}
}

// A request that could run must not wait behind one that cannot. The fairness
// test above only passed when its goroutine lost the race to the queue; when it
// won, the third acquire queued behind it and nothing ever scheduled it.
func TestShellSchedulerAdmitsARunnableRequestBehindABlockedOne(t *testing.T) {
	s := NewShellScheduler(ShellSchedulerConfig{Global: 2, User: 1, Session: 1, Queue: 3})
	first, err := s.acquire(context.Background(), "alice", "one")
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if release, err := s.acquire(context.Background(), "alice", "two"); err == nil {
			release()
		}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		queued := len(s.queue)
		s.mu.Unlock()
		if queued == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the same user's second request never queued")
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	third, err := s.acquire(ctx, "bob", "three")
	if err != nil {
		t.Fatalf("a runnable request waited behind a blocked one: %v", err)
	}
	third()
	first()
	<-done
}

func TestShellSchedulerQueueFullAndCancellation(t *testing.T) {
	s := NewShellScheduler(ShellSchedulerConfig{Global: 1, User: 1, Session: 1, Queue: 1})
	first, err := s.acquire(context.Background(), "alice", "one")
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	go func() {
		_, err := s.acquire(ctx, "alice", "one")
		waiting <- err
	}()
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		queued := len(s.queue)
		s.mu.Unlock()
		if queued == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("request did not enter the queue")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := s.acquire(context.Background(), "bob", "two"); !errors.Is(err, ErrShellQueueFull) {
		t.Fatalf("queue overflow = %v, want ErrShellQueueFull", err)
	}
	cancel()
	if err := <-waiting; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled queue request = %v, want context.Canceled", err)
	}
	first()
	next, err := s.acquire(context.Background(), "bob", "two")
	if err != nil {
		t.Fatal(err)
	}
	next()
}

func TestShellSchedulerSessionLimit(t *testing.T) {
	s := NewShellScheduler(ShellSchedulerConfig{Global: 3, User: 3, Session: 1, Queue: 2})
	first, err := s.acquire(context.Background(), "alice", "same")
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	other, err := s.acquire(context.Background(), "alice", "other")
	if err != nil {
		t.Fatal(err)
	}
	other()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.acquire(ctx, "alice", "same"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("session wait = %v, want deadline", err)
	}
}

func TestBashQueuedTaskStartsOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash process fixture requires a Unix shell")
	}
	scheduler := NewShellScheduler(ShellSchedulerConfig{Global: 1, User: 1, Session: 1, Queue: 2})
	cwd := t.TempDir()
	newRunner := func(session string) *ShellJobRunner {
		r, err := NewShellJobRunner(context.Background(), filepath.Join(cwd, session), ShellJobHooks{}, ShellJobOptions{Scheduler: scheduler, Owner: "alice", Session: session})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.Close)
		return r
	}
	firstRunner, secondRunner := newRunner("one"), newRunner("two")
	firstBash := &Bash{Cwd: cwd, Jobs: firstRunner}
	secondBash := &Bash{Cwd: cwd, Jobs: secondRunner}
	firstResult, err := firstBash.Execute(context.Background(), json.RawMessage(`{"command":"printf first >> first.txt; sleep 0.1","run_in_background":true}`))
	if err != nil {
		t.Fatal(err)
	}
	// A background command asks for its slot on a goroutine of its own, after
	// the call that submitted it has returned. Until the first one has it,
	// the second can take it instead and run first: under load that happened
	// (on Linux, where starting a command is slower, about one run in
	// twenty), and the second finished before the first had written
	// anything. The test is about a command that waits behind a running
	// one, so the first has to be running before the second is submitted.
	firstID := firstResult.Details.(BashDetails).TaskID
	for held := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		record, err := firstRunner.Get(firstID)
		if err != nil {
			t.Fatal(err)
		}
		if record.Status == "running" {
			break
		}
		if record.Status != "queued" || time.Now().After(held) {
			t.Fatalf("the first command never got its slot: %+v", record)
		}
	}
	result, err := secondBash.Execute(context.Background(), json.RawMessage(`{"command":"printf second >> second.txt","run_in_background":true}`))
	if err != nil {
		t.Fatal(err)
	}
	details := result.Details.(BashDetails)
	if details.Status != "queued" {
		t.Fatalf("second command status = %q, want queued", details.Status)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		record, err := secondRunner.Get(details.TaskID)
		if err != nil {
			t.Fatal(err)
		}
		if record.Status != "running" && record.Status != "queued" {
			if record.Status != "completed" {
				t.Fatalf("second command failed: %+v", record)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, name := range []string{"first.txt", "second.txt"} {
		data, err := os.ReadFile(filepath.Join(cwd, name))
		if err != nil || string(data) != name[:len(name)-4] {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
}

func TestBashBackgroundReceiptWhileWaitingForSlot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("managed shell task fixture requires a Unix shell")
	}
	for _, tc := range []struct{ name, args string }{
		{"direct", `{"command":"printf executed","run_in_background":true}`},
		{"yield", `{"command":"printf executed","yield_after":0.001}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheduler := NewShellScheduler(ShellSchedulerConfig{Global: 1})
			release, err := scheduler.acquire(context.Background(), "alice", "other-session")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			events := make(chan ShellJobRecord, 3)
			publish := func(r ShellJobRecord) { events <- r }
			runner, err := NewShellJobRunner(context.Background(), t.TempDir(),
				ShellJobHooks{OnQueued: publish, OnStart: publish, OnComplete: publish}, ShellJobOptions{Scheduler: scheduler})
			if err != nil {
				t.Fatal(err)
			}
			defer runner.Close()
			bash := &Bash{Cwd: t.TempDir(), Jobs: runner}
			result, err := bash.Execute(context.Background(), json.RawMessage(tc.args))
			if err != nil {
				t.Fatal(err)
			}
			receipt, ok := result.Details.(BashDetails)
			if !ok || !receipt.Background || receipt.Status != "queued" || receipt.TaskID == "" {
				t.Fatalf("missing queued background receipt: %+v", result)
			}
			queued := awaitRecord(t, events, "queued")
			if queued.TaskID != receipt.TaskID || queued.Status != "queued" || runner.InFlight() != 1 {
				t.Fatalf("queue state: %+v, in flight %d", queued, runner.InFlight())
			}
			out, err := runner.Output(receipt.TaskID, 0, 1024)
			if err != nil || out.EOF || out.Output != "" {
				t.Fatalf("output while queued: %+v, %v", out, err)
			}
			release()
			for _, status := range []string{"running", "completed"} {
				event := awaitRecord(t, events, status)
				if event.TaskID != receipt.TaskID || event.Status != status {
					t.Fatalf("want %s for %s, got %+v", status, receipt.TaskID, event)
				}
			}
			out, err = runner.Output(receipt.TaskID, 0, 1024)
			if err != nil || !out.EOF || out.Output != "executed" || runner.InFlight() != 0 {
				t.Fatalf("finished output: %+v, %v", out, err)
			}
		})
	}
}

func TestBashStopQueuedTaskDoesNotExecute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Bash process fixture requires a Unix shell")
	}
	scheduler := NewShellScheduler(ShellSchedulerConfig{Global: 1, User: 1, Session: 1, Queue: 2})
	cwd := t.TempDir()
	newRunner := func(session string) *ShellJobRunner {
		r, err := NewShellJobRunner(context.Background(), filepath.Join(cwd, session), ShellJobHooks{}, ShellJobOptions{Scheduler: scheduler, Owner: "alice", Session: session})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.Close)
		return r
	}
	firstRunner, secondRunner := newRunner("one"), newRunner("two")
	firstBash := &Bash{Cwd: cwd, Jobs: firstRunner}
	if _, err := firstBash.Execute(context.Background(), json.RawMessage(`{"command":"printf first >> first.txt; sleep 0.3","run_in_background":true}`)); err != nil {
		t.Fatal(err)
	}
	secondBash := &Bash{Cwd: cwd, Jobs: secondRunner}
	result, err := secondBash.Execute(context.Background(), json.RawMessage(`{"command":"printf second >> second.txt","run_in_background":true}`))
	if err != nil {
		t.Fatal(err)
	}
	id := result.Details.(BashDetails).TaskID
	if err := secondRunner.Stop(id, "cancel queued test"); err != nil {
		t.Fatal(err)
	}
	record, err := secondRunner.Get(id)
	if err != nil || record.Status != "cancelled" {
		t.Fatalf("queued cancellation = %+v, %v", record, err)
	}
	if _, err := os.Stat(filepath.Join(cwd, "second.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled queued command executed: %v", err)
	}
}
