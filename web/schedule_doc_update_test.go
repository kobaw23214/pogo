package web

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// The document a task keeps current is named by its prompt's first line, as
// a clean path inside the workspace and outside its .pogo folder.
func TestDocUpdateTargetIsAPathInsideTheWorkspace(t *testing.T) {
	for prompt, want := range map[string]string{
		"定期更新文档：notes/weekly.md\n（先读…）":  "notes/weekly.md",
		"  定期更新文档： 周报.docx \n更新要求：…":     "周报.docx",
		"定期更新文档：../outside.md":           "",
		"定期更新文档：/etc/hosts":              "",
		"定期更新文档：notes/../../x.md":        "",
		"定期更新文档：notes//weekly.md":        "",
		"定期更新文档：.pogo/memory/MEMORY.md":  "",
		"定期更新文档：notes\\weekly.md":        "",
		"定期更新文档：":                        "",
		"整理一下周报\n定期更新文档：notes/weekly.md": "",
	} {
		got, ok := docUpdateTarget(prompt)
		if got != want || ok != (want != "") {
			t.Errorf("docUpdateTarget(%q) = %q %v, want %q", prompt, got, ok, want)
		}
	}
}

func writeFile(t *testing.T, root, p, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, root, p string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(raw)
}

// The draft goes in when the document is as the run found it, the version it
// replaced kept once; a document a person changed during the run stays
// theirs and the update is kept beside it; a run that wrote nothing, or
// nothing but space, changes nothing and fails.
func TestDocUpdatePutsTheDraftInOrBesideIt(t *testing.T) {
	ws := t.TempDir()
	prompt := "定期更新文档：notes/weekly.md\n更新要求：补上这周的进展"
	now := time.Date(2026, 12, 3, 17, 0, 0, 0, time.Local)

	// The first one makes it.
	run, err := beginDocUpdate(prompt, ws)
	if err != nil || run == nil || run.before != "" {
		t.Fatalf("begin: %+v %v", run, err)
	}
	writeFile(t, ws, ".pogo/doc-updates/notes/weekly.md", "第一版")
	if note, err := run.finish(ws, now); err != nil || note != "已写好 notes/weekly.md" || readFile(t, ws, "notes/weekly.md") != "第一版" {
		t.Fatalf("first: %q %v, %q", note, err, readFile(t, ws, "notes/weekly.md"))
	}

	// The next replaces it, keeping the one before.
	run, _ = beginDocUpdate(prompt, ws)
	writeFile(t, ws, ".pogo/doc-updates/notes/weekly.md", "第二版")
	note, err := run.finish(ws, now)
	if err != nil || readFile(t, ws, "notes/weekly.md") != "第二版" || readFile(t, ws, ".pogo/doc-updates/notes/weekly.md.previous") != "第一版" ||
		!strings.Contains(note, "已更新 notes/weekly.md（上一版留在 .pogo/doc-updates/notes/weekly.md.previous）") {
		t.Fatalf("second: %q %v", note, err)
	}
	if _, err := os.Stat(filepath.Join(ws, ".pogo/doc-updates/notes/weekly.md")); !os.IsNotExist(err) {
		t.Errorf("the draft is left behind: %v", err)
	}

	// A person changes it while the run works: theirs stays.
	for i, want := range []string{"notes/weekly.update-20261203-1700.md", "notes/weekly.update-20261203-1700-2.md"} {
		run, _ = beginDocUpdate(prompt, ws)
		writeFile(t, ws, "notes/weekly.md", "人改的 "+want)
		writeFile(t, ws, ".pogo/doc-updates/notes/weekly.md", "第三版")
		note, err = run.finish(ws, now)
		if err != nil || readFile(t, ws, "notes/weekly.md") != "人改的 "+want || readFile(t, ws, want) != "第三版" ||
			note != "notes/weekly.md 在这一轮里被人改过，没有覆盖；这次的更新另存为 "+want {
			t.Fatalf("changed during run %d: %q %v", i, note, err)
		}
	}

	// Nothing written, or only space.
	run, _ = beginDocUpdate(prompt, ws)
	if _, err := run.finish(ws, now); err == nil || !strings.Contains(err.Error(), "没有写出更新") {
		t.Errorf("no draft: %v", err)
	}
	writeFile(t, ws, ".pogo/doc-updates/notes/weekly.md", " \n")
	if _, err := run.finish(ws, now); err == nil || !strings.Contains(err.Error(), "是空的") {
		t.Errorf("an empty draft: %v", err)
	}
	if readFile(t, ws, "notes/weekly.md") != "人改的 notes/weekly.update-20261203-1700-2.md" {
		t.Errorf("a failed run changed the document: %q", readFile(t, ws, "notes/weekly.md"))
	}

	// Any other task is not one.
	if run, err := beginDocUpdate("整理一下周报", ws); run != nil || err != nil {
		t.Errorf("an ordinary task: %+v %v", run, err)
	}
}

// Nothing outside the workspace is read or written, through a link either.
func TestDocUpdateStaysInsideTheWorkspace(t *testing.T) {
	ws, outside := t.TempDir(), t.TempDir()
	writeFile(t, outside, "secret.md", "外面的")
	if err := os.MkdirAll(filepath.Join(ws, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(ws, "notes", "weekly.md")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if _, err := beginDocUpdate("定期更新文档：notes/weekly.md", ws); err == nil {
		t.Error("a document that links outside was read")
	}
	// A draft folder that links outside is not followed either.
	ws2 := t.TempDir()
	writeFile(t, ws2, "notes/weekly.md", "原来的")
	if err := os.MkdirAll(filepath.Join(ws2, ".pogo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws2, ".pogo", "doc-updates")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, outside, "notes/weekly.md", "外面写进来的")
	run, err := beginDocUpdate("定期更新文档：notes/weekly.md", ws2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.finish(ws2, time.Now()); err == nil {
		t.Error("a draft read through a link outside the workspace")
	}
	if readFile(t, ws2, "notes/weekly.md") != "原来的" || readFile(t, outside, "secret.md") != "外面的" {
		t.Error("something was written through a link")
	}
}

// End to end: a scheduled task of an Agent writes its draft, and the host
// puts it in, keeps the one before, and keeps a person's change.
func TestADocumentTaskKeepsTheDocumentCurrent(t *testing.T) {
	var workspace string
	turns := map[int]llm.Response{
		1: toolTurn("write", `{"path":".pogo/doc-updates/notes/weekly.md","content":"第一版"}`), 2: textTurn("写好了"),
		3: toolTurn("write", `{"path":".pogo/doc-updates/notes/weekly.md","content":"第二版"}`), 4: textTurn("更新好了"),
		6: textTurn("更新好了"),
	}
	h := newContinueHarness(t, func(n int) (llm.Response, error) {
		if n == 5 {
			// A person edits the document while the run works on it.
			if err := os.WriteFile(filepath.Join(workspace, "notes", "weekly.md"), []byte("人改的"), 0o644); err != nil {
				t.Error(err)
			}
			return toolTurn("write", `{"path":".pogo/doc-updates/notes/weekly.md","content":"第三版"}`), nil
		}
		if r, ok := turns[n]; ok {
			return r, nil
		}
		return textTurn("unused"), nil
	})
	a := h.agent("写作")
	source := h.source(aliceToken, a.ID)
	body := scheduleSafetyBody(a.ID, source, "doc-weekly")
	body["prompt"] = "定期更新文档：notes/weekly.md\n（先读 notes/weekly.md，把更新后的完整文档写到 .pogo/doc-updates/notes/weekly.md，不要改 notes/weekly.md 本身。）\n更新要求：补上这周的进展"
	body["approval_mode"] = "auto"
	h.request(aliceToken, "POST", "/api/schedule/jobs", body, 201)

	job := h.run(context.Background(), "doc-weekly")
	if job.LastRunStatus != "ok" {
		t.Fatalf("first run: %q %q", job.LastRunStatus, job.LastError)
	}
	for _, info := range h.sessions() {
		if info.ID == job.SessionID {
			workspace = info.Cwd
		}
	}
	if workspace == "" || readFile(t, workspace, "notes/weekly.md") != "第一版" || !strings.Contains(job.LastSummary, "已写好 notes/weekly.md") {
		t.Fatalf("after the first run: %q, %q, summary %q", workspace, readFile(t, workspace, "notes/weekly.md"), job.LastSummary)
	}
	job = h.run(context.Background(), "doc-weekly")
	if job.LastRunStatus != "ok" || readFile(t, workspace, "notes/weekly.md") != "第二版" || readFile(t, workspace, ".pogo/doc-updates/notes/weekly.md.previous") != "第一版" {
		t.Fatalf("after the second run: %q %q, %q", job.LastRunStatus, job.LastError, readFile(t, workspace, "notes/weekly.md"))
	}
	job = h.run(context.Background(), "doc-weekly")
	if job.LastRunStatus != "ok" || readFile(t, workspace, "notes/weekly.md") != "人改的" || !strings.Contains(job.LastSummary, "在这一轮里被人改过，没有覆盖") {
		t.Fatalf("after a person's change: %q %q, %q, summary %q", job.LastRunStatus, job.LastError, readFile(t, workspace, "notes/weekly.md"), job.LastSummary)
	}
	beside := ""
	if entries, err := os.ReadDir(filepath.Join(workspace, "notes")); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "weekly.update-") {
				beside = e.Name()
			}
		}
	}
	if beside == "" || readFile(t, workspace, "notes/"+beside) != "第三版" {
		t.Errorf("the update kept beside: %q", beside)
	}
	raw, _ := json.Marshal(job)
	if strings.Contains(string(raw), "第三版") {
		t.Errorf("the update's words are in the task's record: %s", raw)
	}
}
