package web

// Starting a group conversation from one of the caller's own conversations
// (room_from.go).

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yosukeno/pogo/llm"
)

// What the owner chose comes along, and nothing else: the words of the latest
// messages, the files picked. Members read it in the room; the Agent meets it
// on its first run there. The private conversation stays as it was.
func TestRoomStartsFromAPrivateConversation(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		switch calls {
		case 1:
			return textTurn("第一版提纲：背景、数据、结论"), nil
		case 2:
			return toolTurn("read", `{"path":".pogo/uploads/notes.csv"}`), nil
		case 3:
			return textTurn("改好了：结论放在最前面"), nil
		}
		return textTurn("收到"), nil
	})
	private := h.studioConversationAs(aliceToken, agentID)
	notes := h.uploadAs(aliceToken, private, "notes.csv", []byte("要点,销售\n周报,1410\n"))
	h.uploadAs(aliceToken, private, "draft.csv", []byte("草稿,不带进群\n"))
	h.askAgent(aliceToken, private, "先列一个周报提纲")
	waitIdleRun(t, h.session(private))
	h.askAgent(aliceToken, private, "把结论放到最前面")
	waitIdleRun(t, h.session(private))

	body := studioBody(map[string]any{"title": "周报（一起改）", "members": []string{"bob"}, "from_session": private, "bring": 3, "files": []string{notes.Path}})
	var out struct {
		Room      roomView `json:"room"`
		SessionID string   `json:"session_id"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/apps/"+agentID+"/rooms", body, http.StatusCreated), &out); err != nil {
		t.Fatal(err)
	}
	room := h.session(out.SessionID)

	// One line in the room: the last three messages that have words, oldest
	// first, and the one file picked.
	var brought *RoomLogEntry
	for _, e := range room.roomLogPage(0, 50) {
		if e.Kind == roomKindContext {
			e := e
			brought = &e
		}
	}
	if brought == nil || brought.Author == nil || brought.Author.Name != "alice" {
		t.Fatalf("no line brought by alice: %+v", room.roomLogPage(0, 50))
	}
	if len(brought.Imported) != 3 || brought.Imported[0].Text != "第一版提纲：背景、数据、结论" || brought.Imported[1].Role != "user" ||
		brought.Imported[1].Text != "把结论放到最前面" || brought.Imported[2].Text != "改好了：结论放在最前面" {
		t.Fatalf("brought messages = %+v", brought.Imported)
	}
	for _, m := range brought.Imported {
		if strings.Contains(m.Text, ".pogo/uploads/notes.csv") || strings.Contains(m.Text, "要点,销售") {
			t.Fatalf("a tool call or its result came along: %+v", m)
		}
	}
	if len(brought.Files) != 1 || brought.Files[0].Name != "notes.csv" || !brought.Files[0].Own {
		t.Fatalf("brought files = %+v", brought.Files)
	}
	copied, err := os.ReadFile(filepath.Join(room.cwd, filepath.FromSlash(brought.Files[0].Path)))
	if err != nil || !strings.Contains(string(copied), "1410") {
		t.Fatalf("the copy in the room: %q, %v", copied, err)
	}
	if _, err := os.Stat(filepath.Join(h.session(private).cwd, filepath.FromSlash(notes.Path))); err != nil {
		t.Fatalf("the private file moved: %v", err)
	}
	// bob reads it, and finds it unread.
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+out.SessionID+"/room-log", "", http.StatusOK)
	if got := h.roomAs(bobToken, out.Room.ID).Unread; got != 1 {
		t.Fatalf("bob's unread = %d, want the brought line", got)
	}
	// The private conversation is still alice's alone.
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+private, "", http.StatusNotFound)

	// The Agent meets it on its first run in the room, once.
	h.askAgent(bobToken, out.SessionID, "@Team Bot 按 alice 带来的提纲写")
	waitIdleRun(t, room)
	asked := userMessages(room)
	if len(asked) != 1 {
		t.Fatalf("requests in the room: %d", len(asked))
	}
	block := roomEventsOf(asked[0])
	for _, want := range []string{`<imported from="alice"`, `<msg role="assistant">改好了：结论放在最前面</msg>`, `name="notes.csv"`} {
		if !strings.Contains(block, want) {
			t.Fatalf("the Agent's room events lack %s:\n%s", want, block)
		}
	}
}

// Only the owner of a conversation can bring it, only into a room with the
// same Agent, and a request that cannot be honoured in full makes no room.
func TestRoomFromAConversationIsTheOwnersAndAllOrNothing(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	private := h.studioConversationAs(aliceToken, agentID)
	h.askAgent(aliceToken, private, "你好")
	waitIdleRun(t, h.session(private))
	other := h.shellAgent("Ops Bot")
	_, existing := h.createRoom(aliceToken, agentID, "已有的群")
	rooms := func() int {
		var out struct {
			Rooms []roomView `json:"rooms"`
		}
		if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/rooms", "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return len(out.Rooms)
	}
	before := rooms()
	create := func(bearer, agent string, extra map[string]any) int {
		body := map[string]any{"title": "x"}
		for k, v := range extra {
			body[k] = v
		}
		return h.statusOf(bearer, http.MethodPost, "/api/apps/"+agent+"/rooms", studioBody(body))
	}
	cases := []struct {
		name   string
		bearer string
		agent  string
		extra  map[string]any
		want   int
	}{
		{"someone else's conversation", bobToken, agentID, map[string]any{"from_session": private, "bring": 2}, http.StatusNotFound},
		{"another Agent", aliceToken, other, map[string]any{"from_session": private, "bring": 2}, http.StatusBadRequest},
		{"a room", aliceToken, agentID, map[string]any{"from_session": existing, "bring": 2}, http.StatusBadRequest},
		{"too many messages", aliceToken, agentID, map[string]any{"from_session": private, "bring": 11}, http.StatusBadRequest},
		{"a file outside the workspace", aliceToken, agentID, map[string]any{"from_session": private, "files": []string{"../../secret"}}, http.StatusBadRequest},
		{"a missing file", aliceToken, agentID, map[string]any{"from_session": private, "files": []string{"uploads/none.csv"}}, http.StatusBadRequest},
	}
	for _, c := range cases {
		if got := create(c.bearer, c.agent, c.extra); got != c.want {
			t.Errorf("%s: status %d, want %d", c.name, got, c.want)
		}
	}
	if after := rooms(); after != before {
		t.Fatalf("refused requests left %d rooms behind", after-before)
	}
	// Bringing nothing is an ordinary room.
	if got := create(aliceToken, agentID, map[string]any{"from_session": private, "bring": 0}); got != http.StatusCreated {
		t.Fatalf("bring 0: %d", got)
	}
}
