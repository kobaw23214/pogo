package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func envOf(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// The server's scheduler for foreground commands: four at once for an
// account (and for a conversation), sixteen for the server, 0 for no limit,
// and a value that cannot be read keeps the default.
func TestCommandSchedulerLimits(t *testing.T) {
	for _, c := range []struct {
		vars            map[string]string
		account, server int
	}{
		{nil, 4, 16},
		{map[string]string{EnvCommandAccountConcurrency: "2", EnvCommandConcurrency: "6"}, 2, 6},
		{map[string]string{EnvCommandAccountConcurrency: "0", EnvCommandConcurrency: "0"}, noCommandLimit, noCommandLimit},
		{map[string]string{EnvCommandAccountConcurrency: "many", EnvCommandConcurrency: "-1"}, 4, 16},
	} {
		s := NewCommandScheduler(envOf(c.vars))
		if s.cfg.User != c.account || s.cfg.Session != c.account || s.cfg.Global != c.server || s.cfg.Queue != commandQueue {
			t.Errorf("%v: %+v, want account %d, server %d", c.vars, s.cfg, c.account, c.server)
		}
	}
}

// A command takes a slot when there is one; when there is none it says which
// limit it is waiting on, waits in turn, and says when it started. Another
// account's commands do not wait on this one's.
func TestACommandWaitsForASlotAndSaysWhy(t *testing.T) {
	scheduler := NewCommandScheduler(envOf(map[string]string{EnvCommandAccountConcurrency: "1", EnvCommandConcurrency: "2"}))
	slots := func(owner, session string) *CommandSlots {
		return &CommandSlots{Scheduler: scheduler, Owner: owner, Session: session}
	}
	var none *CommandSlots
	if release, err := none.take(context.Background(), nil); err != nil || release == nil {
		t.Fatalf("with no scheduler: %v", err)
	}
	first, err := slots("alice", "s1").take(context.Background(), func(Partial) { t.Error("the first command waited") })
	if err != nil {
		t.Fatal(err)
	}
	// Another account has room of its own.
	bob, err := slots("bob", "s9").take(context.Background(), func(Partial) { t.Error("another account's command waited") })
	if err != nil {
		t.Fatal(err)
	}
	waits := map[string]string{
		"alice-other-conversation": "this account already has 1 commands running",
		"alice-same-conversation":  "this conversation already has 1 commands running",
	}
	var wg sync.WaitGroup
	lines := map[string][]string{}
	var mu sync.Mutex
	for name, session := range map[string]string{"alice-other-conversation": "s2", "alice-same-conversation": "s1"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := slots("alice", session).take(context.Background(), func(p Partial) {
				mu.Lock()
				lines[name] = append(lines[name], p.Text)
				mu.Unlock()
			})
			if err != nil {
				t.Errorf("%s: %v", name, err)
				return
			}
			time.Sleep(20 * time.Millisecond)
			release()
		}()
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	for name, want := range waits {
		if len(lines[name]) != 1 || !strings.Contains(lines[name][0], want) || !strings.Contains(lines[name][0], "starts as soon as") {
			t.Errorf("%s said %q, want one line with %q", name, lines[name], want)
		}
	}
	mu.Unlock()
	first()
	bob()
	wg.Wait()
	for name := range waits {
		if len(lines[name]) != 2 || !strings.HasPrefix(lines[name][1], "[started after waiting ") {
			t.Errorf("%s: %q, want a line when it started", name, lines[name])
		}
	}
	// The server's own limit, once every account has room.
	a, _ := slots("a", "1").take(context.Background(), nil)
	b, _ := slots("b", "1").take(context.Background(), nil)
	var said string
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := slots("c", "1").take(ctx, func(p Partial) { said = p.Text }); err == nil || !strings.Contains(said, "the server already has 2 commands running") {
		t.Errorf("at the server's limit: %v, said %q", err, said)
	}
	a()
	b()
}

// Stopping the run stops the wait and leaves no slot taken; a queue that is
// full refuses rather than grows.
func TestAWaitCanBeStoppedAndTheQueueIsBounded(t *testing.T) {
	scheduler := NewShellScheduler(ShellSchedulerConfig{Global: 1, User: 1, Session: 1, Queue: 1})
	slots := &CommandSlots{Scheduler: scheduler, Owner: "alice", Session: "s1"}
	held, err := slots.take(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() {
		_, err := slots.take(ctx, nil)
		stopped <- err
	}()
	time.Sleep(30 * time.Millisecond)
	// The one waiting fills the queue of one.
	if _, err := slots.take(context.Background(), nil); !errors.Is(err, ErrCommandQueueFull) {
		t.Errorf("past a full queue: %v", err)
	}
	cancel()
	if err := <-stopped; err == nil || !strings.Contains(err.Error(), "stopped while waiting") {
		t.Errorf("a stopped wait: %v", err)
	}
	held()
	if release, ok := scheduler.tryAcquire("alice", "s1"); !ok {
		t.Error("a stopped wait left its slot taken")
	} else {
		release()
	}
}

// Through the bash tool: a command of the same account waits for the one
// running, its wait does not count against its own time limit, and what it
// prints is its own — the waiting lines are live output only.
func TestTheBashToolWaitsForItsAccountsSlot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a Unix shell")
	}
	scheduler := NewCommandScheduler(envOf(map[string]string{EnvCommandAccountConcurrency: "1"}))
	cwd := t.TempDir()
	bash := func(session string) *Bash {
		return &Bash{Cwd: cwd, SpillDir: t.TempDir(), Slots: &CommandSlots{Scheduler: scheduler, Owner: "alice", Session: session}}
	}
	run := func(b *Bash, command string, timeout float64, onPartial func(Partial)) (Result, error) {
		raw, _ := json.Marshal(map[string]any{"command": command, "timeout": timeout})
		// Bounded: a slot that is never given back fails here, not by hanging.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return b.ExecuteStreaming(ctx, raw, onPartial)
	}
	type finished struct {
		at   time.Time
		text string
		err  error
	}
	firstDone := make(chan finished, 1)
	go func() {
		res, err := run(bash("s1"), `sleep 0.6; echo first`, 10, nil)
		firstDone <- finished{time.Now(), res.Text, err}
	}()
	time.Sleep(100 * time.Millisecond)
	var live []string
	res, err := run(bash("s2"), `echo second`, 0.4, func(p Partial) { live = append(live, p.Text) })
	secondAt := time.Now()
	first := <-firstDone
	if first.err != nil || !strings.Contains(first.text, "first") {
		t.Fatalf("the first command: %v %q", first.err, first.text)
	}
	if err != nil || strings.TrimSpace(res.Text) != "second" {
		t.Fatalf("the second command, limited to 0.4 s but waiting about 0.5 s first: %v %q", err, res.Text)
	}
	if secondAt.Before(first.at) {
		t.Error("the second command finished before the first: it did not wait")
	}
	if len(live) == 0 || !strings.Contains(live[0], "this account already has 1 commands running") {
		t.Errorf("the second command's live output: %q", live)
	}
}

// A background command keeps its own scheduler and takes no foreground slot;
// a foreground command the runner takes over at its time limit gives its slot
// back as it becomes a background job.
func TestBackgroundCommandsHoldNoForegroundSlot(t *testing.T) {
	f := newHandoffFixture(t, 150*time.Millisecond)
	scheduler := NewCommandScheduler(envOf(map[string]string{EnvCommandAccountConcurrency: "1"}))
	f.bash.Slots = &CommandSlots{Scheduler: scheduler, Owner: "alice", Session: "s1"}
	raw, _ := json.Marshal(map[string]any{"command": `while [ ! -f release ]; do sleep 0.01; done`, "run_in_background": true})
	if _, err := f.bash.ExecuteStreaming(context.Background(), raw, nil); err != nil {
		t.Fatal(err)
	}
	if release, ok := scheduler.tryAcquire("alice", "s1"); !ok {
		t.Error("a background command holds a foreground slot")
	} else {
		release()
	}
	// Foreground, still running at its 150 ms limit: handed over.
	result, err := f.run(t, waitsForRelease, nil)
	if err != nil {
		t.Fatal(err)
	}
	if details, _ := result.Details.(BashDetails); !details.Background {
		t.Fatalf("expected a handover, got %+v", result)
	}
	if release, ok := scheduler.tryAcquire("alice", "s1"); !ok {
		t.Error("a command handed over to the background kept its foreground slot")
	} else {
		release()
	}
	f.release(t)
	awaitRecord(t, f.completed, "a job's completion")
}

// A declared tool's command waits for its slot like the bash tool's.
func TestADeclaredToolWaitsForItsSlot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a Unix shell")
	}
	loaded, _, diags := LoadSynthTools([]SynthSource{writeManifest(t, "files", catTool)})
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("declared\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scheduler := NewCommandScheduler(envOf(map[string]string{EnvCommandAccountConcurrency: "1"}))
	slots := &CommandSlots{Scheduler: scheduler, Owner: "alice", Session: "s1"}
	tool, ok := New(Options{Cwd: cwd, Synth: loaded, CommandSlots: slots}).Get("peek")
	if !ok {
		t.Fatal("the declared tool is not registered")
	}
	held, err := slots.take(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() {
		res, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"a.txt"}`))
		if err != nil {
			done <- err.Error()
			return
		}
		done <- res.Text
	}()
	select {
	case out := <-done:
		t.Fatalf("the declared tool ran while the account's slot was taken: %q", out)
	case <-time.After(150 * time.Millisecond):
	}
	held()
	if out := <-done; !strings.Contains(out, "declared") {
		t.Errorf("after the slot came free: %q", out)
	}
}

// The bash tool takes the session's slots however the registry builds it:
// with every built-in, or with a definition that withholds it for now and
// enables it later (the host keeps that instance, HostNativeTool).
func TestBashGetsTheSlotsWhicheverWayItIsBuilt(t *testing.T) {
	slots := &CommandSlots{Scheduler: NewCommandScheduler(envOf(nil)), Owner: "alice", Session: "s1"}
	withheld := []string{"read"}
	for name, o := range map[string]Options{
		"every built-in":        {Cwd: t.TempDir(), CommandSlots: slots},
		"bash withheld for now": {Cwd: t.TempDir(), CommandSlots: slots, Enabled: &withheld},
	} {
		r := New(o)
		instances := map[string]Tool{}
		if tool, ok := r.Get("bash"); ok {
			instances["registered"] = tool
		}
		if tool, ok := r.HostNativeTool("bash"); ok {
			instances["kept by the host"] = tool
		}
		if len(instances) == 0 {
			t.Fatalf("%s: no bash tool at all", name)
		}
		for which, tool := range instances {
			if b, ok := tool.(*Bash); !ok || b.Slots != slots {
				t.Errorf("%s, %s: the bash tool takes no slots: %#v", name, which, tool)
			}
		}
	}
}
