package web

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A member opens the room's document in the Office canvas. The path resolves
// in the room's tree whoever asks, the open document is the room's for every
// member, and an account outside the room can neither open nor reach it.
func TestRoomOfficeDocumentsBelongToTheRoom(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	secret := filepath.Join(t.TempDir(), "office-jwt")
	if err := os.WriteFile(secret, []byte(strings.Repeat("s", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	h.psrv.opts.Office = &OfficeOptions{BrowserURL: officeTestHealthyEngine(t), PublicURL: h.srv.URL, JWTSecretFile: secret}
	if err := h.psrv.initOffice(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.psrv.closeOffice)

	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	file := filepath.Join(sess.cwd, "report.docx")
	if err := os.WriteFile(file, officeTestPackage(t, "room report"), 0600); err != nil {
		t.Fatal(err)
	}
	// The path as the room's file tree shows it: relative to the room's root.
	panel, err := officePanelPath(h.mgr.UserRoot(*sess.owner), file)
	if err != nil {
		t.Fatal(err)
	}
	request := func(token, method, path string, body any) (int, []byte) {
		t.Helper()
		data, _ := json.Marshal(body)
		response := h.doAs(token, method, path, string(data))
		defer response.Body.Close()
		out, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, out
	}

	code, raw := request(bobToken, "POST", "/api/office/sessions", map[string]string{"path": panel, "conversation_id": sid, "instanceId": officeNewID()})
	var opened struct {
		Session officeSessionView `json:"session"`
	}
	if code != 200 || json.Unmarshal(raw, &opened) != nil || opened.Session.Path != panel {
		t.Fatalf("member open = %d %s", code, raw)
	}
	d := h.psrv.office.findDocument(file)
	if d == nil || !d.owner.IsRoom() {
		t.Fatal("the room's document was not opened as the room's")
	}
	// The editor's browser grant stays each account's own; what lets a member
	// use the room's document through it is membership, read each time.
	if !h.psrv.officeRoomMember("bob", d) || !h.psrv.officeRoomMember("alice", d) || h.psrv.officeRoomMember("carol", d) {
		t.Fatal("room membership does not decide who works on the room's document")
	}
	status := "/api/office/sessions/" + opened.Session.ID + "/status"
	for name, token := range map[string]string{"bob": bobToken, "alice": aliceToken} {
		if code, raw := request(token, "GET", status, nil); code != 200 {
			t.Fatalf("%s reading the room's open document = %d %s", name, code, raw)
		}
	}
	if code, _ := request(carolToken, "GET", status, nil); code != 404 {
		t.Fatalf("an outsider reached the room's document: %d", code)
	}
	if code, _ := request(carolToken, "POST", "/api/office/sessions", map[string]string{"path": panel, "conversation_id": sid, "instanceId": officeNewID()}); code != 404 {
		t.Fatalf("an outsider opened the room's document: %d", code)
	}

	// Taken out of the room, bob loses its documents with it.
	h.expect(aliceToken, "DELETE", "/api/rooms/"+rid+"/members/bob", "", 200)
	if h.psrv.officeRoomMember("bob", d) {
		t.Fatal("a removed member still works on the room's document")
	}
	if code, _ := request(bobToken, "GET", status, nil); code != 404 {
		t.Fatalf("a removed member reached the room's document: %d", code)
	}
}
