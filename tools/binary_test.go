package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// zipOf builds a real zip whose entries appear in the given order.
func zipOf(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range names {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte("<xml>" + name + "</xml>")); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gzipOf(t *testing.T, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tarOf(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// padded follows a signature with the kind of bytes a real file of that format
// has after it: mostly not text, with NULs among them.
func padded(signature string) []byte {
	body := make([]byte, 600)
	for i := range body {
		body[i] = byte(i * 37)
	}
	return append([]byte(signature), body...)
}

// gbk is "你好，世界。" in GBK, repeated: Chinese text in the encoding Windows
// tools still write, with no NUL byte anywhere in it.
func gbk() []byte {
	phrase := []byte{0xC4, 0xE3, 0xBA, 0xC3, 0xA3, 0xAC, 0xCA, 0xC0, 0xBD, 0xE7, 0xA1, 0xA3, '\n'}
	return bytes.Repeat(phrase, 40)
}

func utf16le(s string) []byte {
	out := []byte{0xFF, 0xFE}
	for _, r := range s {
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}

func readFile(t *testing.T, dir, name string, content []byte) (Result, error) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"path": name})
	return (&Read{Cwd: dir}).Execute(context.Background(), args)
}

// The sample table: what read refuses, and where it sends the model instead.
// The judgement is by content — several rows carry a misleading name on purpose.
func TestReadRefusesFilesThatAreNotTextAndSaysWhatToUse(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name    string
		file    string
		content []byte
		is      string   // what the refusal calls the file
		use     []string // what it points to
	}{
		// Images: the vision helper.
		{"png", "shot.png", padded("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "an image (png)", []string{"analyze_image", "shot.png"}},
		{"jpeg", "photo.jpg", padded("\xFF\xD8\xFF\xE0\x00\x10JFIF\x00"), "an image (jpeg)", []string{"analyze_image"}},
		{"gif", "anim.gif", padded("GIF89a\x10\x00\x10\x00"), "an image (gif)", []string{"analyze_image"}},
		{"webp", "pic.webp", padded("RIFF\x24\x00\x00\x00WEBPVP8 "), "an image (webp)", []string{"analyze_image"}},
		{"tiff", "scan.tif", padded("II*\x00"), "an image (tiff)", []string{"analyze_image"}},
		{"an image named like text", "notes.txt", padded("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "an image (png)", []string{"analyze_image"}},

		// Documents: the docs skill.
		{"pdf with compressed streams", "paper.pdf", padded("%PDF-1.7\n%\xE2\xE3\xCF\xD3\n"), "a PDF document", []string{"docs skill", "pdftotext"}},
		{"pdf whose head is all ASCII", "plain.pdf", []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n"), "a PDF document", []string{"docs skill"}},
		{"docx", "report.docx", zipOf(t, "[Content_Types].xml", "word/document.xml"), "an Office document (Word)", []string{"docs skill"}},
		{"xlsx written parts-first", "sales.xlsx", zipOf(t, "xl/workbook.xml", "[Content_Types].xml"), "an Office document (Excel)", []string{"docs skill"}},
		{"pptx", "deck.pptx", zipOf(t, "[Content_Types].xml", "ppt/presentation.xml"), "an Office document (PowerPoint)", []string{"docs skill"}},
		{"office file with no extension", "upload-7f3a", zipOf(t, "[Content_Types].xml", "word/document.xml"), "an Office document (Word, Excel or PowerPoint)", []string{"docs skill"}},
		{"legacy doc", "old.doc", padded("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1"), "a legacy Office document (Word)", []string{"docs skill", "antiword"}},
		{"legacy xls", "old.xls", padded("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1"), "a legacy Office document (Excel)", []string{"docs skill"}},

		// Everything else: a command, named for the format where one is known.
		{"zip without extension", "bundle.bin", zipOf(t, "a.txt", "b.txt"), "a zip archive", []string{"unzip -l bundle.bin"}},
		{"gzip", "log.gz", gzipOf(t, strings.Repeat("line\n", 200)), "gzip-compressed data", []string{"gzip -dc log.gz"}},
		{"tar", "src.tar", tarOf(t, "main.go", "package main\n"), "a tar archive", []string{"tar -tf src.tar"}},
		{"xz", "data.xz", padded("\xFD7zXZ\x00"), "a compressed archive", []string{"file data.xz"}},
		{"sqlite", "app.db", padded("SQLite format 3\x00"), "an SQLite database", []string{"sqlite3 app.db .tables"}},
		{"elf", "server", padded("\x7FELF\x02\x01\x01\x00"), "a compiled program", []string{"strings server"}},
		{"mach-o", "tool", padded("\xCF\xFA\xED\xFE\x07\x00\x00\x01"), "a compiled program", []string{"file tool"}},
		{"windows exe", "setup.exe", padded("MZ\x90\x00\x03\x00\x00\x00"), "a compiled program", []string{"strings setup.exe"}},
		{"unknown binary", "blob.bin", padded("\x01\x02\x03\x04"), "binary data", []string{"file blob.bin", "xxd blob.bin"}},
		{"NULs under a text name", "data.csv", []byte("a,b,c\n1,\x00\x00\x00,3\n"), "binary data", []string{"file data.csv"}},

		// Text, but not in an encoding read can show.
		{"utf-16 with a byte-order mark", "export.txt", utf16le("name,total\n张三,42\n"), "UTF-16 text", []string{"iconv -f UTF-16 -t UTF-8 export.txt"}},
		{"utf-16 big-endian", "be.txt", []byte{0xFE, 0xFF, 0x00, 'h', 0x00, 'i'}, "UTF-16 text", []string{"iconv -f UTF-16"}},
		{"utf-32", "wide.txt", []byte{0xFF, 0xFE, 0x00, 0x00, 'h', 0x00, 0x00, 0x00}, "UTF-32 text", []string{"iconv -f UTF-32"}},
		{"gbk", "客户名单.csv", gbk(), "not UTF-8 text", []string{"another encoding", "iconv -f <encoding> -t UTF-8"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := readFile(t, dir, tc.file, tc.content)
			if err == nil {
				t.Fatalf("read returned %d bytes of a file that is not text", len(res.Text))
			}
			msg := err.Error()
			if res.Text != "" || !strings.Contains(msg, tc.file+" is "+tc.is) {
				t.Fatalf("refusal = %q (result text %q), want it to say %q is %s", msg, res.Text, tc.file, tc.is)
			}
			for _, want := range tc.use {
				if !strings.Contains(msg, want) {
					t.Errorf("refusal does not point to %q: %q", want, msg)
				}
			}
			// The refusal is words about the file, never bytes of it.
			if strings.ContainsRune(msg, 0) || strings.ContainsRune(msg, '�') {
				t.Errorf("the refusal carries the file's bytes: %q", msg)
			}
		})
	}
}

// The other half of the table: text that must still read, including text that a
// cruder test would turn away.
func TestReadStillReadsEverythingThatIsText(t *testing.T) {
	dir := t.TempDir()
	// A multi-byte character straddling the end of the sample is not a decoding
	// failure, it is where the sample happened to end.
	straddling := strings.Repeat("a", sniffLen-1) + strings.Repeat("中文", 600)
	// A NUL beyond the sample is not seen. That is the price of not reading a
	// whole file before deciding, and it reads as it always did.
	lateNUL := strings.Repeat("a\n", sniffLen) + "\x00tail"
	for _, tc := range []struct {
		name    string
		file    string
		content string
	}{
		{"ascii", "main.go", "package main\n\nfunc main() {}\n"},
		{"utf-8 chinese", "说明.md", "# 说明\n\n这是一个中文文档。\n"},
		{"utf-8 with a byte-order mark", "bom.txt", "\xEF\xBB\xBFhello\n"},
		{"empty", "empty.txt", ""},
		{"all multi-byte, larger than the sample", "长文.txt", strings.Repeat("每一行都是中文。\n", 2000)},
		{"a character cut by the sample boundary", "edge.txt", straddling},
		{"begins like a BMP", "report.txt", "BM sales were up 4% this quarter.\n"},
		{"begins like a Windows program", "MZ.txt", "MZ is the airport code for nothing in particular.\n"},
		{"svg", "icon.svg", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M0 0h16v16H0z"/></svg>`},
		{"minified json on one line", "data.json", `{"rows":[` + strings.Repeat(`{"k":"v"},`, 3000) + `{}]}`},
		{"one stray latin-1 byte in a source file", "legacy.c", "/* caf\xE9 */\n" + strings.Repeat("int x;\n", 400)},
		{"a short latin-1 line", "menu.txt", "caf\xE9 cr\xE8me\n"},
		{"a NUL past the sample", "late.log", lateNUL},
		{"control characters that are still text", "term.log", "\x1b[31mred\x1b[0m\ttab\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := readFile(t, dir, tc.file, []byte(tc.content))
			if err != nil {
				t.Fatalf("read refused a text file: %v", err)
			}
			// Short files come back whole; long ones are cut by read's own
			// limits, which begin with the same bytes.
			if len(tc.content) <= 1000 && res.Text != tc.content {
				t.Fatalf("read returned %q, want %q", res.Text, tc.content)
			}
			if len(tc.content) > 1000 && !strings.HasPrefix(res.Text, tc.content[:1000]) {
				t.Fatalf("read returned something other than the start of the file: %q", res.Text[:min(80, len(res.Text))])
			}
		})
	}
}

// In a multi-file read each file stands alone: the one that is not text carries
// its refusal, the others still come back. Refusing the whole call would waste
// the round trip the multi-file form exists to save.
func TestReadManyRefusesOnlyTheFileThatIsNotText(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logo.png"), padded("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), 0o644); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{"paths": []string{"a.go", "logo.png"}})
	res, err := (&Read{Cwd: dir}).Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("the whole call failed: %v", err)
	}
	if !strings.Contains(res.Text, "package a") || !strings.Contains(res.Text, "[error: logo.png is an image (png)") ||
		!strings.Contains(res.Text, "analyze_image") || strings.ContainsRune(res.Text, 0) {
		t.Fatalf("result = %q", res.Text)
	}
	details, _ := res.Details.(ReadManyDetails)
	if len(details.Files) != 2 || details.Files[0].Error != "" || details.Files[1].Error == "" {
		t.Fatalf("details = %+v", details)
	}

	// Nothing but binaries is a failed call, as it is for any other error.
	args, _ = json.Marshal(map[string]any{"paths": []string{"logo.png"}})
	if _, err := (&Read{Cwd: dir}).Execute(context.Background(), args); err == nil || !strings.Contains(err.Error(), "an image (png)") {
		t.Fatalf("err = %v", err)
	}
}

// A file that is not text is refused from its head. The rest is not read: a
// multi-gigabyte image must not be pulled into memory to be turned away.
func TestReadDoesNotLoadAFileItRefuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "disk.img")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(padded("\x7FELF\x02\x01\x01\x00")); err != nil {
		t.Fatal(err)
	}
	// A sparse 64 GiB: reading it whole would be noticed.
	if err := f.Truncate(64 << 30); err != nil {
		f.Close()
		t.Skipf("no sparse files here: %v", err)
	}
	f.Close()
	if _, err := readText(path, "disk.img"); err == nil || !strings.Contains(err.Error(), "a compiled program") {
		t.Fatalf("err = %v", err)
	}
}

func TestUndecodableBytesIgnoresACharacterCutByTheSample(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"", 0},
		{"plain", 0},
		{"中文", 0},
		{"中文"[:5], 0},            // the second character lost its last byte to the cut
		{"\xE4\xB8", 0},          // nothing but the start of one
		{"a\xFFb", 1},            // a byte that begins nothing
		{"\xC4\xE3\xBA\xC3!", 4}, // GBK: every byte fails
		{"\xC4\xE3\xBA\xC3", 3},  // ...except a last one that could begin a character the cut removed
		{"ok\xE4\xB8z", 2},       // a broken sequence in the middle is not a cut
	} {
		if got := undecodableBytes([]byte(tc.in)); got != tc.want {
			t.Errorf("undecodableBytes(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
