package web

// Group conversation tests: membership is the only way into a room's
// conversation, the room owns its resources rather than any member, who said
// what survives every path, and approvals belong to the run's driver.

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
)

const carolToken = "atk-carol-fixed-32-chars-example000"

// newRoomHarness is the multi-user harness with a third account and one
// ready Agent everyone can use.
func newRoomHarness(t *testing.T, respond func(int) (llm.Response, error), tweaks ...func(*Config)) (*muHarness, string) {
	t.Helper()
	h := newMultiuserHarness(t, respond, tweaks...)
	h.armUsers(map[string]userRecord{
		"alice": {Username: "alice", Token: aliceToken},
		"bob":   {Username: "bob", Token: bobToken},
		"carol": {Username: "carol", Token: carolToken},
	})
	def := studioAgentBody("Team Bot", "helps the team.", "ready")
	def["tools"] = []string{"read", "write"}
	body := h.expect(h.token, http.MethodPost, "/api/manage/agents", studioBody(def), http.StatusCreated)
	var a struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &a); err != nil {
		t.Fatal(err)
	}
	return h, a.ID
}

// expect issues a request and fails the test unless the status matches.
func (h *muHarness) expect(bearer, method, path, body string, want int) []byte {
	h.t.Helper()
	resp := h.doAs(bearer, method, path, body)
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		h.t.Fatalf("%s %s: status %d, want %d (%s)", method, path, resp.StatusCode, want, out)
	}
	return out
}

func (h *muHarness) createRoom(bearer, agentID, title string, members ...string) (rid, sid string) {
	h.t.Helper()
	body := h.expect(bearer, http.MethodPost, "/api/apps/"+agentID+"/rooms", studioBody(map[string]any{"title": title, "members": members}), http.StatusCreated)
	var out struct {
		Room      roomView `json:"room"`
		SessionID string   `json:"session_id"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		h.t.Fatal(err)
	}
	return out.Room.ID, out.SessionID
}

func (h *muHarness) control(bearer, sid string, req map[string]any, want int) []byte {
	h.t.Helper()
	return h.expect(bearer, http.MethodPost, "/api/sessions/"+sid+"/control", studioBody(req), want)
}

func waitPendingGate(t *testing.T, sess *Session) PendingGate {
	t.Helper()
	var gate PendingGate
	waitFor(t, 5*time.Second, func() bool {
		gates := sess.Hub().Snapshot().Live.PendingGates
		if len(gates) == 0 {
			return false
		}
		gate = gates[0]
		return true
	})
	return gate
}

func waitIdleRun(t *testing.T, sess *Session) {
	t.Helper()
	waitFor(t, 5*time.Second, func() bool { return !sess.Hub().Snapshot().Run.Active })
}

// Membership is the door: members reach the room's conversation and see it
// in their lists, anyone else gets the same 404 a missing conversation gives,
// and what changes the room for everyone is the owner's alone.
func TestRoomMembershipGatesTheConversation(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "发布准备", "bob")

	h.expect(bobToken, http.MethodGet, "/api/sessions/"+sid, "", http.StatusOK)
	h.expect(carolToken, http.MethodGet, "/api/sessions/"+sid, "", http.StatusNotFound)
	h.expect(carolToken, http.MethodGet, "/api/rooms/"+rid, "", http.StatusNotFound)
	h.expect(carolToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"hi"}`, http.StatusNotFound)

	if !h.listIDs(bobToken)[sid] {
		t.Fatal("the room's conversation is missing from a member's session list")
	}
	if h.listIDs(carolToken)[sid] {
		t.Fatal("a non-member sees the room's conversation")
	}
	var rooms struct {
		Rooms []roomView `json:"rooms"`
	}
	if err := json.Unmarshal(h.expect(bobToken, http.MethodGet, "/api/rooms", "", http.StatusOK), &rooms); err != nil {
		t.Fatal(err)
	}
	if len(rooms.Rooms) != 1 || rooms.Rooms[0].ID != rid || rooms.Rooms[0].MyRole != roomRoleMember || rooms.Rooms[0].AgentName != "Team Bot" {
		t.Fatalf("bob's rooms = %+v", rooms.Rooms)
	}

	// Owner-only actions refuse a member.
	h.expect(bobToken, http.MethodPatch, "/api/rooms/"+rid, `{"title":"x"}`, http.StatusForbidden)
	h.expect(bobToken, http.MethodPost, "/api/rooms/"+rid+"/members", `{"username":"carol"}`, http.StatusForbidden)
	h.expect(bobToken, http.MethodDelete, "/api/sessions/"+sid, "", http.StatusForbidden)
	h.expect(bobToken, http.MethodPatch, "/api/sessions/"+sid, `{"title":"x"}`, http.StatusForbidden)
	h.control(bobToken, sid, map[string]any{"action": "set_policy", "mode": "auto"}, http.StatusForbidden)
	h.control(bobToken, sid, map[string]any{"action": "compact"}, http.StatusForbidden)
	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/share", `{"message_id":"u1"}`, http.StatusForbidden)
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+sid+"/terminal", "", http.StatusForbidden)
	h.expect(aliceToken, http.MethodGet, "/api/sessions/"+sid+"/terminal", "", http.StatusForbidden)

	// The owner manages the room; the new member gets in at once.
	h.expect(aliceToken, http.MethodPost, "/api/rooms/"+rid+"/members", `{"username":"carol"}`, http.StatusOK)
	h.expect(carolToken, http.MethodGet, "/api/sessions/"+sid, "", http.StatusOK)
	h.expect(aliceToken, http.MethodPost, "/api/rooms/"+rid+"/members", `{"username":"nobody"}`, http.StatusBadRequest)
	h.control(aliceToken, sid, map[string]any{"action": "set_policy", "mode": "standard"}, http.StatusOK)

	// A member leaves; the owner cannot.
	h.expect(carolToken, http.MethodDelete, "/api/rooms/"+rid+"/members/carol", "", http.StatusNoContent)
	h.expect(carolToken, http.MethodGet, "/api/sessions/"+sid, "", http.StatusNotFound)
	h.expect(aliceToken, http.MethodDelete, "/api/rooms/"+rid+"/members/alice", "", http.StatusBadRequest)

	// Deleting the conversation deletes the room with it.
	h.expect(aliceToken, http.MethodDelete, "/api/sessions/"+sid, "", http.StatusNoContent)
	h.expect(bobToken, http.MethodGet, "/api/rooms/"+rid, "", http.StatusNotFound)
	if _, ok := h.psrv.rooms.get(rid); ok {
		t.Fatal("the room outlived its conversation")
	}
}

// The room owns its conversation's resources: root, workspace, memory and
// catalog row all sit under the room's scope, never under the creator's, so
// nothing of the creator's private work reaches the room.
func TestRoomOwnsItsResources(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))

	aliceRoot := h.mgr.UserRoot(identity.LocalScope("alice"))
	notes := filepath.Join(aliceRoot, ".pogo", "memory")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "alice-private.md"), []byte("alice's salary is private\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	roomScope := identity.RoomScope(rid)
	if sess.owner == nil || *sess.owner != roomScope {
		t.Fatalf("room conversation owner = %+v, want the room's scope", sess.owner)
	}
	roomRoot := h.mgr.UserRoot(roomScope)
	if !strings.Contains(filepath.ToSlash(roomRoot), "/rooms/") {
		t.Fatalf("room root %q is not under rooms/", roomRoot)
	}
	// A room works in its shared folder, under the room's own root.
	if cwd, _ := sessionCwdAndModel(sess); cwd != filepath.Join(roomRoot, roomSharedDir) {
		t.Fatalf("room conversation cwd = %q, want the room's shared folder", cwd)
	}
	if _, err := h.mgr.cfg.Catalog.Get(t.Context(), roomScope, sid); err != nil {
		t.Fatalf("catalog row is not under the room's scope: %v", err)
	}
	if _, err := h.mgr.cfg.Catalog.Get(t.Context(), identity.LocalScope("alice"), sid); err == nil {
		t.Fatal("the creator owns the room's conversation")
	}

	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"hello team","to_agent":true}`, http.StatusAccepted)
	waitIdleRun(t, sess)
	systems := h.rec.systems()
	if len(systems) == 0 {
		t.Fatal("no model call recorded")
	}
	last := systems[len(systems)-1]
	if strings.Contains(last, "alice-private") {
		t.Fatal("the creator's private memory reached the room's prompt")
	}
	if !strings.Contains(last, "# Group conversation") {
		t.Fatal("the room's prompt lacks the group conversation section")
	}
}

// Who said what survives every path: the transcript, the live fold and the
// queued inbox; the request view renders it for the model.
func TestRoomMessagesCarryTheirAuthor(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)

	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"from bob","to_agent":true}`, http.StatusAccepted)
	waitIdleRun(t, sess)

	var author *llm.Author
	for _, m := range sess.agent.Messages() {
		if m.Role == llm.RoleUser && m.Author != nil {
			author = m.Author
		}
	}
	if author == nil || author.Name != "bob" || !strings.HasPrefix(author.ID, "u_") {
		t.Fatalf("transcript author = %+v", author)
	}
	snap := sess.Hub().Snapshot()
	if len(snap.Messages) == 0 || snap.Messages[0].Author == nil || snap.Messages[0].Author.Name != "bob" {
		t.Fatalf("live fold lost the author: %+v", snap.Messages)
	}

	// A private conversation stamps nobody.
	priv := h.studioConversationAs(aliceToken, agentID)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+priv+"/messages", `{"prompt":"mine"}`, http.StatusAccepted)
	waitIdleRun(t, h.session(priv))
	for _, m := range h.session(priv).agent.Messages() {
		if m.Author != nil {
			t.Fatalf("a private conversation stamped an author: %+v", m.Author)
		}
	}
}

// Approvals belong to the run's driver and the owner. Another member can
// stop the run but cannot decide for the driver, and nobody can turn a room
// approval into "always allow". A message sent while the run is busy queues
// with its author instead of bouncing, and only its author edits it.
func TestRoomApprovalsBelongToTheDriver(t *testing.T) {
	// The harness numbers calls from its recorded prompts; count our own so
	// the first model call is the write and every later one finishes.
	var mu sync.Mutex
	calls := 0
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			return toolTurn("write", `{"path":"report.md","content":"draft"}`), nil
		}
		return textTurn("done"), nil
	})
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob", "carol")
	sess := h.session(sid)

	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"write the report","to_agent":true}`, http.StatusAccepted)
	gate := waitPendingGate(t, sess)
	if d := sess.Hub().Snapshot().Run.Driver; d == nil || d.Name != "bob" {
		t.Fatalf("run driver = %+v, want bob", d)
	}

	h.control(carolToken, sid, map[string]any{"action": "gate_decide", "gate_id": gate.GateID, "allow": true}, http.StatusForbidden)
	h.control(bobToken, sid, map[string]any{"action": "gate_decide", "gate_id": gate.GateID, "allow": true, "remember": "tool"}, http.StatusForbidden)

	// Carol's message while the run waits: queued with her name, not a 409.
	var queued struct {
		Queued bool      `json:"queued"`
		Item   InboxItem `json:"item"`
	}
	if err := json.Unmarshal(h.expect(carolToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"add a summary","to_agent":true}`, http.StatusAccepted), &queued); err != nil {
		t.Fatal(err)
	}
	if !queued.Queued || queued.Item.Author == nil || queued.Item.Author.Name != "carol" {
		t.Fatalf("busy-room message = %+v", queued)
	}
	h.control(bobToken, sid, map[string]any{"action": "inbox_withdraw", "id": queued.Item.ID, "revision": queued.Item.Revision}, http.StatusForbidden)
	h.control(bobToken, sid, map[string]any{"action": "steer", "prompt": "x"}, http.StatusForbidden)

	h.control(bobToken, sid, map[string]any{"action": "gate_decide", "gate_id": gate.GateID, "allow": true}, http.StatusOK)
	waitFor(t, 5*time.Second, func() bool {
		for _, item := range sess.Hub().Snapshot().Inbox {
			if item.ID == queued.Item.ID && item.Status == "delivered" {
				return true
			}
		}
		return false
	})
	// Carol's queued message started the next run: she drives it now.
	waitFor(t, 5*time.Second, func() bool {
		d := sess.Hub().Snapshot().Run.Driver
		return d != nil && d.Name == "carol"
	})
}

// Removing a member cuts their open event stream at once and drops them from
// presence; reconnecting fails the membership check.
func TestRoomRemovalCutsTheStream(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)

	resp := h.doAs(bobToken, http.MethodGet, "/api/sessions/"+sid+"/stream", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream: %d", resp.StatusCode)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
		}
	}()
	waitFor(t, 5*time.Second, func() bool {
		for _, name := range sess.Hub().Present() {
			if name == "bob" {
				return true
			}
		}
		return false
	})

	h.expect(aliceToken, http.MethodDelete, "/api/rooms/"+rid+"/members/bob", "", http.StatusOK)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the removed member's stream stayed open")
	}
	resp.Body.Close()
	for _, name := range sess.Hub().Present() {
		if name == "bob" {
			t.Fatal("the removed member is still present")
		}
	}
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+sid+"/stream", "", http.StatusNotFound)
}

// Workspace routes resolve a room's files for its members through ?room=,
// refuse anyone else, and keep resolving the caller's own tree without it.
func TestRoomFilesResolveAgainstTheRoomRoot(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, _ := h.createRoom(aliceToken, agentID, "周报", "bob")
	roomRoot := h.mgr.UserRoot(identity.RoomScope(rid))
	if err := os.WriteFile(filepath.Join(roomRoot, "agents", agentID, "report.md"), []byte("team draft"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel := "agents/" + agentID + "/report.md"
	path := "/api/files/content?path=" + rel
	body := h.expect(bobToken, http.MethodGet, path+"&room="+rid, "", http.StatusOK)
	if !strings.Contains(string(body), "team draft") {
		t.Fatalf("member read %q", body)
	}
	h.expect(carolToken, http.MethodGet, path+"&room="+rid, "", http.StatusNotFound)
	h.expect(bobToken, http.MethodGet, path, "", http.StatusNotFound)
	// The room-prefixed spelling a server-root-relative client sends strips
	// to the same file.
	roomRel, _ := h.mgr.UserRootRel(identity.RoomScope(rid))
	prefixed := roomRel + "/" + rel
	prefixedPath := "/api/files/content?path=" + prefixed
	var preview struct {
		MtimeMS int64 `json:"mtime_ms"`
	}
	body = h.expect(bobToken, http.MethodGet, prefixedPath+"&room="+rid, "", http.StatusOK)
	if err := json.Unmarshal(body, &preview); err != nil {
		t.Fatal(err)
	}
	const updated = "team revision"
	save := studioBody(fileSaveRequest{Path: prefixed, Text: updated, BaseMtimeMS: preview.MtimeMS})
	h.expect(bobToken, http.MethodPut, "/api/files/content?room="+rid, save, http.StatusOK)
	for _, previewPath := range []string{path, prefixedPath} {
		var reread struct {
			Text string `json:"text"`
		}
		body = h.expect(bobToken, http.MethodGet, previewPath+"&room="+rid, "", http.StatusOK)
		if err := json.Unmarshal(body, &reread); err != nil {
			t.Fatal(err)
		}
		if reread.Text != updated {
			t.Fatalf("member read %q from %s, want %q", reread.Text, previewPath, updated)
		}
	}
}

// A member's pin is their own.
func TestRoomPinsArePerMember(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	h.expect(bobToken, http.MethodPatch, "/api/sessions/"+sid, `{"pinned":true}`, http.StatusNoContent)

	pinned := func(bearer string) bool {
		var out struct {
			Sessions []struct {
				ID     string     `json:"id"`
				Pinned bool       `json:"pinned"`
				Room   *roomBrief `json:"room"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		for _, s := range out.Sessions {
			if s.ID == sid {
				if s.Room == nil {
					t.Fatal("room row lacks its room marker")
				}
				return s.Pinned
			}
		}
		t.Fatalf("room conversation missing from the list")
		return false
	}
	if !pinned(bobToken) || pinned(aliceToken) {
		t.Fatal("a member's pin is shared")
	}
}

// The directory lists names only, never the caller, and only in
// multi-user mode.
func TestDirectoryListsOtherAccountNames(t *testing.T) {
	h, _ := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	var out struct {
		Users []string `json:"users"`
	}
	if err := json.Unmarshal(h.expect(bobToken, http.MethodGet, "/api/directory/users?q=", "", http.StatusOK), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Join(out.Users, ",") != "alice,carol" {
		t.Fatalf("directory = %v", out.Users)
	}
}

// A store record that does not hold together grants nothing.
func TestRoomStoreDropsInvalidRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rooms.json")
	data := `{"version":1,"rooms":[
		{"id":"aaaaaaaaaaaaaaaa","session_id":"s1","agent_id":"a","title":"ok","members":[{"username":"alice","role":"owner"}]},
		{"id":"bbbbbbbbbbbbbbbb","session_id":"s2","agent_id":"a","title":"two owners","members":[{"username":"alice","role":"owner"},{"username":"bob","role":"owner"}]},
		{"id":"cccccccccccccccc","session_id":"s1","agent_id":"a","title":"claims s1 again","members":[{"username":"carol","role":"owner"}]}
	]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := newRoomStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.get("aaaaaaaaaaaaaaaa"); !ok {
		t.Fatal("a valid room was dropped")
	}
	if _, ok := s.get("bbbbbbbbbbbbbbbb"); ok {
		t.Fatal("a room with two owners was trusted")
	}
	if rec, _ := s.bySessionID("s1"); rec.ID != "aaaaaaaaaaaaaaaa" {
		t.Fatalf("session s1 maps to %q", rec.ID)
	}
	if err := s.removeUser("alice"); err != nil {
		t.Fatal(err)
	}
	if rec, _ := s.get("aaaaaaaaaaaaaaaa"); len(rec.Members) != 0 {
		t.Fatalf("deleted account still listed: %+v", rec.Members)
	}
}

// A room's review rule survives the conversation being reloaded: approval
// mode lives in memory, and a reloaded room must not fall back to the
// ordinary bash-only default.
func TestRoomReloadKeepsStrictReview(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	h.control(aliceToken, sid, map[string]any{"action": "set_policy", "mode": "standard"}, http.StatusOK)

	h.mgr.mu.Lock()
	sess := h.mgr.sessions[sid]
	delete(h.mgr.sessions, sid)
	h.mgr.mu.Unlock()
	sess.Close()

	reloaded := h.session(sid)
	if got := reloaded.Hub().Snapshot().Policy.Mode; got != string(ModeStrict) {
		t.Fatalf("reloaded room policy = %q, want strict", got)
	}
}

// The removed member's stream carries the removal before it ends, so their
// page can say what happened.
func TestRoomRemovalIsAnnouncedToTheRemoved(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	_, ch, cancel := sess.Hub().SubscribeAs("bob", sess.Hub().Seq())
	defer cancel()

	h.expect(aliceToken, http.MethodDelete, "/api/rooms/"+rid+"/members/bob", "", http.StatusOK)
	var got *RoomEvent
	for e := range ch {
		if e.Type == EvRoomChanged {
			got = e.RoomEvent
		}
	}
	if got == nil || got.Kind != "member_removed" || got.Subject != "bob" || got.Actor != "alice" {
		t.Fatalf("removed member saw %+v before the stream ended", got)
	}
}
