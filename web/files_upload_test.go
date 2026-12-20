package web

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// uploadToFolder posts one file into a workspace folder the way the file
// panel does, and returns the status and the decoded answer.
func uploadToFolder(t *testing.T, h *harness, dir, name string, content []byte) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(content)
	if dir != "" {
		_ = mw.WriteField("dir", dir)
	}
	mw.Close()
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/api/files/upload", &buf)
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := h.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	if len(out) == 0 {
		out["raw"] = string(bytes.TrimSpace(raw))
	}
	return resp.StatusCode, out
}

func TestFileUploadLandsInTheFolderItWasDroppedOn(t *testing.T) {
	h := filesHarness(t)
	root := h.mgr.Cwd()
	writeFixture(t, root, "docs/.keep", "")

	status, out := uploadToFolder(t, h, "docs", "notes.md", []byte("# 记录\n"))
	if status != http.StatusCreated {
		t.Fatalf("upload: %d %v", status, out)
	}
	if out["path"] != "docs/notes.md" || out["name"] != "notes.md" || out["size"].(float64) != float64(len("# 记录\n")) {
		t.Errorf("answer = %v", out)
	}
	got, err := os.ReadFile(filepath.Join(root, "docs", "notes.md"))
	if err != nil || string(got) != "# 记录\n" {
		t.Fatalf("on disk: %q, %v", got, err)
	}

	// The root of the workspace, when no folder is named.
	if status, out := uploadToFolder(t, h, "", "top.txt", []byte("x")); status != http.StatusCreated || out["path"] != "top.txt" {
		t.Errorf("root upload: %d %v", status, out)
	}
}

func TestFileUploadNeverReplacesAFile(t *testing.T) {
	h := filesHarness(t)
	root := h.mgr.Cwd()
	writeFixture(t, root, "docs/notes.md", "original")

	status, out := uploadToFolder(t, h, "docs", "notes.md", []byte("second"))
	if status != http.StatusCreated || out["name"] != "notes-2.md" {
		t.Fatalf("taken name: %d %v", status, out)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "docs", "notes.md")); string(got) != "original" {
		t.Errorf("the existing file was replaced: %q", got)
	}
	if status, out := uploadToFolder(t, h, "docs", "notes.md", []byte("third")); status != http.StatusCreated || out["name"] != "notes-3.md" {
		t.Errorf("next taken name: %d %v", status, out)
	}
}

func TestFileUploadRefusals(t *testing.T) {
	h := filesHarness(t)
	root := h.mgr.Cwd()
	writeFixture(t, root, "docs/a.txt", "a")

	cases := []struct {
		name, dir, file string
		content         []byte
		want            int
	}{
		{"a folder outside the workspace", "../elsewhere", "x.txt", []byte("x"), http.StatusBadRequest},
		{"a folder that is not there", "missing", "x.txt", []byte("x"), http.StatusNotFound},
		{"a file, not a folder", "docs/a.txt", "x.txt", []byte("x"), http.StatusBadRequest},
		{"an empty file", "docs", "x.txt", nil, http.StatusBadRequest},
		{"a type the settings do not allow", "docs", "tool.exe", []byte("MZ\x90\x00"), http.StatusBadRequest},
	}
	for _, c := range cases {
		if status, out := uploadToFolder(t, h, c.dir, c.file, c.content); status != c.want {
			t.Errorf("%s: %d, want %d (%v)", c.name, status, c.want, out)
		}
	}
	// A name that tries to climb out is cleaned to a plain name in the folder.
	status, out := uploadToFolder(t, h, "docs", "../../escape.txt", []byte("x"))
	if status != http.StatusCreated || out["path"] != "docs/escape.txt" {
		t.Errorf("climbing name: %d %v", status, out)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); err == nil {
		t.Error("a file landed outside the workspace")
	}
}
