package web

import (
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

// The sidebar's archive (parity 10): a conversation put away is a sidebar
// edit like a pin, read back on its row; and a row says when its conversation
// stopped at a step waiting for confirmation.

type listedRow struct {
	ID          string     `json:"id"`
	Path        string     `json:"path"`
	Archived    bool       `json:"archived"`
	Busy        bool       `json:"busy"`
	Waiting     bool       `json:"waiting"`
	Unconfirmed bool       `json:"unconfirmed"`
	Room        *roomBrief `json:"room"`
}

func studioRow(t *testing.T, h *harness, agentID, sid string) listedRow {
	t.Helper()
	res := h.do(http.MethodGet, "/api/apps/"+agentID+"/sessions", "")
	defer res.Body.Close()
	var out struct {
		Sessions []listedRow `json:"sessions"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	for _, row := range out.Sessions {
		if row.ID == sid {
			return row
		}
	}
	t.Fatalf("conversation %s missing from the Agent's list", sid)
	return listedRow{}
}

func patchSession(t *testing.T, h *harness, sid, body string, want int) {
	t.Helper()
	res := h.do(http.MethodPatch, "/api/sessions/"+sid, body)
	res.Body.Close()
	if res.StatusCode != want {
		t.Fatalf("PATCH %s: %d, want %d", body, res.StatusCode, want)
	}
}

func TestArchiveIsASidebarEditReadBackOnTheRow(t *testing.T) {
	dir := t.TempDir()
	h, _ := newStudioHarness(t, []llm.Response{textTurn("ok")}, func(c *Config) { c.SessionDir = dir })
	a := createStudioAgent(t, h, "Archive Bot", "ARCHIVE persona.", "ready")
	sid := startStudioConversation(t, h, a.ID)

	patchSession(t, h, sid, `{"archived":true}`, http.StatusNoContent)
	if row := studioRow(t, h, a.ID, sid); !row.Archived {
		t.Fatalf("archived conversation's row = %+v", row)
	}
	// The other edits are untouched by it, and it by them.
	patchSession(t, h, sid, `{"pinned":true}`, http.StatusNoContent)
	if row := studioRow(t, h, a.ID, sid); !row.Archived {
		t.Fatalf("a pin took the conversation out of the archive: %+v", row)
	}
	patchSession(t, h, sid, `{"archived":false}`, http.StatusNoContent)
	if row := studioRow(t, h, a.ID, sid); row.Archived {
		t.Fatalf("taken out of the archive, the row still says archived: %+v", row)
	}
	patchSession(t, h, sid, `{}`, http.StatusBadRequest)
}

func TestARowSaysItsConversationStoppedAtAConfirmation(t *testing.T) {
	dir := t.TempDir()
	h, _ := newStudioHarness(t, []llm.Response{textTurn("ok")}, func(c *Config) { c.SessionDir = dir })
	a := createStudioAgent(t, h, "Gate Bot", "GATE persona.", "ready")
	sid := startStudioConversation(t, h, a.ID)

	row := studioRow(t, h, a.ID, sid)
	if row.Unconfirmed {
		t.Fatalf("a fresh conversation's row = %+v", row)
	}
	// What the gate leaves beside the transcript while a card is open
	// (session.Store.MarkWaiting); with no run in flight, the process ended
	// there. Where the transcript lies the conversation's store says: the
	// row does not tell a page that (withoutServerPath).
	transcript := h.session(sid).store.Path()
	waiting := transcript + ".waiting.json"
	if err := os.WriteFile(waiting, []byte(`{"waiting":["call_1"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !session.WaitingAtConfirmation(transcript) {
		t.Fatal("the record beside the transcript is not read")
	}
	if row := studioRow(t, h, a.ID, sid); !row.Unconfirmed {
		t.Fatalf("stopped at a confirmation, the row = %+v", row)
	}
	// The next run clears the record (MarkWaiting(nil)), and the row with it.
	if err := os.Remove(waiting); err != nil {
		t.Fatal(err)
	}
	if row := studioRow(t, h, a.ID, sid); row.Unconfirmed {
		t.Fatalf("with nothing on record, the row = %+v", row)
	}
}

// A member's archive is their own, as a pin is.
func TestRoomArchiveIsPerMember(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	h.expect(bobToken, http.MethodPatch, "/api/sessions/"+sid, `{"archived":true}`, http.StatusNoContent)

	archived := func(bearer string) bool {
		var out struct {
			Sessions []listedRow `json:"sessions"`
		}
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/sessions", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		for _, s := range out.Sessions {
			if s.ID == sid {
				if s.Room == nil {
					t.Fatal("room row lacks its room marker")
				}
				return s.Archived
			}
		}
		t.Fatalf("room conversation missing from the list")
		return false
	}
	if !archived(bobToken) || archived(aliceToken) {
		t.Fatal("a member's archive is shared")
	}
	h.expect(bobToken, http.MethodPatch, "/api/sessions/"+sid, `{"archived":false}`, http.StatusNoContent)
	if archived(bobToken) {
		t.Fatal("taken out of the archive, the room still says archived for its member")
	}
}

// A run held up at a confirmation card says so on its list row, as the
// activity poll does: the sidebar's first drawing counts it among the ones
// waiting for the person and puts it first, not the poll seconds later.
func TestAListedRunHeldUpByAConfirmationSaysWaiting(t *testing.T) {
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
	_, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	sess := h.session(sid)
	row := func() listedRow {
		t.Helper()
		var out struct {
			Sessions []listedRow `json:"sessions"`
		}
		if err := json.Unmarshal(h.expect(bobToken, http.MethodGet, "/api/sessions", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		for _, r := range out.Sessions {
			if r.ID == sid {
				return r
			}
		}
		t.Fatal("room conversation missing from the list")
		return listedRow{}
	}

	h.expect(bobToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"write the report","to_agent":true}`, http.StatusAccepted)
	gate := waitPendingGate(t, sess)
	if r := row(); !r.Busy || !r.Waiting || r.Unconfirmed {
		t.Fatalf("held up at a card, the row = %+v", r)
	}
	h.control(bobToken, sid, map[string]any{"action": "gate_decide", "gate_id": gate.GateID, "allow": true}, http.StatusOK)
	waitIdleRun(t, sess)
	if r := row(); r.Busy || r.Waiting || r.Unconfirmed {
		t.Fatalf("the run went on and ended, the row = %+v", r)
	}
}
