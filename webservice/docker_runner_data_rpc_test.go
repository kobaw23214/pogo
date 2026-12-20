package webservice

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// rpcBackuper answers what it was told to, and remembers what it was asked.
type rpcBackuper struct {
	rpcBuilder
	content func() (io.ReadCloser, error)
}

var rpcBackup = DataBackup{ID: "bk_1", Generation: 3, Files: 7, Bytes: 15, Digest: digestID("x"), CreatedAt: entryTime, Skipped: 2, SkippedNames: []string{"a/ä", "b"}}

func (b *rpcBackuper) wait() {
	if b.block != nil {
		<-b.block
	}
}
func (b *rpcBackuper) BackupData(_ context.Context, rec Record, id string) (DataBackup, error) {
	b.ask("backup", rec.ServiceID, id)
	b.wait()
	return rpcBackup, b.err
}
func (b *rpcBackuper) ReceiveDataBackup(_ context.Context, rec Record, id string, content io.Reader) (DataBackup, error) {
	b.ask("receive", rec.ServiceID, id)
	b.wait()
	if b.refuse != nil {
		_, _ = io.ReadFull(content, make([]byte, 10))
		return DataBackup{}, b.refuse
	}
	data, err := io.ReadAll(content)
	b.mu.Lock()
	b.source = data
	b.mu.Unlock()
	return rpcBackup, errors.Join(err, b.err)
}
func (b *rpcBackuper) DataBackups(_ context.Context, rec Record) ([]DataBackup, error) {
	b.ask("list", rec.ServiceID)
	if b.err != nil {
		return nil, b.err
	}
	return []DataBackup{rpcBackup, rpcBackup}, nil
}
func (b *rpcBackuper) ReadDataBackup(_ context.Context, rec Record, id string) (io.ReadCloser, error) {
	b.ask("read", rec.ServiceID, id)
	if b.err != nil {
		return nil, b.err
	}
	return b.content()
}
func (b *rpcBackuper) RestoreData(_ context.Context, rec Record, id string) error {
	b.ask("restore", rec.ServiceID, id)
	b.wait()
	return b.err
}
func (b *rpcBackuper) DeleteDataBackup(_ context.Context, rec Record, id string) error {
	b.ask("delete", rec.ServiceID, id)
	return b.err
}

// named is a stream that knows what it should be.
type named struct {
	io.Reader
	digest string
}

func (n named) Digest() string { return n.digest }
func (n named) Close() error   { return nil }

func TestRunnerRPCCarriesDataBackups(t *testing.T) {
	tree := newTree()
	archive := archiveOfTree(t, tree)
	backend := &rpcBackuper{content: func() (io.ReadCloser, error) { return named{bytes.NewReader(archive), tree.digest}, nil }}
	client, _, _ := buildRPC(t, backend)
	ctx, rec := context.Background(), dataRecord("service-one")
	rec.Spec.Name = "line\nbreaks and \"quotes\""
	backup, err := client.BackupData(ctx, rec, "bk_1")
	if err != nil || mustJSON(t, backup) != mustJSON(t, rpcBackup) {
		t.Errorf("%v %+v", err, backup)
	}
	sent := bytes.Repeat([]byte("0123456789abcde\n"), 3<<20/16)
	backup, err = client.ReceiveDataBackup(ctx, rec, "bk_2", io.MultiReader(bytes.NewReader(sent)))
	if err != nil || mustJSON(t, backup) != mustJSON(t, rpcBackup) || !bytes.Equal(backend.source, sent) {
		t.Errorf("%v %+v %d", err, backup, len(backend.source))
	}
	if _, err := client.ReceiveDataBackup(ctx, rec, "bk_3", strings.NewReader("")); err != nil || len(backend.source) > 0 {
		t.Errorf("%v %d", err, len(backend.source))
	}
	list, err := client.DataBackups(ctx, rec)
	if err != nil || len(list) != 2 || mustJSON(t, list[1]) != mustJSON(t, rpcBackup) {
		t.Errorf("%v %+v", err, list)
	}
	content, err := client.ReadDataBackup(ctx, rec, "bk_1")
	if err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(content); err != nil || !bytes.Equal(data, archive) {
		t.Errorf("%v %d", err, len(data))
	}
	if err := errors.Join(content.Close(), client.RestoreData(ctx, rec, "bk_1"), client.DeleteDataBackup(ctx, rec, "bk_1")); err != nil {
		t.Error(err)
	}
	want := []string{`["backup","service-one","bk_1"]`, `["receive","service-one","bk_2"]`, `["receive","service-one","bk_3"]`, `["list","service-one"]`, `["read","service-one","bk_1"]`, `["restore","service-one","bk_1"]`, `["delete","service-one","bk_1"]`}
	if !slices.Equal(backend.asked, want) {
		t.Errorf("%q", backend.asked)
	}
	// What is refused is refused, in the runner's words.
	backend.err = &Error{Code: CodeBackupInvalid, Message: "words", Details: map[string]any{"path": "a/b"}, Retryable: true}
	_, backupErr := client.BackupData(ctx, rec, "x")
	_, receiveErr := client.ReceiveDataBackup(ctx, rec, "x", strings.NewReader("y"))
	_, listErr := client.DataBackups(ctx, rec)
	_, readErr := client.ReadDataBackup(ctx, rec, "x")
	for i, err := range []error{backupErr, receiveErr, listErr, readErr, client.RestoreData(ctx, rec, "x"), client.DeleteDataBackup(ctx, rec, "x")} {
		var typed *Error
		if !errors.As(err, &typed) || typed.Code != CodeBackupInvalid || typed.Message != "words" || typed.Details["path"] != "a/b" || !typed.Retryable {
			t.Errorf("%d: %v", i, err)
		}
	}
}

// What a backup is read of is what the runner says it is, to its end.
func TestRunnerRPCBackupStreamsAreChecked(t *testing.T) {
	tree := newTree()
	archive := archiveOfTree(t, tree)
	for name, tc := range map[string]struct {
		content io.Reader
		digest  string
		code    string
	}{
		"whole":            {bytes.NewReader(archive), tree.digest, ""},
		"another":          {bytes.NewReader(archive), digestID("x"), CodeBackupInvalid},
		"changed":          {bytes.NewReader(bytes.Replace(archive, []byte("abc"), []byte("abd"), 2)), tree.digest, CodeBackupInvalid},
		"no archive":       {strings.NewReader(strings.Repeat("x", 4096)), tree.digest, CodeBackupInvalid},
		"short":            {bytes.NewReader(archive[:len(archive)-2048]), tree.digest, CodeBackupInvalid},
		"it breaks off":    {failing{bytes.NewReader(archive), errors.New("gone")}, tree.digest, "RUNNER_UNAVAILABLE"},
		"damaged, it says": {failing{bytes.NewReader(archive), storedBackup.damaged("a")}, tree.digest, CodeBackupInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			client, _, _ := buildRPC(t, &rpcBackuper{content: func() (io.ReadCloser, error) { return named{tc.content, tc.digest}, nil }})
			content, err := client.ReadDataBackup(context.Background(), dataRecord("service-one"), "bk_1")
			if err != nil {
				t.Fatal(err)
			}
			defer content.Close()
			_, err = io.Copy(io.Discard, content)
			if code(err) != tc.code {
				t.Error(err)
			}
		})
	}
	client, _, _ := buildRPC(t, &rpcBackuper{content: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(archive)), nil }})
	content, err := client.ReadDataBackup(context.Background(), dataRecord("service-one"), "bk_1")
	if err != nil {
		t.Fatal(err)
	}
	defer content.Close()
	if _, err := io.Copy(io.Discard, content); code(err) != CodeBackupInvalid {
		t.Errorf("nobody said what it should be: %v", err)
	}
}

// What takes long has places of its own, of which there are not many.
func TestRunnerRPCDataCopiesHaveTheirOwnPlaces(t *testing.T) {
	ctx, rec := context.Background(), dataRecord("service-one")
	for name, do := range map[string]struct {
		call func(*RunnerRPCClient) error
		most int
	}{
		"backup":  {func(c *RunnerRPCClient) error { _, err := c.BackupData(ctx, rec, "x"); return err }, maxDataCopies},
		"restore": {func(c *RunnerRPCClient) error { return c.RestoreData(ctx, rec, "x") }, maxDataCopies},
		"receive": {func(c *RunnerRPCClient) error {
			_, err := c.ReceiveDataBackup(ctx, rec, "x", strings.NewReader("y"))
			return err
		}, 4},
	} {
		t.Run(name, func(t *testing.T) {
			backend := &rpcBackuper{}
			backend.block = make(chan struct{})
			client, _, _ := buildRPC(t, backend)
			var wait sync.WaitGroup
			for range do.most {
				wait.Add(1)
				go func() {
					defer wait.Done()
					if err := do.call(client); err != nil {
						t.Error(err)
					}
				}()
			}
			soon(t, "all there", func() bool { backend.mu.Lock(); defer backend.mu.Unlock(); return len(backend.asked) == do.most })
			err := do.call(client)
			var typed *Error
			if !errors.As(err, &typed) || typed.Code != "RUNNER_CAPACITY" || !typed.Retryable {
				t.Error(err)
			}
			// Everything else goes on.
			for range 10 {
				if _, err := client.DataBackups(ctx, rec); err != nil {
					t.Error(err)
				}
				if err := client.DeleteDataBackup(ctx, rec, "x"); err != nil {
					t.Error(err)
				}
				if _, err := client.BuildStatus(ctx, "bld_1"); err != nil {
					t.Error(err)
				}
			}
			close(backend.block)
			wait.Wait()
			if err := do.call(client); err != nil {
				t.Error(err)
			}
		})
	}
	// Streams share theirs with those of results.
	tree := newTree()
	release := make(chan struct{})
	backend := &rpcBackuper{content: func() (io.ReadCloser, error) {
		return named{io.MultiReader(strings.NewReader("x"), waiting{release}), tree.digest}, nil
	}}
	client, _, _ := buildRPC(t, backend)
	for range maxTreeStreams {
		content, err := client.ReadDataBackup(ctx, rec, "x")
		if err != nil {
			t.Fatal(err)
		}
		defer content.Close()
	}
	_, err := client.ReadDataBackup(ctx, rec, "x")
	requireCode(t, err, "RUNNER_CAPACITY")
	close(release)
}

func TestRunnerRPCBackupUploadIsGuarded(t *testing.T) {
	backend := &rpcBackuper{}
	client, server, token := buildRPC(t, backend)
	ctx, rec := context.Background(), dataRecord("service-one")
	head := mustJSON(t, runnerRPCBackup{rec, "bk_1"})
	send := func(method, auth, kind, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, server.URL+"/v1/runner/data-backup-receive", strings.NewReader(body))
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", kind)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data)
	}
	if status, _ := send("PUT", "", backupUpload, head+"\ntar"); status != 401 {
		t.Error(status)
	}
	if status, _ := send("PUT", "Bearer "+token+"x", backupUpload, head+"\ntar"); status != 401 {
		t.Error(status)
	}
	if status, _ := send("PUT", "Bearer "+token, "application/x-tar", head+"\ntar"); status != 400 {
		t.Error(status)
	}
	if status, _ := send("POST", "Bearer "+token, backupUpload, head+"\ntar"); status != 404 {
		t.Error(status)
	}
	for _, body := range []string{"", "tar", head, "{}x\ntar", `{"record":{},"unknown":1}` + "\n", strings.Repeat(" ", maxBackupHead+1) + head + "\n"} {
		if status, text := send("PUT", "Bearer "+token, backupUpload, body); status != 409 || !strings.Contains(text, "INVALID_REQUEST") {
			t.Errorf("%.80q: %d %s", body, status, text)
		}
	}
	if len(backend.asked) > 0 {
		t.Errorf("%q", backend.asked)
	}
	if status, _ := send("PUT", "Bearer "+token, backupUpload, head+"\ntar"); status != 200 || string(backend.source) != "tar" || backend.asked[0] != `["receive","service-one","bk_1"]` {
		t.Errorf("%d %q", status, backend.source)
	}
	// A refusal arrives although the sender has much more to send.
	backend.refuse = badBackup("l", "is neither a file nor a directory")
	_, err := client.ReceiveDataBackup(ctx, rec, "bk_1", io.LimitReader(endless{}, 64<<20))
	requireCode(t, err, CodeBackupInvalid)
	// What is wrong with what is sent is the caller's to know.
	backend.refuse = nil
	changed := Fail("UPLOAD_GONE", "who sends it has gone")
	if _, err = client.ReceiveDataBackup(ctx, rec, "bk_1", io.MultiReader(strings.NewReader("tar"), failingReader{changed})); !errors.Is(err, changed) {
		t.Error(err)
	}
	// A sender that does not go on does not hold the caller.
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	reading, writing := io.Pipe()
	defer writing.Close()
	_, err = client.ReceiveDataBackup(short, rec, "bk_1", reading)
	requireCode(t, err, "RUNNER_UNAVAILABLE")
}

// The bodies that another client would write.
func TestRunnerRPCDataBackupBodies(t *testing.T) {
	backend := &rpcBackuper{}
	_, server, _ := buildRPC(t, backend)
	rec := dataRecord("service-one")
	for action, body := range map[string]any{
		"data-backup":         map[string]any{"record": rec, "backup_id": "bk_1"},
		"data-backup-list":    map[string]any{"record": rec},
		"data-backup-restore": map[string]any{"record": rec, "backup_id": "bk_1"},
		"data-backup-delete":  map[string]any{"record": rec, "backup_id": "bk_1"},
	} {
		res := postRunner(t, server, action, body)
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Errorf("%s: %d %s", action, res.StatusCode, data)
		}
	}
	res := postRunner(t, server, "data-backup-list", map[string]any{"record": rec})
	defer res.Body.Close()
	if data, _ := io.ReadAll(res.Body); string(data) != `{"result":[`+mustJSON(t, rpcBackup)+`,`+mustJSON(t, rpcBackup)+"]}\n" {
		t.Errorf("%s", data)
	}
	res = postRunner(t, server, "data-backup", map[string]any{"record": rec, "backup": "bk_1"})
	defer res.Body.Close()
	if res.StatusCode != 400 {
		t.Error(res.StatusCode)
	}
}

// A runner that has no backups answers like one that has never heard of them.
func TestRunnerRPCWithoutDataBackups(t *testing.T) {
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":{"code":"NOT_FOUND","message":"unknown runner operation"}}`)
	}))
	defer old.Close()
	before, err := NewRunnerRPCClient(old.URL, strings.Repeat("f", 32))
	if err != nil {
		t.Fatal(err)
	}
	without, _, _ := buildRPC(t, &rpcBuilder{})
	ctx, rec := context.Background(), dataRecord("service-one")
	for name, client := range map[string]*RunnerRPCClient{"from before": before, "without": without} {
		_, backupErr := client.BackupData(ctx, rec, "x")
		_, receiveErr := client.ReceiveDataBackup(ctx, rec, "x", strings.NewReader("y"))
		_, listErr := client.DataBackups(ctx, rec)
		_, readErr := client.ReadDataBackup(ctx, rec, "x")
		for i, err := range []error{backupErr, receiveErr, listErr, readErr, client.RestoreData(ctx, rec, "x"), client.DeleteDataBackup(ctx, rec, "x")} {
			if code(err) != "NOT_FOUND" {
				t.Errorf("%s %d: %v", name, i, err)
			}
		}
	}
}

// What takes minutes is not given up after two.
func TestRunnerRPCDataCopiesHaveNoTimeLimit(t *testing.T) {
	backend := &rpcBackuper{}
	client, _, _ := buildRPC(t, backend)
	client.client.Timeout = 50 * time.Millisecond
	backend.block = make(chan struct{})
	time.AfterFunc(400*time.Millisecond, func() { close(backend.block) })
	ctx, rec := context.Background(), dataRecord("service-one")
	done := make(chan error, 3)
	go func() { _, err := client.BackupData(ctx, rec, "x"); done <- err }()
	go func() { done <- client.RestoreData(ctx, rec, "x") }()
	go func() { _, err := client.ReceiveDataBackup(ctx, rec, "x", strings.NewReader("y")); done <- err }()
	for range 3 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

// What is being sent over the wire, by somebody who has nothing more for a while,
// is called off at once.
func TestRunnerRPCUploadIsCalledOffAtOnce(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	client, _, _ := buildRPC(t, r)
	ctx, rec := context.Background(), dataRecord("service-one")
	d.setData(r, rec, someData)
	whole := entriesTar(t, tarFile("a", strings.Repeat("x", 1<<20)))
	reading, writing := io.Pipe()
	defer writing.Close()
	go func() { _, _ = writing.Write(whole[:300<<10]) }()
	done := make(chan error, 1)
	go func() { _, err := client.ReceiveDataBackup(ctx, rec, "upl_1", reading); done <- err }()
	soon(t, "being received", func() bool {
		r.data.mu.Lock()
		defer r.data.mu.Unlock()
		return len(r.data.making) == 1
	})
	time.Sleep(100 * time.Millisecond)
	began := time.Now()
	if err := r.DeleteData(ctx, rec); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Error("it is there")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it was not called off")
	}
	if time.Since(began) > 5*time.Second {
		t.Errorf("it took %s", time.Since(began))
	}
	if containers, volumes := d.present(); len(containers)+len(volumes)+len(backupRecords(t, r)) > 0 {
		t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
	}
}

// The whole way, through the wire.
func TestRunnerRPCBacksDataUpForReal(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	client, _, _ := buildRPC(t, r)
	ctx, rec := context.Background(), dataRecord("service-one")
	dir := d.setData(r, rec, someData)
	backup, err := client.BackupData(ctx, rec, "bk_1")
	if err != nil || backup.Files != 7 {
		t.Fatalf("%v %+v", err, backup)
	}
	tree, err := backupTree(t, client, rec, "bk_1")
	if err != nil || !maps.Equal(tree, someDataBackedUp()) {
		t.Errorf("%v %q", err, tree)
	}
	content, err := client.ReadDataBackup(ctx, rec, "bk_1")
	if err != nil {
		t.Fatal(err)
	}
	twin, err := client.ReceiveDataBackup(ctx, rec, "upl_1", content)
	if err != nil || twin.Digest != backup.Digest {
		t.Errorf("%v %+v", err, twin)
	}
	_ = content.Close()
	d.setData(r, rec, map[string]string{"new": "data"})
	if err := client.RestoreData(ctx, rec, "upl_1"); err != nil {
		t.Fatal(err)
	}
	if got := treeOf(t, dir); !maps.Equal(got, someDataBackedUp()) {
		t.Errorf("%q", got)
	}
	_, err = client.ReceiveDataBackup(ctx, rec, "upl_2", bytes.NewReader(entriesTar(t, tarFile("../x", "1"))))
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != CodeBackupInvalid || typed.Details["path"] != "../x" {
		t.Error(err)
	}
	if err := client.DeleteDataBackup(ctx, rec, "bk_1"); err != nil {
		t.Error(err)
	}
	if list, err := client.DataBackups(ctx, rec); err != nil || len(list) != 1 || mustJSON(t, list[0]) != mustJSON(t, twin) {
		t.Errorf("%v %+v", err, list)
	}
	if _, err := client.ReadDataBackup(ctx, rec, "bk_1"); code(err) != CodeBackupNotFound {
		t.Error(err)
	}
	// Who asked has gone: the service goes on, and nothing is left.
	c := d.service(r, rec, nil)
	g := d.hold(func(call string) bool { return strings.HasSuffix(call, "-help/archive") })
	gone, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { _, err := client.BackupData(gone, rec, "bk_9"); done <- err }()
	<-g.come
	if !c.is(func() bool { return c.paused }) {
		t.Error("it is not paused")
	}
	cancel()
	<-done
	soon(t, "resumed", func() bool { return !c.is(func() bool { return c.paused }) })
	soon(t, "cleaned", func() bool { return len(backupRecords(t, r)) == 1 })
}
