package webservice

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func tarKind(name string, kind byte) tarEntry {
	return tarEntry{name: name, kind: kind, mode: 0755, link: "b", when: entryTime}
}

// cleaned is what becomes of an archive, or why nothing does.
func cleaned(t *testing.T, archive []byte, limits dataLimits) ([]string, error) {
	t.Helper()
	if limits == (dataLimits{}) {
		limits = dataLimits{bytes: 1 << 20, free: 1 << 30, files: 100, names: 1 << 20}
	}
	var out bytes.Buffer
	if err := cleanData(bytes.NewReader(archive), &out, limits); err != nil {
		return nil, err
	}
	var entries []string
	for reader := tar.NewReader(&out); ; {
		h, err := reader.Next()
		if err == io.EOF {
			return entries, nil
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		if h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Linkname != "" {
			t.Errorf("%+v", h)
		}
		entries = append(entries, fmt.Sprintf("%s %o %s", h.Name, h.Mode, content))
	}
}

func TestUploadedDataIsCleaned(t *testing.T) {
	run := tarFile("bin/run", "#!")
	run.mode = 0100700 | 04000
	private := tarFile("./private", "p")
	private.mode = 0600
	got, err := cleaned(t, entriesTar(t, tarKind("./", tar.TypeDir), tarKind("b/", tar.TypeDir), tarKind("b/", tar.TypeDir), private, run, tarFile("b/c/d.txt", "d"), tarFile("b//c/./e.txt", "e"), tarKind("b/c", tar.TypeDir), tarFile("a\nb \xff", "odd"), tarFile("empty", ""), tarKind("z/empty", tar.TypeDir)), dataLimits{})
	want := []string{
		"files/ 755 ", "files/b/ 755 ", "files/private 644 p", "files/bin/ 755 ", "files/bin/run 755 #!", "files/b/c/ 755 ", "files/b/c/d.txt 644 d", "files/b/c/e.txt 644 e",
		"files/a\nb \xff 644 odd", "files/empty 644 ", "files/z/ 755 ", "files/z/empty/ 755 ",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%v\n%q\n%q", err, got, want)
	}
	// What git writes first says nothing about files.
	var comment bytes.Buffer
	writer := tar.NewWriter(&comment)
	if err := writer.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": "0123"}}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	if got, err := cleaned(t, append(comment.Bytes(), entriesTar(t, tarFile("a", "1"))...), dataLimits{}); err != nil || !slices.Equal(got, []string{"files/ 755 ", "files/a 644 1"}) {
		t.Errorf("%v %q", err, got)
	}
	// Nothing at all is a backup too, of nothing.
	if got, err := cleaned(t, entriesTar(t), dataLimits{}); err != nil || !slices.Equal(got, []string{"files/ 755 "}) {
		t.Errorf("%v %q", err, got)
	}
	// The times are the files' own, to the second.
	when := tarFile("a", "1")
	when.when = time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	var out bytes.Buffer
	if err := cleanData(bytes.NewReader(entriesTar(t, when)), &out, dataLimits{bytes: 1 << 20, free: 1 << 20, files: 9, names: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(&out)
	for range 2 {
		h, err := reader.Next()
		if err != nil || h.Name == "files/a" && !h.ModTime.Equal(when.when) {
			t.Errorf("%v %+v", err, h)
		}
	}
}

func TestUploadedDataIsRefused(t *testing.T) {
	long := strings.Repeat("a", 256)
	deep := strings.Repeat("d/", 2000)
	broken := entriesTar(t, tarFile("a", strings.Repeat("x", 4000)))
	whole := entriesTar(t, tarFile("a", "1"), tarFile("b", strings.Repeat("x", 512)))
	zeros := entriesTar(t, tarFile("a", strings.Repeat("\x00", 4096)))
	for name, tc := range map[string]struct {
		archive []byte
		limits  dataLimits
		code    string
		says    string
		path    any
	}{
		"a symbolic link":       {archive: entriesTar(t, tarFile("a", "1"), tarKind("l", tar.TypeSymlink)), code: CodeBackupInvalid, says: "neither a file nor a directory", path: "l"},
		"a hard link":           {archive: entriesTar(t, tarFile("b", "1"), tarKind("d/l", tar.TypeLink)), code: CodeBackupInvalid, says: "neither a file nor a directory", path: "d/l"},
		"a pipe":                {archive: entriesTar(t, tarKind("p", tar.TypeFifo)), code: CodeBackupInvalid, says: "neither a file nor a directory", path: "p"},
		"a device":              {archive: entriesTar(t, tarKind("c", tar.TypeChar)), code: CodeBackupInvalid, says: "neither a file nor a directory", path: "c"},
		"a disk":                {archive: entriesTar(t, tarKind("b", tar.TypeBlock)), code: CodeBackupInvalid, says: "neither a file nor a directory", path: "b"},
		"a path that leaves":    {archive: entriesTar(t, tarFile("a/../../x", "1")), code: CodeBackupInvalid, says: "not a path in the data directory", path: "a/../../x"},
		"one that only might":   {archive: entriesTar(t, tarFile("a/../x", "1")), code: CodeBackupInvalid, says: "not a path in the data directory", path: "a/../x"},
		"a directory that does": {archive: entriesTar(t, tarKind("..", tar.TypeDir)), code: CodeBackupInvalid, says: "not a path in the data directory", path: ".."},
		"an absolute path":      {archive: entriesTar(t, tarFile("/etc/passwd", "1")), code: CodeBackupInvalid, says: "not a path in the data directory", path: "/etc/passwd"},
		"a file twice":          {archive: entriesTar(t, tarFile("a", "1"), tarFile("b", "2"), tarFile("./a", "3")), code: CodeBackupInvalid, says: "is there twice", path: "./a"},
		"a file in a file":      {archive: entriesTar(t, tarFile("a", "1"), tarFile("a/b", "2")), code: CodeBackupInvalid, says: "both a file and a directory", path: "a"},
		"a directory as a file": {archive: entriesTar(t, tarFile("a/b", "2"), tarFile("a", "1")), code: CodeBackupInvalid, says: "both a file and a directory", path: "a"},
		"a file as a directory": {archive: entriesTar(t, tarFile("a", "1"), tarKind("a", tar.TypeDir)), code: CodeBackupInvalid, says: "both a file and a directory", path: "a"},
		"the whole as a file":   {archive: entriesTar(t, tarFile(".", "1")), code: CodeBackupInvalid, says: "both a file and a directory", path: "."},
		"a name too long":       {archive: entriesTar(t, tarFile("d/"+long, "1")), code: CodeBackupInvalid, says: "not a path in the data directory", path: shorten("d/" + long)},
		"a path too long":       {archive: entriesTar(t, tarFile(deep+"x", "1")), code: CodeBackupInvalid, says: "not a path in the data directory", path: shorten(deep + "x")},
		"the platform's own":    {archive: entriesTar(t, tarFile(".pogo-restore-x/new/a", "1")), code: CodeBackupInvalid, says: "the platform keeps for itself", path: ".pogo-restore-x/new/a"},
		"too much":              {archive: entriesTar(t, tarFile("a", strings.Repeat("x", 4096)), tarFile("b", strings.Repeat("x", 4097))), limits: dataLimits{bytes: 12 << 10, free: 1 << 30, files: 9, names: 1 << 20}, code: CodeBackupInvalid, says: "larger than the 0 MiB of data that the service may have", path: "b"},
		"too much of nothing":   {archive: entriesTar(t, tarFile("a", ""), tarFile("b", ""), tarFile("c", "")), limits: dataLimits{bytes: 8 << 10, free: 1 << 30, files: 9, names: 1 << 20}, code: CodeBackupInvalid, says: "larger than", path: "b"},
		"too many directories":  {archive: entriesTar(t, tarFile("a/b/c/d", "1")), limits: dataLimits{bytes: 12 << 10, free: 1 << 30, files: 9, names: 1 << 20}, code: CodeBackupInvalid, says: "larger than", path: "a/b/c"},
		"too many":              {archive: entriesTar(t, tarFile("a/b", "1"), tarFile("a/c", "1"), tarFile("a/d", "1")), limits: dataLimits{bytes: 1 << 20, free: 1 << 30, files: 3, names: 1 << 20}, code: CodeBackupInvalid, says: "one too many: there may be 3 files and directories", path: "a/d"},
		"too long together":     {archive: entriesTar(t, tarFile("a", "1"), tarFile("bb/c", "1")), limits: dataLimits{bytes: 1 << 20, free: 1 << 30, files: 9, names: 101 + 102 + 103}, code: CodeBackupInvalid, says: "all names together are too long", path: "bb/c"},
		"no room":               {archive: entriesTar(t, tarFile("a", "1"), tarFile("b", "1")), limits: dataLimits{bytes: 1 << 20, free: 4096, files: 9, names: 1 << 20}, code: "STORAGE_LIMIT_EXCEEDED", says: "would leave less than 512 MiB of the disk"},
		"no room at all":        {archive: entriesTar(t, tarFile("a", "1")), limits: dataLimits{bytes: 1 << 20, free: -5, files: 9, names: 1 << 20}, code: "STORAGE_LIMIT_EXCEEDED", says: "would leave less than 512 MiB of the disk"},
		"no archive":            {archive: []byte(strings.Repeat("text", 1000)), code: CodeBackupInvalid, says: "not a tar archive"},
		"compressed":            {archive: append([]byte{0x1f, 0x8b, 8, 0}, bytes.Repeat([]byte{7}, 4000)...), code: CodeBackupInvalid, says: "not a tar archive"},
		"cut off":               {archive: broken[:2000], code: CodeBackupInvalid, says: "ends in the middle"},
		"cut where a file ends": {archive: whole[:len(whole)-1024], code: CodeBackupInvalid, says: "ends before its end"},
		"with half its end":     {archive: whole[:len(whole)-512], code: CodeBackupInvalid, says: "ends before its end"},
		"of nothing, cut":       {archive: nil, code: CodeBackupInvalid, says: "ends before its end"},
		"ending in zeros, cut":  {archive: zeros[:len(zeros)-1024], code: CodeBackupInvalid, says: "ends before its end"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := cleaned(t, tc.archive, tc.limits)
			var typed *Error
			if !errors.As(err, &typed) || typed.Code != tc.code || !strings.Contains(typed.Message, tc.says) || typed.Details["path"] != tc.path || typed.Retryable {
				t.Errorf("%v %+v %q", err, typed, got)
			}
			if tc.code == "STORAGE_LIMIT_EXCEEDED" && typed != nil && typed.Details["limit"] != "disk" {
				t.Errorf("%+v", typed)
			}
		})
	}
	// Just as much as there may be.
	if _, err := cleaned(t, entriesTar(t, tarFile("a", strings.Repeat("x", 4096)), tarFile("b/c", "1")), dataLimits{bytes: 16 << 10, free: 16 << 10, files: 3, names: 101 + 101 + 103}); err != nil {
		t.Error(err)
	}
	// Who sends it breaks off: that is not the archive's fault.
	err := cleanData(io.MultiReader(bytes.NewReader(broken[:2000]), failingReader{errors.New("gone")}), io.Discard, dataLimits{bytes: 1 << 20, free: 1 << 20, files: 9, names: 1 << 20})
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != "RUNNER_UNAVAILABLE" || !typed.Retryable {
		t.Error(err)
	}
	err = cleanData(failingReader{errors.New("gone")}, io.Discard, dataLimits{bytes: 1 << 20, free: 1 << 20, files: 9, names: 1 << 20})
	if !errors.As(err, &typed) || typed.Code != "RUNNER_UNAVAILABLE" {
		t.Error(err)
	}
	// Where it goes breaks: it is not the sender's fault either.
	for _, after := range []int{0, 700, 1300, 3000} {
		err = cleanData(bytes.NewReader(broken), &limitedWriter{left: after}, dataLimits{bytes: 1 << 20, free: 1 << 20, files: 9, names: 1 << 20})
		if !errors.Is(err, errFull) {
			t.Errorf("%d: %v", after, err)
		}
	}
}

var errFull = errors.New("full")

type limitedWriter struct{ left int }

func (w *limitedWriter) Write(p []byte) (int, error) {
	if len(p) > w.left {
		return 0, errFull
	}
	w.left -= len(p)
	return len(p), nil
}

func TestBackupIsReceived(t *testing.T) {
	d := newDataDocker(t, nil)
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	run := tarFile("bin/run", "#!")
	run.mode = 0755
	archive := entriesTar(t, tarFile("a", "one"), run, tarKind("empty/", tar.TypeDir), tarFile(".tmp/kept", "t"))
	want := map[string]string{"a": "one", "bin/run": "x #!", "empty/": "", ".tmp/kept": "t"}
	began := time.Now()
	backup, err := r.ReceiveDataBackup(ctx, rec, "upl_1", bytes.NewReader(archive))
	if err != nil || backup.ID != "upl_1" || backup.Files != 3 || backup.Bytes != 6 || backup.Generation != 3 || backup.Skipped != 0 || backup.CreatedAt.Before(began) {
		t.Fatalf("%v %+v", err, backup)
	}
	if tree, err := backupTree(t, r, rec, "upl_1"); err != nil || !maps.Equal(tree, want) {
		t.Errorf("%v %q", err, tree)
	}
	// The service has no data, and has none by that.
	volume := r.backupVolume(rec, "upl_1")
	if containers, volumes := d.present(); len(containers) > 0 || !slices.Equal(volumes, []string{volume}) {
		t.Errorf("%q %q", containers, volumes)
	}
	if list, err := r.DataBackups(ctx, rec); err != nil || len(list) != 1 || mustJSON(t, list[0]) != mustJSON(t, backup) {
		t.Errorf("%v %+v", err, list)
	}
	// What it has is there already: it is not even read.
	again, err := r.ReceiveDataBackup(ctx, rec, "upl_1", failingReader{errors.New("who reads this?")})
	if err != nil || mustJSON(t, again) != mustJSON(t, backup) {
		t.Errorf("%v %+v", err, again)
	}
	if same, err := r.BackupData(ctx, rec, "upl_1"); err != nil || mustJSON(t, same) != mustJSON(t, backup) {
		t.Errorf("%v %+v", err, same)
	}
	// It goes into the place of the data, as any other.
	if err := r.RestoreData(ctx, rec, "upl_1"); err != nil {
		t.Fatal(err)
	}
	_, _, _, _, data := r.names(rec)
	if got := treeOf(t, d.volumeDir(data)); !maps.Equal(got, want) {
		t.Errorf("%q", got)
	}
	// What is downloaded can be sent again, and is the same.
	content, err := r.ReadDataBackup(ctx, rec, "upl_1")
	if err != nil {
		t.Fatal(err)
	}
	defer content.Close()
	twin, err := r.ReceiveDataBackup(ctx, rec, "upl_2", content)
	if err != nil || twin.Digest != backup.Digest || twin.Files != 3 {
		t.Errorf("%v %+v", err, twin)
	}
}

func TestUploadThatIsRefusedLeavesNothing(t *testing.T) {
	d := newDataDocker(t, func(o *DockerRunnerOptions) { o.DataBytesLimit = 1 << 20 })
	r := d.runner("")
	rec, ctx := dataRecord("service-one"), context.Background()
	whole := entriesTar(t, tarFile("a", strings.Repeat("x", 100<<10)))
	for name, tc := range map[string]struct {
		content io.Reader
		code    string
		path    any
	}{
		"a link":         {bytes.NewReader(entriesTar(t, tarFile("a", "1"), tarKind("l", tar.TypeSymlink))), CodeBackupInvalid, "l"},
		"too much":       {bytes.NewReader(entriesTar(t, tarFile("a", "1"), tarFile("b", strings.Repeat("x", 1<<20)))), CodeBackupInvalid, "b"},
		"cut off":        {bytes.NewReader(whole[:50<<10]), CodeBackupInvalid, nil},
		"nothing":        {strings.NewReader(""), CodeBackupInvalid, nil},
		"not a tar":      {strings.NewReader(strings.Repeat("text", 1000)), CodeBackupInvalid, nil},
		"it breaks off":  {io.MultiReader(bytes.NewReader(whole[:50<<10]), failingReader{errors.New("gone")}), "RUNNER_UNAVAILABLE", nil},
		"it never comes": {failingReader{errors.New("gone")}, "RUNNER_UNAVAILABLE", nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := r.ReceiveDataBackup(ctx, rec, "upl_1", tc.content)
			var typed *Error
			if errors.As(err, &typed); code(err) != tc.code || typed != nil && typed.Details["path"] != tc.path {
				t.Errorf("%v %+v", err, typed)
			}
			if tc.code == "" {
				if err := r.DeleteDataBackup(ctx, rec, "upl_1"); err != nil {
					t.Error(err)
				}
			}
			if containers, volumes := d.present(); len(containers)+len(volumes)+len(backupRecords(t, r)) > 0 {
				t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
			}
		})
	}
	// The disk is asked before anything is taken.
	d.edit = func(program, config string) (string, string) {
		return strings.ReplaceAll(program, "space.f_bavail * space.f_frsize", "(512 << 20) + 100"), config
	}
	_, err := r.ReceiveDataBackup(ctx, rec, "upl_1", bytes.NewReader(entriesTar(t, tarFile("a", "1"))))
	if code(err) != "STORAGE_LIMIT_EXCEEDED" {
		t.Error(err)
	}
	// What Docker does not take, whatever it was.
	d.mu.Lock()
	d.edit = nil
	d.refuse = func(call string) int {
		if strings.HasSuffix(call, "-load/archive") {
			return 500
		}
		return 0
	}
	d.mu.Unlock()
	_, err = r.ReceiveDataBackup(ctx, rec, "upl_1", bytes.NewReader(whole))
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != "RUNNER_UNAVAILABLE" || !typed.Retryable {
		t.Error(err)
	}
	if containers, volumes := d.present(); len(containers)+len(volumes)+len(backupRecords(t, r)) > 0 {
		t.Errorf("%q %q %q", containers, volumes, backupRecords(t, r))
	}
	d.mu.Lock()
	d.refuse = nil
	d.mu.Unlock()
	if _, err := r.ReceiveDataBackup(ctx, rec, "upl_1", bytes.NewReader(whole)); err != nil {
		t.Error(err)
	}
}
