package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A conversation whose working directory has become a link out of its
// account's workspace can still be deleted, and deleting it removes nothing
// where the link leads: the clean-up goes by the names the conversation's
// uploads had, and through the link those are another account's files.
func TestDeletingAConversationCollectsNothingThroughALinkedWorkingDirectory(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("done")))
	aliceRoot := h.mgr.UserRoot(h.psrv.localIdentity("alice").Scope)
	bobRoot := h.mgr.UserRoot(h.psrv.localIdentity("bob").Scope)
	proj := filepath.Join(aliceRoot, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	resp := h.doAs(aliceToken, http.MethodPost, "/api/sessions", `{"workspace":"proj"}`)
	var created struct {
		SessionID string `json:"session_id"`
	}
	if err := decodeJSONBody(resp, &created); err != nil || created.SessionID == "" {
		t.Fatalf("no conversation was created: %d, %v", resp.StatusCode, err)
	}
	sid := created.SessionID
	picture := pngBytes2(t, 8, 6)
	if code := uploadAs(t, h, aliceToken, sid, "shot.png", picture); code != http.StatusOK {
		t.Fatalf("an upload: %d", code)
	}
	send := h.doAs(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"look","attachments":[".pogo/uploads/shot.png"]}`)
	send.Body.Close()
	if send.StatusCode >= 300 {
		t.Fatalf("sending the upload: %d", send.StatusCode)
	}
	waitFor(t, 10*time.Second, func() bool {
		raw, _ := os.ReadFile(filepath.Join(h.mgr.cfg.SessionDir, sid+".jsonl"))
		return strings.Contains(string(raw), `"done"`) && !h.session(sid).Active()
	})

	// Bob has an upload of the same name; alice's directory becomes a link to
	// his workspace.
	bobUpload := filepath.Join(bobRoot, UploadsDir, "shot.png")
	if err := os.MkdirAll(filepath.Dir(bobUpload), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bobUpload, picture, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(proj); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bobRoot, proj); err != nil {
		t.Fatal(err)
	}
	del := h.doAs(aliceToken, http.MethodDelete, "/api/sessions/"+sid, "")
	del.Body.Close()
	if del.StatusCode >= 300 {
		t.Errorf("deleting a conversation whose directory is a link out of the workspace: %d", del.StatusCode)
	}
	if _, err := os.Stat(bobUpload); err != nil {
		t.Errorf("deleting the conversation removed another account's upload of the same name: %v", err)
	}
}
