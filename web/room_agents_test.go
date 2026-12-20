package web

// Several Agents in one room (room_agents.go): who may add and remove them,
// what they share, how a request reaches one, and what the others are told.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// anotherAgent defines a further ready Agent with file tools, as the
// operator would.
func (h *muHarness) anotherAgent(name string) string {
	h.t.Helper()
	def := studioAgentBody(name, "helps with data.", "ready")
	def["tools"] = []string{"read", "write"}
	var a struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(h.expect(h.token, http.MethodPost, "/api/manage/agents", studioBody(def), http.StatusCreated), &a); err != nil {
		h.t.Fatal(err)
	}
	return a.ID
}

func (h *muHarness) addRoomAgent(bearer, rid, agentID string, want int) (roomView, string) {
	h.t.Helper()
	var out struct {
		Room      roomView `json:"room"`
		SessionID string   `json:"session_id"`
	}
	body := h.expect(bearer, http.MethodPost, "/api/rooms/"+rid+"/agents", studioBody(map[string]any{"agent_id": agentID}), want)
	if want == http.StatusCreated {
		if err := json.Unmarshal(body, &out); err != nil {
			h.t.Fatal(err)
		}
	}
	return out.Room, out.SessionID
}

// waitAnswers waits for the room's log to hold n answer lines: a run writes
// its answer line just after it reports itself finished.
func waitAnswers(t *testing.T, sess *Session, n int) []RoomLogEntry {
	t.Helper()
	waitFor(t, 5*time.Second, func() bool { return len(roomLines(sess, roomKindAnswer)) >= n })
	return roomLines(sess, roomKindAnswer)
}

// lastRoomEvents is the room events block of the newest request that had one.
func lastRoomEvents(sess *Session) string {
	events := ""
	for _, m := range sess.agent.Messages() {
		if ev := roomEventsOf(m); ev != "" {
			events = ev
		}
	}
	return events
}

func TestRoomAgentsShareOneRoom(t *testing.T) {
	reply := textTurn("第 46 周销售额 2300，已剔除退款。")
	reply.Timing = llm.Timing{TTFT: time.Second, LastContent: 3 * time.Second, Total: 4 * time.Second}
	reply.Usage = llm.Usage{Input: 500, Output: 60}
	h, firstID := newRoomHarness(t, scriptedTurns(reply))
	rid, sid := h.createRoom(aliceToken, firstID, "周报", "bob")
	dataID := h.anotherAgent("Data Bot")

	// Only the owner adds; an Agent is in a room once.
	h.addRoomAgent(bobToken, rid, dataID, http.StatusForbidden)
	view, sid2 := h.addRoomAgent(aliceToken, rid, dataID, http.StatusCreated)
	h.addRoomAgent(aliceToken, rid, dataID, http.StatusConflict)
	// The Agents the owner chose come first; the members' own Agents follow
	// (room_member_agents_test.go).
	chosen := view.Agents[:0:0]
	for _, a := range view.Agents {
		if a.Member == "" {
			chosen = append(chosen, a)
		}
	}
	if len(chosen) != 2 || !chosen[0].First || chosen[0].AgentID != firstID || chosen[1].AgentID != dataID || chosen[1].SessionID != sid2 || chosen[1].Name != "Data Bot" {
		t.Fatalf("agents = %+v", view.Agents)
	}

	// Its conversation is the room's: members reach and list it, others do
	// not, and the workspace is the same directory.
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+sid2, "", http.StatusOK)
	h.expect(carolToken, http.MethodGet, "/api/sessions/"+sid2, "", http.StatusNotFound)
	if !h.listIDs(bobToken)[sid2] {
		t.Fatal("the further Agent's conversation is missing from a member's list")
	}
	first, second := h.session(sid), h.session(sid2)
	if first.cwd != second.cwd {
		t.Fatalf("workspaces differ: %s and %s", first.cwd, second.cwd)
	}
	// One chat: a line said on either page is in both.
	line := h.postChat(bobToken, sid2, "数据在 w46.csv，退款单不算")
	for _, sess := range []*Session{first, second} {
		found := false
		for _, e := range sess.Hub().Snapshot().RoomLog {
			found = found || e.ID == line.ID
		}
		if !found {
			t.Fatalf("session %s did not get the line", sess.ID)
		}
	}
	if first.room != second.room || first.roomAudit != second.roomAudit {
		t.Fatal("the room's conversations hold different logs or ledgers")
	}

	// A request goes to the Agent whose conversation it is sent to; its
	// answer is marked with that Agent and how it began.
	h.askAgent(aliceToken, sid2, "@Data Bot 算一下第 46 周的销售额")
	waitIdleRun(t, second)
	answer := waitAnswers(t, first, 1)[0]
	if answer.Agent == nil || answer.Agent.ID != dataID || answer.Agent.Name != "Data Bot" || answer.Author == nil || answer.Author.Name != "alice" || !strings.Contains(answer.Text, "2300") {
		t.Fatalf("answer line = %+v", answer)
	}
	if answer.ModelOutput == nil || *answer.ModelOutput != (RoomModelOutput{OutputTokens: 60, GenerationMS: 2000}) {
		t.Fatalf("answer output timing = %+v", answer.ModelOutput)
	}
	// The other Agent is told, as background, when it is next asked; it is
	// not set to work by the answer.
	if first.Hub().Snapshot().Run.Active {
		t.Fatal("an answer set another Agent to work")
	}
	h.askAgent(aliceToken, sid, "@Team Bot 把结果写进周报")
	waitIdleRun(t, first)
	waitAnswers(t, first, 2)
	events := lastRoomEvents(first)
	if !strings.Contains(events, `<agent from="Data Bot" to="alice"`) || !strings.Contains(events, "2300") || !strings.Contains(events, "数据在 w46.csv") {
		t.Fatalf("first Agent's room events:\n%s", events)
	}
	// An Agent is not shown its own answers again.
	h.postChat(bobToken, sid, "辛苦")
	h.askAgent(aliceToken, sid2, "@Data Bot 再核对一次")
	waitIdleRun(t, second)
	if events := lastRoomEvents(second); strings.Contains(events, `from="Data Bot"`) || !strings.Contains(events, `<agent from="Team Bot" to="alice"`) {
		t.Fatalf("Data Bot's room events:\n%s", events)
	}

	// One ledger: both Agents' requests are in the room's audit.
	var audit struct {
		Entries []RoomAuditEntry `json:"entries"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, "/api/rooms/"+rid+"/audit?kind=ask", "", http.StatusOK), &audit); err != nil {
		t.Fatal(err)
	}
	if len(audit.Entries) != 3 {
		t.Fatalf("audit = %+v", audit.Entries)
	}
	// The members' unread counts reach the row on each Agent's page.
	var activity struct {
		Rooms map[string]roomUnreadView `json:"rooms"`
	}
	if err := json.Unmarshal(h.expect(bobToken, http.MethodGet, "/api/sessions/activity", "", http.StatusOK), &activity); err != nil {
		t.Fatal(err)
	}
	if activity.Rooms[sid].Unread == 0 || activity.Rooms[sid2].Unread != activity.Rooms[sid].Unread {
		t.Fatalf("activity = %+v", activity.Rooms)
	}
}

func TestRoomAnswerOutputBelongsToTheRecordedRun(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, RunID: "previous"},
		{Role: llm.RoleAssistant, Content: []llm.Block{{Type: llm.BlockText, Text: "previous answer"}},
			Call: &llm.CallStats{TTFTMS: 100, LastContentMS: 1100, Usage: llm.Usage{Output: 30}}},
		{Role: llm.RoleUser, RunID: "current"},
	}
	if _, output := roomAnswerSummary(msgs, "current"); output != nil {
		t.Fatalf("current run with no answer acquired prior output timing: %+v", output)
	}
}

func TestRoomAgentsRemovalKeepsTheRoomAndItsFiles(t *testing.T) {
	h, firstID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, firstID, "周报", "bob")
	ids := []string{h.anotherAgent("Data Bot"), h.anotherAgent("Doc Bot"), h.anotherAgent("Chart Bot"), h.anotherAgent("Fifth Bot")}
	sessions := map[string]string{}
	for _, id := range ids[:3] {
		_, sessions[id] = h.addRoomAgent(aliceToken, rid, id, http.StatusCreated)
	}
	// Four in all.
	h.addRoomAgent(aliceToken, rid, ids[3], http.StatusBadRequest)

	// A file shared on a further Agent's page stays when that Agent goes.
	dataSID := sessions[ids[0]]
	meta := h.uploadAs(bobToken, dataSID, "w46.csv", []byte("week,amount\n46,2300\n"))
	h.expect(bobToken, http.MethodPost, "/api/sessions/"+dataSID+"/messages", studioBody(map[string]any{"prompt": "数据", "attachments": []string{meta.Path}}), http.StatusCreated)
	abs := filepath.Join(h.session(sid).cwd, filepath.FromSlash(meta.Path))

	h.expect(bobToken, http.MethodDelete, "/api/rooms/"+rid+"/agents/"+ids[0], "", http.StatusForbidden)
	h.expect(aliceToken, http.MethodDelete, "/api/rooms/"+rid+"/agents/"+firstID, "", http.StatusBadRequest)
	h.expect(aliceToken, http.MethodDelete, "/api/rooms/"+rid+"/agents/"+ids[0], "", http.StatusOK)
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+dataSID, "", http.StatusNotFound)
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("the shared file went with the Agent: %v", err)
	}
	rec, _ := h.psrv.rooms.get(rid)
	if len(rec.Agents) != 2 {
		t.Fatalf("agents = %+v", rec.Agents)
	}
	if _, ok := h.psrv.roomOf(dataSID); ok {
		t.Fatal("the removed conversation still maps to the room")
	}
	sys := roomLines(h.session(sid), roomKindSystem)
	events := map[string]string{}
	for _, e := range sys {
		events[e.Event] = e.Subject
	}
	if events["agent_added"] == "" || events["agent_removed"] != "Data Bot" {
		t.Fatalf("system lines = %+v", sys)
	}

	// Deleting a further Agent's conversation takes that Agent out; the room
	// stays. Deleting the room's own conversation takes all of them.
	h.expect(bobToken, http.MethodDelete, "/api/sessions/"+sessions[ids[1]], "", http.StatusForbidden)
	h.expect(aliceToken, http.MethodDelete, "/api/sessions/"+sessions[ids[1]], "", http.StatusNoContent)
	if rec, ok := h.psrv.rooms.get(rid); !ok || len(rec.Agents) != 1 {
		t.Fatalf("room after deleting an Agent's conversation: %+v %v", rec, ok)
	}
	h.expect(aliceToken, http.MethodDelete, "/api/sessions/"+sid, "", http.StatusNoContent)
	h.expect(aliceToken, http.MethodGet, "/api/sessions/"+sessions[ids[2]], "", http.StatusNotFound)
	if _, ok := h.psrv.rooms.get(rid); ok {
		t.Fatal("the room outlived its conversation")
	}
}

func TestRoomAgentsShareTheLogAfterAReload(t *testing.T) {
	h, firstID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, firstID, "周报", "bob")
	_, sid2 := h.addRoomAgent(aliceToken, rid, h.anotherAgent("Data Bot"), http.StatusCreated)
	h.postChat(bobToken, sid2, "第一句")
	h.mgr.evictAll()

	// Loaded again, the further Agent's conversation finds the room's log:
	// what is said there lands beside the room's first transcript.
	second := h.session(sid2)
	if n := len(roomLines(second, roomKindChat)); n != 1 {
		t.Fatalf("reloaded log has %d chat lines", n)
	}
	h.postChat(bobToken, sid2, "第二句")
	if got := readRoomLogFile(roomLogPath(h.mgr.transcriptPath(sid))); len(got) == 0 || got[len(got)-1].Text != "第二句" {
		t.Fatalf("room log file = %+v", got)
	}
	if _, err := os.Stat(roomLogPath(h.mgr.transcriptPath(sid2))); !os.IsNotExist(err) {
		t.Fatalf("the further conversation kept a log of its own: %v", err)
	}
	// A copy no conversation holds any more takes no lines.
	stale := second.room
	h.mgr.evictAll()
	if _, err := second.appendRoomEntry(RoomLogEntry{Kind: roomKindChat, Author: authorFor("bob"), Text: "late"}); err == nil || !stale.retired {
		t.Fatal("a retired copy of the log took a line")
	}
}

func TestRoomStoreIndexesEveryConversation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rooms.json")
	st, err := newRoomStore(path)
	if err != nil {
		t.Fatal(err)
	}
	rec := roomRecord{
		ID: "0123456789abcdef", SessionID: "20261111T000000Z-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", AgentID: "ag_first",
		Members: []roomMember{{Username: "alice", Role: roomRoleOwner}},
		Agents:  []roomAgent{{AgentID: "ag_data", SessionID: "20261111T000000Z-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},
	}
	if err := st.create(rec); err != nil {
		t.Fatal(err)
	}
	reloaded, err := newRoomStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reloaded.bySessionID(rec.Agents[0].SessionID); !ok || got.ID != rec.ID {
		t.Fatal("a further Agent's conversation is not indexed after a reload")
	}
	// No conversation in two rooms, no Agent twice, at most four.
	other := rec
	other.ID, other.SessionID, other.Agents = "fedcba9876543210", "20261111T000000Z-cccccccccccccccccccccccccccccccc", []roomAgent{{AgentID: "ag_x", SessionID: rec.Agents[0].SessionID}}
	if err := reloaded.create(other); err == nil {
		t.Fatal("a conversation was let into two rooms")
	}
	if _, err := reloaded.update(rec.ID, func(x *roomRecord) error {
		x.Agents = append(x.Agents, roomAgent{AgentID: "ag_data", SessionID: "20261111T000000Z-dddddddddddddddddddddddddddddddd"})
		return nil
	}); err == nil {
		t.Fatal("an Agent was added twice")
	}
	if _, err := reloaded.update(rec.ID, func(x *roomRecord) error {
		for _, c := range []string{"e", "f", "0"} {
			x.Agents = append(x.Agents, roomAgent{AgentID: "ag_" + c, SessionID: "20261111T000000Z-" + strings.Repeat(c, 32)})
		}
		return nil
	}); err == nil {
		t.Fatal("a room got five Agents")
	}
	// Removing an Agent frees its conversation.
	if _, err := reloaded.update(rec.ID, func(x *roomRecord) error { x.Agents = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.bySessionID(rec.Agents[0].SessionID); ok {
		t.Fatal("a removed Agent's conversation still maps to the room")
	}
	_ = llm.RoleUser
}
