package web

// Per-account nudges (activity_stream.go): the right accounts hear about a
// room, and nothing of its content travels with them.

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// nudgesFor opens bearer's activity stream and returns its nudges as they
// arrive; the stream is closed with the test.
func (h *muHarness) nudgesFor(bearer string) <-chan activityNudge {
	h.t.Helper()
	resp := h.doAs(bearer, http.MethodGet, "/api/me/events", "")
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("activity stream: %d", resp.StatusCode)
	}
	h.t.Cleanup(func() { resp.Body.Close() })
	out := make(chan activityNudge, 64)
	ready := make(chan struct{})
	go func() {
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		event := ""
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				if event == "ready" {
					close(ready)
				} else if event == "nudge" {
					var n activityNudge
					if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &n) == nil {
						out <- n
					}
				}
			}
		}
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		h.t.Fatal("the activity stream never said it was ready")
	}
	return out
}

// expectNudge waits for a nudge of the given kind about sid, skipping others.
func expectNudge(t *testing.T, ch <-chan activityNudge, sid, what string) activityNudge {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case n, ok := <-ch:
			if !ok {
				t.Fatalf("the stream ended before a %q nudge", what)
			}
			if n.SessionID == sid && n.What == what {
				return n
			}
		case <-deadline:
			t.Fatalf("no %q nudge about %s", what, sid)
		}
	}
}

func expectQuiet(t *testing.T, ch <-chan activityNudge, sid string) {
	t.Helper()
	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case n := <-ch:
			if n.SessionID == sid {
				t.Fatalf("an account outside the room heard about it: %+v", n)
			}
		case <-deadline:
			return
		}
	}
}

func TestActivityStreamNudgesTheRightAccounts(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	alice, bob, carol := h.nudgesFor(aliceToken), h.nudgesFor(bobToken), h.nudgesFor(carolToken)

	// A line: everyone in the room hears, nobody else does, and the nudge
	// says where, not what.
	h.postChat(aliceToken, sid, "第 46 周的数据好了")
	n := expectNudge(t, bob, sid, nudgeLine)
	if n.Kind != "room" || n.RoomID != rid {
		t.Fatalf("nudge = %+v", n)
	}
	raw, _ := json.Marshal(n)
	if strings.Contains(string(raw), "第 46 周") {
		t.Fatalf("a nudge carried content: %s", raw)
	}
	expectNudge(t, alice, sid, nudgeLine)
	expectQuiet(t, carol, sid)

	// A run starting.
	h.askAgent(bobToken, sid, "@Team Bot 汇总一下")
	expectNudge(t, alice, sid, nudgeRun)
	waitIdleRun(t, h.session(sid))

	// A request to join reaches the owner; its answer reaches the asker.
	h.expect(aliceToken, http.MethodPatch, "/api/rooms/"+rid, `{"visibility":"public"}`, http.StatusOK)
	h.expect(carolToken, http.MethodPost, "/api/rooms/"+rid+"/requests", `{}`, http.StatusCreated)
	expectNudge(t, alice, sid, nudgeRequest)
	h.expect(aliceToken, http.MethodDelete, "/api/rooms/"+rid+"/requests/carol", "", http.StatusOK)
	expectNudge(t, carol, sid, nudgeAnswer)

	// A new title leaves no line in the log, so it has a nudge of its own.
	h.expect(aliceToken, http.MethodPatch, "/api/sessions/"+sid, `{"title":"周报 46"}`, http.StatusNoContent)
	expectNudge(t, bob, sid, nudgeRenamed)
	expectQuiet(t, carol, sid)

	// Removed: told, though no longer a member.
	h.expect(aliceToken, http.MethodDelete, "/api/rooms/"+rid+"/members/bob", "", http.StatusOK)
	expectNudge(t, bob, sid, nudgeRemoved)
	h.postChat(aliceToken, sid, "bob 已经不在了")
	expectQuiet(t, bob, sid)
}

// A run of one of an account's own conversations — started in another tab, or
// by a script — is told to that account's pages, so their lists show it
// running at once instead of at their next poll (thirty seconds while the
// stream is connected). Nobody else hears, and the nudge names the
// conversation and nothing of what was said.
func TestActivityStreamTellsAnAccountAboutItsOwnRuns(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	// Alice's own conversation with the Agent, outside any room.
	sid := h.studioConversationAs(aliceToken, agentID)
	alice, bob := h.nudgesFor(aliceToken), h.nudgesFor(bobToken)

	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"第 46 周的数据好了"}`, http.StatusAccepted)
	n := expectNudge(t, alice, sid, nudgeRun)
	if n.Kind != "session" || n.RoomID != "" {
		t.Fatalf("nudge = %+v", n)
	}
	raw, _ := json.Marshal(n)
	if strings.Contains(string(raw), "第 46 周") {
		t.Fatalf("a nudge carried content: %s", raw)
	}
	// Its end is told as well: the list stops showing it running.
	waitIdleRun(t, h.session(sid))
	expectNudge(t, alice, sid, nudgeRun)
	expectQuiet(t, bob, sid)
}
