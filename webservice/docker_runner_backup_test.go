package webservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func code(err error) string {
	var typed *Error
	if errors.As(err, &typed) {
		return typed.Code
	}
	if err != nil {
		return "untyped: " + err.Error()
	}
	return ""
}

func TestDataIsBackedUp(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	dir := d.setData(r, rec, someData)
	buildTree(t, dir, map[string]string{".tmp/x": "not kept", "link": "→ app.db"})
	_, _, _, _, data := r.names(rec)
	began := time.Now()
	backup, err := r.BackupData(ctx, rec, "bk_1")
	if err != nil {
		t.Fatal(err)
	}
	if backup.ID != "bk_1" || backup.Generation != 3 || backup.Files != 7 || backup.Bytes != 15 || backup.Skipped != 1 || !slices.Equal(backup.SkippedNames, []string{"link"}) || backup.CreatedAt.Before(began) || backup.CreatedAt.After(time.Now()) {
		t.Errorf("%+v", backup)
	}
	tree, err := backupTree(t, r, rec, "bk_1")
	if err != nil || !maps.Equal(tree, someDataBackedUp()) {
		t.Errorf("%v %q", err, tree)
	}
	// It is in a volume of its own, and nothing else is left.
	volume := r.backupVolume(rec, "bk_1")
	containers, volumes := d.present()
	if len(containers) > 0 || !slices.Equal(volumes, []string{volume, data}) {
		t.Errorf("%q %q", containers, volumes)
	}
	// What copies the data cannot change it, and can do no more than read it.
	capabilities, mounts := d.helperOf(volume + "-help")
	if !slices.Equal(capabilities, []string{"DAC_READ_SEARCH"}) || !slices.Equal(mounts, []string{data + ":/data:ro", volume + ":/out:rw"}) {
		t.Errorf("%q %q", capabilities, mounts)
	}
	labels := d.volumes[volume].labels
	if !matchLabels(labels, r.labels(rec, false)) || labels[roleLabel] != "data-backup" || labels["pogo.web.backup"] != "bk_1" || labels["pogo.web.backup-generation"] != "3" || !strings.HasPrefix(volume, strings.TrimSuffix(data, "-data")+"-backup-") {
		t.Errorf("%s %v", volume, labels)
	}
	if got := backupRecords(t, r); !slices.Equal(got, []string{volume + ".json"}) {
		t.Errorf("%q", got)
	}
	list, err := r.DataBackups(ctx, rec)
	if err != nil || len(list) != 1 || mustJSON(t, list[0]) != mustJSON(t, backup) {
		t.Errorf("%v %+v", err, list)
	}
	// What is made again is returned, as another process does.
	d.setData(r, rec, map[string]string{"other": "data"})
	d.called()
	again, err := d.runner("").BackupData(ctx, rec, "bk_1")
	if calls := d.called(); err != nil || mustJSON(t, again) != mustJSON(t, backup) || len(calls) > 0 {
		t.Errorf("%v %+v %q", err, again, calls)
	}
	// Another of the same service, and one of another service by the same name.
	second, err := r.BackupData(ctx, rec, "bk_2")
	if err != nil || second.Files != 1 || second.Skipped != 0 || second.SkippedNames != nil && len(second.SkippedNames) > 0 {
		t.Errorf("%v %+v", err, second)
	}
	other := dataRecord("service-two")
	d.setData(r, other, map[string]string{"of": "another"})
	if _, err := r.BackupData(ctx, other, "bk_1"); err != nil {
		t.Fatal(err)
	}
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 2 || list[0].ID != "bk_1" || list[1].ID != "bk_2" {
		t.Errorf("%v %+v", err, list)
	}
	if tree, err := backupTree(t, r, other, "bk_1"); err != nil || !maps.Equal(tree, map[string]string{"of": "another"}) {
		t.Errorf("%v %q", err, tree)
	}
	// Nobody else has any.
	for _, change := range []func(*Record){func(r *Record) { r.Owner = "owner-two" }, func(r *Record) { r.Session = "session-two" }, func(r *Record) { r.ServiceID = "service-x" }} {
		stranger := rec
		change(&stranger)
		if list, err := r.DataBackups(ctx, stranger); err != nil || list == nil || len(list) > 0 {
			t.Errorf("%v %+v", err, list)
		}
		if _, err := r.ReadDataBackup(ctx, stranger, "bk_1"); code(err) != CodeBackupNotFound {
			t.Error(err)
		}
		if err := r.RestoreData(ctx, stranger, "bk_1"); code(err) != CodeBackupNotFound {
			t.Error(err)
		}
		if err := r.DeleteDataBackup(ctx, stranger, "bk_1"); err != nil {
			t.Error(err)
		}
	}
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 2 {
		t.Errorf("%v %+v", err, list)
	}
}

func TestBackupDataIsRefused(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	ctx := context.Background()
	// Nothing to copy, and Docker is not made to have an empty one.
	rec := dataRecord("service-one")
	if _, err := r.BackupData(ctx, rec, "bk_1"); code(err) != "NOT_FOUND" {
		t.Error(err)
	}
	if containers, volumes := d.present(); len(containers)+len(volumes) > 0 {
		t.Errorf("%q %q", containers, volumes)
	}
	// A volume of that name that is another's.
	_, _, _, _, data := r.names(rec)
	d.makeVolume(data, map[string]string{managedLabel: "true", "pogo.web.service": "another"})
	if _, err := r.BackupData(ctx, rec, "bk_1"); code(err) != "PERMISSION_DENIED" {
		t.Error(err)
	}
	for _, id := range []string{"", "a/b", "..", "a b", strings.Repeat("a", 200), "ä"} {
		if _, err := r.BackupData(ctx, rec, id); code(err) != "INVALID_ARGUMENT" {
			t.Errorf("%q: %v", id, err)
		}
		if _, err := r.ReceiveDataBackup(ctx, rec, id, strings.NewReader("")); code(err) != "INVALID_ARGUMENT" {
			t.Errorf("%q: %v", id, err)
		}
		if _, err := r.ReadDataBackup(ctx, rec, id); code(err) != "INVALID_ARGUMENT" {
			t.Errorf("%q: %v", id, err)
		}
		if err := r.RestoreData(ctx, rec, id); code(err) != "INVALID_ARGUMENT" {
			t.Errorf("%q: %v", id, err)
		}
		if err := r.DeleteDataBackup(ctx, rec, id); code(err) != "INVALID_ARGUMENT" {
			t.Errorf("%q: %v", id, err)
		}
	}
	strange := rec
	strange.Installation = "another"
	_, backupErr := r.BackupData(ctx, strange, "bk_1")
	_, listErr := r.DataBackups(ctx, strange)
	_, readErr := r.ReadDataBackup(ctx, strange, "bk_1")
	_, receiveErr := r.ReceiveDataBackup(ctx, strange, "bk_1", strings.NewReader(""))
	for i, err := range []error{backupErr, listErr, readErr, receiveErr, r.RestoreData(ctx, strange, "bk_1"), r.DeleteDataBackup(ctx, strange, "bk_1")} {
		if code(err) != "PERMISSION_DENIED" {
			t.Errorf("%d: %v", i, err)
		}
	}
	if containers, volumes := d.present(); len(containers) > 0 || !slices.Equal(volumes, []string{data}) {
		t.Errorf("%q %q", containers, volumes)
	}
}

// A service writes one thing after another; what is copied is of one moment.
// What is paused is written down before: nothing of a service that does not run;
// and what a runner that was killed paused, which may yet come about, as well.
func TestPausesAreWrittenDown(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	marker := r.backupState(r.dataBase(rec) + ".paused")
	var mu sync.Mutex
	var seen []string
	d.mu.Lock()
	d.stall = func(call string) {
		if !strings.HasSuffix(call, "-help/archive") { // when the copy may begin
			return
		}
		mu.Lock()
		defer mu.Unlock()
		data, err := os.ReadFile(marker)
		if err != nil {
			seen = append(seen, "none")
			return
		}
		var paused pausedService
		_ = json.Unmarshal(data, &paused)
		seen = append(seen, strings.Join(paused.Containers, " "))
	}
	d.mu.Unlock()
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	c := d.service(r, rec, nil)
	if err := os.WriteFile(marker, []byte(`{"labels":{},"containers":["earlier-one"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.BackupData(ctx, rec, "bk_2"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"none", strings.Join(slices.Sorted(slices.Values([]string{"earlier-one", c.id})), " ")}; !slices.Equal(seen, want) {
		t.Errorf("got  %q\nwant %q", seen, want)
	}
}

func TestServiceIsPausedWhileItsDataIsCopied(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	tree := map[string]string{}
	for i := range 300 {
		tree[fmt.Sprintf("%03d", i)] = strings.Repeat("x", 1000)
	}
	d.setData(r, rec, tree)
	var steps atomic.Int64
	c := d.service(r, rec, func(dir string, n int) {
		for _, name := range []string{"000", "299"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(strconv.Itoa(n)), 0644); err != nil {
				t.Error(err)
			}
		}
		steps.Add(1)
	})
	soon(t, "running", func() bool { return steps.Load() > 3 })
	marker := r.dataBase(rec) + ".paused"
	var mu sync.Mutex
	var seen []string
	d.stall = func(call string) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(call, "-help/start"):
			seen = append(seen, "the copy is started")
		case strings.HasSuffix(call, "/pause"):
			seen = append(seen, "pause "+strconv.FormatBool(slices.Contains(backupRecords(t, r), marker)))
		case strings.HasSuffix(call, "-help/archive"):
			seen = append(seen, "go")
		case strings.HasSuffix(call, "/unpause"):
			seen = append(seen, "unpause "+strconv.FormatBool(slices.Contains(backupRecords(t, r), marker)))
		}
	}
	for i := range 3 {
		id := fmt.Sprintf("bk_%d", i)
		if _, err := r.BackupData(ctx, rec, id); err != nil {
			t.Fatal(err)
		}
		if c.is(func() bool { return c.paused }) || slices.Contains(backupRecords(t, r), marker) {
			t.Error("it is still paused")
		}
		got, err := backupTree(t, r, rec, id)
		if err != nil || got["000"] != got["299"] || got["000"] == tree["000"] {
			t.Errorf("%v %q %q", err, got["000"], got["299"])
		}
	}
	mu.Lock()
	if want := []string{"the copy is started", "pause true", "go", "unpause true"}; !slices.Equal(seen, slices.Concat(want, want, want)) {
		t.Errorf("%q", seen)
	}
	mu.Unlock()
	before := steps.Load()
	soon(t, "running", func() bool { return steps.Load() > before+3 })
}

// A container that does not run is not resumed either.
func TestServiceThatDoesNotRunIsNotPaused(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	c := d.service(r, rec, nil)
	other := rec
	other.Generation, other.SpecDigest = 2, "before"
	old := d.service(r, other, nil)
	c.kill()
	old.kill()
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	for _, call := range d.called() {
		if strings.Contains(call, "pause") {
			t.Error(call)
		}
	}
	// One that is paused already, by whoever it was, stays so.
	c = d.service(r, rec, nil)
	c.is(func() bool { c.paused = true; return true })
	if _, err := r.BackupData(ctx, rec, "bk_2"); err != nil {
		t.Fatal(err)
	}
	for _, call := range d.called() {
		if strings.Contains(call, "pause") {
			t.Error(call)
		}
	}
	c.is(func() bool { c.paused = false; return true })
	// One that Docker is about to start again may write at any moment.
	c.is(func() bool { c.restarting = true; return true })
	_, err := r.BackupData(ctx, rec, "bk_3")
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != "STOP_UNCONFIRMED" || !typed.Retryable {
		t.Error(err)
	}
	c.is(func() bool { c.restarting = false; return true })
	// One that ends just now does not write either, unless Docker starts it again.
	d.refuse = func(call string) int {
		if strings.HasSuffix(call, "/pause") {
			return 409
		}
		return 0
	}
	if _, err := r.BackupData(ctx, rec, "bk_3"); err != nil {
		t.Error(err)
	}
	c.is(func() bool { c.policy = "unless-stopped"; return true })
	_, err = r.BackupData(ctx, rec, "bk_5")
	if !errors.As(err, &typed) || typed.Code != "STOP_UNCONFIRMED" || !typed.Retryable || len(backupRecords(t, r)) != 3 {
		t.Errorf("%v %q", err, backupRecords(t, r))
	}
	c.is(func() bool { c.policy = "no"; return true })
	d.mu.Lock()
	d.refuse = nil
	d.mu.Unlock()
	// All of a service's that run, of whatever generation, are paused; no others.
	old = d.service(r, other, nil)
	stranger := d.service(r, dataRecord("service-two"), nil)
	d.called()
	if _, err := r.BackupData(ctx, rec, "bk_4"); err != nil {
		t.Fatal(err)
	}
	var paused []string
	for _, call := range d.called() {
		if strings.Contains(call, "pause") {
			paused = append(paused, call)
		}
	}
	slices.Sort(paused)
	want := []string{"POST /containers/" + old.name + "/pause", "POST /containers/" + c.name + "/pause", "POST /containers/" + old.name + "/unpause", "POST /containers/" + c.name + "/unpause"}
	slices.Sort(want)
	if !slices.Equal(paused, want) || strings.Contains(fmt.Sprint(paused), stranger.name) {
		t.Errorf("%q", paused)
	}
	if containers, volumes := d.present(c.name, old.name, stranger.name); len(containers) > 0 || len(volumes) != 6 {
		t.Errorf("%q %q", containers, volumes)
	}
}

// Whatever becomes of the copy, the service goes on.
func TestServiceIsResumedWhateverBecomesOfTheCopy(t *testing.T) {
	for name, tc := range map[string]struct {
		refuse func(call string) int
		edit   func(program, config string) (string, string)
		code   string
	}{
		"it cannot be paused": {refuse: func(call string) int {
			if strings.HasSuffix(call, "/pause") {
				return 500
			}
			return 0
		}, code: "untyped"},
		"it is not told to begin": {refuse: func(call string) int {
			if strings.HasSuffix(call, "-help/archive") {
				return 500
			}
			return 0
		}, code: "untyped"},
		"the disk is full": {edit: func(program, config string) (string, string) {
			return strings.ReplaceAll(program, "space.f_bavail * space.f_frsize", "(512 << 20) + 10"), config
		}, code: "STORAGE_LIMIT_EXCEEDED"},
		"it breaks": {edit: func(program, config string) (string, string) {
			return strings.Replace(program, "print(json.dumps({'copied': True}), flush=True)", "raise Exception('broken')", 1), config
		}, code: "untyped"},
		"it breaks afterwards": {edit: func(program, config string) (string, string) {
			return strings.Replace(program, "settle(os.path.join", "raise Exception('broken')\n    settle(os.path.join", 1), config
		}, code: "untyped"},
		"it says nothing": {edit: func(program, config string) (string, string) {
			return "print('{\"copied\": true}\\n{}')", config
		}, code: "untyped"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDataDocker(t, nil)
			d.refuse, d.edit = tc.refuse, tc.edit
			r := d.runner("")
			rec := dataRecord("service-one")
			d.setData(r, rec, map[string]string{"a": "12345678901"})
			c := d.service(r, rec, nil)
			_, err := r.BackupData(context.Background(), rec, "bk_1")
			if !strings.HasPrefix(code(err), tc.code) || err == nil {
				t.Error(err)
			}
			if c.is(func() bool { return c.paused }) {
				t.Error("it is paused")
			}
			containers, volumes := d.present(c.name)
			_, _, _, _, data := r.names(rec)
			if len(containers) > 0 || !slices.Equal(volumes, []string{data}) || len(backupRecords(t, r)) > 0 {
				t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
			}
			if list, err := r.DataBackups(context.Background(), rec); err != nil || len(list) > 0 {
				t.Errorf("%v %+v", err, list)
			}
			d.mu.Lock()
			d.refuse, d.edit = nil, nil
			d.mu.Unlock()
			if _, err := r.BackupData(context.Background(), rec, "bk_1"); err != nil {
				t.Error(err)
			}
		})
	}
}

// What cannot be resumed at once is tried again, by this process and by the next.
func TestServiceThatCannotBeResumedIsTriedAgain(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	c := d.service(r, rec, nil)
	var left atomic.Int64
	left.Store(3)
	d.refuse = func(call string) int {
		if strings.HasSuffix(call, "/unpause") && left.Add(-1) >= 0 {
			return 500
		}
		return 0
	}
	began := time.Now()
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	if c.is(func() bool { return c.paused }) || time.Since(began) < 2*resumeRetry || len(backupRecords(t, r)) != 1 {
		t.Errorf("%s %q", time.Since(began), backupRecords(t, r))
	}
	// This process ends before it can.
	left.Store(1 << 30)
	done := make(chan error, 1)
	go func() { _, err := r.BackupData(ctx, rec, "bk_2"); done <- err }()
	soon(t, "paused", func() bool { return c.is(func() bool { return c.paused }) })
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	if !c.is(func() bool { return c.paused }) {
		t.Fatal("who resumed it?")
	}
	next := d.runner("")
	if err := next.ReconcileBackups(ctx); err == nil || !strings.Contains(err.Error(), ".paused") {
		t.Error(err)
	}
	if !c.is(func() bool { return c.paused }) {
		t.Fatal("who resumed it?")
	}
	left.Store(0)
	if err := next.ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
	if c.is(func() bool { return c.paused }) {
		t.Error("it is paused")
	}
	// What that one had asked for may come about only now.
	marker := r.dataBase(rec) + ".paused"
	for range 2 {
		c.pause()
		if !slices.Contains(backupRecords(t, next), marker) {
			t.Fatalf("%q", backupRecords(t, next))
		}
		if err := next.ReconcileBackups(ctx); err != nil || c.is(func() bool { return c.paused }) {
			t.Error(err)
		}
	}
	// The same service is backed up meanwhile: that is undone also.
	c.pause()
	if _, err := next.BackupData(ctx, rec, "bk_3"); err != nil || c.is(func() bool { return c.paused }) {
		t.Error(err)
	}
	c.pause()
	if err := next.ReconcileBackups(ctx); err != nil || c.is(func() bool { return c.paused }) {
		t.Error(err)
	}
	// After a while it does not come about any more.
	long := time.Now().Add(-pauseLate - time.Second)
	if err := os.Chtimes(next.backupState(marker), long, long); err != nil {
		t.Fatal(err)
	}
	if err := next.ReconcileBackups(ctx); err != nil || slices.Contains(backupRecords(t, next), marker) {
		t.Errorf("%v %q", err, backupRecords(t, next))
	}
	c.pause()
	if err := next.ReconcileBackups(ctx); err != nil || !c.is(func() bool { return c.paused }) {
		t.Errorf("who resumed it? %v", err)
	}
	c.unpause()
}

// Whoever waits for a pause may not wait for its end.
func TestPauseThatIsNotAnsweredIsUndone(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	c := d.service(r, rec, nil)
	marker := r.dataBase(rec) + ".paused"
	// Its request is not called off with what it is for.
	g := d.hold(func(call string) bool { return strings.HasSuffix(call, "/pause") })
	gone, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { _, err := r.BackupData(gone, rec, "bk_1"); done <- err }()
	<-g.come
	cancel()
	time.Sleep(50 * time.Millisecond)
	g.release()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if c.is(func() bool { return c.paused }) || len(backupRecords(t, r)) > 0 {
		t.Errorf("%q", backupRecords(t, r))
	}
	// The connection breaks: it may come about when nobody expects it any more.
	r.http.Transport = failingCall{r.http.Transport, "/pause"}
	if _, err := r.BackupData(ctx, rec, "bk_1"); err == nil {
		t.Error("it is there")
	}
	if !slices.Contains(backupRecords(t, r), marker) {
		t.Fatalf("%q", backupRecords(t, r))
	}
	c.pause()
	if err := r.ReconcileBackups(ctx); err != nil || c.is(func() bool { return c.paused }) {
		t.Error(err)
	}
	if containers, volumes := d.helped(r, rec); len(containers)+len(volumes) > 0 {
		t.Errorf("%q %q", containers, volumes)
	}
	// A record that nobody can make sense of is said to be one.
	for _, text := range []string{"", "{", `{"containers":["../x"]}`} {
		if err := os.WriteFile(r.backupState(marker), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if err := r.ReconcileBackups(ctx); err == nil || !strings.Contains(err.Error(), marker) {
			t.Errorf("%q: %v", text, err)
		}
		if _, err := r.BackupData(ctx, rec, "bk_1"); err == nil {
			t.Errorf("%q: it is there", text)
		}
	}
}

// failingCall breaks the connection at some calls.
type failingCall struct {
	next http.RoundTripper
	call string
}

func (f failingCall) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, f.call) {
		return nil, errors.New("the connection broke")
	}
	return f.next.RoundTrip(r)
}

// If nobody hears how far a copy is, it is waited for to its end.
func TestCopyThatIsNotHeardIsWaitedFor(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	c := d.service(r, rec, nil)
	d.mu.Lock()
	d.deaf = true
	d.mu.Unlock()
	var paused atomic.Bool
	d.stall = func(call string) {
		if strings.HasSuffix(call, "-help/wait") && c.is(func() bool { return c.paused }) {
			paused.Store(true)
		}
	}
	backup, err := r.BackupData(ctx, rec, "bk_1")
	if err != nil || backup.Files != 7 || !paused.Load() {
		t.Errorf("%v %+v", err, backup)
	}
	if c.is(func() bool { return c.paused }) {
		t.Error("it is paused")
	}
}

// gate holds up calls to Docker, from when the first comes until it is opened.
type gate struct {
	come chan struct{}
	open chan struct{}
	once sync.Once
	free sync.Once
}

func (d *dataDocker) hold(which func(call string) bool) *gate {
	g := &gate{come: make(chan struct{}), open: make(chan struct{})}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stall = func(call string) {
		if which(call) {
			g.once.Do(func() { close(g.come) })
			<-g.open
		}
	}
	d.t.Cleanup(g.release)
	return g
}

func (g *gate) release() { g.free.Do(func() { close(g.open) }) }

// While the files of a service are copied nothing else is done to it or its data.
// What is left of the work then keeps nobody.
func TestNothingElseIsDoneWhileDataIsCopied(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	if _, err := r.BackupData(ctx, rec, "bk_0"); err != nil {
		t.Fatal(err)
	}
	c := d.service(r, rec, nil)
	copying := d.hold(func(call string) bool { return strings.HasSuffix(call, "-help/archive") })
	done := make(chan error, 1)
	go func() { _, err := r.BackupData(ctx, rec, "bk_1"); done <- err }()
	<-copying.come
	d.called()
	others := map[string]func(context.Context) error{
		"start":   func(ctx context.Context) error { _, err := r.Start(ctx, Launch{Record: rec}); return err },
		"stop":    func(ctx context.Context) error { return r.Stop(ctx, rec) },
		"renew":   func(ctx context.Context) error { return r.Renew(ctx, rec) },
		"restore": func(ctx context.Context) error { return r.RestoreData(ctx, rec, "bk_0") },
		"delete":  func(ctx context.Context) error { return r.DeleteData(ctx, rec) },
		"drop":    func(ctx context.Context) error { return r.DeleteDataBackup(ctx, rec, "bk_0") },
		"backup":  func(ctx context.Context) error { _, err := r.BackupData(ctx, rec, "bk_2"); return err },
	}
	for name, other := range others {
		short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
		err := other(short)
		cancel()
		var typed *Error
		if !errors.As(err, &typed) || typed.Code != "RUNNER_UNAVAILABLE" || !typed.Retryable {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Nor is it stopped for what it has, or because its time is over.
	if _, free := r.tryLockData(r.dataBase(rec)); free {
		t.Error("it is free")
	}
	expired := rec
	expired.LeaseExpiresAt = time.Now().Add(-time.Minute)
	if err := os.MkdirAll(r.opts.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.saveLaunch(expired, true); err != nil {
		t.Fatal(err)
	}
	if err := r.ReconcileOwned(ctx); err != nil {
		t.Error(err)
	}
	if err := r.ReconcileBackups(ctx); err != nil {
		t.Error(err)
	}
	if calls := d.called(); len(calls) > 0 {
		t.Errorf("%q", calls)
	}
	// Other services are not concerned, and what there is can be listed and read.
	other := dataRecord("service-two")
	d.setData(r, other, map[string]string{"a": "1"})
	d.mu.Lock()
	d.stall = nil
	d.mu.Unlock()
	if _, err := r.BackupData(ctx, other, "bk_1"); err != nil {
		t.Error(err)
	}
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 1 {
		t.Errorf("%v %+v", err, list)
	}
	if tree, err := backupTree(t, r, rec, "bk_0"); err != nil || !maps.Equal(tree, someDataBackedUp()) {
		t.Errorf("%v %q", err, tree)
	}
	settling := d.hold(func(call string) bool { return strings.HasSuffix(call, "-help/wait") })
	copying.release()
	<-settling.come
	if c.is(func() bool { return c.paused }) {
		t.Error("it is paused")
	}
	// The files are copied, the backup is not there yet.
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 1 {
		t.Errorf("%v %+v", err, list)
	}
	d.called()
	if err := r.ReconcileOwned(ctx); err != nil {
		t.Error(err)
	}
	if calls := d.called(); !slices.Contains(calls, "POST /containers/"+c.name+"/stop") {
		t.Errorf("%q", calls)
	}
	settling.release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 2 {
		t.Errorf("%v %+v", err, list)
	}
	if len(r.data.held)+len(r.data.making) > 0 {
		t.Errorf("%v %v", r.data.held, r.data.making)
	}
}

// A service that has more than it may have is stopped once its files are copied,
// not while.
func TestStorageStopWaitsForTheCopy(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	c := d.service(r, rec, nil)
	if err := os.MkdirAll(r.opts.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.saveLaunch(rec, true); err != nil {
		t.Fatal(err)
	}
	copying := d.hold(func(call string) bool { return strings.HasSuffix(call, "-help/archive") })
	done := make(chan error, 1)
	go func() { _, err := r.BackupData(ctx, rec, "bk_1"); done <- err }()
	<-copying.come
	d.called()
	full := rec
	full.LastError = &Error{Code: "STORAGE_LIMIT_EXCEEDED", Message: "the service has more data than it may have"}
	r.queueStorageStop(full)
	time.Sleep(200 * time.Millisecond)
	if calls := d.called(); len(calls) > 0 {
		t.Errorf("while it is copied: %q", calls)
	}
	copying.release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	soon(t, "stopped", func() bool { return c.is(func() bool { return !c.running }) })
}

// Whoever asked for a backup may not want it any more.
func TestBackupThatIsCalledOffLeavesNothing(t *testing.T) {
	for name, which := range map[string]string{"while it is copied": "-help/archive", "afterwards": "-help/wait", "before": "/volumes/create"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDataDocker(t, nil)
			r := d.runner("")
			rec := dataRecord("service-one")
			d.setData(r, rec, someData)
			c := d.service(r, rec, nil)
			ctx, cancel := context.WithCancel(context.Background())
			g := d.hold(func(call string) bool { return strings.Contains(call, which) })
			done := make(chan error, 1)
			go func() { _, err := r.BackupData(ctx, rec, "bk_1"); done <- err }()
			<-g.come
			d.mu.Lock()
			d.stall = nil
			d.mu.Unlock()
			cancel()
			if which != "/volumes/create" { // which is waited for a moment
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Error(err)
				}
			} else {
				g.release()
				if err := <-done; err == nil {
					t.Error("it is there")
				}
			}
			if c.is(func() bool { return c.paused }) {
				t.Error("it is paused")
			}
			_, _, _, _, data := r.names(rec)
			if containers, volumes := d.present(c.name); len(containers) > 0 || !slices.Equal(volumes, []string{data}) || len(backupRecords(t, r)) > 0 {
				t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
			}
		})
	}
}

// The runner may be told to stop at any time: a service does not stay paused then.
func TestStoppingRunnerResumesServices(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec := dataRecord("service-one")
	d.setData(r, rec, someData)
	c := d.service(r, rec, nil)
	g := d.hold(func(call string) bool { return strings.HasSuffix(call, "-help/archive") })
	done := make(chan error, 1)
	go func() { _, err := r.BackupData(context.Background(), rec, "bk_1"); done <- err }()
	<-g.come
	began := time.Now()
	if err := r.Close(); err != nil {
		t.Error(err)
	}
	if err := <-done; err == nil || time.Since(began) > 5*time.Second {
		t.Errorf("%v after %s", err, time.Since(began))
	}
	if c.is(func() bool { return c.paused }) || len(backupRecords(t, r)) > 0 {
		t.Errorf("%q", backupRecords(t, r))
	}
	for name, do := range map[string]func() error{
		"backup": func() error { _, err := r.BackupData(context.Background(), rec, "bk_1"); return err },
		"receive": func() error {
			_, err := r.ReceiveDataBackup(context.Background(), rec, "bk_1", strings.NewReader(""))
			return err
		},
		"restore": func() error { return r.RestoreData(context.Background(), rec, "bk_1") },
	} {
		if err := do(); code(err) != "RUNNER_UNAVAILABLE" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Two ask for the same backup: it is made once.
func TestBackupIsMadeOnce(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	var wait sync.WaitGroup
	results := make([]DataBackup, 4)
	for i := range results {
		wait.Add(1)
		go func() {
			defer wait.Done()
			var err error
			if results[i], err = r.BackupData(ctx, rec, "bk_1"); err != nil {
				t.Error(err)
			}
		}()
	}
	wait.Wait()
	for _, result := range results {
		if mustJSON(t, result) != mustJSON(t, results[0]) {
			t.Errorf("%+v", results)
		}
	}
	started := 0
	for _, call := range d.called() {
		if strings.HasSuffix(call, "-help/start") {
			started++
		}
	}
	if started != 1 {
		t.Errorf("%d copies", started)
	}
}

// A backup that somebody sends for long keeps who asks for the same one waiting,
// and nobody else.
func TestDataDoesNotWaitForABackup(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	sender := &waitingReader{data: entriesTar(t, tarFile("a", "1"))[:600], come: make(chan struct{}), until: make(chan struct{})}
	sent, made := make(chan error, 1), make(chan error, 1)
	go func() { _, err := r.ReceiveDataBackup(ctx, rec, "one", sender); sent <- err }()
	<-sender.come
	go func() { _, err := r.BackupData(ctx, rec, "one"); made <- err }()
	// It waits for a while, and the service is free all the time.
	for range 20 {
		time.Sleep(5 * time.Millisecond)
		free, cancel := context.WithTimeout(ctx, time.Second)
		unlock, err := r.lockData(free, r.dataBase(rec))
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		unlock()
	}
	select {
	case err := <-made:
		t.Errorf("it did not wait: %v", err)
	default:
	}
	gone, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	if _, err := r.BackupData(gone, rec, "one"); code(err) != "RUNNER_UNAVAILABLE" {
		t.Error(err)
	}
	cancel()
	close(sender.until)
	if err := <-sent; err == nil {
		t.Error("it was received")
	}
	if err := <-made; err != nil {
		t.Error(err)
	}
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 1 || list[0].Files != 7 {
		t.Errorf("%v %+v", err, list)
	}
	if len(r.data.held)+len(r.data.making) > 0 {
		t.Errorf("%v %v", r.data.held, r.data.making)
	}
}

// Deleting a service's data calls off what is being made of its backups, and
// nothing of another service's.
// A backup that is called off when nothing stops it any more is still made; the
// deletion waits for it, and takes it along.
func TestDeletedDataWaitsForWhatItCallsOff(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	volume := r.backupVolume(rec, "bk_1")
	var held atomic.Bool
	g := d.hold(func(call string) bool {
		if call != "DELETE /containers/"+volume+"-help" {
			return false
		}
		d.mu.Lock()
		c := d.containers[volume+"-help"]
		var ended chan struct{}
		if c != nil {
			ended = c.ended
		}
		d.mu.Unlock()
		if ended == nil {
			return false
		}
		select {
		case <-ended: // the copy is done: what follows is that its record is written
			return held.CompareAndSwap(false, true)
		default:
			return false
		}
	})
	made := make(chan error, 1)
	go func() { _, err := r.BackupData(ctx, rec, "bk_1"); made <- err }()
	<-g.come
	deleted := make(chan error, 1)
	go func() { deleted <- r.DeleteData(ctx, rec) }()
	time.Sleep(300 * time.Millisecond)
	g.release()
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	<-made // made or not: either is gone with the data
	if records := backupRecords(t, r); len(records) > 0 {
		t.Errorf("%q", records)
	}
	if _, volumes := d.present(); slices.Contains(volumes, volume) {
		t.Errorf("%q", volumes)
	}
}

func TestDeletedDataCallsOffItsOwnBackups(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, other, ctx := dataRecord("service-one"), dataRecord("service-two"), context.Background()
	for _, rec := range []Record{rec, other} {
		d.setData(r, rec, someData)
	}
	g := d.hold(func(call string) bool { return strings.HasSuffix(call, "-help/wait") })
	mine, theirs := make(chan error, 1), make(chan error, 1)
	go func() { _, err := r.BackupData(ctx, rec, "bk_1"); mine <- err }()
	<-g.come
	go func() { _, err := r.BackupData(ctx, other, "bk_1"); theirs <- err }()
	soon(t, "both copied", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		waiting := 0
		for _, call := range d.calls {
			if strings.HasSuffix(call, "-help/wait") {
				waiting++
			}
		}
		return waiting >= 2
	})
	deleted := make(chan error, 1)
	go func() { deleted <- r.DeleteData(ctx, rec) }()
	select {
	case err := <-mine:
		if err == nil {
			t.Error("it was made")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it was not called off")
	}
	select {
	case err := <-theirs:
		t.Fatalf("another's was called off: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	g.release()
	if err := errors.Join(<-deleted, <-theirs); err != nil {
		t.Error(err)
	}
	if list, err := r.DataBackups(ctx, other); err != nil || len(list) != 1 {
		t.Errorf("%v %+v", err, list)
	}
	_, _, _, _, data := r.names(other)
	if containers, volumes := d.present(); len(containers) > 0 || !slices.Equal(volumes, []string{r.backupVolume(other, "bk_1"), data}) {
		t.Errorf("%q %q", containers, volumes)
	}
}

// A record is taken only for the backup whose name it has and which it says it is.
// A volume that has the name of a backup and is not one is left alone.
func TestVolumesThatAreNotBackupsAreLeftAlone(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	for id, labels := range map[string]map[string]string{
		"bk_1": {"made": "by hand"},
		"bk_2": r.labels(rec, false), // of the service, as its data is
	} {
		volume := r.backupVolume(rec, id)
		d.makeVolume(volume, labels)
		if _, err := r.BackupData(ctx, rec, id); code(err) != "PERMISSION_DENIED" {
			t.Errorf("%s: %v", id, err)
		}
		if _, volumes := d.present(); !slices.Contains(volumes, volume) {
			t.Errorf("%s is gone", id)
		}
	}
}

func TestRecordsThatAreNotTheirOwnAreNotTaken(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	for _, id := range []string{"bk_1", "bk_2"} {
		if _, err := r.BackupData(ctx, rec, id); err != nil {
			t.Fatal(err)
		}
	}
	file := r.backupState(r.backupVolume(rec, "bk_2") + ".json")
	right, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := r.loadBackup(file)
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.ReadFile(r.backupState(r.backupVolume(rec, "bk_1") + ".json"))
	if err != nil {
		t.Fatal(err)
	}
	doctored := func(change func(*savedBackup)) []byte {
		copied := saved
		copied.Labels = maps.Clone(saved.Labels)
		change(&copied)
		return []byte(mustJSON(t, copied))
	}
	for name, content := range map[string][]byte{
		"another's":           other,
		"of another ID":       doctored(func(s *savedBackup) { s.ID = "bk_9" }),
		"of another service":  doctored(func(s *savedBackup) { s.Labels["pogo.web.service"] = "service-two" }),
		"of another volume":   doctored(func(s *savedBackup) { s.Volume = r.backupVolume(rec, "bk_1") }),
		"without what it has": doctored(func(s *savedBackup) { s.Digest = "x" }),
		"of what was deleted": doctored(func(s *savedBackup) { s.Deleted = true }),
	} {
		if err := os.WriteFile(file, content, 0600); err != nil {
			t.Fatal(err)
		}
		_, readErr := r.ReadDataBackup(ctx, rec, "bk_2")
		for i, err := range []error{readErr, r.RestoreData(ctx, rec, "bk_2")} {
			if code(err) != CodeBackupNotFound {
				t.Errorf("%s %d: %v", name, i, err)
			}
		}
		if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 1 || list[0].ID != "bk_1" {
			t.Errorf("%s: %v %+v", name, err, list)
		}
	}
	if err := os.WriteFile(file, right, 0600); err != nil {
		t.Fatal(err)
	}
	if tree, err := backupTree(t, r, rec, "bk_2"); err != nil || !maps.Equal(tree, someDataBackedUp()) {
		t.Errorf("%v %q", err, tree)
	}
}

// What an attempt left in Docker is no hindrance to the next.
func TestLeftoversOfAnAttemptAreReplaced(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	_, _, _, _, data := r.names(rec)
	for _, id := range []string{"bk_1", "upl_1"} {
		volume := r.backupVolume(rec, id)
		dir := d.makeVolume(volume, r.backupLabels(r.labels(rec, false), id, rec.Generation))
		buildTree(t, dir, map[string]string{"files/half": "of it", "go-123": ""})
		d.mu.Lock()
		for _, suffix := range []string{"-help", "-load"} {
			c := &dataContainer{d: d, id: "id-" + volume + suffix, name: volume + suffix, changed: make(chan struct{}), labels: map[string]string{}}
			c.mounts = []dataMount{{volume: volume, dir: dir, target: resultDir}, {volume: data, dir: d.volumeDir(data), target: serviceDataDir}}
			d.containers[c.name] = c
		}
		d.mu.Unlock()
	}
	if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	if tree, err := backupTree(t, r, rec, "bk_1"); err != nil || !maps.Equal(tree, someDataBackedUp()) {
		t.Errorf("%v %q", err, tree)
	}
	if _, err := r.ReceiveDataBackup(ctx, rec, "upl_1", bytes.NewReader(entriesTar(t, tarFile("a", "1")))); err != nil {
		t.Fatal(err)
	}
	if tree, err := backupTree(t, r, rec, "upl_1"); err != nil || !maps.Equal(tree, map[string]string{"a": "1"}) {
		t.Errorf("%v %q", err, tree)
	}
	for _, id := range []string{"bk_1", "upl_1"} {
		if err := r.DeleteDataBackup(ctx, rec, id); err != nil {
			t.Error(err)
		}
	}
	if containers, volumes := d.present(); len(containers) > 0 || !slices.Equal(volumes, []string{data}) {
		t.Errorf("%q %q", containers, volumes)
	}
}

// Several are sent at once; one that is sent while the same is made waits for it.
func TestUploadsGoSideBySide(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	senders := []*waitingReader{}
	results := make(chan error, 2)
	for i, id := range []string{"upl_1", "upl_2"} {
		sender := &waitingReader{data: entriesTar(t, tarFile(id, strings.Repeat("x", 100<<10)))[:50<<10], come: make(chan struct{}), until: make(chan struct{})}
		senders = append(senders, sender)
		go func() { _, err := r.ReceiveDataBackup(ctx, rec, id, sender); results <- err }()
		<-sender.come
		_ = i
	}
	for _, sender := range senders {
		sender.Interrupt()
	}
	for range 2 {
		if err := <-results; code(err) != "RUNNER_UNAVAILABLE" {
			t.Error(err)
		}
	}
	// The same, while it is made.
	g := d.hold(func(call string) bool { return strings.HasSuffix(call, "-help/wait") })
	made := make(chan DataBackup, 1)
	go func() {
		backup, err := r.BackupData(ctx, rec, "same")
		if err != nil {
			t.Error(err)
		}
		made <- backup
	}()
	<-g.come
	sent := make(chan error, 1)
	var got DataBackup
	go func() {
		var err error
		got, err = r.ReceiveDataBackup(ctx, rec, "same", bytes.NewReader(entriesTar(t, tarFile("other", "1"))))
		sent <- err
	}()
	select {
	case err := <-sent:
		t.Fatalf("it did not wait: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	g.release()
	backup := <-made
	if err := <-sent; err != nil || got.Digest != backup.Digest || got.Files != 7 {
		t.Errorf("%v %+v", err, got)
	}
}

// Backups are listed in the order in which they were made, whatever they are
// called.
func TestBackupsAreListedInTheOrderTheyWereMade(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	d.setData(r, rec, someData)
	ids := []string{"zz", "mm", "aa"}
	for _, id := range ids {
		if _, err := r.BackupData(ctx, rec, id); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	list, err := r.DataBackups(ctx, rec)
	var got []string
	for _, b := range list {
		got = append(got, b.ID)
	}
	if err != nil || !slices.Equal(got, ids) {
		t.Errorf("%v %q", err, got)
	}
}

// waitingReader is a sender that waits in the middle of what it sends.
type waitingReader struct {
	data  []byte
	come  chan struct{}
	until chan struct{}
	once  sync.Once
	ended sync.Once
}

// Interrupt is what an HTTP request's body has, by its read deadline.
func (w *waitingReader) Interrupt() { w.ended.Do(func() { close(w.until) }) }

func (w *waitingReader) Read(p []byte) (int, error) {
	if len(w.data) > 0 {
		n := copy(p, w.data)
		w.data = w.data[n:]
		return n, nil
	}
	w.once.Do(func() { close(w.come) })
	<-w.until
	return 0, errors.New("gone")
}

// What is being sent is called off by what would delete it, and keeps nobody else.
func TestUploadIsCalledOff(t *testing.T) {
	for name, off := range map[string]func(r *DockerRunner, rec Record, cancel func()) error{
		"by who sends it": func(_ *DockerRunner, _ Record, cancel func()) error { cancel(); return nil },
		"by the deletion": func(r *DockerRunner, rec Record, _ func()) error {
			return r.DeleteDataBackup(context.Background(), rec, "upl_1")
		},
		"with the data":        func(r *DockerRunner, rec Record, _ func()) error { return r.DeleteData(context.Background(), rec) },
		"by the runner's stop": func(r *DockerRunner, _ Record, _ func()) error { return r.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDataDocker(t, nil)
			r := d.runner("")
			rec := dataRecord("service-one")
			d.setData(r, rec, someData)
			if err := os.MkdirAll(r.opts.StateDir, 0700); err != nil {
				t.Fatal(err)
			}
			whole := entriesTar(t, tarFile("a", strings.Repeat("x", 1<<20)))
			sender := &waitingReader{data: whole[:700<<10], come: make(chan struct{}), until: make(chan struct{})}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := r.ReceiveDataBackup(ctx, rec, "upl_1", sender); done <- err }()
			<-sender.come
			// Only one at a time sends it, others are free.
			_, err := r.ReceiveDataBackup(context.Background(), rec, "upl_1", strings.NewReader(""))
			var typed *Error
			if !errors.As(err, &typed) || typed.Code != "RUNNER_CAPACITY" || !typed.Retryable {
				t.Error(err)
			}
			if _, err := r.BackupData(context.Background(), rec, "bk_1"); err != nil {
				t.Error(err)
			}
			if list, err := r.DataBackups(context.Background(), rec); err != nil || len(list) != 1 {
				t.Errorf("%v %+v", err, list)
			}
			if err := r.ReconcileBackups(context.Background()); err != nil {
				t.Error(err)
			}
			if err := r.DeleteDataBackup(context.Background(), rec, "bk_1"); err != nil {
				t.Error(err)
			}
			ended := make(chan error, 1)
			go func() { ended <- off(r, rec, cancel) }()
			select {
			case err := <-done:
				if err == nil {
					t.Error("it is there")
				}
			case <-time.After(10 * time.Second):
				sender.Interrupt()
				t.Fatal("it was not called off")
			}
			if err := <-ended; err != nil {
				t.Error(err)
			}
			_, _, _, _, data := r.names(rec)
			containers, volumes := d.present(data)
			if len(containers)+len(volumes)+len(backupRecords(t, r)) > 0 {
				t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
			}
		})
	}
}

// What an earlier process had begun to remove may be there for a moment yet, and so
// may its name, and the volumes that it had.
func TestRemovalsThatGoOnAreWaitedFor(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	dir := d.setData(r, rec, someData)
	var mu sync.Mutex
	refused := map[string]int{}
	d.refuse = func(call string) int {
		mu.Lock()
		defer mu.Unlock()
		most := 0
		switch {
		case strings.HasPrefix(call, "DELETE /containers/"), strings.HasPrefix(call, "POST /containers/create ") && !strings.Contains(call, "-read-"):
			most = 2
		case strings.HasPrefix(call, "DELETE /volumes/"):
			most = 4
		}
		if refused[call] < most {
			refused[call]++
			return 409
		}
		return 0
	}
	backup, err := r.BackupData(ctx, rec, "bk_1")
	if err != nil || backup.Files != 7 {
		t.Fatalf("%v %+v", err, backup)
	}
	if _, err := r.ReceiveDataBackup(ctx, rec, "upl_1", strings.NewReader(string(entriesTar(t, tarFile("a", "1"))))); err != nil {
		t.Fatal(err)
	}
	if err := r.RestoreData(ctx, rec, "upl_1"); err != nil {
		t.Fatal(err)
	}
	if got := treeOf(t, dir); !maps.Equal(got, map[string]string{"a": "1"}) {
		t.Errorf("%q", got)
	}
	if err := r.DeleteDataBackup(ctx, rec, "bk_1"); err != nil {
		t.Error(err)
	}
	if volumes := second(d.present()); slices.Contains(volumes, r.backupVolume(rec, "bk_1")) {
		t.Errorf("%q", volumes)
	}
	mu.Lock()
	if len(refused) < 8 {
		t.Errorf("%v", refused)
	}
	mu.Unlock()
	// But not for ever.
	d.mu.Lock()
	d.refuse = func(call string) int {
		if strings.HasPrefix(call, "DELETE /containers/") && strings.HasSuffix(call, "-data-help") {
			return 409
		}
		return 0
	}
	d.mu.Unlock()
	r.builds.patience = 300 * time.Millisecond
	began := time.Now()
	err = r.RestoreData(ctx, rec, "upl_1")
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != "RUNNER_UNAVAILABLE" || typed.Details["replaced"] != false || time.Since(began) > 5*time.Second {
		t.Errorf("%v %+v after %s", err, typed, time.Since(began))
	}
	d.mu.Lock()
	d.refuse = nil
	d.mu.Unlock()
}

// mortal is a runner's way to Docker, which is killed at some call: before that
// is made, or before it is answered.
type mortal struct {
	next  http.RoundTripper
	mu    sync.Mutex
	left  int
	after bool
	dead  bool
	dies  func(call string)
}

var errKilled = errors.New("the runner was killed")

func (m *mortal) RoundTrip(r *http.Request) (*http.Response, error) {
	m.mu.Lock()
	if m.dead {
		m.mu.Unlock()
		return nil, errKilled
	}
	m.left--
	last := m.left == 0
	die := func() {
		if !m.dead {
			m.dead = true
			m.dies(r.Method + " " + r.URL.Path)
		}
	}
	if last && !m.after {
		die()
		m.mu.Unlock()
		return nil, errKilled
	}
	m.mu.Unlock()
	res, err := m.next.RoundTrip(r)
	m.mu.Lock()
	defer m.mu.Unlock()
	if last {
		die()
	}
	if m.dead {
		if err == nil {
			res.Body.Close()
		}
		return nil, errKilled
	}
	return res, err
}

// kills has something done by runners that are killed at each call that they make
// to Docker, and then what a next one finds is checked: while the programs that
// the last one had started still run, or after they have ended.
func kills(t *testing.T, prepare func(d *dataDocker, r *DockerRunner) (act func(r *DockerRunner) error), check func(t *testing.T, d *dataDocker, r *DockerRunner, killed bool)) {
	try := func(t *testing.T, at int, after, settled bool) (killed bool) {
		d := newDataDocker(t, nil)
		act := prepare(d, d.runner(""))
		r := d.runner("")
		state := filepath.Join(d.dir, "state-of-the-next")
		m := &mortal{next: r.http.Transport, left: at, after: after}
		where := ""
		m.dies = func(call string) {
			where = call
			r.builds.cancel(errKilled) // nothing of it goes on, nor waits
			if err := os.CopyFS(state, os.DirFS(d.options.StateDir)); err != nil {
				t.Error(err)
			}
		}
		r.http.Transport, r.stream.Transport = m, m
		ctx := context.Background()
		err := act(r)
		m.mu.Lock()
		killed = m.dead
		m.mu.Unlock()
		if !killed {
			if err != nil {
				t.Errorf("not killed: %v", err)
			}
			state = d.options.StateDir
		}
		_ = r.Close()
		if killed && settled {
			// One that waits to be told to begin does so for long.
			for deadline := time.Now().Add(500 * time.Millisecond); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
				running := false
				d.mu.Lock()
				for _, c := range d.containers {
					running = running || c.command != nil && c.running
				}
				d.mu.Unlock()
				if !running {
					break
				}
			}
		}
		next := d.runner(state)
		for _, name := range backupRecords(t, next) { // as they will be before long
			if strings.HasSuffix(name, ".paused") {
				long := time.Now().Add(-time.Hour)
				_ = os.Chtimes(next.backupState(name), long, long)
			}
		}
		if err := errors.Join(next.ReconcileBackups(ctx), next.sweepReaders(ctx)); err != nil {
			t.Errorf("the next: %v", err)
		}
		check(t, d, next, killed)
		if t.Failed() {
			t.Logf("killed at %s: %s", where, strings.Join(d.called(), "\n"))
		}
		return killed
	}
	most := 0
	for try(t, most+1, false, false) {
		most++
	}
	t.Logf("killed at %d calls", most)
	for at := range most {
		for _, settled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d settled=%t", at+1, settled), func(t *testing.T) {
				t.Parallel()
				try(t, at+1, true, settled)
			})
		}
	}
}

// helped are the containers and volumes that there are besides those of a service.
func (d *dataDocker) helped(r *DockerRunner, rec Record) (containers, volumes []string) {
	name, _, _, _, data := r.names(rec)
	return d.present(name, data)
}

func TestKilledWhileDataIsBackedUp(t *testing.T) {
	rec, ctx := dataRecord("service-one"), context.Background()
	kills(t, func(d *dataDocker, r *DockerRunner) func(*DockerRunner) error {
		d.setData(r, rec, someData)
		d.service(r, rec, nil)
		return func(r *DockerRunner) error {
			_, err := r.BackupData(ctx, rec, "bk_1")
			return err
		}
	}, func(t *testing.T, d *dataDocker, r *DockerRunner, killed bool) {
		name, _, _, _, _ := r.names(rec)
		if c := d.container(name); c.is(func() bool { return c.paused }) {
			t.Error("the service is paused")
		}
		list, err := r.DataBackups(ctx, rec)
		if err != nil {
			t.Fatal(err)
		}
		volume := r.backupVolume(rec, "bk_1")
		containers, volumes := d.helped(r, rec)
		if len(list) == 0 {
			if len(containers)+len(volumes) > 0 || len(backupRecords(t, r)) > 0 {
				t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
			}
		} else if len(containers) > 0 || !slices.Equal(volumes, []string{volume}) || !slices.Equal(backupRecords(t, r), []string{volume + ".json"}) {
			t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
		}
		if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
			t.Fatal(err)
		}
		list, err = r.DataBackups(ctx, rec)
		if err != nil || len(list) != 1 || list[0].ID != "bk_1" || list[0].Generation != 3 || list[0].Files != 7 || list[0].Bytes != 15 {
			t.Errorf("%v %+v", err, list)
		}
		if tree, err := backupTree(t, r, rec, "bk_1"); err != nil || !maps.Equal(tree, someDataBackedUp()) {
			t.Errorf("%v %q", err, tree)
		}
	})
}

func TestKilledWhileABackupIsReceived(t *testing.T) {
	rec, ctx := dataRecord("service-one"), context.Background()
	sent := entriesTar(t, tarFile("a", "one"), tarFile("b/c", "two"))
	kills(t, func(d *dataDocker, r *DockerRunner) func(*DockerRunner) error {
		d.setData(r, rec, someData)
		return func(r *DockerRunner) error {
			_, err := r.ReceiveDataBackup(ctx, rec, "bk_1", strings.NewReader(string(sent)))
			return err
		}
	}, func(t *testing.T, d *dataDocker, r *DockerRunner, killed bool) {
		list, err := r.DataBackups(ctx, rec)
		if err != nil {
			t.Fatal(err)
		}
		volume := r.backupVolume(rec, "bk_1")
		containers, volumes := d.helped(r, rec)
		if len(list) == 0 {
			if len(containers)+len(volumes) > 0 || len(backupRecords(t, r)) > 0 {
				t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
			}
		} else if len(containers) > 0 || !slices.Equal(volumes, []string{volume}) || !slices.Equal(backupRecords(t, r), []string{volume + ".json"}) {
			t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
		}
		backup, err := r.ReceiveDataBackup(ctx, rec, "bk_1", strings.NewReader(string(sent)))
		if err != nil || backup.Files != 2 || backup.Bytes != 6 {
			t.Fatalf("%v %+v", err, backup)
		}
		if tree, err := backupTree(t, r, rec, "bk_1"); err != nil || !maps.Equal(tree, map[string]string{"a": "one", "b/c": "two"}) {
			t.Errorf("%v %q", err, tree)
		}
	})
}

func TestKilledWhileDataIsReplaced(t *testing.T) {
	rec, ctx := dataRecord("service-one"), context.Background()
	old := map[string]string{"old": "data", "app.db": "of now", "a": "was a directory", "sub/x": "1", "sub/y/z": "2"}
	kills(t, func(d *dataDocker, r *DockerRunner) func(*DockerRunner) error {
		d.setData(r, rec, someData)
		if _, err := r.BackupData(ctx, rec, "bk_1"); err != nil {
			d.t.Fatal(err)
		}
		d.setData(r, rec, old)
		return func(r *DockerRunner) error { return r.RestoreData(ctx, rec, "bk_1") }
	}, func(t *testing.T, d *dataDocker, r *DockerRunner, killed bool) {
		_, _, _, _, data := r.names(rec)
		volume := r.backupVolume(rec, "bk_1")
		if got := treeOf(t, d.volumeDir(data)); !maps.Equal(got, old) && !maps.Equal(got, someDataBackedUp()) || !killed && maps.Equal(got, old) {
			t.Errorf("%q", got)
		}
		containers, volumes := d.helped(r, rec)
		if len(containers) > 0 || !slices.Equal(volumes, []string{volume}) || !slices.Equal(backupRecords(t, r), []string{volume + ".json"}) || r.dataReplaced(data) {
			t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
		}
		if err := r.RestoreData(ctx, rec, "bk_1"); err != nil {
			t.Fatal(err)
		}
		if got := treeOf(t, d.volumeDir(data)); !maps.Equal(got, someDataBackedUp()) {
			t.Errorf("%q", got)
		}
		if tree, err := backupTree(t, r, rec, "bk_1"); err != nil || !maps.Equal(tree, someDataBackedUp()) {
			t.Errorf("%v %q", err, tree)
		}
	})
}

func TestKilledWhileABackupIsDeleted(t *testing.T) {
	rec, ctx := dataRecord("service-one"), context.Background()
	kills(t, func(d *dataDocker, r *DockerRunner) func(*DockerRunner) error {
		d.setData(r, rec, someData)
		for _, id := range []string{"bk_1", "bk_2"} {
			if _, err := r.BackupData(ctx, rec, id); err != nil {
				d.t.Fatal(err)
			}
		}
		return func(r *DockerRunner) error { return r.DeleteDataBackup(ctx, rec, "bk_1") }
	}, func(t *testing.T, d *dataDocker, r *DockerRunner, killed bool) {
		list, err := r.DataBackups(ctx, rec)
		if err != nil || len(list) == 0 || list[len(list)-1].ID != "bk_2" || !killed && len(list) > 1 {
			t.Fatalf("%v %+v", err, list)
		}
		if len(list) == 2 {
			if tree, err := backupTree(t, r, rec, "bk_1"); err != nil || !maps.Equal(tree, someDataBackedUp()) {
				t.Errorf("%v %q", err, tree)
			}
		} else if containers, volumes := d.helped(r, rec); len(containers) > 0 || len(volumes) != 1 {
			t.Errorf("%q %q", containers, volumes)
		}
		if err := r.DeleteDataBackup(ctx, rec, "bk_1"); err != nil {
			t.Fatal(err)
		}
		last := r.backupVolume(rec, "bk_2")
		if containers, volumes := d.helped(r, rec); len(containers) > 0 || !slices.Equal(volumes, []string{last}) || !slices.Equal(backupRecords(t, r), []string{last + ".json"}) {
			t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
		}
		if tree, err := backupTree(t, r, rec, "bk_2"); err != nil || !maps.Equal(tree, someDataBackedUp()) {
			t.Errorf("%v %q", err, tree)
		}
	})
}

func TestKilledWhileDataIsDeleted(t *testing.T) {
	rec, other, ctx := dataRecord("service-one"), dataRecord("service-two"), context.Background()
	kills(t, func(d *dataDocker, r *DockerRunner) func(*DockerRunner) error {
		for _, rec := range []Record{rec, other} {
			d.setData(r, rec, someData)
			for _, id := range []string{"bk_1", "bk_2"} {
				if _, err := r.BackupData(ctx, rec, id); err != nil {
					d.t.Fatal(err)
				}
			}
		}
		return func(r *DockerRunner) error { return r.DeleteData(ctx, rec) }
	}, func(t *testing.T, d *dataDocker, r *DockerRunner, killed bool) {
		if err := r.DeleteData(ctx, rec); err != nil {
			t.Fatal(err)
		}
		_, _, _, _, data := r.names(other)
		want := []string{r.backupVolume(other, "bk_1"), r.backupVolume(other, "bk_2"), data}
		slices.Sort(want)
		if containers, volumes := d.present(); len(containers) > 0 || !slices.Equal(volumes, want) || len(backupRecords(t, r)) != 2 {
			t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
		}
		for _, id := range []string{"bk_1", "bk_2"} {
			if tree, err := backupTree(t, r, other, id); err != nil || !maps.Equal(tree, someDataBackedUp()) {
				t.Errorf("%v %q", err, tree)
			}
		}
	})
}
