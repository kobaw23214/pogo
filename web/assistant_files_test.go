package web

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

func handoffFileFixture(t *testing.T, s *Session, rel, data string) MessageInputPart {
	t.Helper()
	full := filepath.Join(s.cwd, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return MessageInputPart{Type: "file", Path: rel, AttachmentID: attachmentRefID(s.ID, rel, sha256.Sum256([]byte(data)))}
}

func handoffFileBytes(t *testing.T, s *Session, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.cwd, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func acceptHandoffFixture(s *Session, src string, refs ...MessageInputPart) handoffReceipt {
	f := &handoffFiles{target: s, source: src}
	defer f.close()
	kept, dropped := s.acceptHandoffReferences(refs, f)
	return handoffReceipt{kept: kept, dropped: dropped}
}

func TestHandoffFilesCopyActualBytesAndRebindNestedShortcuts(t *testing.T) {
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "help", "ready")
	src := h.session(ensureSuper(t, h).SessionID)
	dst, err := h.mgr.createStudioConversation(writer, nil)
	if err != nil {
		t.Fatal(err)
	}
	old := handoffFileFixture(t, dst, ".pogo/uploads/sub/deploy.sh", "worker")
	file := handoffFileFixture(t, src, "uploads/sub/deploy.sh", "original")
	image := handoffFileFixture(t, src, ".pogo/uploads/screen.png", "image bytes")
	// Shortcut snapshots can lack IDs even when the expanded host blocks
	// have them. Preserve ordering and reuse one copy for repeated paths.
	snapshot := file
	snapshot.AttachmentID = ""
	guide := handoffGuide(snapshot, image)
	blocks := orderedInputBlocks([]MessageInputPart{guide, file}, map[string][]llm.Block{
		inputAttachmentKey(snapshot): {{Type: llm.BlockFile, FilePath: file.Path, AttachmentID: file.AttachmentID}},
		inputAttachmentKey(file):     {{Type: llm.BlockFile, FilePath: file.Path, AttachmentID: file.AttachmentID}},
		inputAttachmentKey(image):    {{Type: llm.BlockImage, ImageRef: image.Path, AttachmentID: image.AttachmentID}},
	})
	refs := referencePartsFromBlocks(blocks)
	if len(refs) != 2 || refs[0].Parts[0].AttachmentID != file.AttachmentID {
		t.Fatalf("references: %+v", refs)
	}
	r := acceptHandoffFixture(dst, src.ID, refs...)
	if len(r.kept) != 2 || len(r.dropped) != 0 || len(r.kept[0].Parts) != 2 {
		t.Fatalf("receipt: %+v", r)
	}
	got := r.kept[1]
	if got.Path != ".pogo/uploads/sub/deploy-2.sh" || r.kept[0].Parts[0].Path != got.Path ||
		got.AttachmentID != attachmentRefID(dst.ID, got.Path, sha256.Sum256([]byte("original"))) || !got.AsFile {
		t.Fatalf("copy: %+v", r.kept)
	}
	if handoffFileBytes(t, dst, old.Path) != "worker" || handoffFileBytes(t, dst, got.Path) != "original" || handoffFileBytes(t, src, file.Path) != "original" {
		t.Fatal("wrong file or overwrite")
	}
	if p := r.kept[0].Parts[1]; p.AttachmentID == image.AttachmentID || p.AsFile || handoffFileBytes(t, dst, p.Path) != "image bytes" {
		t.Fatalf("image: %+v", p)
	}
	ledger := sessionUploadLedger(dst.cwd, dst.ID)
	if len(ledger) != 2 || !slices.Contains(ledger, got.Path) {
		t.Fatalf("ledger: %+v", ledger)
	}
	if _, _, _, _, err := dst.prepareInputAttachments(nil, r.kept); err != nil {
		t.Fatal(err)
	}
}

func TestHandoffFilesSameWorkspaceNoDuplicateAndNoStaleRebinding(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	src := h.session(ensureRouter(t, h, a.ID))
	dst, err := h.mgr.createStudioConversation(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	ref := handoffFileFixture(t, src, ".pogo/uploads/deploy.sh", "selected")
	legacy := handoffFileFixture(t, src, "uploads/prior.txt", "prior")
	legacy.AttachmentID = ""
	r := acceptHandoffFixture(dst, src.ID, ref, legacy)
	if len(r.kept) != 2 || r.kept[0].Path != ref.Path || r.kept[1].Path != legacy.Path || r.kept[1].AttachmentID == "" || r.kept[0].AttachmentID == ref.AttachmentID || len(sessionUploadLedger(dst.cwd, dst.ID)) != 0 {
		t.Fatalf("same cwd: %+v", r)
	}
	if err := os.Remove(filepath.Join(src.cwd, ref.Path)); err != nil {
		t.Fatal(err)
	}
	handoffFileFixture(t, src, ref.Path, "replacement")
	if r := acceptHandoffFixture(dst, src.ID, ref); len(r.kept) != 0 || len(r.dropped) != 1 {
		t.Fatalf("reused stale file: %+v", r)
	}
	if r := acceptHandoffFixture(dst, "", legacy); len(r.kept) != 0 {
		t.Fatal("accepted source-less legacy reference")
	}
}

func TestHandoffFilesRefuseCrossAccountLinksAndMissingSource(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	var own superEnsured
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/me/assistant", "", http.StatusOK), &own); err != nil {
		t.Fatal(err)
	}
	src := h.session(own.SessionID)
	dst := h.session(h.studioConversationAs(aliceToken, agentID))
	foreign := h.session(h.studioConversationAs(bobToken, agentID))
	ref := handoffFileFixture(t, src, ".pogo/uploads/demo.txt", "source")
	handoffFileFixture(t, dst, ref.Path, "different")
	if r := acceptHandoffFixture(foreign, src.ID, ref); len(r.kept) != 0 {
		t.Fatal("cross-account copy")
	}
	invalid := ref
	invalid.AttachmentID = ""
	if r := acceptHandoffFixture(dst, src.ID, invalid); len(r.kept) != 0 {
		t.Fatal("chose existing file for unverified reference")
	}
	if err := os.Symlink("demo.txt", filepath.Join(src.cwd, ".pogo/uploads/link.txt")); err != nil {
		t.Fatal(err)
	}
	link := MessageInputPart{Type: "file", Path: ".pogo/uploads/link.txt"}
	link.AttachmentID = attachmentRefID(src.ID, link.Path, sha256.Sum256([]byte("source")))
	if r := acceptHandoffFixture(dst, src.ID, link); len(r.kept) != 0 {
		t.Fatal("followed a symlink")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dst.cwd, ".pogo/uploads/folder")); err != nil {
		t.Fatal(err)
	}
	nested := handoffFileFixture(t, src, ".pogo/uploads/folder/doc.txt", "source")
	if r := acceptHandoffFixture(dst, src.ID, nested); len(r.kept) != 0 {
		t.Fatal("wrote through a link")
	}
	if err := os.Remove(filepath.Join(src.cwd, ref.Path)); err != nil {
		t.Fatal(err)
	}
	r, err := deliverHandoff(dst, src.ID, "brief-w9", "summary", []MessageInputPart{ref}, "queued")
	if err != nil || len(r.kept) != 0 || len(r.dropped) != 1 || !strings.Contains(r.summary(), "demo.txt") || strings.Contains(r.summary(), "carrying") {
		t.Fatalf("receipt: %+v, %v", r, err)
	}
	waitIdleRun(t, dst)
	if handoffFileBytes(t, dst, ref.Path) != "different" {
		t.Fatal("replaced destination")
	}
}

func TestSuperAssistantHandoffFileReachesWorkerMessage(t *testing.T) {
	h, _ := newSuperHarness(t)
	createStudioAgent(t, h, "写作", "write things", "ready")
	src := h.session(ensureSuper(t, h).SessionID)
	file := handoffFileFixture(t, src, ".pogo/uploads/deploy.sh", "hello")
	body, _ := json.Marshal(map[string]any{"parts": []MessageInputPart{file, {Type: "text", Text: "把周报交给写作"}}, "input_layout": "top"})
	h.post("/api/sessions/"+src.ID+"/messages", string(body), 202)
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		items := superStatus(t, h).Items
		if len(items) == 1 && items[0].State == "done" {
			worker := h.session(items[0].WorkerSessionID)
			store, err := session.Open(h.mgr.transcriptPath(worker.ID))
			if err != nil {
				t.Fatal(err)
			}
			for _, tm := range store.TimedMessages("") {
				if tm.Message.InboxID != "brief-s1" {
					continue
				}
				refs := referencePartsFromBlocks(tm.Message.Content)
				if len(refs) != 1 || refs[0].AttachmentID != attachmentRefID(worker.ID, file.Path, sha256.Sum256([]byte("hello"))) || handoffFileBytes(t, worker, refs[0].Path) != "hello" {
					t.Fatalf("worker: %+v, text %s", refs, studioMessageText(tm.Message))
				}
				return
			}
			t.Fatal("no worker brief")
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("no work completed")
}

func TestHandoffFilesQueuedBriefAndReleasedFollowup(t *testing.T) {
	h, _ := newAssistantHarness(t)
	h.mgr.assistant.maxRunning.Store(0)
	a := createStudioAgent(t, h, "Assistant", "", "ready")
	router := h.session(ensureRouter(t, h, a.ID))
	stale := handoffFileFixture(t, router, ".pogo/uploads/old.sh", "first")
	unchanged := handoffFileFixture(t, router, ".pogo/uploads/still.txt", "keep")
	body, _ := json.Marshal(map[string]any{"parts": []MessageInputPart{stale, unchanged, {Type: "text", Text: "整理文件"}}, "input_layout": "top"})
	h.post("/api/sessions/"+router.ID+"/messages", string(body), 202)
	queued := waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && items[0].State == "queued" })[0]
	if queued.References != 0 {
		t.Fatalf("reports delivery before start: %+v", queued)
	}
	// The ledger has already captured IDs. Do not accidentally attach a
	// later file at the same path when the waiting worker gets its slot.
	handoffFileFixture(t, router, stale.Path, "replacement")
	h.mgr.setAssistantMaxRunning(1)
	done := waitAssistant(t, h, a.ID, func(items []workStatus) bool {
		return len(items) == 1 && items[0].State == "done" && items[0].LastReport != nil
	})[0]
	if done.References != 1 {
		t.Fatalf("wrong delivered count: %+v", done)
	}
	worker := h.session(done.WorkerSessionID)
	assertMessage := func(id string) {
		t.Helper()
		store, err := session.Open(h.mgr.transcriptPath(worker.ID))
		if err != nil {
			t.Fatal(err)
		}
		for _, tm := range store.TimedMessages("") {
			if tm.Message.InboxID != id {
				continue
			}
			refs := referencePartsFromBlocks(tm.Message.Content)
			if len(refs) != 1 || refs[0].Path != unchanged.Path || refs[0].AttachmentID != attachmentRefID(worker.ID, unchanged.Path, sha256.Sum256([]byte("keep"))) ||
				!strings.Contains(studioMessageText(tm.Message), "old.sh") || !strings.Contains(studioMessageText(tm.Message), "没有带过来") {
				t.Fatalf("delivered %s %+v: %s", id, refs, studioMessageText(tm.Message))
			}
			return
		}
		t.Fatalf("missing %s", id)
	}
	assertMessage("brief-w1")
	q, err := h.mgr.queueWorkFollowup(nil, a.ID, done.ID, "addition", "请再检查", router.ID, []MessageInputPart{stale, unchanged})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.mgr.assistantFollowupAction(nil, a.ID, done.ID, "deliver", q.ID); err != nil {
		t.Fatal(err)
	}
	waitIdleRun(t, worker)
	assertMessage("followup-w1-1")
}
