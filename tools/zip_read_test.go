package tools

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func zipReadFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestZIPReadAndLsDirectoryAndPaging(t *testing.T) {
	root := t.TempDir()
	const archive = ".pogo/uploads/案例 包.ZIP"
	file := write(t, root, archive, zipReadFixture(t, map[string]string{
		"空/":         "",
		"说明/简介.txt":  "甲\n乙\n丙",
		"说明/目录/1.md": "深入一层",
		"START.txt":  "从这里开始",
	}))
	for _, handles := range []bool{false, true} {
		t.Run(fmt.Sprintf("handles=%v", handles), func(t *testing.T) {
			ls := &Ls{Cwd: root, handles: handles}
			read := &Read{Cwd: root, handles: handles}
			res, err := runTool(t, ls, lsArgs{Path: archive})
			if err != nil || !strings.Contains(res.Text, "START.txt\n空/\n说明/") || strings.Contains(res.Text, "简介.txt") {
				t.Fatalf("ls root: %q, %v", res.Text, err)
			}
			d, ok := res.Details.(LsDetails)
			if !ok || d.Path != archive || d.Dirs != 2 || d.Files != 1 || d.Total != 3 || d.Truncated {
				t.Fatalf("ls details: %#v", res.Details)
			}
			res, err = runTool(t, read, readArgs{Path: archive})
			rd, ok := res.Details.(ReadDirectoryDetails)
			if err != nil || !ok || !rd.Directory || rd.Entries != 3 || !strings.Contains(res.Text, "START.txt") {
				t.Fatalf("read root: %+v, %v", res, err)
			}
			res, err = runTool(t, ls, lsArgs{Path: archive + "/说明/", Limit: 1})
			d, ok = res.Details.(LsDetails)
			if err != nil || !ok || !d.EntryLimited || d.Entries != 1 || d.Total != 2 || strings.Contains(res.Text, "1.md") {
				t.Fatalf("ls implicit directory: %+v, %v", res, err)
			}
			res, err = runTool(t, ls, lsArgs{Path: archive + "/空"})
			if err != nil || res.Details.(LsDetails).Entries != 0 {
				t.Fatalf("ls empty: %+v, %v", res, err)
			}
			res, err = runTool(t, read, readArgs{Path: filepath.Join(file, "说明", "简介.txt"), Offset: 2, Limit: 1})
			page, ok := res.Details.(ReadDetails)
			if err != nil || !ok || page.TotalLines != 3 || page.ShownLines != 1 || page.FirstLine != 2 ||
				!strings.Contains(res.Text, "乙") || strings.ContainsAny(res.Text, "甲丙") {
				t.Fatalf("read page: %+v, %v", res, err)
			}
		})
	}
	if files, err := os.ReadDir(filepath.Dir(file)); err != nil || len(files) != 1 || files[0].IsDir() {
		t.Fatalf("unexpected files beside the archive: %v, %v", files, err)
	}
}

func TestZIPReadNestedBatchAndPartialFailure(t *testing.T) {
	root := t.TempDir()
	write(t, root, "plain.txt", "工作区")
	write(t, root, "samples.zip", zipReadFixture(t, map[string]string{
		"START.txt": "外层说明",
		"01-Web-Zeek-CyberChef.zip": zipReadFixture(t, map[string]string{
			"START.txt":   "内层说明",
			"notice.pcap": "\x00\x01binary-data",
		}),
	}))
	const child = "samples.zip/01-Web-Zeek-CyberChef.zip"
	res, err := runTool(t, &Ls{Cwd: root}, lsArgs{Path: child})
	if err != nil || !strings.Contains(res.Text, "START.txt") || !strings.Contains(res.Text, "notice.pcap") {
		t.Fatalf("ls nested: %+v, %v", res, err)
	}
	paths := []string{"plain.txt", "samples.zip/START.txt", child + "/START.txt", child, child + "/notice.pcap", child + "/absent.txt"}
	res, err = runTool(t, &Read{Cwd: root, handles: true}, readArgs{Paths: paths})
	d, ok := res.Details.(ReadManyDetails)
	if err != nil || !ok || len(d.Files) != len(paths) || strings.Contains(res.Text, "binary-data") {
		t.Fatalf("mixed batch: %+v, %v", res, err)
	}
	for i, want := range []string{"工作区", "外层说明", "内层说明"} {
		f := d.Files[i]
		if f.Path != paths[i] || f.Error != "" || res.Text[f.BodyOffset:f.BodyOffset+f.BodyLength] != want {
			t.Errorf("batch item %d: %+v, text: %q", i, f, res.Text)
		}
	}
	if !d.Files[3].Directory || d.Files[3].Entries != 2 || d.Files[4].Error == "" || d.Files[5].Error == "" {
		t.Fatalf("directory and failures: %+v", d.Files[3:])
	}
}

func TestZIPMissingDirectorySuggestsArchiveWithoutSubstitution(t *testing.T) {
	root := t.TempDir()
	const base = ".pogo/uploads/01-Web-Zeek-CyberChef"
	write(t, root, base+".zip", zipReadFixture(t, map[string]string{"START.txt": "archive-only-content"}))
	read, ls := &Read{Cwd: root}, &Ls{Cwd: root}
	for _, tc := range []struct {
		tool Tool
		path string
	}{{read, base + "/START.txt"}, {ls, base}} {
		res, err := runTool(t, tc.tool, map[string]string{"path": tc.path})
		if err == nil || !strings.Contains(err.Error(), "01-Web-Zeek-CyberChef.zip") ||
			strings.Contains(res.Text+err.Error(), "archive-only-content") {
			t.Errorf("%s missing %q: %q, %v", tc.tool.Name(), tc.path, res.Text, err)
		}
	}
	write(t, root, base+"/START.txt", "real directory")
	write(t, root, "directory.zip/START.txt", "real .zip directory")
	for path, want := range map[string]string{base + "/START.txt": "real directory", "directory.zip/START.txt": "real .zip directory"} {
		if res, err := runTool(t, read, readArgs{Path: path}); err != nil || res.Text != want {
			t.Errorf("real path %q: %q, %v", path, res.Text, err)
		}
	}
}

func TestZIPReadAndLsKeepWorkspaceBoundary(t *testing.T) {
	root := t.TempDir()
	other := write(t, t.TempDir(), "other.zip", zipReadFixture(t, map[string]string{"secret.txt": "other-workspace"}))
	write(t, root, "broken.zip", "PK\x03\x04\x00")
	for _, handles := range []bool{false, true} {
		for _, tool := range []Tool{&Read{Cwd: root, handles: handles}, &Ls{Cwd: root, handles: handles}} {
			for _, path := range []string{other, other + "/secret.txt", "broken.zip", "broken.zip/file.txt"} {
				res, err := runTool(t, tool, map[string]string{"path": path})
				if err == nil || strings.Contains(res.Text+err.Error(), "other-workspace") {
					t.Errorf("%s %q (handles=%t): %q, %v", tool.Name(), path, handles, res.Text, err)
				}
			}
		}
	}
	if err := os.Symlink(other, filepath.Join(root, "link.zip")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := runTool(t, &Read{Cwd: root, handles: true}, readArgs{Path: "link.zip/secret.txt"}); err == nil {
		t.Fatal("read followed a ZIP symlink outside the workspace")
	}
	if _, err := runTool(t, &Ls{Cwd: root, handles: true}, lsArgs{Path: "link.zip"}); err == nil {
		t.Fatal("ls followed a ZIP symlink outside the workspace")
	}
}

func TestZIPNestedHintsAndLimits(t *testing.T) {
	root := t.TempDir()
	read := &Read{Cwd: root, handles: true}
	ls := &Ls{Cwd: root, handles: true}
	zipText := zipReadFixture(t, map[string]string{"START.txt": "private content"})
	write(t, root, "case.zip", zipReadFixture(t, map[string]string{"nested.zip": zipText}))
	for _, tool := range []Tool{read, ls} {
		_, err := runTool(t, tool, map[string]string{"path": "case.zip/nested/START.txt"})
		if err == nil || !strings.Contains(err.Error(), "case.zip/nested.zip") || strings.Contains(err.Error(), "private content") {
			t.Errorf("nested ZIP hint: %v", err)
		}
	}
	write(t, root, "bad.zip", zipReadFixture(t, map[string]string{"../bad": "bad"}))
	write(t, root, "conflict.zip", zipReadFixture(t, map[string]string{"a": "bad", "a/b": "bad"}))
	write(t, root, "huge.zip", zipReadFixture(t, map[string]string{"too-large.txt": strings.Repeat("A", maxZIPText+1)}))
	deep := zipText
	for i := 0; i < maxZIPDepth; i++ {
		deep = zipReadFixture(t, map[string]string{"next.zip": deep})
	}
	write(t, root, "deep.zip", deep)
	for _, p := range []string{"bad.zip", "conflict.zip", "case.zip/../case.zip", "huge.zip/too-large.txt", "deep.zip/" + strings.Repeat("next.zip/", maxZIPDepth) + "START.txt"} {
		if _, err := runTool(t, read, readArgs{Path: p}); err == nil {
			t.Errorf("expected refusal for %q", p)
		}
	}
}
