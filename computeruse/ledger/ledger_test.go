package ledger

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

var (
	a = Device{"deviceA", "userA", strings.Repeat("a", 64)}
	b = Device{"deviceB", "userB", strings.Repeat("b", 64)}
)

func openStore(t *testing.T, path string, devices ...Device) *Store {
	t.Helper()
	s, err := Open(path)
	must(t, err)
	t.Cleanup(func() { must(t, s.Close()) })
	for _, d := range devices {
		must(t, s.Register(d))
	}
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func denied(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("unexpected success")
	}
}

func next(t *testing.T, s *Store, d Device, write bool, want int64) {
	t.Helper()
	f, err := s.NextFence(d.Principal, d.ID, write)
	must(t, err)
	if f != want {
		t.Fatalf("fence = %d, want %d", f, want)
	}
}

func TestBindingAndRevocation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	s := openStore(t, path, a, a, b)
	for _, d := range []Device{
		{a.ID, b.Principal, a.Fingerprint},
		{a.ID, a.Principal, strings.Repeat("c", 64)},
		{"new", b.Principal, b.Fingerprint},
		{"", a.Principal, strings.Repeat("c", 64)},
		{"new", "user@local", strings.Repeat("c", 64)},
		{"new", a.Principal, strings.Repeat("C", 64)},
		{"new", a.Principal, "invalid"},
	} {
		denied(t, s.Register(d))
	}
	got, err := s.Authenticate(a.Fingerprint)
	must(t, err)
	if got != a {
		t.Fatal("binding changed")
	}
	denied(t, s.Revoke(b.Principal, a.ID))
	next(t, s, a, true, 1)
	must(t, s.Begin(a.Principal, a.ID, "run", "action", 1))
	must(t, s.Revoke(a.Principal, a.ID))
	must(t, s.Close())
	s = openStore(t, path)
	must(t, s.Revoke(a.Principal, a.ID))
	denied(t, s.Register(a))
	denied(t, s.Register(Device{"other", a.Principal, a.Fingerprint}))
	_, err = s.Authenticate(a.Fingerprint)
	denied(t, err)
	_, err = s.NextFence(a.Principal, a.ID, false)
	denied(t, err)
	denied(t, s.Begin(a.Principal, a.ID, "run", "other", 1))
	denied(t, s.Finish(a.Principal, a.ID, "action", "verified", "ui_state"))
	_, err = s.Lookup(a.Principal, a.ID, "action")
	denied(t, err)
	for principal, want := range map[string][]Device{a.Principal: {}, b.Principal: {b}} {
		list, err := s.List(principal)
		must(t, err)
		if !slices.Equal(list, want) {
			t.Fatal("device listing is not scoped")
		}
	}
}

func TestPendingCrashAndReconciliation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "ledger #1.sqlite")
	s := openStore(t, path, a, b)
	next(t, s, a, true, 1)
	next(t, s, b, true, 1)
	must(t, s.Begin(a.Principal, a.ID, "runA", "action", 1))
	receipt := Receipt{ActionID: "action", Run: "runA", Status: "pending", Fence: 1}
	check := func() {
		t.Helper()
		r, err := s.Lookup(a.Principal, a.ID, "action")
		must(t, err)
		if r != receipt {
			t.Fatalf("unexpected receipt: %+v", r)
		}
		blocked, err := s.Unresolved(a.Principal, a.ID)
		must(t, err)
		if !slices.Equal(blocked, []Receipt{receipt}) {
			t.Fatalf("unresolved: %+v", blocked)
		}
		if f, err := s.NextFence(a.Principal, a.ID, true); !errors.Is(err, ErrUnresolved) || f != 0 {
			t.Fatalf("write permitted: %d, %v", f, err)
		}
		if !errors.Is(s.Begin(a.Principal, a.ID, "runA", "next", 1), ErrUnresolved) {
			t.Fatal("new action not blocked")
		}
	}
	check()
	must(t, s.Close())
	s = openStore(t, path, a, b)
	receipt.Status = "unknown"
	check()
	denied(t, s.Begin(b.Principal, b.ID, "runB", "stale", 1)) // no lease survives restart
	next(t, s, b, true, 2)
	denied(t, s.Begin(b.Principal, b.ID, "runB", "action", 2))
	must(t, s.Begin(b.Principal, b.ID, "runB", "other", 2))
	next(t, s, a, false, 2)
	must(t, s.Finish(a.Principal, a.ID, "action", "dispatched", ""))
	receipt.Status = "dispatched"
	denied(t, s.Finish(a.Principal, a.ID, "action", "not_executed", ""))
	check()
	must(t, s.Finish(a.Principal, a.ID, "action", "verified", "application_receipt"))
	denied(t, s.Begin(a.Principal, a.ID, "runA", "new", 2)) // read-only fence
	next(t, s, a, true, 3)
	denied(t, s.Begin(a.Principal, a.ID, "runA", "new", 1))
	denied(t, s.Begin(a.Principal, a.ID, "runA", "action", 3))
	must(t, s.Close())
	s = openStore(t, path)
	r, err := s.Lookup(a.Principal, a.ID, "action")
	must(t, err)
	if r.Status != "verified" || r.Evidence != "application_receipt" || r.Fence != 1 {
		t.Fatalf("bad reconciliation: %+v", r)
	}
	next(t, s, a, true, 4)
}

func TestReceiptOwnershipAndTerminalState(t *testing.T) {
	s := openStore(t, ":memory:", a, b)
	next(t, s, a, true, 1)
	next(t, s, b, true, 1)
	_, err := s.NextFence(b.Principal, a.ID, true)
	denied(t, err)
	denied(t, s.Begin(a.Principal, b.ID, "runA", "action", 1))
	denied(t, s.Begin(a.Principal, a.ID, "runA", "action", 2))
	denied(t, s.Begin(a.Principal, a.ID, "runA", "action", 0))
	must(t, s.Begin(a.Principal, a.ID, "runA", "action", 1))
	for _, d := range []Device{b, {a.ID, b.Principal, ""}, {b.ID, a.Principal, ""}} {
		_, err := s.Lookup(d.Principal, d.ID, "action")
		denied(t, err)
		denied(t, s.Finish(d.Principal, d.ID, "action", "not_executed", ""))
		if blocked, _ := s.Unresolved(d.Principal, d.ID); len(blocked) != 0 {
			t.Fatal("receipt disclosed")
		}
	}
	for _, pair := range [][2]string{{"pending", ""}, {"verified", ""}, {"verified", "private text"}, {"unknown", "ui_state"}, {"custom", ""}} {
		denied(t, s.Finish(a.Principal, a.ID, "action", pair[0], pair[1]))
	}
	must(t, s.Finish(a.Principal, a.ID, "action", "unknown", ""))
	must(t, s.Finish(a.Principal, a.ID, "action", "not_executed", ""))
	must(t, s.Finish(a.Principal, a.ID, "action", "not_executed", ""))
	denied(t, s.Finish(a.Principal, a.ID, "action", "verified", "ui_state"))
	must(t, s.Begin(a.Principal, a.ID, "runA", "second", 1))
	must(t, s.Finish(a.Principal, a.ID, "second", "verified", "fresh_observation"))
	must(t, s.Finish(a.Principal, a.ID, "second", "verified", "fresh_observation"))
	denied(t, s.Finish(a.Principal, a.ID, "second", "verified", "ui_state"))
	denied(t, s.Finish(a.Principal, a.ID, "second", "unknown", ""))
	denied(t, s.Finish(a.Principal, a.ID, "second", "not_executed", ""))
	blocked, err := s.Unresolved(a.Principal, a.ID)
	must(t, err)
	if len(blocked) > 0 {
		t.Fatalf("unexpected unresolved: %+v", blocked)
	}
}

func TestConcurrentFencesAndBegin(t *testing.T) {
	const count = 32
	s := openStore(t, ":memory:", a)
	fences := make([]int64, count)
	var wg sync.WaitGroup
	for i := range count {
		wg.Go(func() {
			f, err := s.NextFence(a.Principal, a.ID, true)
			if err != nil {
				t.Error(err)
			}
			fences[i] = f
		})
	}
	wg.Wait()
	slices.Sort(fences)
	for i, f := range fences {
		if f != int64(i+1) {
			t.Fatalf("gap or duplicate: %v", fences)
		}
	}
	for i := range count {
		wg.Go(func() {
			err := s.Begin(a.Principal, a.ID, "run", fmt.Sprintf("action_%d", i), count)
			if err != nil && !errors.Is(err, ErrUnresolved) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	blocked, err := s.Unresolved(a.Principal, a.ID)
	must(t, err)
	if len(blocked) != 1 {
		t.Fatalf("got %d pending actions", len(blocked))
	}
}

func TestOpenPrivateAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "private", "devices.sqlite")
	s := openStore(t, path, a)
	if runtime.GOOS != "windows" {
		for _, name := range []string{filepath.Dir(path), path, path + "-wal", path + "-shm"} {
			info, err := os.Stat(name)
			must(t, err)
			if info.Mode().Perm()&077 != 0 {
				t.Fatalf("not private: %s %s", name, info.Mode())
			}
		}
		link := filepath.Join(dir, "link")
		must(t, os.Symlink(path, link))
		_, err := Open(link)
		denied(t, err)
	}
	_, err := s.db.Exec("UPDATE devices SET fence=?", maxFence-1)
	must(t, err)
	next(t, s, a, true, maxFence)
	_, err = s.NextFence(a.Principal, a.ID, true)
	denied(t, err)
	_, err = s.db.Exec("PRAGMA user_version=999")
	must(t, err)
	must(t, s.Close())
	for _, p := range []string{"", dir, "file::memory:", path} {
		store, err := Open(p)
		if err == nil {
			store.Close()
			t.Fatalf("accepted invalid path or incompatible version: %s", p)
		}
	}
}

func TestRunBindingSurvivesReconciliationAndRestart(t *testing.T) {
	other := Device{"other", a.Principal, strings.Repeat("d", 64)}
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	s := openStore(t, path, a, other, b)
	reserve := func(d Device, run string, write bool, want int64, fail error) {
		t.Helper()
		f, err := s.ReserveRun(d.Principal, d.ID, run, write)
		if !errors.Is(err, fail) || f != want {
			t.Fatalf("reserve %s %s: got %d %v, want %d %v", d.ID, run, f, err, want, fail)
		}
	}
	reserve(a, "", true, 0, errInvalid)
	reserve(a, "run1", true, 1, nil)
	if !errors.Is(s.Begin(a.Principal, a.ID, "run2", "act", 1), ErrRunBound) {
		t.Fatal("wrong run used a valid fence")
	}
	must(t, s.Begin(a.Principal, a.ID, "run1", "act", 1))
	must(t, s.Close())
	s = openStore(t, path)
	reserve(other, "run1", true, 0, ErrRunBound)
	reserve(other, "run1", false, 0, ErrRunBound)
	reserve(a, "run1", true, 0, ErrUnresolved)
	reserve(a, "run1", false, 2, nil)
	reserve(b, "run1", true, 1, nil) // different principal
	next(t, s, other, true, 1)
	if !errors.Is(s.Begin(other.Principal, other.ID, "run1", "replay", 1), ErrRunBound) {
		t.Fatal("standalone fence bypassed a recorded target")
	}
	must(t, s.Finish(a.Principal, a.ID, "act", "verified", "fresh_observation"))
	reserve(a, "run1", true, 3, nil)
	denied(t, s.Begin(a.Principal, a.ID, "run1", "act2", 1))
	must(t, s.Begin(a.Principal, a.ID, "run1", "act2", 3))
	must(t, s.Finish(a.Principal, a.ID, "act2", "not_executed", ""))
	reserve(a, "run2", false, 4, nil)
	reserve(other, "run2", true, 0, ErrRunBound) // read leases also bind
	must(t, s.Revoke(a.Principal, a.ID))
	must(t, s.Close())
	s = openStore(t, path)
	reserve(other, "run1", true, 0, ErrRunBound)
	reserve(other, "run2", false, 0, ErrRunBound)
	reserve(other, "run3", true, 2, nil)
}

func TestReserveRunAtomicity(t *testing.T) {
	other := Device{"other", a.Principal, strings.Repeat("d", 64)}
	s := openStore(t, ":memory:", a, other)
	// Force a failure between inserting the binding and committing the fence.
	_, err := s.db.Exec(`CREATE TRIGGER fail_fence BEFORE UPDATE OF fence ON devices
		BEGIN SELECT RAISE(ABORT,'injected failure'); END`)
	must(t, err)
	if f, err := s.ReserveRun(a.Principal, a.ID, "run1", true); err == nil || f != 0 {
		t.Fatalf("failed reservation returned %d %v", f, err)
	}
	_, err = s.db.Exec("DROP TRIGGER fail_fence")
	must(t, err)
	if f, err := s.ReserveRun(other.Principal, other.ID, "run1", true); err != nil || f != 1 {
		t.Fatalf("rolled back binding still took effect: %d %v", f, err)
	}
	type result struct {
		id    string
		fence int64
		err   error
	}
	done := make(chan result, 2)
	for _, d := range []Device{a, other} {
		go func() {
			f, err := s.ReserveRun(d.Principal, d.ID, "run2", true)
			done <- result{d.ID, f, err}
		}()
	}
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, ErrRunBound) || loser.fence != 0 {
		t.Fatalf("expected exactly one winner: %+v %+v", winner, loser)
	}
	must(t, s.Begin(a.Principal, winner.id, "run2", "bound", winner.fence))
}

func TestOpenLeavesOtherFilesUntouched(t *testing.T) {
	dir := t.TempDir()
	check := func(path string, files ...string) {
		t.Helper()
		for _, name := range files {
			t.Run(filepath.Base(name), func(t *testing.T) {
				before, err := os.Stat(name)
				must(t, err)
				content, err := os.ReadFile(name)
				must(t, err)
				if s, err := Open(path); err == nil {
					s.Close()
					t.Fatal("unrelated database opened as ledger")
				}
				after, err := os.Stat(name)
				must(t, err)
				got, err := os.ReadFile(name)
				must(t, err)
				if before.Mode() != after.Mode() || !bytes.Equal(content, got) {
					t.Fatal("open changed an unrelated file")
				}
			})
		}
	}
	for _, mode := range []os.FileMode{0600, 0644} {
		path := filepath.Join(dir, fmt.Sprintf("existing-%o.sqlite", mode))
		db, err := sql.Open("sqlite", path)
		must(t, err)
		_, err = db.Exec("CREATE TABLE unrelated(id INTEGER)")
		must(t, err)
		must(t, db.Close())
		must(t, os.Chmod(path, mode))
		check(path, path)
	}
	path := filepath.Join(dir, "foreign")
	must(t, os.WriteFile(path, []byte("ordinary file"), 0644))
	must(t, os.WriteFile(path+"-wal", []byte("separate file"), 0644))
	check(path, path, path+"-wal")
	must(t, os.Chmod(path, 0600))
	must(t, os.Chmod(path+"-wal", 0600))
	check(path, path, path+"-wal")
	must(t, os.Remove(path))
	check(path, path+"-wal")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created ledger alongside orphaned sidecar")
	}
}

func TestConnectedRunArchivesWithoutConfirming(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.sqlite")
	s := openStore(t, path, a)
	// Reproduce the v1 index and a lost response, then upgrade in place.
	_, err := s.db.Exec("DROP INDEX one_unresolved_per_run; DROP INDEX one_pending_per_device; CREATE UNIQUE INDEX one_unresolved_per_device ON actions(device) WHERE " + unresolved)
	must(t, err)
	f, err := s.ReserveRun(a.Principal, a.ID, "old", true)
	must(t, err)
	must(t, s.Begin(a.Principal, a.ID, "old", "original", f))
	if _, err := s.ReserveConnectedRun(a.Principal, a.ID, "fresh", true); !errors.Is(err, ErrUnresolved) {
		t.Fatalf("pending operation did not block overlapping run: %v", err)
	}
	must(t, s.Close())
	s = openStore(t, path)
	reserve := func(run string, want error) int64 {
		t.Helper()
		f, err := s.ReserveConnectedRun(a.Principal, a.ID, run, true)
		if !errors.Is(err, want) {
			t.Fatalf("run %s: %v, want %v", run, err, want)
		}
		return f
	}
	reserve("old", ErrUnresolved)
	f = reserve("fresh", nil)
	denied(t, s.Begin(a.Principal, a.ID, "fresh", "original", f))
	must(t, s.Begin(a.Principal, a.ID, "fresh", "second", f))
	must(t, s.Finish(a.Principal, a.ID, "second", "dispatched", ""))
	denied(t, s.Begin(a.Principal, a.ID, "fresh", "would-retry", f))
	reserve("fresh", ErrUnresolved)
	if _, err := s.ReserveRun(a.Principal, a.ID, "legacy", true); !errors.Is(err, ErrUnresolved) {
		t.Fatalf("legacy client changed: %v", err)
	}
	must(t, s.Close())
	s = openStore(t, path)
	reserve("fresh", ErrUnresolved)
	f = reserve("another", nil)
	must(t, s.Begin(a.Principal, a.ID, "another", "third", f))
	must(t, s.Finish(a.Principal, a.ID, "third", "verified", "ui_state"))
	for id, want := range map[string]string{"original": "unknown", "second": "dispatched", "third": "verified"} {
		r, err := s.Lookup(a.Principal, a.ID, id)
		must(t, err)
		if r.Status != want {
			t.Fatalf("rewrote receipt: %+v", r)
		}
	}
	must(t, s.Finish(a.Principal, a.ID, "original", "verified", "fresh_observation"))
	left, err := s.Unresolved(a.Principal, a.ID)
	must(t, err)
	if len(left) != 1 || left[0].ActionID != "second" {
		t.Fatal(left)
	}
}
