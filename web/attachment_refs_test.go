package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/prefs"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

func TestReadAttachmentByIDInSessionAndAfterReload(t *testing.T) {
	sweepEnv(t)
	p := prefs.Default()
	p.AttachmentExts = append(defaultAttachExts(), ".txt")
	if err := prefs.Save(prefs.Path(), p); err != nil {
		t.Fatal(err)
	}
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "附件测试", "", "ready")
	s, err := h.mgr.createStudioConversation(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	const content = "first line\nsecond line\nthird line"
	first := upload2(t, h, s.ID, []byte("unrelated"), "report.txt")
	meta := upload2(t, h, s.ID, []byte(content), "report.txt")
	if first.AttachmentID == "" || meta.AttachmentID == "" || meta.Path != ".pogo/uploads/report-2.txt" || first.AttachmentID == meta.AttachmentID {
		t.Fatalf("metadata: %+v %+v", first, meta)
	}
	read, ok := s.agent.Tool("read")
	if !ok {
		t.Fatal("missing read")
	}
	args := json.RawMessage(fmt.Sprintf(`{"attachment_id":%q,"offset":2,"limit":1}`, meta.AttachmentID))
	if err := tools.ValidateArgs(read, args); err != nil {
		t.Fatal(err)
	}
	if _, err := read.Execute(context.Background(), args); err == nil {
		t.Fatal("unsent upload visible to model")
	}
	h.post("/api/sessions/"+s.ID+"/messages", fmt.Sprintf(`{"parts":[{"type":"file","path":%q,"attachment_id":%q},{"type":"text","text":"看看附件"}],"input_layout":"top"}`, meta.Path, meta.AttachmentID), http.StatusAccepted)
	waitFor(t, 5*time.Second, func() bool { return len(s.ReadAttachments()) == 1 && !s.Active() })
	check := func(reader tools.Tool) {
		t.Helper()
		out, err := reader.Execute(context.Background(), args)
		if err != nil || !strings.HasPrefix(out.Text, "second line") || strings.Contains(out.Text, "first line") {
			t.Fatalf("read: %+v %v", out, err)
		}
		raw, _ := json.Marshal(out.Details)
		if !strings.Contains(string(raw), meta.Path) {
			t.Fatal("resolved path missing from read details")
		}
	}
	check(read)
	for _, invalid := range []string{`{"attachment_id":"","path":"report.txt"}`, `{"attachment_id":"invalid","paths":[]}`, `{"attachment_id":"x","path":"abc"}`} {
		if err := tools.ValidateArgs(read, json.RawMessage(invalid)); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	store, err := session.Open(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	restore := &Session{ID: s.ID, cwd: s.cwd, root: s.root, hub: NewHub()}
	restore.hub.Seed(store.TimedMessages(""))
	check(&tools.Read{Cwd: restore.cwd, Attachments: restore})
	restore.ID = "other"
	if _, err := (&tools.Read{Cwd: restore.cwd, Attachments: restore}).Execute(context.Background(), args); err == nil {
		t.Fatal("attachment from another session was readable by ID")
	}
	wrongRoot := filepath.Join(s.root, meta.Path)
	for _, mode := range []Mode{ModeStandard, ModeAuto} {
		s.SetPolicy(mode, 0)
		_, err := read.Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"path":%q}`, wrongRoot)))
		if err == nil || !strings.Contains(err.Error(), meta.AttachmentID) || !strings.Contains(err.Error(), meta.Path) || strings.Contains(err.Error(), first.AttachmentID) {
			t.Fatalf("wrong-root guidance %s: %v", mode, err)
		}
	}
	if err := os.WriteFile(filepath.Join(s.cwd, meta.Path), []byte("replacement bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := read.Execute(context.Background(), args); err == nil || strings.Contains(out.Text, "replacement") {
		t.Fatal("replaced file was accepted")
	}
	part := MessageInputPart{Type: "file", Path: meta.Path, AttachmentID: meta.AttachmentID}
	if _, _, _, _, err := s.prepareInputAttachments(nil, []MessageInputPart{part}); err == nil {
		t.Fatal("replaced queued file was accepted")
	}
}

func TestReadZIPAttachmentByIDVerifiesOriginalArchive(t *testing.T) {
	sweepEnv(t)
	p := prefs.Default()
	p.AttachmentExts = []string{".zip"}
	if err := prefs.Save(prefs.Path(), p); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(int) (llm.Response, error) { return plainTurn() })
	s := h.session(h.createSession())
	file := filepath.Join(t.TempDir(), "sample.zip")
	zipFixture(t, file, map[string]string{"START.txt": "hello"})
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	meta := upload2(t, h, s.ID, data, "sample.zip")
	h.post("/api/sessions/"+s.ID+"/messages", fmt.Sprintf(`{"parts":[{"type":"file","path":%q,"attachment_id":%q},{"type":"text","text":"查看压缩包"}]}`, meta.Path, meta.AttachmentID), http.StatusAccepted)
	waitFor(t, 5*time.Second, func() bool { return len(s.ReadAttachments()) == 1 && !s.Active() })
	read, ok := s.agent.Tool("read")
	if !ok {
		t.Fatal("missing read")
	}
	args := json.RawMessage(fmt.Sprintf(`{"attachment_id":%q}`, meta.AttachmentID))
	if out, err := read.Execute(t.Context(), args); err != nil || !strings.Contains(out.Text, "START.txt") {
		t.Fatalf("ZIP by ID: %q, %v", out.Text, err)
	}
	zipFixture(t, filepath.Join(s.cwd, meta.Path), map[string]string{"OTHER.txt": "replacement"})
	if out, err := read.Execute(t.Context(), args); err == nil || !strings.Contains(err.Error(), "content changed") || strings.Contains(out.Text, "OTHER.txt") {
		t.Fatalf("replaced ZIP: %q, %v", out.Text, err)
	}
}

func TestReadAttachmentLegacyPathsAndUnknownID(t *testing.T) {
	dir := t.TempDir()
	s := &Session{ID: "legacy", cwd: dir, root: dir, hub: NewHub()}
	for _, rel := range []string{"uploads/same.txt", ".pogo/uploads/same.txt"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(rel)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, rel), []byte("file "+rel), 0600); err != nil {
			t.Fatal(err)
		}
		s.hub.Publish(Event{Type: EvUserMessage, Content: []llm.Block{{Type: llm.BlockFile, FilePath: rel}}})
	}
	reader := &tools.Read{Cwd: dir, Attachments: s}
	for _, rel := range []string{"uploads/same.txt", ".pogo/uploads/same.txt"} {
		out, err := reader.Execute(context.Background(), json.RawMessage(fmt.Sprintf(`{"path":%q}`, rel)))
		if err != nil || out.Text != "file "+rel {
			t.Fatalf("legacy path changed: %q, %v", out.Text, err)
		}
	}
	out, err := reader.Execute(context.Background(), json.RawMessage(`{"path":"same.txt"}`))
	if err == nil || out.Text != "" || !strings.Contains(err.Error(), `path="uploads/same.txt"`) || !strings.Contains(err.Error(), `path=".pogo/uploads/same.txt"`) {
		t.Fatalf("ambiguous filename: %q %v", out.Text, err)
	}
}

func TestWorkspacePromptUsesActualTools(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a, err := h.mgr.studio.put("", studioInput{Name: "只读", Instructions: "阅读", Model: "k3", Status: "ready", Tools: &[]string{"read", "find", "ls"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	s, err := h.mgr.createStudioConversation(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.SetPolicy(ModeAuto, 0)
	prompt := s.fileAccessPrompt()
	if !strings.Contains(prompt, s.cwd) || !strings.Contains(prompt, "attachment_id") || strings.Contains(prompt, "may read and modify") || strings.Contains(prompt, "report_page") || strings.Contains(prompt, ", write") || strings.Contains(prompt, ", bash") {
		t.Fatalf("read-only: %s", prompt)
	}
	if err := s.agent.ReplaceNativeSelection(&[]string{"read", "write"}, nil, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.fileAccessPrompt(), ", write") {
		t.Fatalf("prompt did not follow registry refresh: %s", s.fileAccessPrompt())
	}
	router := h.session(ensureRouter(t, h, a.ID))
	if p := router.fileAccessPrompt(); !strings.Contains(p, "report_page") || strings.Contains(p, ", write") {
		t.Fatalf("report tool availability: %s", p)
	}
}

func TestWorkspaceZIPPromptFollowsToolSelection(t *testing.T) {
	for _, tc := range []struct {
		tools          string
		read, ls, find bool
	}{
		{"read, ls, find", true, true, true},
		{"ls", false, true, false},
		{"read", true, false, false},
		{"find, grep", false, false, true},
		{"", false, false, false},
	} {
		s := &Session{initialWorkspaceTools: tc.tools}
		prompt := s.fileAccessPrompt()
		if !strings.Contains(prompt, "without prepending cwd or the account root") {
			t.Fatalf("missing relative path guidance: %s", prompt)
		}
		for example, want := range map[string]bool{
			`read(path=".pogo/uploads/notes.txt")`:        tc.read,
			"ZIP uploads stay compressed":                 tc.read || tc.ls,
			`ls(path="archive.zip")`:                      tc.ls,
			`ls(path="archive.zip/child.zip")`:            tc.ls,
			`read(path="archive.zip/dir/file.txt")`:       tc.read,
			`read(path="archive.zip/child.zip/file.txt")`: tc.read,
			"read(attachment_id=":                         tc.read,
			"find(pattern=":                               tc.find,
		} {
			if strings.Contains(prompt, example) != want {
				t.Errorf("tool selection %q, want %q present=%t, got %s", tc.tools, example, want, prompt)
			}
		}
	}
}

func TestReadAttachmentViaRealToolLoop(t *testing.T) {
	sweepEnv(t)
	var id string
	h := newHarness(t, func(n int) (llm.Response, error) {
		if n == 1 {
			return toolTurn("read", fmt.Sprintf(`{"attachment_id":%q}`, id)), nil
		}
		return textTurn("read"), nil
	})
	sid := h.createSession()
	meta := upload2(t, h, sid, []byte("a,b\n13,17"), "rows.csv")
	id = meta.AttachmentID
	stream := h.stream(sid, "")
	defer stream.close()
	if ev := stream.next(t); ev.Type != EvSnapshot {
		t.Fatal(ev.Type)
	}
	h.post("/api/sessions/"+sid+"/messages", fmt.Sprintf(`{"parts":[{"type":"file","path":%q,"attachment_id":%q},{"type":"text","text":"read file"}]}`, meta.Path, id), http.StatusAccepted)
	stream.wait(t, EvRunEnd)
	result := h.session(sid).Hub().Snapshot().Results["call_read"]
	if result.IsError || !strings.Contains(result.Text, "13,17") {
		t.Fatalf("tool loop returned: %+v", result)
	}
}
