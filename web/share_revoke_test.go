package web

// A shared answer can be taken back: the conversation's owner lists its
// shares and stops one, after which the link answers exactly as one that never
// existed. Deleting the conversation, or the account that made the share,
// takes the share with it.

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// askedAndAnswered sends prompt into sid as bearer, waits for the answer, and
// returns the question's timeline id, the one a share is made from.
func (h *muHarness) askedAndAnswered(bearer, sid, prompt string, extra map[string]any) string {
	h.t.Helper()
	body := map[string]any{"prompt": prompt}
	for k, v := range extra {
		body[k] = v
	}
	h.expect(bearer, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(body), http.StatusAccepted)
	waitIdleRun(h.t, h.session(sid))
	var env struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions/"+sid, "", http.StatusOK), &env); err != nil {
		h.t.Fatal(err)
	}
	for _, m := range env.Snapshot.Messages {
		if m.Role != string(llm.RoleUser) {
			continue
		}
		for _, b := range m.Content {
			if strings.Contains(b.Text, prompt) {
				return m.ID
			}
		}
	}
	h.t.Fatalf("question %q not on the timeline", prompt)
	return ""
}

// publishAs makes a share of the exchange qid opens.
func (h *muHarness) publishAs(bearer, sid, qid string) string {
	h.t.Helper()
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(h.expect(bearer, http.MethodPost, "/api/sessions/"+sid+"/share", `{"message_id":"`+qid+`"}`, http.StatusCreated), &out); err != nil || out.ID == "" {
		h.t.Fatalf("share: %v %+v", err, out)
	}
	return out.ID
}

// publicShare is what anyone gets for a share id, the id taken out.
func (h *muHarness) publicShare(id string) (int, string) {
	h.t.Helper()
	resp, err := http.Get(h.srv.URL + "/api/share/" + id)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.ReplaceAll(string(body), id, "{id}")
}

type shareListing struct {
	Shares []struct {
		ID        string `json:"id"`
		URL       string `json:"url"`
		CreatedAt int64  `json:"created_at"`
		Question  string `json:"question"`
	} `json:"shares"`
}

func (h *muHarness) sharesOf(bearer, sid string) shareListing {
	h.t.Helper()
	var out shareListing
	if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions/"+sid+"/shares", "", http.StatusOK), &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func TestASharedAnswerCanBeTakenBack(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("the answer")))
	sid := h.createAs(aliceToken)
	qid := h.askedAndAnswered(aliceToken, sid, "what is in the library", nil)
	first := h.publishAs(aliceToken, sid, qid)
	second := h.publishAs(aliceToken, sid, qid)
	bobSid := h.createAs(bobToken)
	bobs := h.publishAs(bobToken, bobSid, h.askedAndAnswered(bobToken, bobSid, "bob asks", nil))

	missingStatus, missingBody := h.publicShare(randomID(16))
	if missingStatus != http.StatusNotFound {
		t.Fatalf("a share id that never existed: %d (%s)", missingStatus, missingBody)
	}

	// The owner sees the conversation's shares, newest first.
	list := h.sharesOf(aliceToken, sid)
	if len(list.Shares) != 2 || list.Shares[0].ID != second || list.Shares[1].ID != first {
		t.Fatalf("the conversation's shares: %+v, want %s then %s", list.Shares, second, first)
	}
	for _, s := range list.Shares {
		if s.URL != "/share/"+s.ID || s.CreatedAt <= 0 || !strings.Contains(s.Question, "what is in the library") {
			t.Errorf("a listed share: %+v", s)
		}
	}

	// Nobody else lists them or takes them back: another account gets what a
	// conversation it cannot see gets, and a share is taken back only from
	// its own conversation.
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+sid+"/shares", "", http.StatusNotFound)
	h.expect(bobToken, http.MethodDelete, "/api/sessions/"+sid+"/shares/"+first, "", http.StatusNotFound)
	h.expect(aliceToken, http.MethodDelete, "/api/sessions/"+sid+"/shares/"+bobs, "", http.StatusNotFound)
	h.expect(bobToken, http.MethodDelete, "/api/sessions/"+bobSid+"/shares/"+first, "", http.StatusNotFound)
	for _, id := range []string{first, second, bobs} {
		if status, body := h.publicShare(id); status != http.StatusOK {
			t.Fatalf("share %s before anything was taken back: %d (%s)", id, status, body)
		}
	}

	// Taken back, the link answers as one that never existed, and taking it
	// back again finds nothing.
	h.expect(aliceToken, http.MethodDelete, "/api/sessions/"+sid+"/shares/"+first, "", http.StatusOK)
	if status, body := h.publicShare(first); status != missingStatus || body != missingBody {
		t.Errorf("a share taken back: %d (%s), want what an id that never existed gets: %d (%s)", status, body, missingStatus, missingBody)
	}
	h.expect(aliceToken, http.MethodDelete, "/api/sessions/"+sid+"/shares/"+first, "", http.StatusNotFound)
	if list := h.sharesOf(aliceToken, sid); len(list.Shares) != 1 || list.Shares[0].ID != second {
		t.Errorf("the conversation's shares after one was taken back: %+v", list.Shares)
	}
	// The public page does not say who made it.
	if _, body := h.publicShare(second); strings.Contains(body, "created_by") || strings.Contains(body, sid) {
		t.Errorf("the public share names its maker or its conversation: %s", body)
	}

	// Deleting the conversation takes its shares; others' stay.
	resp := h.doAs(aliceToken, http.MethodDelete, "/api/sessions/"+sid, "")
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("delete the conversation: %d", resp.StatusCode)
	}
	if status, body := h.publicShare(second); status != missingStatus || body != missingBody {
		t.Errorf("a deleted conversation's share: %d (%s)", status, body)
	}
	if status, _ := h.publicShare(bobs); status != http.StatusOK {
		t.Errorf("another account's share after a deletion: %d", status)
	}
}

func TestAnAccountsSharesGoWithIt(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	h.psrv.auth.mu.Lock()
	h.psrv.auth.path = filepath.Join(t.TempDir(), "users.json")
	h.psrv.auth.mu.Unlock()

	// Alice's own conversation, and a room she owns, each shared.
	sid := h.createAs(aliceToken)
	own := h.publishAs(aliceToken, sid, h.askedAndAnswered(aliceToken, sid, "alice asks", nil))
	_, roomSid := h.createRoom(aliceToken, agentID, "发布准备", "bob")
	roomShare := h.publishAs(aliceToken, roomSid, h.askedAndAnswered(aliceToken, roomSid, "a question for the room", map[string]any{"to_agent": true}))
	// A member who is not the room's owner neither lists the room's shares
	// nor takes one back.
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+roomSid+"/shares", "", http.StatusForbidden)
	h.expect(bobToken, http.MethodDelete, "/api/sessions/"+roomSid+"/shares/"+roomShare, "", http.StatusForbidden)
	if list := h.sharesOf(aliceToken, roomSid); len(list.Shares) != 1 || list.Shares[0].ID != roomShare {
		t.Fatalf("the room's shares for its owner: %+v", list.Shares)
	}
	bobSid := h.createAs(bobToken)
	bobs := h.publishAs(bobToken, bobSid, h.askedAndAnswered(bobToken, bobSid, "bob asks", nil))
	// Shares made before their maker was recorded: one of Alice's own
	// conversation, one of the room she owns.
	for _, e := range []shareEntry{{ID: "old-own-share", SessionID: sid, Answer: "x", CreatedAt: 1}, {ID: "old-room-share", SessionID: roomSid, Answer: "x", CreatedAt: 1}} {
		if err := h.psrv.shares.put(e); err != nil {
			t.Fatal(err)
		}
	}

	h.expect(h.token, http.MethodDelete, "/api/accounts/alice", "", http.StatusOK)

	missingStatus, missingBody := h.publicShare(randomID(16))
	for _, id := range []string{own, roomShare, "old-own-share", "old-room-share"} {
		if status, body := h.publicShare(id); status != missingStatus || body != missingBody {
			t.Errorf("share %s after its account was deleted: %d (%s)", id, status, body)
		}
	}
	if status, _ := h.publicShare(bobs); status != http.StatusOK {
		t.Errorf("another account's share after a deletion: %d", status)
	}
}
