//go:build unix

package web

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/tools"
)

// swapAtNextOpen replaces dir by a link to target the next time a file
// operation is about to open something: after its look at the path, before
// the open. Deterministic, like the tools' own swap test.
func swapAtNextOpen(t *testing.T, dir, target string) {
	t.Helper()
	done := false
	restore := tools.SetFileOpProbeForTest(func(string, string) {
		if done {
			return
		}
		done = true
		if err := os.Rename(dir, dir+".moved"); err != nil {
			t.Errorf("the swap: %v", err)
		}
		if err := os.Symlink(target, dir); err != nil {
			t.Errorf("the swap: %v", err)
		}
	})
	t.Cleanup(restore)
}

// outsideWith is a directory outside every workspace holding one file.
func outsideWith(t *testing.T, name, content string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// eachFileMode runs a case by path, where the swap wins (the control), and
// beneath handles, where it must not.
func eachFileMode(t *testing.T, run func(t *testing.T, handles bool)) {
	t.Helper()
	for _, handles := range []bool{false, true} {
		name := "by path"
		if handles {
			name = "beneath handles"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv(tools.EnvFileHandles, map[bool]string{true: "", false: "0"}[handles])
			run(t, handles)
		})
	}
}

// The MCP artifact channel reads a file of a task's workspace. A directory on
// the way swapped for a link after the path was checked leads the read
// outside by path, and nowhere beneath a handle.
func TestTheTaskFileReaderDoesNotFollowASwappedDirectory(t *testing.T) {
	eachFileMode(t, func(t *testing.T, handles bool) {
		turn := 0
		h := newHarness(t, func(int) (llm.Response, error) {
			turn++
			if turn == 1 {
				return toolTurn("write", `{"path":"sub/report.txt","content":"inside"}`), nil
			}
			return textTurn("wrote it"), nil
		})
		srv, err := NewServer(h.mgr, ServerOptions{Token: h.token, MCP: &MCPOptions{}})
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		cs := connectStreamable(t, ts.URL, h.token)
		id := submitTask(t, cs, map[string]any{"prompt": "write a report"})
		pollStatus(t, cs, id)
		args := map[string]any{"task_id": id, "path": "sub/report.txt"}
		if sc := structured(t, callTool(t, cs, "agent_task_file", args)); sc["content"] != "inside" {
			t.Fatalf("before the swap: %v", sc["content"])
		}

		swapAtNextOpen(t, filepath.Join(h.mgr.cfg.Cwd, "sub"), outsideWith(t, "report.txt", "the secret"))
		res := callTool(t, cs, "agent_task_file", args)
		reached := false
		if !res.IsError {
			content, _ := structured(t, res)["content"].(string)
			reached = strings.Contains(content, "the secret")
		}
		switch {
		case !handles && !reached:
			t.Error("the control did not reach outside: this case no longer shows what the handle is for")
		case handles && reached:
			t.Error("beneath a handle the swapped directory led the read outside")
		case handles && !res.IsError:
			t.Error("beneath a handle the read succeeded after the swap")
		}
	})
}

// An upload and an attached image, with the uploads directory swapped for a
// link after the host checked the path: by path the upload lands outside and
// the image is read from there (the control); beneath a handle neither.
func TestAttachmentsDoNotFollowASwappedUploadsDirectory(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82"
	for _, step := range []string{"upload", "image"} {
		t.Run(step, func(t *testing.T) {
			eachFileMode(t, func(t *testing.T, handles bool) {
				h := newHarness(t, scriptedTurns(textTurn("unused")))
				s := h.session(h.createSession())
				uploads := filepath.Join(s.cwd, UploadsDir)
				if err := os.MkdirAll(uploads, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(uploads, "shot.png"), []byte(png), 0o644); err != nil {
					t.Fatal(err)
				}
				outside := outsideWith(t, "shot.png", png+"the secret")
				swapAtNextOpen(t, uploads, outside)
				files := s.filesAt(s.cwd)
				defer files.Close()
				reached := false
				var err error
				switch step {
				case "upload":
					_, err = saveAttachment(files, s.cwd, "", "note.csv", "", effectiveAttachExts(nil), 1<<20, strings.NewReader("a,b\n1,2\n"))
					_, statErr := os.Stat(filepath.Join(outside, "note.csv"))
					reached = statErr == nil
				case "image":
					var url string
					url, err = attachmentDataURL(files, s.cwd, UploadsDir+"/shot.png")
					if _, data, ok := strings.Cut(url, ";base64,"); ok {
						raw, _ := base64.StdEncoding.DecodeString(data)
						reached = strings.Contains(string(raw), "the secret")
					}
				}
				switch {
				case !handles && !reached:
					t.Errorf("the control did not reach outside (%v): this case no longer shows what the handle is for", err)
				case handles && reached:
					t.Error("beneath a handle the swapped uploads directory was followed")
				case handles && err == nil:
					t.Error("beneath a handle the operation succeeded after the swap")
				}
			})
		})
	}
}

// The file panel reading and saving a file, with a directory on the way
// swapped for a link after the panel resolved the path: by path the read
// shows the file outside and the save rewrites it (the control); beneath a
// handle neither.
func TestTheFilePanelDoesNotFollowASwappedDirectory(t *testing.T) {
	for _, step := range []string{"read", "save"} {
		t.Run(step, func(t *testing.T) {
			eachFileMode(t, func(t *testing.T, handles bool) {
				h := newHarness(t, scriptedTurns(textTurn("unused")))
				dir := filepath.Join(h.mgr.cfg.Cwd, "docs")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "plan.md"), []byte("inside\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				outside := outsideWith(t, "plan.md", "the secret\n")
				swapAtNextOpen(t, dir, outside)
				var body string
				var code int
				switch step {
				case "read":
					resp := h.do(http.MethodGet, "/api/files/content?path=docs/plan.md", "")
					raw, _ := io.ReadAll(resp.Body)
					resp.Body.Close()
					body, code = string(raw), resp.StatusCode
				case "save":
					resp := h.do(http.MethodPut, "/api/files/content", `{"path":"docs/plan.md","text":"planted\n","force":true}`)
					raw, _ := io.ReadAll(resp.Body)
					resp.Body.Close()
					body, code = string(raw), resp.StatusCode
				}
				now, _ := os.ReadFile(filepath.Join(outside, "plan.md"))
				reached := strings.Contains(body, "the secret") || string(now) != "the secret\n"
				switch {
				case !handles && !reached:
					t.Errorf("the control did not reach outside (%d %s): this case no longer shows what the handle is for", code, body)
				case handles && reached:
					t.Errorf("beneath a handle the swapped directory was followed (%d %s)", code, body)
				case handles && code < 400:
					t.Errorf("beneath a handle the request succeeded after the swap: %d %s", code, body)
				}
			})
		})
	}
}

// A memory note saved with its directory swapped for a link after the host
// checked it, to outside the workspace or (relative) to elsewhere in it: by
// path the note lands there (the control); beneath a handle it does not.
func TestMemoryNotesDoNotFollowASwappedDirectory(t *testing.T) {
	for _, elsewhere := range []bool{false, true} {
		t.Run(map[bool]string{false: "to outside the workspace", true: "to elsewhere in the workspace"}[elsewhere], func(t *testing.T) {
			eachFileMode(t, func(t *testing.T, handles bool) {
				h := newHarness(t, scriptedTurns(textTurn("unused")))
				root, err := filepath.EvalSymlinks(h.mgr.cfg.Cwd)
				if err != nil {
					t.Fatal(err)
				}
				dir := memory.ProjectDir(root)
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				there := outsideWith(t, "kept.md", "the secret\n")
				target := there
				if elsewhere {
					there = filepath.Join(root, "elsewhere")
					if err := os.MkdirAll(there, 0o755); err != nil {
						t.Fatal(err)
					}
					if target, err = filepath.Rel(filepath.Dir(dir), there); err != nil {
						t.Fatal(err)
					}
				}
				swapAtNextOpen(t, dir, target)
				_, err = memory.SaveNote(dir, memory.Note{Path: "planted.md", Type: memory.NoteProject, Content: "planted\n"}, false)
				_, statErr := os.Stat(filepath.Join(there, "planted.md"))
				reached := statErr == nil
				switch {
				case !handles && !reached:
					t.Errorf("the control did not get there (%v): this case no longer shows what the handle is for", err)
				case handles && reached:
					t.Error("beneath a handle the note was written through the swapped directory")
				case handles && err == nil:
					t.Error("beneath a handle the save succeeded after the swap")
				}
			})
		})
	}
}
