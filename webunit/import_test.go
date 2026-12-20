package webunit

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/unicode/norm"

	"github.com/yosukeno/pogo/webservice"
)

// raw is an entry of a package made on the spot, with everything that can be
// wrong about one.
type rawEntry struct {
	name    string
	data    []byte
	mode    uint32 // the whole Unix mode; zero is a plain file
	creator uint16 // the system it says it comes from, 3 (Unix) unless set
	method  uint16
	stored  bool // not compressed
	flags   uint16
}

func rawPackage(t *testing.T, good map[string]string, extra ...rawEntry) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	add := func(e rawEntry) {
		if e.mode == 0 {
			e.mode = 0o100644
		}
		if e.creator == 0 {
			e.creator = 3
		}
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate, CreatorVersion: e.creator << 8, ExternalAttrs: e.mode << 16, Flags: e.flags, Modified: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
		if e.creator == 99 { // from a system that says nothing about modes
			h.CreatorVersion, h.ExternalAttrs = 0, 0
		}
		if e.method != 0 || e.stored {
			h.Method = e.method
			h.CRC32, h.CompressedSize64, h.UncompressedSize64 = crc32.ChecksumIEEE(e.data), uint64(len(e.data)), uint64(len(e.data))
			entry, err := w.CreateRaw(h)
			if err == nil {
				_, err = entry.Write(e.data)
			}
			if err != nil {
				t.Fatal(err)
			}
			return
		}
		if strings.HasSuffix(e.name, "/") {
			h.Method = zip.Store
		}
		entry, err := w.CreateHeader(h)
		if err == nil && len(e.data) > 0 {
			_, err = entry.Write(e.data)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	names := make([]string, 0, len(good))
	for name := range good {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		add(rawEntry{name: name, data: []byte(good[name])})
	}
	for _, e := range extra {
		add(e)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// bomb is a small package that unpacks into mib MiB of zeros.
func bomb(t *testing.T, files, mib int) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for name, content := range plainProject() {
		entry, err := w.Create(strings.TrimSuffix(name, "!"))
		if err == nil {
			_, err = io.WriteString(entry, content)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	block := make([]byte, 1<<20)
	for i := range files {
		entry, err := w.Create(fmt.Sprintf("data/zeros-%03d.bin", i))
		if err != nil {
			t.Fatal(err)
		}
		for range mib {
			if _, err = entry.Write(block); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// lying is a package whose list says a file of mib MiB holds 16 bytes.
func lying(t *testing.T, mib int) []byte {
	data := bytes.Clone(bomb(t, 1, mib))
	marker := []byte("data/zeros-000.bin")
	central := bytes.LastIndex(data, marker) - 46
	if binary.LittleEndian.Uint32(data[central:]) != 0x02014b50 {
		t.Fatal("the list was not found")
	}
	binary.LittleEndian.PutUint32(data[central+24:], 16)
	return data
}

// many is a package of many small files.
func many(t *testing.T, n int, under string) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	entry, err := w.Create(ManifestFile)
	if err == nil {
		_, err = io.WriteString(entry, plainManifest)
	}
	for i := 0; i < n && err == nil; i++ {
		if entry, err = w.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%s%03d/%06d.txt", under, i/1000, i), Method: zip.Store}); err == nil {
			_, err = entry.Write([]byte("x"))
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// Every package of this table is refused with a reason that names the file,
// and nothing of the account's changes. The first nineteen are the acceptance
// suite's (acceptlib/badzips.py).
//
// The limits are lower than the defaults only to keep the bombs small; that
// the defaults are the design's is TestDefaultLimits.
func TestBadPackagesAreRefusedWithAReason(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.limits = Limits{UnpackedBytes: 16 << 20, Files: 500} })
	good := map[string]string{}
	for name, content := range plainProject() {
		good[strings.TrimSuffix(name, "!")] = content
	}
	const link, fifo, device, socket, block = 0o120777, 0o010644, 0o020644, 0o140644, 0o060644
	manifest := func(text string) []byte {
		return rawPackage(t, map[string]string{ManifestFile: text, "app.py": "x"})
	}
	gbk, _ := simplifiedchinese.GBK.NewEncoder().String("外面.txt")
	for _, c := range []struct {
		name, code, file string
		data             func() []byte
	}{
		{"..", "PATH_OUTSIDE", "../outside.txt", func() []byte { return rawPackage(t, good, rawEntry{name: "../outside.txt", data: []byte("x")}) }},
		{".. in the middle", "PATH_OUTSIDE", "src/../../outside.txt", func() []byte {
			return rawPackage(t, good, rawEntry{name: "src/../../outside.txt", data: []byte("x")})
		}},
		{"absolute", "PATH_ABSOLUTE", "/etc/outside.txt", func() []byte { return rawPackage(t, good, rawEntry{name: "/etc/outside.txt", data: []byte("x")}) }},
		{".. with backslashes", "PATH_INVALID", "..\\outside.txt", func() []byte { return rawPackage(t, good, rawEntry{name: "..\\outside.txt", data: []byte("x")}) }},
		{"a drive", "PATH_ABSOLUTE", "C:/outside.txt", func() []byte { return rawPackage(t, good, rawEntry{name: "C:/outside.txt", data: []byte("x")}) }},
		{"a link to outside", "LINK", "link", func() []byte {
			return rawPackage(t, good, rawEntry{name: "link", data: []byte("/etc/passwd"), mode: link})
		}},
		{"a link to inside", "LINK", "src/link", func() []byte {
			return rawPackage(t, good, rawEntry{name: "src/link", data: []byte("../app.py"), mode: link})
		}},
		{"a link as a directory", "LINK", "dir", func() []byte {
			return rawPackage(t, good, rawEntry{name: "dir", data: []byte("/tmp"), mode: link}, rawEntry{name: "dir/outside.txt", data: []byte("x")})
		}},
		{"a pipe", "SPECIAL_FILE", "pipe", func() []byte { return rawPackage(t, good, rawEntry{name: "pipe", mode: fifo}) }},
		{"a device", "SPECIAL_FILE", "device", func() []byte { return rawPackage(t, good, rawEntry{name: "device", mode: device}) }},
		{"a control character", "PATH_INVALID", "bad␀name.txt", func() []byte { return rawPackage(t, good, rawEntry{name: "bad\nname.txt", data: []byte("x")}) }},
		{"one name twice", "PATH_TWICE", "app.py", func() []byte { return rawPackage(t, good, rawEntry{name: "app.py", data: []byte("another")}) }},
		{"too much in one file", "UNPACKED_TOO_LARGE", "data/zeros-000.bin", func() []byte { return bomb(t, 1, 20) }},
		{"too much in many files", "UNPACKED_TOO_LARGE", "data/zeros-", func() []byte { return bomb(t, 10, 2) }},
		{"a list that lies", "SIZE_MISMATCH", "data/zeros-000.bin", func() []byte { return lying(t, 20) }},
		{"too many files", "TOO_MANY_FILES", "many/", func() []byte { return many(t, 501, "many/") }},
		{"not a zip", "NOT_A_ZIP", "", func() []byte { return bytes.Repeat([]byte("this is not a zip file"), 100) }},
		{"cut off", "NOT_A_ZIP", "", func() []byte { data := rawPackage(t, good); return data[:len(data)-40] }},
		{"empty", "PACKAGE_EMPTY", "", func() []byte { return rawPackage(t, nil) }},

		{"nothing at all", "NOT_A_ZIP", "", func() []byte { return nil }},
		{"a socket", "SPECIAL_FILE", "socket", func() []byte { return rawPackage(t, good, rawEntry{name: "socket", mode: socket}) }},
		{"a block device", "SPECIAL_FILE", "disk", func() []byte { return rawPackage(t, good, rawEntry{name: "disk", mode: block}) }},
		{"a link from another system", "LINK", "link", func() []byte {
			return rawPackage(t, good, rawEntry{name: "link", data: []byte("/etc/passwd"), mode: link, creator: 11})
		}},
		{"a manifest that is a link", "LINK", ManifestFile, func() []byte {
			return rawPackage(t, map[string]string{"app.py": "x"}, rawEntry{name: ManifestFile, data: []byte("/etc/passwd"), mode: link})
		}},
		{"an origin mark that is a link", "LINK", OriginFile, func() []byte {
			return rawPackage(t, good, rawEntry{name: OriginFile, data: []byte("/etc/passwd"), mode: link})
		}},
		{"one path written twice", "PATH_TWICE", "lib/./util.py", func() []byte { return rawPackage(t, good, rawEntry{name: "lib/./util.py", data: []byte("x")}) }},
		{"a file where a directory is", "PATH_CONFLICT", "lib", func() []byte { return rawPackage(t, good, rawEntry{name: "lib", data: []byte("x")}) }},
		{"a directory where a file is", "PATH_CONFLICT", "app.py/x", func() []byte { return rawPackage(t, good, rawEntry{name: "app.py/x", data: []byte("x")}) }},
		{"a directory entry where a file is", "PATH_CONFLICT", "app.py/", func() []byte { return rawPackage(t, good, rawEntry{name: "app.py/", mode: 0o040755}) }},
		{"a directory with content", "PATH_INVALID", "folder", func() []byte {
			return bytes.ReplaceAll(rawPackage(t, good, rawEntry{name: "folder_", data: []byte("hidden")}), []byte("folder_"), []byte("folder/"))
		}},
		{"a password", "ENCRYPTED", "secret.bin", func() []byte {
			return rawPackage(t, good, rawEntry{name: "secret.bin", data: []byte("x"), stored: true, flags: 1})
		}},
		{"another compression", "COMPRESSION_UNSUPPORTED", "packed.bin", func() []byte { return rawPackage(t, good, rawEntry{name: "packed.bin", data: []byte("x"), method: 12}) }},
		{"a damaged file", "CONTENT_DAMAGED", "app.py", func() []byte {
			data := rawPackage(t, nil, rawEntry{name: "app.py", data: []byte("print('a long enough line')"), stored: true})
			return bytes.Replace(data, []byte("long enough"), []byte("LONG ENOUGH"), 1)
		}},
		{"a name of no encoding", "PATH_INVALID", "?", func() []byte { return rawPackage(t, good, rawEntry{name: "\xff\xfe\xfd.txt", data: []byte("x")}) }},
		{"a name too long", "PATH_TOO_LONG", "nnn", func() []byte {
			return rawPackage(t, good, rawEntry{name: strings.Repeat("n", 300) + ".txt", data: []byte("x")})
		}},
		{"a path too long", "PATH_TOO_LONG", "d/d/", func() []byte {
			return rawPackage(t, good, rawEntry{name: strings.Repeat("d/", 600) + "x", data: []byte("x")})
		}},
		{"GBK with ..", "PATH_OUTSIDE", "../外面.txt", func() []byte { return rawPackage(t, good, rawEntry{name: "../" + gbk, data: []byte("x")}) }},
		{"dependencies only", "PACKAGE_EMPTY", "", func() []byte {
			return rawPackage(t, map[string]string{"node_modules/a/index.js": "x", ".git/config": "x"})
		}},
		{"no kind", "KIND_UNKNOWN", "", func() []byte { return rawPackage(t, map[string]string{"notes/a.txt": "x", "b.txt": "x"}) }},
		{"a manifest that is not JSON", "MANIFEST_INVALID", ManifestFile, func() []byte { return manifest("{\n  \"schema\": 1,\n  oops\n}") }},
		{"a manifest with a secret's value", "MANIFEST_SECRET_VALUE", ManifestFile, func() []byte {
			return manifest(`{"schema":1,"profile":"python-web","start":["python3","app.py"],"env":[{"name":"K","secret":true,"value":"top"}]}`)
		}},
		{"a manifest of another schema", "MANIFEST_INVALID", ManifestFile, func() []byte { return manifest(`{"schema":2,"profile":"python-web","start":["python3","app.py"]}`) }},
		{"a command that is a string", "MANIFEST_INVALID", ManifestFile, func() []byte { return manifest(`{"schema":1,"profile":"python-web","start":"python3 app.py"}`) }},
		{"a build without a result", "MANIFEST_INVALID", ManifestFile, func() []byte {
			return manifest(`{"schema":1,"profile":"go-web","start":["./app"],"build":[{"toolchain":"go","argv":["go","build"]}]}`)
		}},
		{"a step outside the project", "MANIFEST_INVALID", ManifestFile, func() []byte {
			return manifest(`{"schema":1,"profile":"go-web","start":["./app"],"build":[{"toolchain":"go","workdir":"../x","argv":["go","build"]}],"artifact":{"include":["app"]}}`)
		}},
		{"an unknown template", "MANIFEST_INVALID", ManifestFile, func() []byte {
			return manifest(`{"schema":1,"profile":"python-web","start":["python3","{{SECRET}}"]}`)
		}},
		{"a huge manifest", "MANIFEST_INVALID", ManifestFile, func() []byte { return manifest(`{"schema":1,"x":"` + strings.Repeat("x", 300<<10) + `"}`) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := f.host.Check(ctx(), alice, Upload{Content: bytes.NewReader(c.data())})
			wantCode(t, err, CodePackageRejected)
			problems := problemsOf(err)
			if len(problems) == 0 || problems[0].Code != c.code || !strings.Contains(problems[0].File, c.file) || len(problems[0].Message) < 10 {
				t.Fatalf("problems: %+v", problems)
			}
			if c.file != "" && !strings.Contains(err.Error(), c.file) || strings.ContainsAny(err.Error(), "\n\r") {
				t.Fatalf("the message does not name the file, on one line: %v", err)
			}
		})
	}
	if units, err := f.host.Units(ctx(), alice, nil); err != nil || len(units) != 0 {
		t.Fatalf("a refused package left %v %v", units, err)
	}
	// Dropped stages are removed in the background.
	deadline := time.Now().Add(5 * time.Second)
	for {
		entries, err := os.ReadDir(f.store.objects.tmp)
		if err == nil && len(entries) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("refused packages left %v %v", entries, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if data := everything(t, f.store.objects.dir); len(data) != 0 {
		t.Fatal("a refused package left content in the store")
	}
}

func TestDefaultLimits(t *testing.T) {
	want := Limits{PackageBytes: 200 << 20, UnpackedBytes: 1 << 30, Files: 20000, OwnerBytes: 10 << 30}
	if got := (Limits{}).filled(); got != want {
		t.Fatalf("%+v", got)
	}
	for _, name := range []string{"PACKAGE_MIB", "UNPACKED_MIB", "FILES", "ACCOUNT_MIB"} {
		t.Setenv("POGO_WEB_UNITS_"+name, "-3")
	}
	if got := LimitsFromEnv(); got != want {
		t.Fatalf("%+v", got)
	}
	t.Setenv("POGO_WEB_UNITS_PACKAGE_MIB", "300")
	t.Setenv("POGO_WEB_UNITS_FILES", " 5 ")
	if got := LimitsFromEnv(); got.PackageBytes != 300<<20 || got.Files != 5 || got.UnpackedBytes != 1<<30 {
		t.Fatalf("%+v", got)
	}
}

// Several things wrong are said one by one.
func TestARefusalListsEveryReason(t *testing.T) {
	f := newFixture(t)
	_, err := f.host.Check(ctx(), alice, Upload{Content: bytes.NewReader(rawPackage(t, map[string]string{"app.py": "x"}, rawEntry{name: "../one"}, rawEntry{name: "/two"}, rawEntry{name: "C:\\three"}))})
	if problems := problemsOf(err); len(problems) != 3 {
		t.Fatalf("%+v", problems)
	}
	if !strings.Contains(err.Error(), "nothing was changed") || !strings.Contains(err.Error(), "and 2 more") {
		t.Fatal(err)
	}
}

func TestLimitsApplyToWhatArrives(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.limits = Limits{PackageBytes: 4000, UnpackedBytes: 6000, Files: 6} })
	read := &counting{r: io.LimitReader(zeros{}, 1<<30)}
	_, err := f.host.Check(ctx(), alice, Upload{Content: read})
	wantCode(t, err, CodePackageTooLarge)
	if read.n > 1<<20 {
		t.Fatalf("%d bytes of an upload over the limit were read", read.n)
	}
	for name, files := range map[string]map[string]string{
		"UNPACKED_TOO_LARGE": merged(plainProject(), map[string]string{"zeros.txt": strings.Repeat("0", 6000)}),
		"TOO_MANY_FILES":     merged(plainProject(), map[string]string{"a": "1", "b": "2", "c": "3"}),
	} {
		_, err = f.host.Check(ctx(), alice, Upload{Content: bytes.NewReader(zipped(t, files))})
		if problems := problemsOf(err); len(problems) != 1 || problems[0].Code != name || problems[0].Limit == 0 {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// What is left out does not count.
	f.check(alice, zipped(t, merged(plainProject(), map[string]string{"node_modules/big.js": strings.Repeat("x", 20000), "target/a": "1", "target/b": "2", "target/c": "3"})))
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type counting struct {
	r io.Reader
	n int64
}

func (c *counting) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// The list of a package is counted before anything is made of it, wherever it
// is and whatever the end record says.
func TestEntriesAreCountedBeforeTheyAreRead(t *testing.T) {
	data := many(t, 50, "m/")
	for name, prefix := range map[string][]byte{"as it is": nil, "with something in front": bytes.Repeat([]byte("#!/bin/sh\n"), 100)} {
		whole := append(bytes.Clone(prefix), data...)
		r := bytes.NewReader(whole)
		if _, err := zip.NewReader(r, int64(len(whole))); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := countEntries(r, int64(len(whole)), 51); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := countEntries(r, int64(len(whole)), 50); !errors.Is(err, errTooMuch) {
			t.Fatalf("%s: 51 entries passed a limit of 50: %v", name, err)
		}
		// An end record that says there is one entry does not hide the rest.
		end := bytes.LastIndex(whole, []byte("PK\x05\x06"))
		binary.LittleEndian.PutUint16(whole[end+8:], 1)
		binary.LittleEndian.PutUint16(whole[end+10:], 1)
		if err := countEntries(bytes.NewReader(whole), int64(len(whole)), 50); !errors.Is(err, errTooMuch) {
			t.Fatalf("%s: a short count hid the list: %v", name, err)
		}
	}
	f := newFixture(t)
	for _, junk := range [][]byte{nil, []byte("PK\x05\x06"), bytes.Repeat([]byte("PK\x05\x06"), 2000), bytes.Repeat([]byte{0xff}, 70<<10)} {
		if err := countEntries(bytes.NewReader(junk), int64(len(junk)), 10); err != nil {
			t.Fatal(err)
		}
		_, err := f.host.Check(ctx(), alice, Upload{Content: bytes.NewReader(junk)})
		wantCode(t, err, CodePackageRejected)
	}
}

func TestLeftoversAreSkippedAndListed(t *testing.T) {
	f := newFixture(t)
	const link = 0o120777
	imp := f.check(alice, rawPackage(t, map[string]string{
		ManifestFile: plainManifest, "app.py": "x", ".env.example": "APP_MODE=demo\n", "src/target.py": "x",
		"node_modules/left-pad/index.js": "x", "node_modules/b.js": "x", "target/classes/App.class": "x", ".venv/bin/pip": "x",
		".git/config": "x", "src/node_modules/x/index.js": "x", ".env": "API_TOKEN=hunter2hunter2", ".env.local": "x", "certs/site.key": "x",
		"__MACOSX/._app.py": "x", ".DS_Store": "x", ".pogo/cache.json": "x", ".ssh/id_rsa": "x", "deep/__pycache__/a.pyc": "x",
	}, rawEntry{name: "node_modules/.bin/tool", data: []byte("../x"), mode: link}, rawEntry{name: ".venv/bin/python", data: []byte("/usr/bin/python3"), mode: link}, rawEntry{name: "empty/"}))
	got := map[string]string{}
	for _, s := range imp.Skipped {
		got[s.Path] = fmt.Sprintf("%s %d", s.Reason, s.Files)
	}
	want := map[string]string{
		"node_modules": "dependencies 3", "target": "build 1", ".venv": "dependencies 2", ".git": "vcs 1", "src/node_modules": "dependencies 1",
		".env": "private 1", ".env.local": "private 1", "certs/site.key": "private 1", "__MACOSX": "junk 1", ".DS_Store": "junk 1", ".ssh": "private 1", "deep/__pycache__": "cache 1",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("skipped %v\nwant    %v", got, want)
	}
	paths := []string{}
	for _, file := range imp.tree {
		paths = append(paths, file.Path)
	}
	if fmt.Sprint(paths) != "[.env.example app.py pogo-web.json src/target.py]" {
		t.Fatalf("kept %v", paths)
	}
	if strings.Contains(string(everything(t, f.store.dir)), "hunter2") {
		t.Fatal("what was left out is on the disk")
	}
}

// A folder that was zipped whole is the project itself; two folders are not.
// A package may hold more than a service can be started from. That is said when
// it is checked, not only when it is started.
func TestASourceTooLargeToRun(t *testing.T) {
	f := newFixture(t)
	many := map[string]string{}
	for i := range plainSourceFiles {
		many[fmt.Sprintf("static/%d.txt", i)] = "x"
	}
	warned := func(imp *Import) bool {
		return slices.ContainsFunc(imp.Warnings, func(p Problem) bool { return p.Code == "TOO_LARGE_TO_RUN" })
	}
	if imp := f.check(alice, zipped(t, merged(plainProject(), many))); !warned(imp) {
		t.Fatalf("%v", imp.Warnings)
	}
	if imp := f.check(alice, zipped(t, plainProject())); warned(imp) {
		t.Fatalf("%v", imp.Warnings)
	}
	// What is built may be larger.
	if imp := f.check(alice, zipped(t, merged(builtProject(), many))); warned(imp) {
		t.Fatalf("%v", imp.Warnings)
	}
}

func TestAFolderZippedWholeIsTheProject(t *testing.T) {
	f := newFixture(t)
	nested := map[string]string{"__MACOSX/demo/._app.py": "x"}
	for name, content := range plainProject() {
		nested["demo-v3/"+name] = content
	}
	imp := f.check(alice, zipped(t, nested))
	if _, ok := imp.tree.Find(ManifestFile); !ok || imp.Root != "demo-v3" || imp.Guessed {
		t.Fatalf("root %q, guessed %v", imp.Root, imp.Guessed)
	}
	two := f.check(alice, zipped(t, map[string]string{"backend/pom.xml": "<project/>", "frontend/package.json": "{}"}))
	if _, ok := two.tree.Find("backend/pom.xml"); !ok || two.Root != "" || two.Manifest.Profile != "java-web" || two.Manifest.Build[0].Workdir != "backend" {
		t.Fatalf("%+v", two.Manifest)
	}
	only := f.check(alice, zipped(t, map[string]string{"backend/pom.xml": "<project/>", "backend/src/App.java": "x"}))
	if only.Manifest.Profile != "java-web" || only.Manifest.Build[0].Workdir != "" || only.Name != "backend" {
		t.Fatalf("%+v", only.Manifest)
	}
}

func TestNamesWrittenInGBKAreRead(t *testing.T) {
	f := newFixture(t)
	gbk, err := simplifiedchinese.GBK.NewEncoder().String("资料/说明.txt")
	if err != nil {
		t.Fatal(err)
	}
	imp := f.check(alice, rawPackage(t, map[string]string{ManifestFile: plainManifest, "app.py": "x"}, rawEntry{name: gbk, data: []byte("x"), creator: 99}))
	if _, ok := imp.tree.Find("资料/说明.txt"); !ok {
		t.Fatalf("%+v", imp.tree)
	}
	if len(imp.Warnings) != 1 || imp.Warnings[0].Code != "FILE_NAMES_DECODED" {
		t.Fatalf("%+v", imp.Warnings)
	}
}

// A package made where files have no modes keeps what was executable.
func TestExecutableBitsSurviveAZipWithoutModes(t *testing.T) {
	f := newFixture(t)
	made := f.imported(alice, merged(plainProject(), map[string]string{"tool!": "no shebang, executable all the same"}), false)
	files, _ := unzipped(t, f.export(alice, made.Unit.ID, 1))
	entries := []rawEntry{}
	for name, content := range merged(files, map[string]string{"app.py": "print('changed outside')\n", "new.sh": "#!/bin/sh\n", "new.txt": "plain"}) {
		entries = append(entries, rawEntry{name: name, data: []byte(content), creator: 99})
	}
	imp := f.check(alice, rawPackage(t, nil, entries...))
	if imp.Mode != ModeUpdate || imp.Base != 1 {
		t.Fatalf("%+v", imp)
	}
	exec := map[string]bool{}
	for _, file := range imp.tree {
		exec[file.Path] = file.Exec
	}
	for name, want := range map[string]bool{"tool": true, "run.sh": true, "app.py": false, "new.sh": true, "new.txt": false} {
		if exec[name] != want {
			t.Errorf("%s: executable %v", name, exec[name])
		}
	}
	changed := []string{}
	for _, c := range imp.Changes {
		changed = append(changed, c.Status+" "+c.Path)
	}
	if fmt.Sprint(changed) != "[modified app.py added new.sh added new.txt]" {
		t.Fatalf("%v", changed)
	}
}

func TestTimesAFileSystemWouldNotAcceptAreReplaced(t *testing.T) {
	f := newFixture(t)
	for _, at := range []time.Time{{}, time.Date(1979, 11, 30, 0, 0, 0, 0, time.UTC), time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)} {
		var out bytes.Buffer
		w := zip.NewWriter(&out)
		for name, content := range map[string]string{ManifestFile: plainManifest, "app.py": "x"} {
			entry, err := w.CreateHeader(&zip.FileHeader{Name: name, Modified: at})
			if err == nil {
				_, err = io.WriteString(entry, content)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		for _, file := range f.check(alice, out.Bytes()).tree {
			if age := time.Since(file.Time); age < 0 || age > time.Hour {
				t.Fatalf("%v became %v", at, file.Time)
			}
		}
	}
}

func TestKindsAreGuessedFromTheFiles(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		name    string
		files   map[string]string
		profile string
		start   string
		build   string
		entry   string
		note    string
	}{
		{"maven", map[string]string{"pom.xml": "<project><artifactId>demo</artifactId><version>1.2</version><properties><java.version>21</java.version></properties></project>", "src/main/java/A.java": "x"}, "java-web", "java -jar {{ARTIFACT}}", "mvn -B -DskipTests package", "target/demo-1.2.jar", ""},
		{"maven with a name of its own", map[string]string{"pom.xml": "<project><artifactId>demo</artifactId><version>${revision}</version><build><finalName>app</finalName></build></project>"}, "java-web", "java -jar {{ARTIFACT}}", "mvn -B -DskipTests package", "target/app.jar", ""},
		{"maven that cannot be read", map[string]string{"pom.xml": "<project"}, "java-web", "java -jar {{ARTIFACT}}", "mvn -B -DskipTests package", "target/*.jar", "POM_UNREADABLE"},
		{"a front end inside", map[string]string{"pom.xml": "<project><artifactId>demo</artifactId></project>", "frontend/package.json": "{}"}, "java-web", "java -jar {{ARTIFACT}}", "mvn -B -DskipTests package", "target/demo-*.jar", "FRONTEND_NOT_BUILT"},
		{"gradle", map[string]string{"build.gradle": "x"}, "java-web", "java -jar {{ARTIFACT}}", "gradle --no-daemon --console=plain -x test assemble", "build/libs/*.jar", "ENTRY_UNCLEAR"},
		{"go", map[string]string{"go.mod": "module example.com/thing\n\ngo 1.26\n", "main.go": "package main\n"}, "go-web", "{{ARTIFACT}}", "go build -trimpath -o app .", "app", ""},
		{"go in cmd", map[string]string{"go.mod": "module thing\n", "cmd/serve/main.go": "package main\n", "lib.go": "package thing\n"}, "go-web", "{{ARTIFACT}}", "go build -trimpath -o app ./cmd/serve", "app", ""},
		{"go with assets", map[string]string{"go.mod": "module thing\n", "main.go": "package main\n", "static/a.css": "x"}, "go-web", "{{ARTIFACT}}", "go build -trimpath -o app .", "app", "FILES_NOT_INCLUDED"},
		{"node", map[string]string{"package.json": `{"name":"@me/site","main":"index.js"}`, "index.js": "x"}, "node-web", "node index.js", "", "", ""},
		{"node with dependencies", map[string]string{"package.json": `{"scripts":{"start":"node dist/server.js","build":"tsc"},"dependencies":{"express":"^4"}}`, "package-lock.json": "{}"}, "node-web", "node {{ARTIFACT}}", "npm ci", "dist/server.js", ""},
		{"node without a lock", map[string]string{"package.json": `{"dependencies":{"express":"^4"}}`, "server.js": "x"}, "node-web", "node {{ARTIFACT}}", "npm install", "server.js", "NO_LOCK_FILE"},
		{"python", map[string]string{"app.py": "x", "util.py": "x"}, "python-web", "python3 app.py", "", "", ""},
		{"python, one script", map[string]string{"serve.py": "x", "test_serve.py": "x"}, "python-web", "python3 serve.py", "", "", ""},
		{"python, no script", map[string]string{"pyproject.toml": "x", "pkg/__init__.py": "x"}, "python-web", "python3 app.py", "", "", "ENTRY_UNCLEAR"},
		{"python with requirements", map[string]string{"requirements.txt": "fastapi==1\n", "main.py": "x"}, "python-web", "python3 {{ARTIFACT}}", "python3 -m pip install --no-compile --target deps -r requirements.txt", "main.py", "NO_LOCK_FILE"},
		{"python with an empty list", map[string]string{"requirements.txt": "# nothing\n\n", "main.py": "x"}, "python-web", "python3 main.py", "", "", ""},
		{"one directory down", map[string]string{"README.md": "x", "service/app.py": "x"}, "python-web", "python3 service/app.py", "", "", ""},
		{"java before javascript", map[string]string{"pom.xml": "<project/>", "package.json": "{}"}, "java-web", "java -jar {{ARTIFACT}}", "mvn -B -DskipTests package", "target/*.jar", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			imp := f.check(alice, zipped(t, c.files))
			m := imp.Manifest
			build, entry := "", ""
			if len(m.Build) > 0 {
				build = strings.Join(m.Build[0].Argv, " ")
			}
			if m.Artifact != nil {
				entry = m.Artifact.Entry
			}
			if !imp.Guessed || m.Profile != c.profile || strings.Join(m.Start, " ") != c.start || build != c.build || entry != c.entry || m.Version == "" {
				t.Fatalf("%+v entry %q", m, entry)
			}
			notes := []string{}
			for _, w := range imp.Warnings {
				notes = append(notes, w.Code)
			}
			if c.note != "" && !slices.Contains(notes, c.note) {
				t.Fatalf("notes: %v", notes)
			}
			made, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeNew, Health: "/healthz"}, false)
			if err != nil {
				t.Fatal(err)
			}
			file, err := f.host.File(ctx(), alice, made.Unit.ID, 1, ManifestFile)
			if err != nil || !strings.Contains(file.Content, `"health": "/healthz"`) {
				t.Fatalf("the draft was not stored with what was chosen: %s %v", file.Content, err)
			}
			if _, err = f.host.Delete(ctx(), alice, made.Unit.ID, ""); err != nil {
				t.Fatal(err)
			}
		})
	}
	if imp := f.check(alice, zipped(t, map[string]string{"pom.xml": "<project><properties><java.version>21</java.version></properties></project>"})); imp.Manifest.Version != "17" {
		t.Fatalf("the draft names a version this platform does not have: %s", imp.Manifest.Version)
	}
}

func TestChoosingTheHealthPathLeavesTheRestOfTheManifest(t *testing.T) {
	f := newFixture(t)
	text := "\xef\xbb\xbf{\n\t\"start\": [\"python3\", \"app.py\"], \"x_team\": {\"b\": 1, \"a\": \"<&>\"},\n\"schema\":1,\"health\":\"/old\",\"profile\": \"python-web\" }"
	imp := f.check(alice, zipped(t, map[string]string{ManifestFile: text, "app.py": "x"}))
	if len(imp.Warnings) != 1 || imp.Warnings[0].Code != "MANIFEST_FIELD_UNKNOWN" || imp.Manifest.Health != "/old" {
		t.Fatalf("%+v %+v", imp.Warnings, imp.Manifest)
	}
	_, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeNew, Health: "//evil"}, false)
	wantCode(t, err, CodeInvalidArgument)
	made, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeNew, Health: "/new"}, false)
	if err != nil {
		t.Fatal(err)
	}
	file, err := f.host.File(ctx(), alice, made.Unit.ID, 1, ManifestFile)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	decoder := json.NewDecoder(strings.NewReader(file.Content))
	_, _ = decoder.Token()
	for decoder.More() {
		key, _ := decoder.Token()
		order = append(order, key.(string))
		var skip json.RawMessage
		_ = decoder.Decode(&skip)
	}
	if fmt.Sprint(order) != "[start x_team schema health profile]" || !strings.Contains(file.Content, `"/new"`) || !strings.Contains(file.Content, `"<&>"`) {
		t.Fatalf("%v\n%s", order, file.Content)
	}
}

func TestImportsWaitForAnHourAndAreStoredOnce(t *testing.T) {
	now := time.Now()
	f := newFixture(t)
	f.store.now = func() time.Time { return now }
	imp := f.check(alice, zipped(t, plainProject()))
	first, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeNew}, false)
	if err != nil {
		t.Fatal(err)
	}
	if first.Unit.Name != "demo" {
		t.Fatalf("named %q", first.Unit.Name)
	}
	_, err = f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeNew}, false)
	wantCode(t, err, CodeImportExpired)
	waiting := f.check(alice, zipped(t, plainProject()))
	now = now.Add(61 * time.Minute)
	_, err = f.host.Confirm(ctx(), alice, Confirmation{Token: waiting.Token, Mode: ModeNew}, false)
	wantCode(t, err, CodeImportExpired)
	// An account's oldest waiting import makes room for its newest.
	tokens := []string{}
	for range importsPerOwner + 1 {
		now = now.Add(time.Second)
		tokens = append(tokens, f.check(alice, zipped(t, plainProject())).Token)
	}
	if err = f.store.Discard(alice, tokens[0]); code(err) != CodeImportExpired {
		t.Fatalf("the oldest is still there: %v", err)
	}
	for _, token := range tokens[1:] {
		if err = f.store.Discard(alice, token); err != nil {
			t.Fatal(err)
		}
	}
	for _, order := range []Confirmation{{Token: "imp_nothing", Mode: ModeNew}, {Mode: ModeNew}} {
		_, err = f.host.Confirm(ctx(), alice, order, false)
		wantCode(t, err, CodeImportExpired)
	}
	imp = f.check(alice, zipped(t, plainProject()))
	for _, order := range []Confirmation{{Token: imp.Token, Mode: "other"}, {Token: imp.Token, Mode: ModeNew, Name: "two\nlines"}, {Token: imp.Token, Mode: ModeNew, Name: strings.Repeat("长", 81)}} {
		_, err = f.host.Confirm(ctx(), alice, order, false)
		wantCode(t, err, CodeInvalidArgument)
	}
	_, err = f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeUpdate}, false)
	wantCode(t, err, CodeNotAnUpdate)
	if _, err = f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeNew, Name: "终于"}, false); err != nil {
		t.Fatal(err)
	}
}

// ---- out and back ----

func TestExportedPackagesComeBackUnchanged(t *testing.T) {
	f := newFixture(t)
	made := f.imported(alice, plainProject(), false)
	id := made.Unit.ID
	data := f.export(alice, id, 0)
	files, exec := unzipped(t, data)
	for _, name := range []string{ManifestFile, ReadmeFile, EnvExampleFile, OriginFile} {
		if files[name] == "" {
			t.Fatalf("the package has no %s", name)
		}
	}
	for name, content := range plainProject() {
		path, executable := strings.CutSuffix(name, "!")
		if files[path] != content || exec[path] != executable {
			t.Fatalf("%s came out as %q, executable %v", path, files[path], exec[path])
		}
	}
	if len(files) != len(plainProject())+3 {
		t.Fatalf("%d files came out", len(files))
	}
	var origin Origin
	if err := json.Unmarshal([]byte(files[OriginFile]), &origin); err != nil {
		t.Fatal(err)
	}
	_, tree, err := f.host.Files(ctx(), alice, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if origin.Unit != id || origin.Version != 1 || origin.Schema != 1 || origin.Digest != "sha256:"+tree.Digest() || origin.ExportedAt.IsZero() {
		t.Fatalf("%+v", origin)
	}
	// Back as it left: the same service, nothing changed, nothing stored.
	imp := f.check(alice, data)
	if imp.Mode != ModeUpdate || imp.Unit == nil || imp.Unit.ID != id || imp.Base != 1 || imp.Latest != 1 || !imp.Unchanged || len(imp.Changes) != 0 || len(imp.Conflicts)+len(imp.Behind)+len(imp.Warnings) != 0 {
		t.Fatalf("%+v", imp)
	}
	again, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeUpdate}, false)
	if err != nil || again.Version != 0 || again.New || again.Unit.Last != 1 {
		t.Fatalf("%+v %v", again, err)
	}
	// As a new service: the very same files.
	imp = f.check(alice, data)
	fresh, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeNew, Name: "另一个"}, false)
	if err != nil || !fresh.New || fresh.Unit.ID == id {
		t.Fatalf("%+v %v", fresh, err)
	}
	_, copied, err := f.host.Files(ctx(), alice, fresh.Unit.ID, 1)
	if err != nil || copied.Digest() != tree.Digest() {
		t.Fatalf("%v %v", Compare(tree, copied), err)
	}
	// And once more around, through the second one.
	imp = f.check(alice, f.export(alice, fresh.Unit.ID, 0))
	if imp.Unit == nil || imp.Unit.ID != fresh.Unit.ID || !imp.Unchanged {
		t.Fatalf("%+v", imp)
	}
	// Two exports of one version have the same content.
	once, _ := unzipped(t, f.export(alice, id, 1))
	twice, _ := unzipped(t, f.export(alice, id, 1))
	delete(once, OriginFile)
	delete(twice, OriginFile)
	if fmt.Sprint(once) != fmt.Sprint(twice) {
		t.Fatal("two exports of one version differ")
	}
}

func TestChangesMadeOutsideComeBackAsTheNextVersion(t *testing.T) {
	f := newFixture(t)
	made := f.imported(alice, plainProject(), true)
	id := made.Unit.ID
	f.ready(id)
	files, exec := unzipped(t, f.export(alice, id, 0))
	outside := map[string]string{}
	for name, content := range files {
		if exec[name] {
			name += "!"
		}
		outside[name] = content
	}
	delete(outside, "lib/util.py")
	outside["app.py"] = "print('edited outside')\n"
	outside["lib/more.py!"] = "#!/usr/bin/env python3\n"
	outside["资料/新的.txt"] = "加的\n"
	outside["README.md"] += "\n在外面加了一句。\n"
	outside[".env"] = "API_TOKEN=only-on-my-computer\n"
	outside["node_modules/x/index.js"] = "x"
	// And zipped as a folder, the way a person does it.
	folder := map[string]string{"__MACOSX/demo-v1-source/._app.py": "x"}
	for name, content := range outside {
		folder["demo-v1-source/"+name] = content
	}
	imp := f.check(alice, zipped(t, folder))
	if imp.Mode != ModeUpdate || imp.Base != 1 || imp.Latest != 1 || imp.Unchanged || len(imp.Conflicts)+len(imp.Behind) != 0 {
		t.Fatalf("%+v", imp)
	}
	got := []string{}
	for _, c := range imp.Changes {
		got = append(got, c.Status+" "+c.Path)
	}
	want := "[added README.md modified app.py added lib/more.py deleted lib/util.py added 资料/新的.txt]"
	if fmt.Sprint(got) != want {
		t.Fatalf("changes %v\nwant    %s", got, want)
	}
	out, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeUpdate, By: "alice"}, false)
	if err != nil || out.Version != 2 || out.New {
		t.Fatalf("%+v %v", out, err)
	}
	v, err := f.host.View(ctx(), alice, id)
	if err != nil || v.CurrentVersion != 1 || v.LatestVersion != 2 || v.State != "ready" {
		t.Fatalf("storing a version changed what runs: %+v %v", v, err)
	}
	_, tree, err := f.host.Files(ctx(), alice, id, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", OriginFile, EnvExampleFile, "lib/util.py"} {
		if _, ok := tree.Find(name); ok {
			t.Errorf("version 2 has %s", name)
		}
	}
	_, detail, err := f.host.VersionDetail(ctx(), alice, id, 2)
	if err != nil || detail.Base != 1 || detail.Added != 3 || detail.Modified != 1 || detail.Deleted != 1 || detail.Source != SourceImport || len(detail.Changes) != 5 {
		t.Fatalf("%+v %v", detail, err)
	}
	if string(everything(t, f.dir)) == "" || bytes.Contains(everything(t, f.dir), []byte("only-on-my-computer")) {
		t.Fatal("a person's own .env was stored")
	}
	// Put it into use: what runs is what came back.
	if _, err = f.host.Activate(ctx(), alice, id, 2, "alice"); err != nil {
		t.Fatal(err)
	}
	f.wait(id, "version 2", func(v View) bool { return v.State == "ready" && v.CurrentVersion == 2 })
	if app := untar(t, f.lastLaunch().Archive)["app.py"]; app != "print('edited outside')\n" {
		t.Fatalf("runs %q", app)
	}
	// Out again and back: nothing to store.
	if back := f.check(alice, f.export(alice, id, 2)); !back.Unchanged || back.Base != 2 {
		t.Fatalf("%+v", back)
	}
}

// A package from before the newest version says what it does not have of it.
func TestAPackageFromAnOlderVersionSaysWhatItMisses(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	files, _ := unzipped(t, f.export(alice, id, 1))
	files["run.sh!"] = files["run.sh"]
	delete(files, "run.sh")
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 1, Put: []EditedFile{{Path: "app.py", Content: []byte("print('in the panel')\n")}, {Path: "both.txt", Content: []byte("the same")}, {Path: "panel.txt", Content: []byte("x")}}, Delete: []string{"run.sh"}}); err != nil {
		t.Fatal(err)
	}
	files["app.py"] = "print('outside')\n"
	files["both.txt"] = "the same"
	files["outside.txt"] = "x"
	imp := f.check(alice, zipped(t, files))
	if imp.Mode != ModeUpdate || imp.Base != 1 || imp.Latest != 2 || imp.Unchanged {
		t.Fatalf("%+v", imp)
	}
	if fmt.Sprint(imp.Conflicts) != "[app.py]" || fmt.Sprint(imp.Behind) != "[app.py panel.txt run.sh]" {
		t.Fatalf("conflicts %v, behind %v", imp.Conflicts, imp.Behind)
	}
	out, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeUpdate}, false)
	if err != nil || out.Version != 3 {
		t.Fatalf("%+v %v", out, err)
	}
	if _, detail, err := f.host.VersionDetail(ctx(), alice, id, 3); err != nil || detail.Base != 1 {
		t.Fatalf("%+v %v", detail, err)
	}
	// A package of the first version as it was is a version of its own: going
	// back in content.
	back := f.check(alice, f.export(alice, id, 1))
	if back.Unchanged || back.Base != 1 || len(back.Changes) != 0 || len(back.Behind) == 0 {
		t.Fatalf("%+v", back)
	}
	if out, err = f.host.Confirm(ctx(), alice, Confirmation{Token: back.Token, Mode: ModeUpdate}, false); err != nil || out.Version != 4 {
		t.Fatalf("%+v %v", out, err)
	}
}

// The mark only says where a package came from to the account it came from.
func TestTheOriginMarkIsTheAccountsOwn(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	data := f.export(alice, id, 0)
	other := f.check(bob, data)
	if other.Mode != ModeNew || other.Unit != nil || len(other.Changes)+len(other.Warnings) != 0 {
		t.Fatalf("another account's import is related: %+v", other)
	}
	_, err := f.host.Confirm(ctx(), bob, Confirmation{Token: other.Token, Mode: ModeUpdate}, false)
	wantCode(t, err, CodeNotAnUpdate)
	theirs, err := f.host.Confirm(ctx(), bob, Confirmation{Token: other.Token, Mode: ModeNew, Name: "借来的"}, false)
	if err != nil || theirs.Unit.Owner != bob || theirs.Unit.ID == id {
		t.Fatalf("%+v %v", theirs, err)
	}
	// Nor does it once the service is gone.
	if done, err := f.host.Delete(ctx(), alice, id, ""); err != nil || !done {
		t.Fatal(done, err)
	}
	if gone := f.check(alice, data); gone.Mode != ModeNew || gone.Unit != nil {
		t.Fatalf("%+v", gone)
	}
	files, _ := unzipped(t, data)
	for name, mark := range map[string]string{
		"not JSON":    "{",
		"no unit":     `{"schema":1,"version":1}`,
		"made up":     `{"schema":1,"unit":"wu_000000000000000000000000","version":1,"digest":"x"}`,
		"a path":      `{"schema":1,"unit":"../../etc","version":1,"digest":"x"}`,
		"a statement": `{"schema":1,"unit":"x' OR '1'='1","version":1,"digest":"x"}`,
		"too large":   `{"schema":1,"unit":"` + strings.Repeat("x", 70<<10) + `","version":1}`,
	} {
		imp := f.check(alice, zipped(t, merged(files, map[string]string{OriginFile: mark})))
		if imp.Mode != ModeNew {
			t.Errorf("%s: %+v", name, imp)
		}
		if err := f.store.Discard(alice, imp.Token); err != nil {
			t.Error(err)
		}
	}
}

// A version the mark names that keeps only its record now, or is not what it
// was, does not keep the package from being an update.
func TestAnUpdateWhoseBaseIsGone(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	first := f.export(alice, id, 1)
	for i := 1; i <= 3; i++ {
		if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: i, Put: []EditedFile{{Path: "app.py", Content: fmt.Appendf(nil, "print(%d)\n", i)}}}); err != nil {
			t.Fatal(err)
		}
	}
	second := f.export(alice, id, 4)
	for range 2 { // and the one before it as well
		if _, err := f.store.update(ctx(), id, func(u *Unit) error { u.Current, u.Previous = 4, 4; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.host.Edit(ctx(), alice, id, Edit{Base: 4, Put: []EditedFile{{Path: "app.py", Content: []byte("print('five')\n")}}}); err != nil {
		t.Fatal(err)
	}
	imp := f.check(alice, first)
	if imp.Mode != ModeUpdate || imp.Base != 0 || imp.Latest != 5 || len(imp.Changes) == 0 || len(imp.Warnings) != 1 || imp.Warnings[0].Code != "BASE_UNKNOWN" {
		t.Fatalf("%+v", imp)
	}
	files, _ := unzipped(t, second)
	imp = f.check(alice, zipped(t, merged(files, map[string]string{OriginFile: strings.Replace(files[OriginFile], "sha256:", "sha256:0", 1)})))
	if imp.Mode != ModeUpdate || imp.Base != 0 || imp.Warnings[0].Code != "BASE_UNKNOWN" {
		t.Fatalf("%+v", imp)
	}
	if out, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeUpdate}, false); err != nil || out.Version != 6 {
		t.Fatalf("%+v %v", out, err)
	}
}

// A manifest that was taken out outside is drafted again; one that became
// invalid refuses the package.
func TestAnUpdateWithoutItsManifest(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	files, _ := unzipped(t, f.export(alice, id, 0))
	imp := f.check(alice, zipped(t, merged(files, map[string]string{ManifestFile: ""})))
	if imp.Mode != ModeUpdate || !imp.Guessed || imp.Manifest.Profile != "python-web" {
		t.Fatalf("%+v", imp)
	}
	_, err := f.host.Check(ctx(), alice, Upload{Content: bytes.NewReader(zipped(t, merged(files, map[string]string{ManifestFile: "{}"})))})
	wantCode(t, err, CodePackageRejected)
}

func TestExportRefusesWhatItCannotMake(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	_, err := f.host.Export(ctx(), alice, id, "other", 0, "")
	wantCode(t, err, CodeInvalidArgument)
	_, err = f.host.Export(ctx(), alice, id, KindSource, 7, "")
	wantCode(t, err, CodeNotFound)
	stopped, cancel := context.WithCancel(ctx())
	p, err := f.host.Export(ctx(), alice, id, KindSource, 1, "")
	if err != nil || p.FileName != "demo-"+today(1)+"-source.zip" || p.Bytes == 0 {
		t.Fatalf("%+v %v", p, err)
	}
	// The package is named after what the version is called, and so says its origin, beside the number an update goes by.
	if origin := string(p.docs[OriginFile]); !strings.Contains(origin, `"version": 1,`) || !strings.Contains(origin, `"label": "`+today(1)+`"`) {
		t.Fatal(origin)
	}
	cancel()
	if err = p.WriteTo(stopped, io.Discard); err == nil {
		t.Fatal("a cancelled export finished")
	}
}

// Generated documents say how to run a service outside, and say the same each
// time.
func TestGeneratedDocuments(t *testing.T) {
	m, problems, _ := readManifest([]byte(`{"schema":1,"name":"demo","profile":"go-web","version":"1.26","build":[{"toolchain":"node","workdir":"web ui","argv":["npm","ci"]},{"toolchain":"go","argv":["go","build","-o","app","."]}],"artifact":{"include":["app"],"entry":"app"},"start":["{{ARTIFACT}}","--listen={{HOST}}:{{PORT}}","--data","{{DATA_DIR}}"],"health":"/health","env":[{"name":"MODE","value":"a b"},{"name":"LINES","value":"a\nb"},{"name":"TOKEN","secret":true}]}`))
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	readme := string(m.readme("slot"))
	for _, want := range []string{"# demo", "(cd 'web ui' && npm ci)", "go build -o app .", "HOST=127.0.0.1 PORT=8080 POGO_DATA_DIR=./data ./app --listen=127.0.0.1:8080 --data ./data", "http://127.0.0.1:8080/health", EnvExampleFile} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md does not say %q:\n%s", want, readme)
		}
	}
	example := string(m.envExample())
	if !strings.Contains(example, "MODE=a b\n") || !strings.Contains(example, "\nTOKEN=\n") || strings.Contains(example, "\nb\n") {
		t.Errorf(".env.example:\n%s", example)
	}
}

func TestProfileUnavailableNamesWhatThereIs(t *testing.T) {
	f := newFixture(t)
	for _, order := range []New{{Name: "x", Profile: "rust-web"}, {Name: "x", Profile: "java-web", Version: "8"}} {
		_, err := f.host.Create(ctx(), alice, order)
		wantCode(t, err, CodeProfileUnavailable)
		var e *webservice.Error
		if errors.As(err, &e); fmt.Sprint(e.Details["available"]) != "[python-web node-web go-web java-web]" {
			t.Fatalf("%v", e.Details)
		}
	}
	for _, profile := range []string{"python-web", "node-web", "go-web", "java-web", ""} {
		u, err := f.host.Create(ctx(), alice, New{Name: "新的 " + profile, Profile: profile, Agent: "a", By: "alice"})
		if err != nil {
			t.Fatal(err)
		}
		_, tree, err := f.host.Files(ctx(), alice, u.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{ManifestFile, ReadmeFile, EnvExampleFile} {
			if _, ok := tree.Find(name); !ok {
				t.Errorf("%s has no %s", profile, name)
			}
		}
		// A skeleton is a package like any other.
		if imp := f.check(alice, f.export(alice, u.ID, 0)); !imp.Unchanged || len(imp.Warnings) != 0 {
			t.Errorf("%s: %+v", profile, imp)
		}
	}
}

// A Mac writes letters with marks in two parts. The names come back as they
// left all the same, and two spellings of one name are one name.
func TestNamesAMacTakesApartComeBackTheSame(t *testing.T) {
	f := newFixture(t)
	names := []string{"café.txt", "한국어/설명.txt", "ガイド.md", "ñandú.py"}
	project := plainProject()
	for _, name := range names {
		project[name] = "x"
	}
	id := f.imported(alice, project, false).Unit.ID
	files, exec := unzipped(t, f.export(alice, id, 0))
	apart := map[string]string{}
	taken := 0
	for name, content := range files {
		other := norm.NFD.String(name)
		if other != name {
			taken++
		}
		if exec[name] {
			other += "!"
		}
		apart[other] = content
	}
	if taken != len(names) {
		t.Fatalf("%d names were taken apart", taken)
	}
	if imp := f.check(alice, zipped(t, apart)); !imp.Unchanged || len(imp.Changes) != 0 {
		t.Fatalf("%+v", imp.Changes)
	}
	_, err := f.host.Check(ctx(), alice, Upload{Content: bytes.NewReader(rawPackage(t, map[string]string{ManifestFile: plainManifest, "café.txt": "1", norm.NFD.String("café.txt"): "2"}))})
	if problems := problemsOf(err); len(problems) != 1 || problems[0].Code != "PATH_TWICE" {
		t.Fatalf("%v", err)
	}
}

// A package that lost its mark (zip -r x.zip * leaves out what begins with a
// dot) updates the service it is sent for.
func TestAPackageIsSentForAService(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, plainProject(), false).Unit.ID
	files, exec := unzipped(t, f.export(alice, id, 0))
	bare := map[string]string{}
	for name, content := range files {
		if strings.HasPrefix(name, ".") {
			continue
		}
		if exec[name] {
			name += "!"
		}
		bare[name] = content
	}
	bare["app.py"] = "print('outside')\n"
	if imp := f.check(alice, zipped(t, bare)); imp.Mode != ModeNew {
		t.Fatalf("%+v", imp)
	}
	imp, err := f.host.Check(ctx(), alice, Upload{Unit: id, Content: bytes.NewReader(zipped(t, bare))})
	if err != nil {
		t.Fatal(err)
	}
	if imp.Mode != ModeUpdate || imp.Unit.ID != id || imp.Base != 0 || imp.Latest != 1 || len(imp.Warnings) != 1 || imp.Warnings[0].Code != "BASE_UNKNOWN" || len(imp.Changes) != 1 || imp.Changes[0].Path != "app.py" {
		t.Fatalf("%+v", imp)
	}
	if out, err := f.host.Confirm(ctx(), alice, Confirmation{Token: imp.Token, Mode: ModeUpdate}, false); err != nil || out.Version != 2 || out.Unit.ID != id {
		t.Fatalf("%+v %v", out, err)
	}
	// One with a mark still says what it was made from; one of another service
	// is compared with the newest version.
	if imp, err = f.host.Check(ctx(), alice, Upload{Unit: id, Content: bytes.NewReader(f.export(alice, id, 1))}); err != nil || imp.Base != 1 || len(imp.Warnings) != 0 {
		t.Fatalf("%+v %v", imp, err)
	}
	other := f.imported(alice, plainProject(), false).Unit.ID
	if imp, err = f.host.Check(ctx(), alice, Upload{Unit: id, Content: bytes.NewReader(f.export(alice, other, 1))}); err != nil || imp.Unit.ID != id || imp.Base != 0 || len(imp.Warnings) != 1 || len(imp.Changes) != 1 {
		t.Fatalf("%+v %v", imp, err)
	}
	for _, try := range []struct{ owner, unit string }{{bob, id}, {alice, "wu_000000000000000000000000"}, {alice, "x' OR '1'='1"}} {
		_, err = f.host.Check(ctx(), try.owner, Upload{Unit: try.unit, Content: bytes.NewReader(zipped(t, bare))})
		wantCode(t, err, CodeNotFound)
	}
}

// Documents a project has in other letters are its documents.
func TestDocumentsInOtherLettersAreNotDoubled(t *testing.T) {
	f := newFixture(t)
	id := f.imported(alice, merged(plainProject(), map[string]string{"readme.md": "mine"}), false).Unit.ID
	data := f.export(alice, id, 0)
	files, _ := unzipped(t, data)
	if files["readme.md"] != "mine" || files[ReadmeFile] != "" || files[EnvExampleFile] == "" {
		t.Fatalf("%v", files)
	}
	if imp := f.check(alice, data); !imp.Unchanged {
		t.Fatalf("%+v", imp)
	}
}

// Uploads that stand still keep their own account from sending more, and only
// so many unpacked packages wait at a time.
func TestUploadsAndWaitingImportsAreBounded(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.limits = Limits{UnpackedBytes: 2000} })
	pipes := []*io.PipeWriter{}
	results := make(chan error, uploadsPerOwner)
	for range uploadsPerOwner {
		r, w := io.Pipe()
		pipes = append(pipes, w)
		go func() { _, err := f.host.Check(ctx(), alice, Upload{Content: r}); results <- err }()
		if _, err := w.Write([]byte("PK")); err != nil {
			t.Fatal(err)
		}
	}
	_, err := f.host.Check(ctx(), alice, Upload{Content: bytes.NewReader(nil)})
	wantCode(t, err, CodeImportBusy)
	if other := f.check(bob, zipped(t, plainProject())); other.Token == "" {
		t.Fatal("another account's upload waits for this one's")
	}
	for _, w := range pipes {
		_ = w.CloseWithError(io.ErrUnexpectedEOF)
	}
	for range pipes {
		wantCode(t, <-results, CodeUploadInterrupted)
	}
	f.check(alice, zipped(t, plainProject()))
	// Content that waits is bounded whoever it belongs to.
	big := zipped(t, merged(plainProject(), map[string]string{"big.txt": strings.Repeat("x", 1500)}))
	busy := false
	for i := range 10 {
		_, err := f.host.Check(ctx(), fmt.Sprintf("owner-%d", i), Upload{Content: bytes.NewReader(big)})
		busy = busy || code(err) == CodeImportBusy
	}
	if !busy {
		t.Fatal("any number of unpacked packages may wait")
	}
}

func TestStoringLeavesNothingInStaging(t *testing.T) {
	f := newFixture(t)
	f.imported(alice, plainProject(), false)
	deadline := time.Now().Add(5 * time.Second)
	for {
		left, err := filepath.Glob(filepath.Join(f.store.objects.tmp, "*"))
		if err == nil && len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%v %v", left, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
