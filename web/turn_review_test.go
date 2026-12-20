package web

import (
	"encoding/json"
	"fmt"
	"github.com/yosukeno/pogo/llm"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTurnReviewRealWriteConflictAndReload(t *testing.T) {
	write := func(path, content string) llm.Response {
		return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockToolUse, ID: "w" + path, Name: "write", Input: json.RawMessage(fmt.Sprintf(`{"path":%q,"content":%q}`, path, content))}}}, StopReason: llm.StopToolUse}
	}
	h := newHarness(t, scriptedTurns(write("a.md", "first\n"), write("b.md", "second\n"), textTurn("done")))
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	stream := h.start(sid, "do it")
	evt := stream.wait(t, EvTurnChanges)
	stream.wait(t, EvRunEnd)
	stream.close()
	if evt.TurnChangeCount == nil || *evt.TurnChangeCount != 2 {
		t.Fatalf("event: %+v", evt)
	}
	h.mgr.evictAll()
	u := h.session(sid).Hub().Snapshot().Messages[0]
	if u.TurnChangeCount == nil || *u.TurnChangeCount != 2 {
		t.Fatal("review lost after reload")
	}
	endpoint := "/api/sessions/" + sid + "/turn-changes?message_id=" + u.ID
	readReview := func() []reviewFileView {
		t.Helper()
		res := h.do(http.MethodGet, endpoint, "")
		defer res.Body.Close()
		var result struct {
			Available bool
			Files     []reviewFileView
		}
		if err := json.NewDecoder(res.Body).Decode(&result); err != nil || !result.Available {
			t.Fatalf("review %v %+v", err, result)
		}
		return result.Files
	}
	if files := readReview(); len(files) != 2 || !files[0].CanUndo || !files[1].CanUndo {
		t.Fatalf("bad write receipt: %+v", files)
	}
	path := filepath.Join(h.mgr.cfg.Cwd, "b.md")
	if err := os.WriteFile(path, []byte("someone else\n"), 0600); err != nil {
		t.Fatal(err)
	}
	control := func(mode, paths string, status int) {
		t.Helper()
		h.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"rewind","mode":%q,"message_id":%q,"paths":%s}`, mode, u.ID, paths), status)
	}
	control("turn", `["a.md","b.md"]`, http.StatusConflict)
	control("turn-file", `["b.md"]`, http.StatusConflict)
	control("turn-file", `["unrelated.txt"]`, http.StatusUnprocessableEntity)
	if data, err := os.ReadFile(filepath.Join(h.mgr.cfg.Cwd, "a.md")); err != nil || string(data) != "first\n" {
		t.Fatal("partial undo")
	}
	control("turn-file", `["a.md"]`, 200)
	if data, err := os.ReadFile(path); err != nil || string(data) != "someone else\n" {
		t.Fatal("external edit lost")
	}
	res := h.do(http.MethodGet, endpoint+"&path=b.md", "")
	defer res.Body.Close()
	var detail struct{ Patch string }
	json.NewDecoder(res.Body).Decode(&detail)
	if !strings.Contains(detail.Patch, "+second") || strings.Contains(detail.Patch, "someone else") {
		t.Fatalf("patch drift: %s", detail.Patch)
	}
}

func TestTurnReviewLegacyUnavailableAndPrivate(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("done")))
	sid := h.createSession()
	s := h.start(sid, "no files")
	s.wait(t, EvRunEnd)
	s.close()
	msg := h.session(sid).Hub().Snapshot().Messages[0]
	route := "/api/sessions/" + sid + "/turn-changes?message_id=" + msg.ID
	resp := h.get(route)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", resp.StatusCode)
	}
	resp = h.do("GET", route, "")
	defer resp.Body.Close()
	var view struct {
		Available bool
		Files     []reviewFileView
	}
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil || view.Available || len(view.Files) > 0 {
		t.Fatalf("invented change: %+v %v", view, err)
	}
	resp = h.do("GET", route+"&path=never.seen", "")
	resp.Body.Close()
	if resp.StatusCode != 422 {
		t.Fatalf("unknown file has patch: %d", resp.StatusCode)
	}
	h.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"rewind","mode":"turn-file","paths":["never.seen"],"message_id":%q}`, msg.ID), http.StatusUnprocessableEntity)
}

func TestTurnReviewRoomMembershipAndOwnerOnlyRestore(t *testing.T) {
	h, agent := newRoomHarness(t, scriptedTurns(textTurn("unused")))
	_, sid := h.createRoom(aliceToken, agent, "Review", "bob")
	route := "/api/sessions/" + sid
	h.expect(carolToken, http.MethodGet, route+"/turn-changes?message_id=unused", "", http.StatusNotFound)
	for _, mode := range []string{"turn", "turn-file", "redo"} {
		body := fmt.Sprintf(`{"action":"rewind","mode":%q,"message_id":"unused","paths":["a"]}`, mode)
		h.expect(bobToken, http.MethodPost, route+"/control", body, http.StatusForbidden)
		h.expect(carolToken, http.MethodPost, route+"/control", body, http.StatusNotFound)
	}
	personal := "/api/sessions/" + h.createAs(aliceToken)
	h.expect(bobToken, http.MethodGet, personal+"/turn-changes?message_id=unused", "", http.StatusNotFound)
}
