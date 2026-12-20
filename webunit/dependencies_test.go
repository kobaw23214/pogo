package webunit

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"testing"
)

type zipFile struct {
	name     string
	data     string
	stored   bool // as it is, with its size before it
	streamed bool // as it is or not, with its size after it
}

// zipOf makes an archive the ways tools do: sizes before an entry or after it.
func zipOf(t *testing.T, files ...zipFile) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, f := range files {
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
		if f.stored {
			h.Method = zip.Store
		}
		var err error
		if f.streamed {
			var entry io.Writer
			if entry, err = w.CreateHeader(h); err == nil {
				_, err = io.WriteString(entry, f.data)
			}
		} else {
			var body bytes.Buffer
			if f.stored {
				body.WriteString(f.data)
			} else {
				c := mustDeflate(t, []byte(f.data))
				body.Write(c)
			}
			h.CRC32, h.CompressedSize64, h.UncompressedSize64 = crc32.ChecksumIEEE([]byte(f.data)), uint64(body.Len()), uint64(len(f.data))
			var entry io.Writer
			if entry, err = w.CreateRaw(h); err == nil {
				_, err = entry.Write(body.Bytes())
			}
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func mustDeflate(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	c := newDeflater(&out)
	if _, err := c.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func sumOf(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestAZipIsReadWithoutGoingBack(t *testing.T) {
	files := []zipFile{
		{name: "META-INF/", stored: true}, {name: "a.txt", data: strings.Repeat("hello ", 5000)}, {name: "streamed.txt", data: strings.Repeat("world ", 5000), streamed: true},
		{name: "stored.bin", data: strings.Repeat("\x00\x01PK\x03\x04", 3000), stored: true}, {name: "empty", data: ""}, {name: "empty-streamed", data: "", streamed: true}, {name: "last.txt", data: "end"},
	}
	whole := zipOf(t, files...)
	for name, data := range map[string][]byte{"as it is": whole, "with a program before it": append([]byte("#!/bin/sh\nexec java -jar \"$0\"\nexit\n"), whole...)} {
		for _, take := range []int{-1, 0, 10} {
			z := &zipStream{r: newZipReader(bytes.NewReader(data))}
			for _, f := range files {
				got, content, err := z.next()
				if err != nil || got != f.name {
					t.Fatalf("%s, taking %d: %q %v, want %q", name, take, got, err, f.name)
				}
				if take == 0 {
					continue
				}
				r := io.Reader(content)
				if take > 0 {
					r = io.LimitReader(content, int64(take))
				}
				text, err := io.ReadAll(r)
				want := f.data
				if take > 0 {
					want = want[:min(take, len(want))]
				}
				if err != nil || string(text) != want {
					t.Fatalf("%s, taking %d: %s holds %d bytes, want %d: %v", name, take, f.name, len(text), len(want), err)
				}
			}
			if got, _, err := z.next(); err != io.EOF {
				t.Fatalf("%s: after the last: %q %v", name, got, err)
			}
		}
	}
	// What is cut off, or is none at all, ends with an error and not in a loop.
	for n := range len(whole) / 97 {
		z := &zipStream{r: newZipReader(bytes.NewReader(whole[:n*97]))}
		for range 20 {
			if _, _, err := z.next(); err != nil {
				break
			}
		}
	}
	for name, data := range map[string]string{"nothing": "", "no zip": strings.Repeat("x", 100), "much of it": strings.Repeat("x", zipPrefix+10)} {
		z := &zipStream{r: newZipReader(strings.NewReader(data))}
		if _, _, err := z.next(); err == nil || err == io.EOF {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Encrypted, or of unknown length.
	odd := append([]byte(nil), whole...)
	odd[6] |= 1
	if _, _, err := (&zipStream{r: newZipReader(bytes.NewReader(odd))}).next(); err == nil {
		t.Error("an encrypted entry is read")
	}
	stored := zipOf(t, zipFile{name: "x.bin", data: "xyz", stored: true, streamed: true})
	if _, _, err := (&zipStream{r: newZipReader(bytes.NewReader(stored))}).next(); err == nil {
		t.Error("an entry of unknown length is read")
	}
}

func pom(group, artifact, version string) zipFile {
	return zipFile{name: "META-INF/maven/" + group + "/" + artifact + "/pom.properties", data: "#Generated\nartifactId=" + artifact + "\ngroupId=" + group + "\nversion=" + version + "\n"}
}

func inventoryOf(t *testing.T, entry string, files map[string]string) *inventory {
	t.Helper()
	inv := newInventory(entry)
	for _, name := range sortedKeys(files) {
		data := files[name]
		if look := inv.reader(name, []byte(data)[:min(4, len(data))], true); look != nil {
			look(strings.NewReader(data))
		}
	}
	return inv
}

func listed(deps []Dependency) string {
	out := []string{}
	for _, d := range deps {
		out = append(out, fmt.Sprintf("%s %s %s %s %s", d.Ecosystem, d.Name, d.Version, d.Checksum, d.Path))
	}
	return strings.Join(out, "\n")
}

func TestWhatAJarCarries(t *testing.T) {
	core := zipOf(t, zipFile{name: "org/x/Core.class", data: "class", streamed: true})
	json := zipOf(t, pom("com.example", "json-kit", "2.1"), zipFile{name: "x.class", data: "c", streamed: true})
	merged := zipOf(t, pom("a", "one", "1.0"), pom("b", "two", "2.0"))
	boot := zipOf(t, pom("demo", "app", "1.0"), zipFile{name: "BOOT-INF/classes/App.class", data: "c", streamed: true},
		zipFile{name: "BOOT-INF/lib/spring-core-6.1.3.jar", data: string(core), stored: true}, zipFile{name: "BOOT-INF/lib/json-kit-2.1.jar", data: string(json), stored: true},
		zipFile{name: "BOOT-INF/lib/merged-9.jar", data: string(merged), stored: true}, zipFile{name: "BOOT-INF/lib/not-a-jar.txt", data: "x"})
	inv := inventoryOf(t, "target/app-1.0.jar", map[string]string{"target/app-1.0.jar": string(boot)})
	want := "maven com.example:json-kit 2.1 " + sumOf(json) + " BOOT-INF/lib/json-kit-2.1.jar\n" +
		"maven merged 9 " + sumOf(merged) + " BOOT-INF/lib/merged-9.jar\n" +
		"maven spring-core 6.1.3 " + sumOf(core) + " BOOT-INF/lib/spring-core-6.1.3.jar"
	if got := listed(inv.list()); got != want || len(inv.notes) != 0 {
		t.Fatalf("%s\n%v", got, inv.notes)
	}
	// A war, and one that a program stands before.
	war := append([]byte("#!/bin/bash\n"), zipOf(t, zipFile{name: "WEB-INF/lib/spring-core-6.1.3.jar", data: string(core), stored: true})...)
	if got := listed(inventoryOf(t, "app.war", map[string]string{"app.war": string(war)}).list()); got != "maven spring-core 6.1.3 "+sumOf(core)+" WEB-INF/lib/spring-core-6.1.3.jar" {
		t.Fatal(got)
	}
	// Libraries beside what is started, and some that were merged into it.
	shaded := zipOf(t, pom("demo", "svc", "3.0"), pom("a", "one", "1.0"), pom("b", "two", "2.0"))
	inv = inventoryOf(t, "svc-3.0.jar", map[string]string{"svc-3.0.jar": string(shaded), "lib/spring-core-6.1.3.jar": string(core), "lib/json-kit-2.1.jar": string(json)})
	want = "maven a:one 1.0  \nmaven b:two 2.0  \nmaven com.example:json-kit 2.1 " + sumOf(json) + " lib/json-kit-2.1.jar\nmaven spring-core 6.1.3 " + sumOf(core) + " lib/spring-core-6.1.3.jar"
	if got := listed(inv.list()); got != want {
		t.Fatal(got)
	}
	// What cannot be read is said, and is still listed by its name.
	inv = inventoryOf(t, "app.jar", map[string]string{"lib/broken-1.0.jar": "not a zip at all", "app.jar": "neither"})
	if got := listed(inv.list()); got != "maven broken 1.0 "+sumOf([]byte("not a zip at all"))+" lib/broken-1.0.jar" || len(inv.notes) != 2 {
		t.Fatalf("%s %v", got, inv.notes)
	}
}

// The program that runs this test is one of Go's: what is read in passing is
// what the tool that has all of it at hand reads.
func TestWhatAGoProgramCarries(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, err := buildinfo.ReadFile(self)
	if err != nil {
		t.Skip(err)
	}
	f, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got := goBuildInfo(f); got == nil || got.String() != want.String() {
		t.Fatalf("%v, want %v", got, want)
	}
	// One with dependencies, in the middle of what else a program holds.
	made := &debug.BuildInfo{Path: "demo", Main: debug.Module{Path: "demo", Version: "(devel)"}, Deps: []*debug.Module{
		{Path: "github.com/x/y", Version: "v1.2.3", Sum: "h1:aaa="}, {Path: "example.com/old", Version: "v1.0.0", Replace: &debug.Module{Path: "example.com/new", Version: "v2.0.0", Sum: "h1:bbb="}},
	}}
	program := "\x7fELF" + strings.Repeat("\x00", 70_000-4) + strings.Repeat("\x00", 16-70_000%16) + goInfoBlob("go1.26.1", made.String()) + strings.Repeat("z", 100_000)
	inv := inventoryOf(t, "app", map[string]string{"app": program, "notes.txt": program})
	if got := listed(inv.list()); got != "go example.com/new v2.0.0 h1:bbb= \ngo github.com/x/y v1.2.3 h1:aaa= " {
		t.Fatal(got)
	}
	// Built from vendored source it does not have the checksums; go.sum does.
	made.Deps[0].Sum = ""
	inv = inventoryOf(t, "app", map[string]string{"app": "\x7fELF" + strings.Repeat("\x00", 12) + goInfoBlob("go1.26.1", made.String())})
	inv.project("go.sum", strings.NewReader("github.com/x/y v1.2.3 h1:sum=\ngithub.com/x/y v1.2.3/go.mod h1:mod=\nexample.com/new v2.0.0 h1:other=\nodd line\n"))
	if got := listed(inv.list()); got != "go example.com/new v2.0.0 h1:bbb= \ngo github.com/x/y v1.2.3 h1:sum= " {
		t.Fatal(got)
	}
	// The mark may stand elsewhere as well: in a program that looks for it, say.
	head := make([]byte, 16*4096)
	copy(head[32:], goBuildInfoMark)
	copy(head[64:], "\xff Go buildinf:\x08\x02")
	copy(head[96:], "\x05nogo!")
	copy(head[133:], goBuildInfoMark)                                                              // not where the linker puts it
	copy(head[200:], "\xff Go buildinf:\x08\x02"+strings.Repeat("\x00", 16)+"\x06go1.26\x05short") // nor that
	if got := goBuildInfo(io.MultiReader(bytes.NewReader(head), strings.NewReader(program))); got == nil || len(got.Deps) != 2 {
		t.Fatalf("%+v", got)
	}
	for name, data := range map[string]string{"nothing": "", "short": "\x7fELF", "no program": strings.Repeat("x", 1<<20), "a mark and no more": "\xff Go buildinf:\x08\x02" + strings.Repeat("\x00", 16), "a length beyond it": "\xff Go buildinf:\x08\x02" + strings.Repeat("\x00", 16) + "\x06go1.26\xff\xff\xff\xff\x7f", "half of it": "\xff Go buildinf:\x08\x02" + strings.Repeat("\x00", 16) + "\x06go1.26\x40path"} {
		if got := goBuildInfo(strings.NewReader(data)); got != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestWhatANodeServiceCarries(t *testing.T) {
	lock := `{"lockfileVersion":3,"packages":{"":{"name":"app"},"node_modules/express":{"version":"4.18.2","integrity":"sha512-aaa"},"node_modules/express/node_modules/ms":{"version":"2.0.0","integrity":"sha512-bbb"},"node_modules/@types/node":{"version":"20.1.0","integrity":"sha512-ccc","dev":true},"node_modules/linked":{"link":true}}}`
	installed := map[string]string{
		"package.json": `{"name":"app","version":"1.0.0"}`, "dist/server.js": "x",
		"node_modules/express/package.json": `{"name":"express","version":"4.18.2"}`, "node_modules/express/node_modules/ms/package.json": `{"name":"ms","version":"2.0.0"}`,
		"node_modules/express/lib/package.json": `{"name":"inner","version":"9"}`, "node_modules/express/test/node_modules/fixture/package.json": `{"name":"fixture","version":"1"}`,
		"node_modules/@scope/tool/package.json": `{"name":"@scope/tool","version":"3.0.0"}`, "node_modules/broken/package.json": `{`, "node_modules/nameless/package.json": `{"type":"module"}`,
	}
	with := func(changes map[string]string) map[string]string { return merged(installed, changes) }
	// Without a lock it is what is there.
	if got := listed(inventoryOf(t, "", installed).list()); got != "npm @scope/tool 3.0.0  node_modules/@scope/tool\nnpm express 4.18.2  node_modules/express\nnpm fixture 1  node_modules/express/test/node_modules/fixture\nnpm ms 2.0.0  node_modules/express/node_modules/ms" {
		t.Fatal(got)
	}
	want := "npm express 4.18.2 sha512-aaa node_modules/express\nnpm ms 2.0.0 sha512-bbb node_modules/express/node_modules/ms"
	if got := listed(inventoryOf(t, "", with(map[string]string{"package-lock.json": lock})).list()); got != want {
		t.Fatal(got)
	}
	// What npm wrote down of what it installed goes before what it was to.
	hidden := strings.Replace(lock, "sha512-aaa", "sha512-real", 1)
	if got := listed(inventoryOf(t, "", with(map[string]string{"package-lock.json": lock, "node_modules/.package-lock.json": hidden})).list()); got != strings.Replace(want, "aaa", "real", 1) {
		t.Fatal(got)
	}
	// Built into one file, it is what the lock says is needed to run it.
	if got := listed(inventoryOf(t, "", map[string]string{"package-lock.json": lock, "dist/server.js": "x"}).list()); got != "npm express 4.18.2 sha512-aaa \nnpm ms 2.0.0 sha512-bbb " {
		t.Fatal(got)
	}
	// In a directory of its own.
	moved := map[string]string{"web/package-lock.json": lock}
	for name, data := range installed {
		moved["web/"+name] = data
	}
	if got := listed(inventoryOf(t, "", moved).list()); got != strings.ReplaceAll(want, " node_modules/", " web/node_modules/") {
		t.Fatal(got)
	}
}

func TestWhatAPythonServiceCarries(t *testing.T) {
	record := "fastapi/__init__.py,sha256=xyz,100\n"
	files := map[string]string{
		"deps/fastapi-0.110.0.dist-info/METADATA": "Metadata-Version: 2.1\r\nName: fastapi\r\nVersion: 0.110.0\r\n\r\nName: not-this\n", "deps/fastapi-0.110.0.dist-info/RECORD": record,
		"deps/anyio-4.3.0.dist-info/METADATA": "Name: anyio\nVersion: 4.3.0\n", "deps/odd.dist-info/METADATA": "Summary: nothing\n", "service/METADATA": "Name: mine\nVersion: 1\n",
	}
	if got := listed(inventoryOf(t, "", files).list()); got != "pypi anyio 4.3.0  deps/anyio-4.3.0.dist-info\npypi fastapi 0.110.0 "+sumOf([]byte(record))+" deps/fastapi-0.110.0.dist-info" {
		t.Fatal(got)
	}
}

// goInfoBlob is what Go's linker writes into a program.
func goInfoBlob(version, mod string) string {
	mod = strings.Repeat("\x01", 16) + mod + strings.Repeat("\x02", 16)
	out := append([]byte("\xff Go buildinf:\x08\x02"), make([]byte, 16)...)
	out = append(binary.AppendUvarint(out, uint64(len(version))), version...)
	return string(append(binary.AppendUvarint(out, uint64(len(mod))), mod...))
}

func newZipReader(r io.Reader) *bufio.Reader { return bufio.NewReaderSize(r, 64<<10) }

func newDeflater(w io.Writer) *flate.Writer {
	c, err := flate.NewWriter(w, flate.DefaultCompression)
	if err != nil {
		panic(err)
	}
	return c
}
