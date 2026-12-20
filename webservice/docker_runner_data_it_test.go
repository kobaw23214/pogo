//go:build dockerit

package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// itWriter counts in two files, one after the other, as fast as it can. Between
// them, in the order in which they are copied, is whatever else there is.
const itWriter = `
import http.server, os, threading
first, last = (os.open('/data/' + name, os.O_CREAT | os.O_RDWR, 0o600) for name in ('000-first', 'zzz-last'))
count = 0
def write():
    global count
    while True:
        count += 1
        for fd in (first, last):
            os.pwrite(fd, b'%012d' % count, 0)
threading.Thread(target=write, daemon=True).start()
class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = str(count).encode()
        self.send_response(200)
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *args):
        pass
http.server.ThreadingHTTPServer((os.environ['HOST'], int(os.environ['PORT'])), Handler).serve_forever()
`

// onData runs a program on a volume, as root.
func (d *dockerIT) onData(t *testing.T, volume, program string, args ...string) string {
	t.Helper()
	return dockerDo(t, append([]string{"run", "--rm", "-u", "0:0", "--network", "none", "--name", itPrefix + "-look", "-v", volume + ":/data", "--entrypoint", "/usr/bin/python3", d.image, "-I", "-c", program}, args...)...)
}

// fillData gives a service data that does not run yet.
func (d *dockerIT) fillData(t *testing.T, r *DockerRunner, rec Record, program string, args ...string) (volume string) {
	t.Helper()
	_, _, _, _, volume = r.names(rec)
	if err := r.ensureVolume(context.Background(), volume, r.labels(rec, false)); err != nil {
		t.Fatal(err)
	}
	d.onData(t, volume, `
import os, shutil, sys
for name in os.listdir('/data'):
    path = '/data/' + name
    shutil.rmtree(path) if os.path.isdir(path) and not os.path.islink(path) else os.remove(path)
os.chown('/data', 1000, 1000)
os.setgid(1000); os.setuid(1000)
`+program, args...)
	return volume
}

const itManyFiles = `
size, files, mark = int(sys.argv[1]), int(sys.argv[2]), sys.argv[3]
block = os.urandom(1 << 20)
os.umask(0)
for i in range(files):
    if i % 100 == 0:
        os.makedirs('/data/many/%03d' % (i // 100), exist_ok=True)
    with open('/data/many/%03d/%d.txt' % (i // 100, i), 'w') as f:
        f.write(mark)
for i in range(files // 10):
    with open('/data/top-%d-%s' % (i, mark), 'w') as f:
        f.write(mark)
with open('/data/big', 'wb') as f:
    for i in range(size):
        f.write(block)
with open('/data/mark', 'w') as f:
    f.write(mark)
`

// dataMarks are what is in the files that itManyFiles wrote, and how many there
// are.
func (d *dockerIT) dataMarks(t *testing.T, volume string) (marks []string, files, size int, odd []string) {
	t.Helper()
	var found struct {
		Marks, Odd  []string
		Files, Size int
	}
	out := d.onData(t, volume, `
import json, os
marks, odd, files = set(), [], 0
for base, directories, names in os.walk('/data'):
    for name in directories + names:
        info = os.lstat(os.path.join(base, name))
        if (info.st_uid, info.st_gid) != (1000, 1000) or name.startswith('.pogo'):
            odd.append([os.path.join(base, name), info.st_uid, oct(info.st_mode)])
    for name in names:
        if name == 'big':
            continue
        files += 1
        marks.add(open(os.path.join(base, name)).read())
        if name.startswith('top-'):
            marks.add(name.rsplit('-', 1)[1])
size = os.stat('/data/big').st_size >> 20 if os.path.exists('/data/big') else 0
print(json.dumps({'marks': sorted(marks), 'files': files, 'size': size, 'odd': [str(o) for o in odd[:5]]}))
`)
	if err := json.Unmarshal([]byte(out), &found); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	return found.Marks, found.Files, found.Size, found.Odd
}

func itVolumes(t *testing.T) []string {
	t.Helper()
	names := strings.Fields(dockerDo(t, "volume", "ls", "--format", "{{.Name}}", "--filter", "label="+roleLabel+"="+roleDataBackup, "--filter", "name="+itPrefix))
	slices.Sort(names)
	return names
}

func itHelpers(t *testing.T) []string {
	t.Helper()
	return strings.Fields(dockerDo(t, "ps", "-a", "--format", "{{.Names}}", "--filter", "name="+itPrefix, "--filter", "label="+roleLabel))
}

func itPaused(t *testing.T, name string) bool {
	t.Helper()
	return dockerDo(t, "inspect", "-f", "{{.State.Paused}}", name) == "true"
}

func TestDockerITData(t *testing.T) {
	d := newDockerIT(t)
	t.Run("backup of a running service", d.testDataBackup)
	t.Run("what there may be in data", d.testDataOdd)
	t.Run("restore", d.testDataRestore)
	t.Run("upload", d.testDataUpload)
	t.Run("runner killed while it is paused", d.testDataKilledPaused)
	t.Run("runner killed while data is replaced", d.testDataKilledRestoring)
	t.Run("paused and measured", d.testDataMeasured)
	t.Run("nothing left", func(t *testing.T) {
		if volumes, helpers := itVolumes(t), itHelpers(t); len(volumes)+len(helpers) > 0 {
			t.Errorf("%q %q", volumes, helpers)
		}
	})
}

// A service that runs is backed up as it was at one moment, and goes on.
func (d *dockerIT) testDataBackup(t *testing.T) {
	r := d.runner(t, nil)
	client, _, _ := buildRPC(t, r)
	ctx := context.Background()
	for _, layout := range []string{"", NetworkLoopback} {
		t.Run("network "+layout, func(t *testing.T) {
			rec := d.record(func(rec *Record) { rec.Runtime.Network = layout })
			if layout != "" {
				rec.Runtime.Restart = RestartOnFailure
			}
			d.fillData(t, r, rec, itManyFiles, "200", "3000", "A")
			w := d.start(t, r, rec, nil, itFile{"app.py", itWriter, 0644})
			w.ready()
			before := w.inspect()
			for i := range 3 {
				began := time.Now()
				backup, err := client.BackupData(ctx, rec, fmt.Sprintf("bk_%d", i))
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%d files, %d MiB in %s", backup.Files, backup.Bytes>>20, time.Since(began).Round(time.Millisecond))
				if backup.Files != 3000+300+4 || backup.Bytes>>20 != 200 || backup.Skipped != 0 {
					t.Errorf("%+v", backup)
				}
				content, err := client.ReadDataBackup(ctx, rec, backup.ID)
				if err != nil {
					t.Fatal(err)
				}
				read, err := itContents(content, "000-first", "zzz-last", "mark")
				if closing := content.Close(); err != nil || closing != nil {
					t.Fatal(err, closing)
				}
				first, _ := strconv.Atoi(read["000-first"])
				last, _ := strconv.Atoi(read["zzz-last"])
				if first == 0 || first < last || first > last+1 || read["mark"] != "A" {
					t.Errorf("%q", read)
				}
				t.Logf("copied at %d and %d", first, last)
			}
			// It goes on, as the same one.
			var counted int
			w.json("/", &counted)
			w.until("counting", 10*time.Second, func() bool { var now int; w.json("/", &now); return now > counted })
			if after := w.inspect(); !after.Running || after.Restarts != before.Restarts || after.Instance.ID != before.Instance.ID || itPaused(t, w.name) {
				t.Errorf("%s %s", mustJSON(t, before), mustJSON(t, after))
			}
			list, err := client.DataBackups(ctx, rec)
			if err != nil || len(list) != 3 || len(itVolumes(t)) != 3 {
				t.Errorf("%v %+v %q", err, list, itVolumes(t))
			}
			if helpers := itHelpers(t); len(helpers) > 0 {
				t.Errorf("%q", helpers)
			}
			if err := client.RestoreData(ctx, rec, "bk_0"); code(err) != "STOP_UNCONFIRMED" {
				t.Error(err)
			}
			if err := client.DeleteDataBackup(ctx, rec, "bk_1"); err != nil {
				t.Error(err)
			}
			if volumes := itVolumes(t); len(volumes) != 2 {
				t.Errorf("%q", volumes)
			}
		})
		// What is started is stopped and deleted at the end of its test.
		if volumes := itVolumes(t); len(volumes) > 0 {
			t.Errorf("%q", volumes)
		}
	}
}

// itContents are some of the files of a tree.
func itContents(content io.Reader, names ...string) (map[string]string, error) {
	found := map[string]string{}
	reader := tar.NewReader(content)
	for {
		h, err := reader.Next()
		if err == io.EOF {
			_, err = io.Copy(io.Discard, content)
			return found, err
		}
		if err != nil {
			return found, err
		}
		if slices.Contains(names, h.Name) {
			data, err := io.ReadAll(reader)
			if err != nil {
				return found, err
			}
			found[h.Name] = string(data)
		}
	}
}

// Whatever a service made of its data is copied, or said not to be.
func (d *dockerIT) testDataOdd(t *testing.T) {
	r := d.runner(t, nil)
	ctx, rec := context.Background(), d.record(nil)
	t.Cleanup(func() {
		if err := r.DeleteData(ctx, rec); err != nil {
			t.Error(err)
		}
	})
	volume := d.fillData(t, r, rec, `
import socket
os.umask(0)
def put(name, text='x', mode=0o644):
    path = os.path.join(b'/data', name)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, 'w') as f:
        f.write(text)
    os.chmod(path, mode)
    os.utime(path, (1600000000, 1600000000))
put(b'plain')
put(b'private', mode=0o600)
put(b'none', mode=0)
put(b'run', mode=0o4755)
put(b'run-mine', mode=0o100)
put(b'caf\xe9/\xff\xfe', 'odd')
put('日本語 "q" \\ \n'.encode(), 'text')
put(b'deep/' + b'd/' * 25 + b'end', 'deep')
put(b'closed/inside/file', 'closed')
put(b'.tmp/tomcat/x')
put(b'sub/.tmp/kept')
put(b'.hidden')
os.makedirs('/data/empty/er')
os.symlink('/etc/passwd', '/data/link')
os.symlink('plain', '/data/sub/link')
os.link('/data/plain', '/data/hard')
os.mkfifo('/data/pipe')
s = socket.socket(socket.AF_UNIX); s.bind('/data/sock')
os.chmod('/data/closed', 0)
os.chmod('/data/empty', 0o1777)
`)
	backup, err := r.BackupData(ctx, rec, "bk_1")
	if err != nil {
		t.Fatal(err)
	}
	if backup.Skipped != 4 || !slices.Equal(backup.SkippedNames, []string{"link", "pipe", "sock", "sub/link"}) {
		t.Errorf("%+v", backup)
	}
	content, err := r.ReadDataBackup(ctx, rec, "bk_1")
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := entriesOf(content)
	if closing := content.Close(); err != nil || closing != nil {
		t.Fatal(err, closing)
	}
	deep := ""
	var want []string
	want = append(want, `0 644 ".hidden"`, `5 755 "caf\xe9/"`, `0 644 "caf\xe9/\xff\xfe"`, `5 755 "closed/"`, `5 755 "closed/inside/"`, `0 644 "closed/inside/file"`, `5 755 "deep/"`)
	for range 25 {
		deep += "d/"
		want = append(want, fmt.Sprintf(`5 755 "deep/%s"`, deep))
	}
	want = append(want, fmt.Sprintf(`0 644 "deep/%send"`, deep), `5 755 "empty/"`, `5 755 "empty/er/"`, `0 644 "hard"`, `0 644 "none"`, `0 644 "plain"`, `0 644 "private"`, `0 755 "run"`, `0 755 "run-mine"`, `5 755 "sub/"`, `5 755 "sub/.tmp/"`, `0 644 "sub/.tmp/kept"`, `0 644 "日本語 \"q\" \\ \n"`)
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// It is put back as it was copied, over whatever is there.
	if err := r.RestoreData(ctx, rec, "bk_1"); err != nil {
		t.Fatal(err)
	}
	out := d.onData(t, volume, `
import json, os
found = {}
for base, directories, names in os.walk(b'/data'):
    for name in directories + names:
        path = os.path.join(base, name)
        info = os.lstat(path)
        found[os.fsdecode(path[6:])] = '%o %d:%d%s' % (info.st_mode, info.st_uid, info.st_gid, ' %d' % info.st_mtime if not os.path.isdir(path) else '')
info = os.stat('/data')
found[''] = '%o %d:%d' % (info.st_mode, info.st_uid, info.st_gid)
print(json.dumps({os.fsencode(k).decode('latin-1'): v for k, v in found.items()}))
`)
	var restored map[string]string
	if err := json.Unmarshal([]byte(out), &restored); err != nil {
		t.Fatal(err)
	}
	for name, is := range map[string]string{"": "40755 1000:1000", "plain": "100644 1000:1000 1600000000", "none": "100644 1000:1000 1600000000", "run": "100755 1000:1000 1600000000", "run-mine": "100755 1000:1000 1600000000", "closed": "40755 1000:1000", "closed/inside/file": "100644 1000:1000 1600000000", "café/ÿþ": "100644 1000:1000 1600000000", "empty/er": "40755 1000:1000"} {
		if restored[name] != is {
			t.Errorf("%q: %s", name, restored[name])
		}
	}
	if len(restored) != len(want)+1 {
		t.Errorf("%d: %q", len(restored), slices.Sorted(maps.Keys(restored)))
	}
	again, err := r.BackupData(ctx, rec, "bk_2")
	if err != nil || again.Digest != backup.Digest || again.Skipped != 0 {
		t.Errorf("%v %+v", err, again)
	}
}

// What was put back is what the service then has, and can write to.
func (d *dockerIT) testDataRestore(t *testing.T) {
	r := d.runner(t, nil)
	ctx := context.Background()
	rec := d.record(nil)
	volume := d.fillData(t, r, rec, itManyFiles, "20", "500", "A")
	if _, err := r.BackupData(ctx, rec, "bk_a"); err != nil {
		t.Fatal(err)
	}
	d.fillData(t, r, rec, itManyFiles, "5", "900", "B")
	if _, err := r.BackupData(ctx, rec, "bk_b"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, mark    string
		files, size int
	}{{"bk_a", "A", 551, 20}, {"bk_b", "B", 991, 5}, {"bk_b", "B", 991, 5}} {
		began := time.Now()
		if err := r.RestoreData(ctx, rec, tc.id); err != nil {
			t.Fatal(err)
		}
		t.Logf("restored in %s", time.Since(began).Round(time.Millisecond))
		if marks, files, size, odd := d.dataMarks(t, volume); !slices.Equal(marks, []string{tc.mark}) || files != tc.files || size != tc.size || len(odd) > 0 {
			t.Errorf("%s: %q %d %d %q", tc.id, marks, files, size, odd)
		}
	}
	w := d.start(t, r, rec, nil)
	w.ready()
	var got string
	w.json("/read?path=/data/mark", &got)
	if got != "B" {
		t.Error(got)
	}
	for _, path := range []string{"/data/new", "/data/mark", "/data/many/000/1.txt", "/data/many/000/new"} {
		w.json("/write?path="+path, &got)
		if got != "1" {
			t.Errorf("%s: %s", path, got)
		}
	}
	if err := r.RestoreData(ctx, rec, "bk_a"); code(err) != "STOP_UNCONFIRMED" {
		t.Error(err)
	}
	if err := r.Stop(ctx, w.rec); err != nil {
		t.Fatal(err)
	}
	if err := r.RestoreData(ctx, rec, "bk_a"); err != nil {
		t.Error(err)
	}
	if marks, _, _, _ := d.dataMarks(t, volume); !slices.Equal(marks, []string{"A"}) {
		t.Errorf("%q", marks)
	}
	if helpers := itHelpers(t); len(helpers) > 0 {
		t.Errorf("%q", helpers)
	}
}

func (d *dockerIT) testDataUpload(t *testing.T) {
	r := d.runner(t, nil)
	client, _, _ := buildRPC(t, r)
	ctx, rec := context.Background(), d.record(nil)
	t.Cleanup(func() {
		if err := r.DeleteData(ctx, rec); err != nil {
			t.Error(err)
		}
	})
	run := tarFile("bin/run", "#!")
	run.mode = 0700
	// Larger than what is buffered anywhere on the way.
	big := strings.Repeat("0123456789abcdef", 64<<20/16)
	archive := entriesTar(t, run, tarFile("a/b/c.txt", "abc"), tarKind("empty/", '5'), tarFile("caf\xe9", "e"), tarFile("big", big))
	began := time.Now()
	backup, err := client.ReceiveDataBackup(ctx, rec, "upl_1", bytes.NewReader(archive))
	if err != nil || backup.Files != 4 || backup.Bytes != 64<<20+6 {
		t.Fatalf("%v %+v", err, backup)
	}
	t.Logf("received in %s", time.Since(began).Round(time.Millisecond))
	content, err := client.ReadDataBackup(ctx, rec, "upl_1")
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := entriesOf(content)
	if closing := content.Close(); err != nil || closing != nil {
		t.Fatal(err, closing)
	}
	if want := []string{`5 755 "a/"`, `5 755 "a/b/"`, `0 644 "a/b/c.txt"`, `0 644 "big"`, `5 755 "bin/"`, `0 755 "bin/run"`, `0 644 "caf\xe9"`, `5 755 "empty/"`}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	for name, bad := range map[string][]byte{
		"l":         entriesTar(t, tarFile("big", big), tarKind("l", '2')),
		"../x":      entriesTar(t, tarFile("a", "1"), tarFile("../x", "1")),
		"/x":        entriesTar(t, tarFile("/x", "1")),
		"p":         entriesTar(t, tarFile("a", "1"), tarKind("p", '6')),
		"big-again": entriesTar(t, tarFile("big", big), tarFile("big-again", strings.Repeat("x", 500<<20))),
	} {
		_, err := client.ReceiveDataBackup(ctx, rec, "upl_2", bytes.NewReader(bad))
		var typed *Error
		if !errors.As(err, &typed) || typed.Code != CodeBackupInvalid || typed.Details["path"] != name {
			t.Errorf("%s: %v", name, err)
		}
		if volumes, helpers := itVolumes(t), itHelpers(t); len(volumes) != 1 || len(helpers) > 0 {
			t.Errorf("%s: %q %q", name, volumes, helpers)
		}
	}
	// Who sends it goes away.
	reading, writing := io.Pipe()
	gone, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { _, err := client.ReceiveDataBackup(gone, rec, "upl_3", reading); done <- err }()
	if _, err := writing.Write(archive[:30<<20]); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err == nil {
		t.Error("it is there")
	}
	for deadline := time.Now().Add(30 * time.Second); len(itVolumes(t)) != 1 || len(itHelpers(t)) > 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%q %q", itVolumes(t), itHelpers(t))
		}
	}
	// The service never had data. What it starts with is that, and its own.
	if err := client.RestoreData(ctx, rec, "upl_1"); err != nil {
		t.Fatal(err)
	}
	w := d.start(t, r, rec, nil)
	w.ready()
	var read string
	w.json("/read?path=/data/a/b/c.txt", &read)
	if read != "abc" {
		t.Error(read)
	}
	for _, path := range []string{"/data/new", "/data/a/b/c.txt", "/data/a/b/new", "/data/empty/new"} {
		if w.json("/write?path="+path, &read); read != "1" {
			t.Errorf("%s: %s", path, read)
		}
	}
	if err := r.Stop(ctx, w.rec); err != nil {
		t.Error(err)
	}
	if err := r.DeleteData(ctx, rec); err != nil {
		t.Error(err)
	}
	if volumes := itVolumes(t); len(volumes) > 0 {
		t.Errorf("%q", volumes)
	}
}

// itJob is what a runner of its own process does.
type itJob struct {
	Options DockerRunnerOptions
	Record  Record
	ID      string
	Restore bool
}

// TestDockerITDataProcess is a process that TestDockerITData kills.
func TestDockerITDataProcess(t *testing.T) {
	text := os.Getenv("POGO_IT_DATA_JOB")
	if text == "" {
		t.Skip("it is started by TestDockerITData")
	}
	var job itJob
	if err := json.Unmarshal([]byte(text), &job); err != nil {
		t.Fatal(err)
	}
	r, err := NewDockerRunner(job.Options)
	if err != nil {
		t.Fatal(err)
	}
	if job.Restore {
		err = r.RestoreData(context.Background(), job.Record, job.ID)
	} else {
		_, err = r.BackupData(context.Background(), job.Record, job.ID)
	}
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("the job is done")
}

// inProcess starts a process that does this, and can be killed.
func (d *dockerIT) inProcess(t *testing.T, r *DockerRunner, job itJob) (kill func() (done bool, output string)) {
	t.Helper()
	job.Options = r.opts
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	command := exec.Command(program, "-test.run=^TestDockerITDataProcess$", "-test.v")
	command.Env = append(os.Environ(), "POGO_IT_DATA_JOB="+mustJSON(t, job))
	command.Stdout, command.Stderr = &output, &output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	return func() (bool, string) {
		_ = command.Process.Kill()
		_ = command.Wait()
		return strings.Contains(output.String(), "the job is done"), output.String()
	}
}

// The next runner resumes what one that was killed had paused.
func (d *dockerIT) testDataKilledPaused(t *testing.T) {
	r := d.runner(t, nil)
	ctx := context.Background()
	rec := d.record(func(rec *Record) { rec.Runtime.Network, rec.Runtime.Restart = NetworkLoopback, RestartOnFailure })
	d.fillData(t, r, rec, itManyFiles, "400", "3000", "A")
	w := d.start(t, r, rec, nil, itFile{"app.py", itWriter, 0644})
	w.ready()
	for round := range 3 {
		kill := d.inProcess(t, r, itJob{Record: rec, ID: fmt.Sprintf("killed_%d", round)})
		deadline := time.Now().Add(30 * time.Second)
		for !itPaused(t, w.name) && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		done, output := kill()
		if !itPaused(t, w.name) {
			t.Fatalf("it was never found paused: %t\n%s", done, output)
		}
		if status := w.inspect(); !status.Running || status.Restarts != 0 {
			t.Errorf("%s", mustJSON(t, status))
		}
		records := backupRecords(t, r)
		if !slices.Contains(records, r.dataBase(rec)+".paused") {
			t.Errorf("%q", records)
		}
		next := d.runner(t, nil)
		began := time.Now()
		if err := next.ReconcileBackups(ctx); err != nil {
			t.Error(err)
		}
		t.Logf("resumed and swept in %s", time.Since(began).Round(time.Millisecond))
		if itPaused(t, w.name) {
			t.Error("it is paused")
		}
		w.ready()
		marker := r.dataBase(rec) + ".paused"
		if volumes, helpers := itVolumes(t), itHelpers(t); len(volumes) > 0 || len(helpers) > 0 || !slices.Equal(backupRecords(t, next), []string{marker}) {
			t.Errorf("%q %q %q", volumes, helpers, backupRecords(t, next))
		}
		// What that one had asked for may come about a while later.
		dockerDo(t, "pause", w.name)
		if err := next.ReconcileBackups(ctx); err != nil || itPaused(t, w.name) {
			t.Error(err)
		}
		long := time.Now().Add(-2 * time.Minute)
		if err := os.Chtimes(next.backupState(marker), long, long); err != nil {
			t.Error(err)
		}
		if err := next.ReconcileBackups(ctx); err != nil || len(backupRecords(t, next)) > 0 {
			t.Errorf("%v %q", err, backupRecords(t, next))
		}
	}
	if _, err := d.runner(t, nil).BackupData(ctx, rec, "killed_0"); err != nil {
		t.Error(err)
	}
	if status := w.inspect(); !status.Running || status.Restarts != 0 {
		t.Errorf("%s", mustJSON(t, status))
	}
}

// Wherever a runner is killed, what the next one finds the data to be is the old
// or the whole of the new.
func (d *dockerIT) testDataKilledRestoring(t *testing.T) {
	r := d.runner(t, nil)
	ctx, rec := context.Background(), d.record(nil)
	t.Cleanup(func() {
		if err := r.DeleteData(ctx, rec); err != nil {
			t.Error(err)
		}
	})
	type content struct {
		mark        string
		files, size int
	}
	contents := map[string]content{"bk_a": {"A", 2000 + 200 + 1, 60}, "bk_b": {"B", 9000 + 900 + 1, 10}}
	volume := d.fillData(t, r, rec, itManyFiles, "60", "2000", "A")
	if _, err := r.BackupData(ctx, rec, "bk_a"); err != nil {
		t.Fatal(err)
	}
	d.fillData(t, r, rec, itManyFiles, "10", "9000", "B")
	if _, err := r.BackupData(ctx, rec, "bk_b"); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := r.RestoreData(ctx, rec, "bk_a"); err != nil {
		t.Fatal(err)
	}
	typical := time.Since(began) + time.Second
	t.Logf("a restore takes %s", typical)
	now := "bk_a"
	file := r.backupState(r.dataBase(rec) + ".restore")
	ends := map[string]int{}
	rounds := 10
	if text := os.Getenv("POGO_IT_KILLS"); text != "" {
		rounds, _ = strconv.Atoi(text)
	}
	for round := range rounds {
		other := map[string]string{"bk_a": "bk_b", "bk_b": "bk_a"}[now]
		kill := d.inProcess(t, r, itJob{Record: rec, ID: other, Restore: true})
		if round%2 == 0 {
			time.Sleep(time.Duration(rand.Int64N(int64(typical))))
		} else {
			// Just when, or just after, there is no way back.
			for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
				if state, err := loadStaged(file); err == nil && state.State == restoreReplacing {
					break
				}
			}
			time.Sleep(time.Duration(rand.Int64N(int64(400 * time.Millisecond))))
		}
		done, output := kill()
		state, err := loadStaged(file)
		at := state.State
		if os.IsNotExist(err) {
			at = "nothing begun, or all done"
		} else if err != nil {
			t.Fatal(err)
		}
		// The next runner looks after it, or starts the service: both have to finish it.
		next := d.runner(t, nil)
		if round%3 == 0 {
			unlock, err := next.lockData(ctx, next.dataBase(rec))
			if err != nil {
				t.Fatal(err)
			}
			err = next.finishRestore(ctx, next.dataBase(rec)) // as Start does first
			unlock()
			if err != nil {
				t.Error(err)
			}
		}
		if err := next.ReconcileBackups(ctx); err != nil {
			t.Error(err)
		}
		marks, files, size, odd := d.dataMarks(t, volume)
		if len(marks) != 1 || len(odd) > 0 {
			t.Fatalf("round %d, killed at %q: %q %q\n%s", round, at, marks, odd, output)
		}
		became := "bk_a"
		if marks[0] == "B" {
			became = "bk_b"
		}
		if want := contents[became]; files != want.files || size != want.size || at == restoreStaging && became != now || at == restoreReplacing && became != other || done && became != other {
			t.Fatalf("round %d, killed at %q: %s became %s: %d files, %d MiB\n%s", round, at, now, became, files, size, output)
		}
		if records := backupRecords(t, next); len(records) != 2 {
			t.Errorf("%q", records)
		}
		ends[at+" → "+map[bool]string{true: "new", false: "old"}[became == other]]++
		now = became
	}
	t.Logf("%v", ends)
	for _, id := range []string{"bk_a", "bk_b"} {
		content, err := r.ReadDataBackup(ctx, rec, id)
		if err != nil {
			t.Fatal(err)
		}
		read, err := itContents(content, "mark")
		_ = content.Close()
		if err != nil || read["mark"] != contents[id].mark {
			t.Errorf("%v %q", err, read)
		}
	}
	// Docker may have made something that was asked for by one that was killed after
	// the next had looked. It goes with the data.
	t.Logf("left by then: %q", itHelpers(t))
	if err := r.DeleteData(ctx, rec); err != nil {
		t.Error(err)
	}
	if helpers, volumes := itHelpers(t), itVolumes(t); len(helpers)+len(volumes) > 0 {
		t.Errorf("%q %q", helpers, volumes)
	}
}

// Nothing is asked of a paused container, and it is not taken for trouble.
func (d *dockerIT) testDataMeasured(t *testing.T) {
	r := d.runner(t, nil)
	ctx := context.Background()
	rec := d.record(func(rec *Record) { rec.Runtime.Network, rec.Runtime.Restart = NetworkLoopback, RestartOnFailure })
	d.fillData(t, r, rec, itManyFiles, "30", "100", "A")
	w := d.start(t, r, rec, nil)
	w.ready()
	if err := r.ReconcileStorage(ctx); err != nil {
		t.Fatal(err)
	}
	before := w.inspect()
	if before.Storage == nil || before.Storage.DataBytes < 30<<20 {
		t.Fatalf("%s", mustJSON(t, before))
	}
	dockerDo(t, "pause", w.name)
	defer dockerTry("unpause", w.name)
	began := time.Now()
	if err := errors.Join(r.ReconcileStorage(ctx), r.ReconcileOwned(ctx)); err != nil {
		t.Error(err)
	}
	if during := w.inspect(); !during.Running || during.Storage == nil || during.Storage.DataBytes != before.Storage.DataBytes || during.StorageWarning != nil || during.Restarts != before.Restarts {
		t.Errorf("after %s: %s", time.Since(began), mustJSON(t, during))
	}
	dockerDo(t, "unpause", w.name)
	w.ready()
	if err := r.ReconcileStorage(ctx); err != nil {
		t.Error(err)
	}
	if after := w.inspect(); !after.Running || after.Storage == nil || after.StorageWarning != nil {
		t.Errorf("%s", mustJSON(t, after))
	}
	// Stopping one that is paused stops it.
	dockerDo(t, "pause", w.name)
	if err := r.Stop(ctx, w.rec); err != nil {
		t.Error(err)
	}
	if status := w.inspect(); status.Exists {
		t.Errorf("%s", mustJSON(t, status))
	}
}
