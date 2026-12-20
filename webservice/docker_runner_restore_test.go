package webservice

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDataIsReplaced(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	dir := d.setData(r, rec, someData)
	when := time.Date(2020, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(dir, "app.db"), when, when); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "a-b"), os.ModeSetuid|os.ModeSetgid|0700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	_, _, _, _, data := r.names(rec)
	volume := r.backupVolume(rec, "bk_1")
	for name, now := range map[string]map[string]string{
		"other data":  {"app.db": "of now", "a": "was a directory", "a-b": "→ app.db", "more/of/it": "x", ".tmp/tomcat/x": "y", ".pogo-restore-old/new/x": "left"},
		"none":        {},
		"the same":    someDataBackedUp(),
		"one by one":  {"app.db/x": "is a directory", ".hidden": "is a file", "new": "moving", "old": "y", "moving": "z"},
		"no volume":   nil,
		"a container": {"x": "y"},
	} {
		d.setData(r, rec, now)
		if now == nil {
			d.mu.Lock()
			delete(d.volumes, data)
			d.mu.Unlock()
			if err := os.RemoveAll(d.volumeDir(data)); err != nil {
				t.Fatal(err)
			}
		}
		if name == "a container" { // that has ended
			c := d.service(r, rec, nil)
			c.kill()
		}
		if err := r.RestoreData(ctx, rec, "bk_1"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// What lays it out does not change the backup; what puts it in place has
		// nothing but the data.
		if _, capabilities, mounts := d.helperDoing(r.dataBase(rec)+"-data-help", "stage"); !slices.Equal(capabilities, []string{"CHOWN", "DAC_OVERRIDE", "FOWNER"}) || !slices.Equal(mounts, []string{data + ":/data:rw", volume + ":/out:ro"}) {
			t.Errorf("%s: %q %q", name, capabilities, mounts)
		}
		if capabilities, mounts := d.helperOf(r.dataBase(rec) + "-data-help"); !slices.Equal(capabilities, []string{"DAC_OVERRIDE", "FOWNER"}) || !slices.Equal(mounts, []string{data + ":/data:rw"}) {
			t.Errorf("%s: %q %q", name, capabilities, mounts)
		}
		if got := treeOf(t, dir); !maps.Equal(got, someDataBackedUp()) {
			t.Errorf("%s: %q", name, got)
		}
		if !matchLabels(d.volumes[data].labels, r.labels(rec, false)) {
			t.Errorf("%s: %v", name, d.volumes[data].labels)
		}
		if info, err := os.Stat(filepath.Join(dir, "app.db")); err != nil || !info.ModTime().Equal(when) || info.Mode() != 0644 {
			t.Errorf("%s: %v %v", name, info, err)
		}
		if info, err := os.Stat(filepath.Join(dir, "a-b")); err != nil || info.Mode() != 0755 {
			t.Errorf("%s: %v %v", name, info, err)
		}
		containers, volumes := d.helped(r, rec)
		if len(containers) > 0 || !slices.Equal(volumes, []string{volume}) || !slices.Equal(backupRecords(t, r), []string{volume + ".json"}) || r.dataReplaced(data) {
			t.Errorf("%s: %q %q %q", name, containers, volumes, backupRecords(t, r))
		}
	}
}

// What is refused leaves the data as it was.
func TestRestoreIsRefused(t *testing.T) {
	rec, ctx := dataRecord("service-one"), context.Background()
	now := map[string]string{"of": "now"}
	for name, tc := range map[string]struct {
		prepare   func(t *testing.T, d *dataDocker, r *DockerRunner)
		id        string
		code      string
		retryable bool
		path      any
	}{
		"there is none":      {id: "bk_2", code: CodeBackupNotFound},
		"its volume is gone": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) { delete(d.volumes, r.backupVolume(rec, "bk_1")) }, code: CodeBackupNotFound},
		"its volume is another's": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) {
			d.volumes[r.backupVolume(rec, "bk_1")].labels = nil
		}, code: "PERMISSION_DENIED"},
		"the data is another's": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) { d.volumes[r.dataBase(rec)+"-data"].labels = nil }, code: "PERMISSION_DENIED"},
		"its record is damaged": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) {
			damage(t, r.backupState(r.backupVolume(rec, "bk_1")+".json"))
		}, code: CodeBackupNotFound},
		"the service runs": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) { d.service(r, rec, nil) }, code: "STOP_UNCONFIRMED", retryable: true},
		"it is being started again": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) {
			c := d.service(r, rec, nil)
			c.kill()
			c.restarting = true
		}, code: "STOP_UNCONFIRMED", retryable: true},
		"Docker would start it": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) {
			c := d.service(r, rec, nil)
			c.kill()
			c.policy = "unless-stopped"
		}, code: "STOP_UNCONFIRMED", retryable: true},
		"an older one runs": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) {
			old := rec
			old.Generation, old.SpecDigest = 1, "before"
			d.service(r, old, nil)
		}, code: "STOP_UNCONFIRMED", retryable: true},
		"a file was changed": {prepare: damaged(rec, func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "files/app.db"), []byte("databasE"), 0644)
		}), code: CodeBackupInvalid},
		"a file is gone":      {prepare: damaged(rec, func(dir string) error { return os.Remove(filepath.Join(dir, "files/zero")) }), code: CodeBackupInvalid},
		"a file is new":       {prepare: damaged(rec, func(dir string) error { return os.WriteFile(filepath.Join(dir, "files/more"), nil, 0644) }), code: CodeBackupInvalid},
		"a file is run now":   {prepare: damaged(rec, func(dir string) error { return os.Chmod(filepath.Join(dir, "files/app.db"), 0755) }), code: CodeBackupInvalid},
		"a directory is gone": {prepare: damaged(rec, func(dir string) error { return os.Remove(filepath.Join(dir, "files/a/empty")) }), code: CodeBackupInvalid},
		"it has no manifest":  {prepare: damaged(rec, func(dir string) error { return os.Remove(filepath.Join(dir, "manifest.json")) }), code: CodeBackupInvalid, path: "manifest.json"},
		"it has another manifest": {prepare: damaged(rec, func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"directories":[],"files":[]}`), 0644)
		}), code: CodeBackupInvalid},
		"it has no files": {prepare: damaged(rec, func(dir string) error { return os.RemoveAll(filepath.Join(dir, "files")) }), code: CodeBackupInvalid, path: "files"},
		"the disk is full": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) {
			d.edit = func(program, config string) (string, string) {
				return strings.ReplaceAll(program, "space.f_bavail * space.f_frsize", "(512 << 20) + 4096 * 5 - 1"), config
			}
		}, code: "STORAGE_LIMIT_EXCEEDED"},
		"the disk fills": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) {
			d.edit = func(program, config string) (string, string) {
				return strings.ReplaceAll(program, "size, content, most = 0, hashlib.sha256(), room()", "size, content, most = 0, hashlib.sha256(), 1"), config
			}
		}, code: "STORAGE_LIMIT_EXCEEDED"},
		"it breaks": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) {
			d.edit = func(program, config string) (string, string) {
				return strings.Replace(program, "return {'staged': True}", "raise Exception('broken')", 1), config
			}
		}, code: "RUNNER_UNAVAILABLE", retryable: true},
		"it cannot be begun": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) {
			n := 0
			d.refuse = func(call string) int {
				if strings.HasSuffix(call, "-data-help/start") {
					if n++; n == 2 {
						return 500
					}
				}
				return 0
			}
		}, code: "RUNNER_UNAVAILABLE", retryable: true},
		"Docker is not there": {prepare: func(t *testing.T, d *dataDocker, r *DockerRunner) {
			d.refuse = func(call string) int {
				if strings.HasPrefix(call, "GET /containers/json") {
					return 500
				}
				return 0
			}
		}, code: "RUNNER_UNAVAILABLE", retryable: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDataDocker(t, nil)
			r := d.runner("")
			d.setData(r, rec, someData)
			if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
				t.Fatal(err)
			}
			dir := d.setData(r, rec, now)
			if tc.prepare != nil {
				tc.prepare(t, d, r)
			}
			id := tc.id
			if id == "" {
				id = "bk_1"
			}
			err := r.RestoreData(ctx, rec, id)
			var typed *Error
			errors.As(err, &typed)
			if err == nil || !strings.HasPrefix(code(err), tc.code) || typed != nil && (typed.Retryable != tc.retryable || typed.Details["path"] != tc.path && tc.path != nil) {
				t.Errorf("%v %+v", err, typed)
			}
			if typed != nil && typed.Code == "RUNNER_UNAVAILABLE" && typed.Details["replaced"] != false {
				t.Errorf("%+v", typed)
			}
			if got := treeOf(t, dir); !maps.Equal(got, now) {
				t.Errorf("%q", got)
			}
			name, _, _, _, data := r.names(rec)
			containers, _ := d.present(name, strings.TrimSuffix(name, "-g3")+"-g1")
			if len(containers) > 0 || slices.Contains(backupRecords(t, r), r.dataBase(rec)+".restore") || r.dataReplaced(data) {
				t.Errorf("%q %q", containers, backupRecords(t, r))
			}
		})
	}
}

func damage(t *testing.T, file string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(`{"volume":`), 0600); err != nil {
		t.Fatal(err)
	}
}

func damaged(rec Record, how func(dir string) error) func(*testing.T, *dataDocker, *DockerRunner) {
	return func(t *testing.T, d *dataDocker, r *DockerRunner) {
		if err := how(d.volumeDir(r.backupVolume(rec, "bk_1"))); err != nil {
			t.Fatal(err)
		}
	}
}

// What would be more than there may be is refused before anything is done: an
// account that has too much is stopped.
func TestRestoreThatWouldBeTooMuchIsRefused(t *testing.T) {
	const kib = 1 << 10
	d := newDataDocker(t, func(o *DockerRunnerOptions) { o.DataBytesLimit, o.OwnerDataBytesLimit = 256*kib, 400*kib })
	r := d.runner("")
	ctx := context.Background()
	rec, neighbour, stranger := dataRecord("service-one"), dataRecord("service-two"), dataRecord("service-three")
	stranger.Owner = "owner-two"
	if err := os.MkdirAll(r.opts.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	save := func(rec Record) {
		t.Helper()
		rec.State = "stopped"
		if err := r.saveLaunch(rec, true); err != nil {
			t.Fatal(err)
		}
	}
	for _, rec := range []Record{rec, neighbour, stranger} {
		save(rec)
	}
	older := rec
	older.Generation, older.SpecDigest = 1, "before"
	save(older)
	d.setData(r, rec, map[string]string{"a": strings.Repeat("x", 200*kib)})
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	refused := func(what string) {
		t.Helper()
		d.called()
		err := r.RestoreData(ctx, rec, "bk_1")
		var typed *Error
		if !errors.As(err, &typed) || typed.Code != "STORAGE_LIMIT_EXCEEDED" || !strings.Contains(typed.Message, what) || typed.Details["limit"] != "data" || typed.Retryable {
			t.Errorf("%s: %v", what, err)
		}
		started := 0 // to count what is needed
		for _, call := range d.called() {
			if strings.HasSuffix(call, "-data-help/start") {
				started++
			}
		}
		if started != 1 || len(backupRecords(t, r)) != 1 {
			t.Errorf("%s: %d %q", what, started, backupRecords(t, r))
		}
	}
	// Its own data of now does not count, that of the others of the account does.
	d.setData(r, rec, map[string]string{"a": strings.Repeat("x", 250*kib)})
	d.setData(r, stranger, map[string]string{"a": strings.Repeat("x", 250*kib)})
	d.setData(r, neighbour, map[string]string{"a": strings.Repeat("x", 180*kib)})
	if err := r.RestoreData(ctx, rec, "bk_1"); err != nil {
		t.Error(err)
	}
	d.setData(r, neighbour, map[string]string{"a": strings.Repeat("x", 200*kib)})
	refused("the account would have more than 0 MiB of data")
	// More than the service may have, as it is now.
	d.setData(r, neighbour, nil)
	r.opts.DataBytesLimit = 203 * kib
	refused("the service would have more than 0 MiB of data")
	r.opts.DataBytesLimit = 204 * kib
	if err := r.RestoreData(ctx, rec, "bk_1"); err != nil {
		t.Error(err)
	}
	// What cannot be measured is not taken for nothing.
	d.mu.Lock()
	d.refuse = func(call string) int {
		if strings.Contains(call, "-meter-") && strings.HasSuffix(call, "/start") {
			return 500
		}
		return 0
	}
	d.mu.Unlock()
	if err := r.RestoreData(ctx, rec, "bk_1"); code(err) != "STORAGE_CHECK_UNAVAILABLE" {
		t.Error(err)
	}
}

// A restore that was begun is taken to its end before the service starts.
func TestServiceStartsOnlyWithWholeData(t *testing.T) {
	rec, ctx := dataRecord("service-one"), context.Background()
	old := map[string]string{"old": "data", "app.db": "of now"}
	for name, tc := range map[string]struct {
		state string
		want  map[string]string
	}{"staging": {restoreStaging, old}, "replacing": {restoreReplacing, someDataBackedUp()}} {
		t.Run(name, func(t *testing.T) {
			d := newDataDocker(t, nil)
			r := d.runner("")
			d.setData(r, rec, someData)
			if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
				t.Fatal(err)
			}
			_, _, _, _, data := r.names(rec)
			dir := d.setData(r, rec, old)
			// The runner ends as soon as it has come so far.
			d.refuse = func(call string) int {
				state, _ := loadStaged(r.backupState(r.dataBase(rec) + ".restore"))
				if strings.HasSuffix(call, "-data-help/wait") && state.State == restoreStaging && tc.state == restoreStaging || state.State == restoreReplacing && strings.Contains(call, "-data-help") {
					r.builds.cancel(errKilled)
					return 500
				}
				return 0
			}
			if err := r.RestoreData(ctx, rec, "bk_1"); err == nil {
				t.Fatal("it is done")
			}
			_ = r.Close()
			next := d.runner("")
			if !next.dataReplaced(data) {
				t.Error("it is not known")
			}
			if got, err := loadStaged(next.backupState(next.dataBase(rec) + ".restore")); err != nil || got.State != tc.state || got.Data != data || !strings.HasPrefix(got.Stage, ".pogo-restore-") {
				t.Fatalf("%v %+v", err, got)
			}
			// As long as that cannot be done it does not start, and nothing is made for it.
			launch := Launch{Record: rec}
			d.called()
			d.mu.Lock()
			d.refuse = func(call string) int {
				if strings.HasSuffix(call, "-data-help/start") {
					return 500
				}
				return 0
			}
			d.mu.Unlock()
			if _, err := next.Start(ctx, launch); err == nil || len(backupRecords(t, next)) != 2 {
				t.Errorf("%v %q", err, backupRecords(t, next))
			}
			if _, err := next.BackupData(ctx, rec, "bk_2"); err == nil {
				t.Error("it was backed up")
			}
			if err := next.ReconcileBackups(ctx); err == nil {
				t.Error("who finished it?")
			}
			for _, call := range d.called() {
				if strings.Contains(call, "create") && !strings.Contains(call, "-data-help") {
					t.Error(call)
				}
			}
			d.mu.Lock()
			d.refuse = nil
			d.mu.Unlock()
			// It fails for want of a network and an image, after that.
			if _, err := next.Start(ctx, launch); err == nil {
				t.Error("it started")
			}
			if got := treeOf(t, dir); !maps.Equal(got, tc.want) {
				t.Errorf("%q", got)
			}
			if len(backupRecords(t, next)) != 1 || next.dataReplaced(data) {
				t.Errorf("%q", backupRecords(t, next))
			}
		})
	}
}

// A backup has the data of the service as it is when it is not being replaced any
// more.
func TestBackupFinishesWhatWasBegun(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	dir := d.setData(r, rec, map[string]string{"old": "data", ".pogo-restore-x/new/new": "data"})
	if err := r.saveStaged(r.dataBase(rec), stagedRestore{Labels: r.labels(rec, false), Data: r.dataBase(rec) + "-data", Stage: ".pogo-restore-x", State: restoreReplacing}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"new": "data"}
	if got := treeOf(t, dir); !maps.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if tree, err := backupTree(t, r, rec, "bk_1"); err != nil || !maps.Equal(tree, want) {
		t.Errorf("%v %q", err, tree)
	}
	// So does the next restore.
	d.setData(r, rec, map[string]string{"old": "data", ".pogo-restore-x/new/x": "y"})
	if err := r.saveStaged(r.dataBase(rec), stagedRestore{Labels: r.labels(rec, false), Data: r.dataBase(rec) + "-data", Stage: ".pogo-restore-x", State: restoreStaging}); err != nil {
		t.Fatal(err)
	}
	if err := r.RestoreData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	if got := treeOf(t, dir); !maps.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// What had no way back is not lost by what comes after it, whatever becomes of that.
func TestRestoreThatWasBegunIsNotLost(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	dir := d.setData(r, rec, map[string]string{"old": "data", ".pogo-restore-x/new/new": "data"})
	if err := r.saveStaged(r.dataBase(rec), stagedRestore{Labels: r.labels(rec, false), Data: r.dataBase(rec) + "-data", Stage: ".pogo-restore-x", State: restoreReplacing}); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.edit = func(program, config string) (string, string) {
		return strings.Replace(program, "def stage(config):\n", "def stage(config):\n    raise Exception('broken')\n", 1), config
	}
	d.mu.Unlock()
	if err := r.RestoreData(ctx, rec, "bk_1"); err == nil {
		t.Error("it is done")
	}
	if got := treeOf(t, dir); !maps.Equal(got, map[string]string{"new": "data"}) || len(backupRecords(t, r)) != 1 {
		t.Errorf("%q %q", got, backupRecords(t, r))
	}
}

// Until there is no way back whoever asked for it can call it off, and the data is
// at once as it was. After that it is done, whoever waits for it.
func TestRestoreIsCalledOffWhileItCanBe(t *testing.T) {
	rec := dataRecord("service-one")
	old := map[string]string{"old": "data"}
	for name, tc := range map[string]struct {
		state string // of the record
		call  string
		want  map[string]string
	}{
		"while it is staged":      {restoreStaging, "-data-help/wait", old},
		"just when that is over":  {restoreStaging, "DELETE ", old},
		"when there is no way":    {restoreReplacing, "-data-help/start", someDataBackedUp()},
		"while it takes place":    {restoreReplacing, "-data-help/wait", someDataBackedUp()},
		"before anything is done": {"", "POST /containers/create qa-web-", old},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDataDocker(t, nil)
			r := d.runner("")
			d.setData(r, rec, someData)
			if _, err := r.BackupData(context.Background(), rec, "bk_1"); err != nil {
				t.Fatal(err)
			}
			dir := d.setData(r, rec, old)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var once atomic.Bool
			d.mu.Lock()
			d.stall = func(call string) {
				staged, _ := loadStaged(r.backupState(r.dataBase(rec) + ".restore"))
				if staged.State != tc.state || !strings.Contains(call, "-data-help") || !strings.Contains(call, tc.call) {
					return
				}
				if tc.call == "DELETE " { // of what is there, when it has ended
					if c := d.container(r.dataBase(rec) + "-data-help"); c == nil || c.is(func() bool { return c.running || c.command == nil }) {
						return
					}
				}
				if once.CompareAndSwap(false, true) {
					cancel()
					time.Sleep(20 * time.Millisecond)
				}
			}
			d.mu.Unlock()
			err := r.RestoreData(ctx, rec, "bk_1")
			if replaced := tc.state == restoreReplacing; replaced != (err == nil) || !replaced && !errors.Is(err, context.Canceled) {
				t.Errorf("%v", err)
			}
			if !once.Load() {
				t.Error("it was not called off")
			}
			if got := treeOf(t, dir); !maps.Equal(got, tc.want) {
				t.Errorf("%q", got)
			}
			containers, volumes := d.helped(r, rec)
			if len(containers) > 0 || len(volumes) != 1 || len(backupRecords(t, r)) != 1 || r.dataReplaced(r.dataBase(rec)+"-data") {
				t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
			}
		})
	}
}

// What cannot be written down is not done, and the data is measured as before.
func TestRestoreThatCannotBeWrittenDownIsNotDone(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	dir := d.setData(r, rec, map[string]string{"old": "data"})
	if err := os.Chmod(r.backupState(""), 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(r.backupState(""), 0700)
	if err := r.RestoreData(ctx, rec, "bk_1"); err == nil {
		t.Error("it is done")
	}
	if got := treeOf(t, dir); !maps.Equal(got, map[string]string{"old": "data"}) || r.dataReplaced(r.dataBase(rec)+"-data") {
		t.Errorf("%q", got)
	}
}

// A runner that is told to stop does not wait for long: the next one goes on.
func TestStoppingRunnerLeavesARestoreToTheNext(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	dir := d.setData(r, rec, map[string]string{"old": "data"})
	g := d.hold(func(call string) bool {
		staged, _ := loadStaged(r.backupState(r.dataBase(rec) + ".restore"))
		return staged.State == restoreReplacing && strings.HasSuffix(call, "-data-help/start")
	})
	done := make(chan error, 1)
	go func() { done <- r.RestoreData(ctx, rec, "bk_1") }()
	<-g.come
	began := time.Now()
	if err := r.Close(); err != nil {
		t.Error(err)
	}
	var typed *Error
	if err := <-done; !errors.As(err, &typed) || typed.Code != "RUNNER_UNAVAILABLE" || typed.Details["replaced"] != true || time.Since(began) > 10*time.Second {
		t.Errorf("%v %+v after %s", err, typed, time.Since(began))
	}
	if staged, err := loadStaged(r.backupState(r.dataBase(rec) + ".restore")); err != nil || staged.State != restoreReplacing {
		t.Errorf("%v %+v", err, staged)
	}
	g.release()
	if err := d.runner("").ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
	if got := treeOf(t, dir); !maps.Equal(got, someDataBackedUp()) || len(backupRecords(t, r)) != 1 {
		t.Errorf("%q %q", got, backupRecords(t, r))
	}
}

// What a sweep cannot remove is said, and tried again before long.
func TestSweepSaysWhatItCannotRemove(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	name := r.dataBase(rec) + "-data-help"
	d.mu.Lock()
	c := &dataContainer{d: d, id: "id-" + name, name: name, changed: make(chan struct{}), labels: r.labels(rec, false)}
	c.labels[roleLabel] = roleDataHelper
	d.containers[name] = c
	d.refuse = func(call string) int {
		if call == "DELETE /containers/"+name {
			return 500
		}
		return 0
	}
	d.mu.Unlock()
	if err := r.ReconcileBackups(ctx); err == nil {
		t.Error("it is gone")
	}
	d.mu.Lock()
	d.refuse = nil
	d.mu.Unlock()
	if err := r.ReconcileBackups(ctx); err != nil || d.container(name) == nil {
		t.Errorf("%v: it was tried again at once", err)
	}
	r.data.swept = r.data.swept.Add(-sweepAgain)
	if err := r.ReconcileBackups(ctx); err != nil || d.container(name) != nil {
		t.Errorf("%v: it is still there", err)
	}
	// Nor a record that cannot be read, of a backup that has no volume.
	if os.Getuid() == 0 {
		return // root reads everything
	}
	record := r.backupState(r.backupVolume(rec, "bk_gone") + ".json")
	if err := os.MkdirAll(filepath.Dir(record), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte("{}"), 0); err != nil {
		t.Fatal(err)
	}
	r.data.swept = time.Time{}
	if err := r.ReconcileBackups(ctx); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("%v", err)
	}
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	r.data.swept = time.Time{}
	if err := r.ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
}

// What works on the data for a restore is not swept away meanwhile.
func TestSweepLeavesWhatRestores(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	helper := r.dataBase(rec) + "-data-help"
	g := d.hold(func(call string) bool { return strings.HasSuffix(call, "/"+helper+"/wait") })
	restored := make(chan error, 1)
	go func() { restored <- r.RestoreData(ctx, rec, "bk_1") }()
	<-g.come
	r.data.swept = time.Time{}
	if err := r.ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
	if d.container(helper) == nil {
		t.Error("it was swept away")
	}
	g.release()
	if err := <-restored; err != nil {
		t.Fatal(err)
	}
}

// What a backup needs is measured as the data will be: the directory itself, and
// blocks of 4 KiB for each file and directory.
func TestRestoreNeedsWhatItWillTake(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, map[string]string{"a/x": "1", "b/y": "1", "c/z": strings.Repeat("x", 4097)})
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	need := int64(4096 * (1 + 3 + 1 + 1 + 2))
	r.opts.DataBytesLimit = need - 1
	if err := r.RestoreData(ctx, rec, "bk_1"); code(err) != "STORAGE_LIMIT_EXCEEDED" {
		t.Error(err)
	}
	r.opts.DataBytesLimit = need
	if err := r.RestoreData(ctx, rec, "bk_1"); err != nil {
		t.Error(err)
	}
}

// A helper that an earlier process had asked Docker to start may have been started
// by the time this one does.
func TestHelperThatWasStartedIsTakenForStarted(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	dir := d.setData(r, rec, map[string]string{"old": "data"})
	var once atomic.Bool
	d.mu.Lock()
	d.stall = func(call string) {
		if strings.HasSuffix(call, "-data-help/start") && once.CompareAndSwap(false, true) {
			d.container(r.dataBase(rec) + "-data-help").start()
		}
	}
	d.mu.Unlock()
	if err := r.RestoreData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	if got := treeOf(t, dir); !maps.Equal(got, someDataBackedUp()) || !once.Load() {
		t.Errorf("%q", got)
	}
}

// A sweep leaves alone what is being sent.
func TestSweepLeavesWhatIsBeingSent(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	whole := entriesTar(t, tarFile("a", strings.Repeat("x", 1<<20)))
	first, rest := whole[:300<<10], whole[300<<10:]
	sender := &waitingReader{data: first, come: make(chan struct{}), until: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		_, err := r.ReceiveDataBackup(ctx, rec, "upl_1", io.MultiReader(&onlyFirst{sender}, bytes.NewReader(rest)))
		done <- err
	}()
	<-sender.come
	if err := r.ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
	if d.container(r.backupVolume(rec, "upl_1")+"-load") == nil {
		t.Fatal("it was swept")
	}
	sender.Interrupt()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if tree, err := backupTree(t, r, rec, "upl_1"); err != nil || len(tree["a"]) != 1<<20 {
		t.Errorf("%v %d", err, len(tree["a"]))
	}
}

// onlyFirst is what a waitingReader has before it waits, and then the end of it.
type onlyFirst struct{ w *waitingReader }

func (o *onlyFirst) Read(p []byte) (int, error) {
	n, err := o.w.Read(p)
	if err != nil {
		return n, io.EOF
	}
	return n, nil
}

// What a process was writing when it was killed is no record.
func TestUnfinishedRecordsAreRemoved(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.backupState(".new-12345"), []byte(`{"volume":`), 0600); err != nil {
		t.Fatal(err)
	}
	next := d.runner("")
	if got := backupRecords(t, next); len(got) != 1 || got[0] != r.backupVolume(rec, "bk_1")+".json" {
		t.Errorf("%q", got)
	}
}

// Of an account whose data is being replaced elsewhere it is not known how much it
// will have.
func TestRestoreWaitsForOtherRestores(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, other, ctx := dataRecord("service-one"), dataRecord("service-two"), context.Background()
	d.setData(r, rec, someData)
	d.setData(r, other, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []Record{rec, other} {
		if err := r.saveLaunch(rec, true); err != nil {
			t.Fatal(err)
		}
	}
	r.data.mu.Lock()
	r.data.replaced[r.dataBase(other)+"-data"] = true
	r.data.mu.Unlock()
	err := r.RestoreData(ctx, rec, "bk_1")
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != "STORAGE_CHECK_UNAVAILABLE" || !typed.Retryable {
		t.Error(err)
	}
	r.data.mu.Lock()
	delete(r.data.replaced, r.dataBase(other)+"-data")
	r.data.mu.Unlock()
	if err := r.RestoreData(ctx, rec, "bk_1"); err != nil {
		t.Error(err)
	}
}

// A record that nobody can make sense of keeps the service from being started:
// its data may be neither the one nor the other.
func TestDamagedRestoreIsNotPassedOver(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	file := r.backupState(r.dataBase(rec) + ".restore")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	whole := mustJSON(t, stagedRestore{Labels: r.labels(rec, false), Data: r.dataBase(rec) + "-data", Stage: ".pogo-restore-x", State: restoreReplacing})
	for _, text := range []string{"", "{}", "x", whole[:40], strings.Replace(whole, "-data", "-backup", 1), strings.Replace(whole, ".pogo-restore-x", "app.db", 1), strings.Replace(whole, ".pogo-restore-x", "a", 1), strings.Replace(whole, ".pogo-restore-x", ".pogo-restore-/../..", 1), strings.Replace(whole, "replacing", "done", 1)} {
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		next := d.runner("")
		if _, err := next.Start(ctx, Launch{Record: rec}); err == nil || !strings.Contains(err.Error(), "damaged") {
			t.Errorf("%q: %v", text, err)
		}
		if _, err := next.BackupData(ctx, rec, "bk_1"); err == nil || !strings.Contains(err.Error(), "damaged") {
			t.Errorf("%q: %v", text, err)
		}
		if err := next.ReconcileBackups(ctx); err == nil || !strings.Contains(err.Error(), "damaged") {
			t.Errorf("%q: %v", text, err)
		}
	}
	if err := os.WriteFile(file, []byte(whole), 0600); err != nil {
		t.Fatal(err)
	}
	// The data went with all that there was of it.
	d.mu.Lock()
	delete(d.volumes, r.dataBase(rec)+"-data")
	d.mu.Unlock()
	if err := r.ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
	if containers, volumes := d.present(); len(containers)+len(volumes)+len(backupRecords(t, r)) > 0 {
		t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
	}
}

// What is measured is what the service has: not twice as much for the moment in
// which it is replaced, and nothing that has to be asked of a paused container.
func TestDataThatIsReplacedIsNotMeasured(t *testing.T) {
	d := newDataDocker(t, func(o *DockerRunnerOptions) { o.DataBytesLimit = 100 << 10 })
	r := d.runner("")
	rec, other, ctx := dataRecord("service-one"), dataRecord("service-two"), context.Background()
	for _, rec := range []Record{rec, other} {
		d.setData(r, rec, map[string]string{"a": strings.Repeat("x", 60<<10)})
	}
	measure := func() (*ownerStorage, string, string) {
		t.Helper()
		result, err := r.measureOwnerLocked(ctx, []Record{rec, other})
		if err != nil || len(result.warnings) > 0 {
			t.Fatalf("%v %v", err, result.warnings)
		}
		one, _, _, _, _ := r.names(rec)
		two, _, _, _, _ := r.names(other)
		return result, one, two
	}
	stopped := func(r *Record) { r.State = "stopped" }
	stopped(&rec)
	stopped(&other)
	result, one, two := measure()
	if result.usage[one].DataBytes != 64<<10 && result.usage[one].DataBytes < 60<<10 || result.usage[two].DataBytes != result.usage[one].DataBytes || len(result.issues) > 0 {
		t.Fatalf("%s", mustJSON(t, result.usage))
	}
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	g := d.hold(func(call string) bool {
		return strings.HasSuffix(call, "-data-help/wait") && slices.Contains(backupRecords(t, r), r.dataBase(rec)+".restore")
	})
	done := make(chan error, 1)
	go func() { done <- r.RestoreData(ctx, rec, "bk_1") }()
	<-g.come
	soon(t, "staged", func() bool {
		c := d.container(r.dataBase(rec) + "-data-help")
		return c != nil && !c.is(func() bool { return c.running })
	})
	result, _, _ = measure()
	if result.usage[one] != nil || result.usage[two] == nil || len(result.issues) > 0 || result.usage[two].OwnerDataBytes != result.usage[two].DataBytes {
		t.Errorf("%s %v", mustJSON(t, result.usage), result.issues)
	}
	g.release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	result, _, _ = measure()
	if result.usage[one] == nil || result.usage[one].DataBytes != result.usage[two].DataBytes {
		t.Errorf("%s", mustJSON(t, result.usage))
	}
	// One that had begun to measure it is waited for, one that only means to does not
	// look at it any more; and what either has found is not used.
	for _, held := range []string{"/wait", "-data"} {
		meter, proceed := make(chan struct{}), make(chan struct{})
		var come atomic.Bool
		d.mu.Lock()
		d.stall = func(call string) {
			if held == "/wait" && strings.Contains(call, "-meter-") && strings.HasSuffix(call, held) || held == "-data" && call == "GET /volumes/"+r.dataBase(rec)+held {
				if come.CompareAndSwap(false, true) {
					close(meter)
					<-proceed
				}
			}
		}
		d.mu.Unlock()
		measured := make(chan *ownerStorage, 1)
		go func() {
			result, err := r.measureOwnerLocked(ctx, []Record{rec, other})
			if err != nil || len(result.warnings) > 0 {
				t.Errorf("%v %v", err, result.warnings)
			}
			measured <- result
		}()
		<-meter
		go func() { done <- r.RestoreData(ctx, rec, "bk_1") }()
		soon(t, "replaced", func() bool { return r.dataReplacements(r.dataBase(rec)+"-data") > 0 })
		if held == "/wait" {
			time.Sleep(50 * time.Millisecond)
			if c := d.container(r.dataBase(rec) + "-data-help"); c != nil && c.is(func() bool { return c.running }) {
				t.Error("it did not wait")
			}
			close(proceed)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		} else {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			close(proceed)
		}
		result := <-measured
		if result.usage[one] != nil || result.usage[two] == nil || len(result.issues) > 0 || result.usage[two].OwnerDataBytes != result.usage[two].DataBytes {
			t.Errorf("%s: %s %v", held, mustJSON(t, result.usage), result.issues)
		}
		r.data.mu.Lock()
		delete(r.data.replacements, r.dataBase(rec)+"-data")
		r.data.mu.Unlock()
	}
	// What cannot be known of the account is not taken for nothing.
	d.mu.Lock()
	d.stall = nil
	d.refuse = func(call string) int {
		if call == "GET /volumes/"+r.dataBase(other)+"-data" {
			return 500
		}
		return 0
	}
	d.mu.Unlock()
	if err := os.MkdirAll(r.opts.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.saveLaunch(other, true); err != nil {
		t.Fatal(err)
	}
	if err := r.RestoreData(ctx, rec, "bk_1"); code(err) != "STORAGE_CHECK_UNAVAILABLE" {
		t.Error(err)
	}
	d.mu.Lock()
	d.refuse = nil
	d.mu.Unlock()
	// It is not waited for for ever.
	r.storageMu.Lock()
	r.storageVolumes[r.dataBase(rec)+"-data"]++
	r.storageMu.Unlock()
	r.data.meters = 100 * time.Millisecond
	began := time.Now()
	if err := r.RestoreData(ctx, rec, "bk_1"); err != nil || time.Since(began) < r.data.meters {
		t.Errorf("%v after %s", err, time.Since(began))
	}
	r.storageMu.Lock()
	delete(r.storageVolumes, r.dataBase(rec)+"-data")
	r.storageMu.Unlock()
}

func TestPausedServiceIsNotAskedForItsUsage(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, map[string]string{"a": "1"})
	c := d.service(r, rec, nil)
	c.is(func() bool { c.paused = true; return true })
	_, _, work, _, _ := r.names(rec)
	d.makeVolume(work, r.labels(rec, true))
	d.called()
	result, err := r.measureOwnerLocked(ctx, []Record{rec})
	if err != nil || len(result.warnings)+len(result.issues) > 0 || result.usage[c.name] != nil {
		t.Errorf("%v %s %v", err, mustJSON(t, result.usage), result.warnings)
	}
	for _, call := range d.called() {
		if strings.Contains(call, "exec") {
			t.Error(call)
		}
	}
	c.is(func() bool { c.paused = false; return true })
}

// What attempts have left is removed, and what is whole is kept, whatever became
// of its record.
func TestBackupsAreSwept(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	made := map[string]DataBackup{}
	for _, id := range []string{"kept", "lost", "damaged", "deleted", "gone", "other", "unread"} {
		backup, err := r.BackupData(ctx, rec, id)
		if err != nil {
			t.Fatal(err)
		}
		made[id] = backup
	}
	file := func(id string) string { return r.backupState(r.backupVolume(rec, id) + ".json") }
	if err := os.Remove(file("lost")); err != nil {
		t.Fatal(err)
	}
	damage(t, file("damaged"))
	saved, err := r.loadBackup(file("deleted"))
	if err != nil {
		t.Fatal(err)
	}
	saved.Deleted = true
	if err := r.saveBackup(saved); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	delete(d.volumes, r.backupVolume(rec, "gone"))
	d.mu.Unlock()
	// The volume of this one is not listed, but it is there.
	if _, err := r.BackupData(ctx, rec, "relabelled"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	delete(d.volumes[r.backupVolume(rec, "relabelled")].labels, roleLabel)
	d.mu.Unlock()
	labels := r.backupLabels(r.labels(rec, false), "unfinished", 3)
	d.makeVolume(r.backupVolume(rec, "unfinished"), labels)
	half := d.makeVolume(r.backupVolume(rec, "half"), r.backupLabels(r.labels(rec, false), "half", 3))
	buildTree(t, half, map[string]string{"files/a": "1", "manifest.json": `{"directories":[],"fil`})
	// Nobody knows what this is, but it is no backup of that name, whatever it has.
	misnamed := d.makeVolume(r.dataBase(rec)+"-backup-4567", r.backupLabels(r.labels(rec, false), "misnamed", 3))
	if err := os.CopyFS(misnamed, os.DirFS(d.volumeDir(r.backupVolume(rec, "kept")))); err != nil {
		t.Fatal(err)
	}
	// Others' are not touched.
	foreign := r.backupLabels(r.labels(rec, false), "foreign", 3)
	foreign["pogo.web.installation"] = "another"
	d.makeVolume("another-backup", foreign)
	d.makeVolume(r.dataBase(rec)+"-backup-unlabelled", nil)
	// Helpers of an earlier process, and one that Docker made late, with what it had
	// no volume for.
	helper := func(name string, volumes ...string) {
		d.mu.Lock()
		defer d.mu.Unlock()
		c := &dataContainer{d: d, id: "id-" + name, name: name, changed: make(chan struct{}), labels: r.labels(rec, false)}
		c.labels[roleLabel] = roleDataHelper
		for _, v := range volumes {
			c.mounts = append(c.mounts, dataMount{volume: v, dir: d.makeVolumeLocked(v, nil), target: "/x"})
		}
		d.containers[name] = c
	}
	_, _, _, _, data := r.names(rec)
	helper(r.backupVolume(rec, "unfinished")+"-help", data, r.backupVolume(rec, "unfinished"))
	helper(r.backupVolume(rec, "late")+"-load", r.backupVolume(rec, "late"))
	helper(r.dataBase(rec)+"-data-help", data)
	// One of another service's, whose data nobody else has.
	neighbour := dataRecord("service-two")
	_, _, _, _, neighbours := r.names(neighbour)
	d.makeVolume(neighbours, r.labels(neighbour, false))
	helper(r.dataBase(neighbour)+"-data-help", neighbours)
	// Their runners are still at it.
	busy := r.backupVolume(rec, "busy")
	helper(busy+"-help", data, busy)
	unlock, free := r.tryLockData(busy)
	if !free {
		t.Fatal("it is not free")
	}
	next := r
	if err := next.ReconcileBackups(ctx); err != nil {
		t.Fatal(err)
	}
	if containers, _ := d.present(); !slices.Equal(containers, []string{busy + "-help"}) {
		t.Errorf("%q", containers)
	}
	var want []string
	for _, id := range []string{"kept", "lost", "damaged", "other", "unread", "busy", "relabelled"} {
		want = append(want, r.backupVolume(rec, id))
	}
	want = append(want, data, neighbours, "another-backup", r.dataBase(rec)+"-backup-unlabelled")
	slices.Sort(want)
	if _, volumes := d.present(); !slices.Equal(volumes, want) {
		t.Errorf("%q\n%q", volumes, want)
	}
	unlock()
	list, err := r.DataBackups(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, b := range list {
		ids = append(ids, b.ID)
		// When it was made is what Docker knows of it, if nobody else does.
		if was := made[b.ID]; b.Digest != was.Digest || b.Files != was.Files || b.Bytes != was.Bytes || b.Generation != 3 || b.CreatedAt.Sub(was.CreatedAt).Abs() > 10*time.Second {
			t.Errorf("%+v %+v", b, was)
		}
		if tree, err := backupTree(t, r, rec, b.ID); err != nil || !maps.Equal(tree, someDataBackedUp()) {
			t.Errorf("%s: %v %q", b.ID, err, tree)
		}
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"damaged", "kept", "lost", "other", "unread"}) {
		t.Errorf("%q", ids)
	}
	if records := backupRecords(t, r); slices.Contains(records, r.backupVolume(rec, "gone")+".json") || !slices.Contains(records, r.backupVolume(rec, "relabelled")+".json") {
		t.Errorf("%q", records)
	}
	// It is not done all the time.
	d.makeVolume(r.backupVolume(rec, "unfinished"), labels)
	d.called()
	if err := r.ReconcileBackups(ctx); err != nil || len(d.called()) > 0 {
		t.Error(err)
	}
	if _, volumes := d.present(); !slices.Contains(volumes, r.backupVolume(rec, "unfinished")) {
		t.Errorf("%q", volumes)
	}
	// It can be made whatever was left of it.
	if _, err := r.BackupData(ctx, rec, "unfinished"); err != nil {
		t.Error(err)
	}
}

// What cannot be read is not taken for missing: it would be removed.
func TestBackupsThatCannotBeReadAreKept(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	volume := r.backupVolume(rec, "bk_1")
	file := r.backupState(volume + ".json")
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	if list, err := r.DataBackups(ctx, rec); err == nil {
		t.Errorf("%+v", list)
	}
	if err := r.ReconcileBackups(ctx); err == nil {
		t.Error("it was swept")
	}
	// It is not tried all the time.
	if err := r.ReconcileBackups(ctx); err != nil || time.Since(r.data.swept) < sweepInterval-sweepAgain || time.Since(r.data.swept) > sweepInterval-sweepAgain/2 {
		t.Errorf("%v %s", err, time.Since(r.data.swept))
	}
	if err := r.DeleteData(ctx, rec); err == nil {
		t.Error("it is gone")
	}
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 1 {
		t.Errorf("%v %+v", err, list)
	}
	// One that is deleted while the others are listed is none of them.
	if err := os.Symlink("nowhere", r.backupState(r.backupVolume(rec, "gone")+".json")); err != nil {
		t.Fatal(err)
	}
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 1 {
		t.Errorf("%v %+v", err, list)
	}
	if err := os.Remove(r.backupState(r.backupVolume(rec, "gone") + ".json")); err != nil {
		t.Fatal(err)
	}
	// Nor is what is too large to be looked at just now.
	_, _, _, _, data := r.names(rec)
	large := d.makeVolume(r.backupVolume(rec, "large"), r.backupLabels(r.labels(rec, false), "large", 3))
	if err := os.WriteFile(filepath.Join(large, "manifest.json"), make([]byte, largeTreeManifest+1), 0600); err != nil {
		t.Fatal(err)
	}
	r.builds.large <- struct{}{}
	r.data.swept = time.Time{}
	if err := r.ReconcileBackups(ctx); code(err) != "RUNNER_CAPACITY" || len(second(d.present(data, volume))) != 1 {
		t.Errorf("%v %q", err, second(d.present(data, volume)))
	}
	<-r.builds.large
	r.data.swept = time.Time{}
	if err := r.ReconcileBackups(ctx); err != nil || len(second(d.present(data, volume))) > 0 || len(r.builds.large) > 0 {
		t.Errorf("%v %q", err, second(d.present(data, volume)))
	}
	// Nor is what Docker does not give.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	for _, fails := range []string{"/archive", "GET /volumes/" + volume, "POST /containers/create"} {
		d.mu.Lock()
		d.refuse = func(call string) int {
			if strings.Contains(call, fails) {
				return 500
			}
			return 0
		}
		d.mu.Unlock()
		r.data.swept = time.Time{}
		if err := r.ReconcileBackups(ctx); err == nil {
			t.Errorf("%s: it was swept", fails)
		}
		if _, volumes := d.present(); !slices.Contains(volumes, volume) {
			t.Errorf("%s: %q", fails, volumes)
		}
	}
	d.mu.Lock()
	d.refuse = nil
	d.mu.Unlock()
	r.data.swept = time.Time{}
	if err := r.ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 1 {
		t.Errorf("%v %+v", err, list)
	}
}

func TestBackupsGoWithTheData(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, other, ctx := dataRecord("service-one"), dataRecord("service-two"), context.Background()
	if err := os.MkdirAll(r.opts.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []Record{rec, other} {
		d.setData(r, rec, someData)
		for _, id := range []string{"bk_1", "bk_2"} {
			if _, err := r.BackupData(ctx, rec, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	// One is known by its record only, and one by its volume; and one is being read.
	d.mu.Lock()
	delete(d.volumes, r.backupVolume(rec, "bk_2"))
	d.mu.Unlock()
	d.makeVolume(r.backupVolume(rec, "bk_3"), r.backupLabels(r.labels(rec, false), "bk_3", 1))
	content, err := r.ReadDataBackup(ctx, rec, "bk_1")
	if err != nil {
		t.Fatal(err)
	}
	defer content.Close()
	others, err := r.ReadDataBackup(ctx, other, "bk_2")
	if err != nil {
		t.Fatal(err)
	}
	// What an earlier process had begun, with the data and with a backup.
	d.mu.Lock()
	for _, name := range []string{r.dataBase(rec) + "-data-help", r.backupVolume(rec, "bk_9") + "-help"} {
		c := &dataContainer{d: d, id: "id-" + name, name: name, changed: make(chan struct{}), labels: r.labels(rec, false)}
		c.labels[roleLabel] = roleDataHelper
		c.mounts = []dataMount{{volume: r.dataBase(rec) + "-data", target: serviceDataDir}}
		d.containers[name] = c
	}
	d.mu.Unlock()
	// A container that was paused, and a restore that was begun.
	c := d.service(r, rec, nil)
	if err := writePrivate(r.backupState(r.dataBase(rec)+".paused"), []byte(mustJSON(t, pausedService{Labels: r.labels(rec, false), Containers: []string{c.id, "gone"}}))); err != nil {
		t.Fatal(err)
	}
	c.kill()
	d.mu.Lock()
	delete(d.containers, c.name)
	d.mu.Unlock()
	if err := r.saveStaged(r.dataBase(rec), stagedRestore{Labels: r.labels(rec, false), Data: r.dataBase(rec) + "-data", Stage: ".pogo-restore-x", State: restoreReplacing}); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteData(ctx, rec); err != nil {
		t.Fatal(err)
	}
	// What reads another's is left alone.
	if containers, _ := d.present(); len(containers) != 1 || !strings.HasPrefix(containers[0], "qa-web-read-") {
		t.Errorf("%q", containers)
	}
	if tree, err := unpackedTree(t, others); err != nil || !maps.Equal(tree, someDataBackedUp()) {
		t.Errorf("%v %q", err, tree)
	}
	_, _, _, _, data := r.names(other)
	want := []string{r.backupVolume(other, "bk_1"), r.backupVolume(other, "bk_2"), data}
	slices.Sort(want)
	containers, volumes := d.present()
	if len(containers) > 0 || !slices.Equal(volumes, want) || len(backupRecords(t, r)) != 2 || r.dataReplaced(r.dataBase(rec)+"-data") {
		t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
	}
	// Again, as a host does that has not heard of it.
	if err := r.DeleteData(ctx, rec); err != nil {
		t.Error(err)
	}
	if tree, err := backupTree(t, r, other, "bk_1"); err != nil || !maps.Equal(tree, someDataBackedUp()) {
		t.Errorf("%v %q", err, tree)
	}
}

// Data that cannot be deleted keeps its backups, and what is known of its state.
func TestBackupsStayWithDataThatIsNotDeleted(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	if err := os.MkdirAll(r.opts.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	if err := r.saveStaged(r.dataBase(rec), stagedRestore{Labels: r.labels(rec, false), Data: r.dataBase(rec) + "-data", Stage: ".pogo-restore-x", State: restoreReplacing}); err != nil {
		t.Fatal(err)
	}
	c := d.service(r, rec, nil) // which still has it
	if err := r.DeleteData(ctx, rec); err == nil {
		t.Error("it is deleted")
	}
	if got := backupRecords(t, r); len(got) != 2 {
		t.Errorf("%q", got)
	}
	if tree, err := backupTree(t, r, rec, "bk_1"); err != nil || !maps.Equal(tree, someDataBackedUp()) {
		t.Errorf("%v %q", err, tree)
	}
	c.kill()
	d.mu.Lock()
	delete(d.containers, c.name)
	// Somebody looks at a backup in a way of their own.
	d.containers["looks"] = &dataContainer{d: d, id: "looks", name: "looks", changed: make(chan struct{}), mounts: []dataMount{{volume: r.backupVolume(rec, "bk_1"), target: "/x"}}}
	d.mu.Unlock()
	if err := r.DeleteData(ctx, rec); code(err) != "STOP_UNCONFIRMED" {
		t.Error(err)
	}
	if containers, volumes := d.present(); !slices.Equal(containers, []string{"looks"}) || !slices.Equal(volumes, []string{r.backupVolume(rec, "bk_1")}) {
		t.Errorf("%q %q", containers, volumes)
	}
	d.mu.Lock()
	delete(d.containers, "looks")
	d.mu.Unlock()
	if err := r.DeleteData(ctx, rec); err != nil {
		t.Error(err)
	}
	if containers, volumes := d.present(); len(containers)+len(volumes)+len(backupRecords(t, r)) > 0 {
		t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
	}
}

// Between being found and being held a backup is not deleted: Docker would make an
// empty volume of its name.
func TestBackupIsNotDeletedBeforeItIsHeld(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	var once atomic.Bool
	deleted := make(chan error, 1)
	d.mu.Lock()
	d.stall = func(call string) {
		if strings.HasPrefix(call, "POST /containers/create qa-web-read-") && once.CompareAndSwap(false, true) {
			go func() { deleted <- r.DeleteDataBackup(ctx, rec, "bk_1") }()
			time.Sleep(100 * time.Millisecond)
		}
	}
	d.mu.Unlock()
	if tree, err := backupTree(t, r, rec, "bk_1"); err != nil || !maps.Equal(tree, someDataBackedUp()) {
		t.Errorf("%v %q", err, tree)
	}
	if err := <-deleted; err != nil {
		t.Error(err)
	}
	r.data.swept = time.Time{}
	if err := r.ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
	if containers, volumes := d.helped(r, rec); len(containers)+len(volumes)+len(backupRecords(t, r)) > 0 {
		t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
	}
}

// A backup that is read can be deleted: nobody finds it any more, and it goes when
// it was read.
func TestBackupIsDeletedWhileItIsRead(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, map[string]string{"a": strings.Repeat("x", 3<<20)})
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	content, err := r.ReadDataBackup(ctx, rec, "bk_1")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteDataBackup(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) > 0 {
		t.Errorf("%v %+v", err, list)
	}
	if _, err := r.ReadDataBackup(ctx, rec, "bk_1"); code(err) != CodeBackupNotFound {
		t.Error(err)
	}
	if err := r.ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
	if volume := r.backupVolume(rec, "bk_1"); !slices.Contains(second(d.present()), volume) {
		t.Error("it is gone")
	}
	if tree, err := unpackedTree(t, content); err != nil || len(tree) != 1 || len(tree["a"]) != 3<<20 {
		t.Errorf("%v %d", err, len(tree))
	}
	if containers, volumes := d.helped(r, rec); len(containers)+len(volumes)+len(backupRecords(t, r)) > 0 {
		t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
	}
	// One whose reader was lost is swept.
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	saved, err := r.loadBackup(r.backupState(r.backupVolume(rec, "bk_1") + ".json"))
	if err != nil {
		t.Fatal(err)
	}
	saved.Deleted = true
	if err := r.saveBackup(saved); err != nil {
		t.Fatal(err)
	}
	r.data.swept = time.Time{}
	if err := r.ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
	if containers, volumes := d.helped(r, rec); len(containers)+len(volumes)+len(backupRecords(t, r)) > 0 {
		t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
	}
	// Once it is gone another can be made by its name.
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Error(err)
	}
}

func second[A, B any](_ A, b B) B { return b }

func TestDamagedBackupIsNotReadAsIfItWereWhole(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	dir := d.volumeDir(r.backupVolume(rec, "bk_1"))
	if err := os.WriteFile(filepath.Join(dir, "files/app.db"), []byte("databasE"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := backupTree(t, r, rec, "bk_1")
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != CodeBackupInvalid || typed.Details["path"] != "app.db" {
		t.Error(err)
	}
	if err := os.Remove(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := backupTree(t, r, rec, "bk_1"); code(err) != CodeBackupInvalid {
		t.Error(err)
	}
	if containers, _ := d.present(); len(containers) > 0 {
		t.Errorf("%q", containers)
	}
}
