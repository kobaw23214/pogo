package web

// Roles in a group conversation: a viewer reads everything and changes
// nothing, only the owner changes who is what, and handing the room over
// leaves exactly one owner.

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func (h *muHarness) statusOf(bearer, method, path, body string) int {
	h.t.Helper()
	resp := h.doAs(bearer, method, path, body)
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func (h *muHarness) myRole(bearer, rid string) string {
	h.t.Helper()
	var out struct {
		Room roomView `json:"room"`
	}
	if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/rooms/"+rid, "", http.StatusOK), &out); err != nil {
		h.t.Fatal(err)
	}
	return out.Room.MyRole
}

// There are no viewers any more (2026-11-11): everyone in a room is a
// member. An older page inviting or approving as a viewer gets a member, and
// making someone a viewer is refused.
func TestRoomHasNoViewers(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	h.expect(aliceToken, http.MethodPost, "/api/rooms/"+rid+"/members", `{"username":"carol","role":"boss"}`, http.StatusBadRequest)
	h.expect(aliceToken, http.MethodPost, "/api/rooms/"+rid+"/members", `{"username":"carol","role":"viewer"}`, http.StatusOK)
	if got := h.myRole(carolToken, rid); got != roomRoleMember {
		t.Fatalf("carol joined as %q, want member", got)
	}
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid+"/members/carol", `{"role":"viewer"}`, http.StatusBadRequest)
	if got := h.statusOf(carolToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"hi"}`); got == http.StatusForbidden {
		t.Fatal("a member invited the old way cannot post")
	}
	waitIdleRun(t, h.session(sid))
}

// Only the owner changes roles; handing the room over swaps the two roles,
// so the former owner is a member who can leave and the new one cannot.
func TestRoomRolesAndOwnerTransfer(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok"), textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob", "carol")
	member := "/api/rooms/" + rid + "/members/"

	// What the owner cannot do with roles.
	h.expect(bobToken, http.MethodPatch, member+"carol", `{"role":"owner"}`, http.StatusForbidden)
	h.expect(aliceToken, http.MethodPatch, member+"carol", `{"role":"member"}`, http.StatusBadRequest) // already one
	h.expect(aliceToken, http.MethodPatch, member+"alice", `{"role":"member"}`, http.StatusBadRequest) // not their own
	h.expect(aliceToken, http.MethodPatch, member+"bob", `{"role":"boss"}`, http.StatusBadRequest)
	h.expect(aliceToken, http.MethodPatch, member+"nobody", `{"role":"member"}`, http.StatusBadRequest)
	_ = sid

	// Handing over.
	h.expect(aliceToken, http.MethodPatch, member+"bob", `{"role":"owner"}`, http.StatusOK)
	rec, _ := h.psrv.rooms.get(rid)
	owners := 0
	for _, m := range rec.Members {
		if m.Role == roomRoleOwner {
			owners++
		}
	}
	if owners != 1 || rec.role("bob") != roomRoleOwner || rec.role("alice") != roomRoleMember {
		t.Fatalf("after the transfer: %+v", rec.Members)
	}
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"title":"x"}`, http.StatusForbidden)
	h.control(aliceToken, sid, map[string]any{"action": "set_policy", "mode": "standard"}, http.StatusForbidden)
	h.control(bobToken, sid, map[string]any{"action": "set_policy", "mode": "standard"}, http.StatusOK)

	// The former owner can go; the new one has to hand over first.
	h.expect(bobToken, http.MethodDelete, member+"bob", "", http.StatusBadRequest)
	h.expect(aliceToken, http.MethodDelete, member+"alice", "", http.StatusNoContent)
	h.expect(aliceToken, http.MethodGet, "/api/sessions/"+sid, "", http.StatusNotFound)
}

// A viewer stored before the role went away is a member when the store
// loads, and the room passes to its earliest member when the owner's account
// goes.
func TestRoomStoredViewersBecomeMembers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rooms.json")
	data := `{"version":1,"rooms":[
		{"id":"aaaaaaaaaaaaaaaa","session_id":"s1","agent_id":"a","title":"t","members":[
			{"username":"alice","role":"owner"},
			{"username":"carol","role":"viewer"},
			{"username":"bob","role":"member"}]}
	]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := newRoomStore(path)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := s.get("aaaaaaaaaaaaaaaa")
	if !ok || rec.role("carol") != roomRoleMember {
		t.Fatalf("a stored viewer: %+v", rec.Members)
	}
	if err := s.removeUser("alice"); err != nil {
		t.Fatal(err)
	}
	if rec, _ := s.get("aaaaaaaaaaaaaaaa"); rec.role("carol") != roomRoleOwner || rec.role("bob") != roomRoleMember {
		t.Fatalf("after the owner left: %+v", rec.Members)
	}
}
