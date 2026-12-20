package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

// roomSuperFake answers a member's own Agent in a room by its role prompt, a
// conversation carrying one of its items by the brief, anything else plainly.
type roomSuperFake struct {
	model string
	log   *assistantFakeLog
}

func (c *roomSuperFake) Model() string { return c.model }

func (c *roomSuperFake) Stream(ctx context.Context, system string, history []llm.Message, schemas []llm.ToolSchema, onDelta func(llm.Delta)) (llm.Response, error) {
	role := "other"
	switch {
	case strings.Contains(system, "Your role: one member's own Agent in this group chat"):
		role = "roomsuper"
	case slices.ContainsFunc(history, func(m llm.Message) bool { return strings.Contains(studioMessageText(m), "助理转来的任务") }):
		role = "worker"
	}
	last := history[len(history)-1]
	lastText := studioMessageText(last)
	toolResult := false
	for _, b := range last.Content {
		if b.Type == llm.BlockToolResult {
			toolResult = true
			lastText = b.Text
		}
	}
	c.log.record(role, schemas, lastText)
	if role == "roomsuper" {
		// What the run was told: the system prompt, which keeps the state the
		// conversation started with, and the newest state note, which replaces it.
		c.log.recordSystem(role, system+"\n\n"+currentStateNote(history))
	}
	switch {
	case role == "roomsuper" && toolResult:
		return textTurn("好的。"), nil
	case role == "roomsuper" && strings.Contains(lastText, bgNotificationMarker):
		return textTurn("写作写好了周报。"), nil
	case role == "roomsuper" && strings.Contains(lastText, "看看我的会话"):
		return toolTurn("sessions_list", `{}`), nil
	case role == "roomsuper" && strings.Contains(lastText, "交给写作"):
		return toolTurn("work_item", `{"action":"start","agent":"写作","title":"写周报","objective":"写 notes/weekly.md"}`), nil
	case role == "worker":
		return textTurn("写好了 notes/weekly.md"), nil
	}
	return textTurn("好的"), nil
}

func (l *assistantFakeLog) recordSystem(role, system string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.systems == nil {
		l.systems = map[string][]string{}
	}
	l.systems[role] = append(l.systems[role], system)
}

func (l *assistantFakeLog) lastSystem(role string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := len(l.systems[role]); n > 0 {
		return l.systems[role][n-1]
	}
	return ""
}

func newMemberAgentHarness(t *testing.T) (*muHarness, *assistantFakeLog) {
	t.Helper()
	log := &assistantFakeLog{schemas: map[string][][]string{}, seen: map[string][]string{}}
	h, _ := newRoomHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		c.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &roomSuperFake{model: rc.Model, log: log}
		}
	})
	return h, log
}

func (h *muHarness) createMyRoom(bearer, title string, members ...string) (roomView, string) {
	h.t.Helper()
	body := h.expect(bearer, http.MethodPost, "/api/rooms", studioBody(map[string]any{"title": title, "members": members}), http.StatusCreated)
	var out struct {
		Room      roomView `json:"room"`
		SessionID string   `json:"session_id"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		h.t.Fatal(err)
	}
	return out.Room, out.SessionID
}

func (h *muHarness) roomOf(bearer, rid string) roomView {
	h.t.Helper()
	var out struct {
		Room roomView `json:"room"`
	}
	if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/rooms/"+rid, "", http.StatusOK), &out); err != nil {
		h.t.Fatal(err)
	}
	return out.Room
}

func memberAgentsOf(v roomView) map[string]roomAgentView {
	out := map[string]roomAgentView{}
	for _, a := range v.Agents {
		if a.Member != "" {
			out[a.Member] = a
		}
	}
	return out
}

// Every member brings their own Agent, named after them; a room made around
// its creator's own Agent starts with it.
func TestRoomMembersBringTheirOwnAgents(t *testing.T) {
	h, _ := newMemberAgentHarness(t)
	view, sid := h.createMyRoom(aliceToken, "周报", "bob")
	mine := memberAgentsOf(view)
	if a := mine["alice"]; !a.First || a.Name != "alice的Agent" || a.SessionID != sid {
		t.Fatalf("alice's own Agent = %+v (agents %+v)", a, view.Agents)
	}
	if a := mine["bob"]; a.First || a.Name != "bob的Agent" || a.SessionID == "" {
		t.Fatalf("bob's own Agent = %+v", a)
	}
	if view.MyAgentID != mine["alice"].AgentID || view.MySessionID != sid {
		t.Fatalf("alice's own page = %s %s", view.MyAgentID, view.MySessionID)
	}
	if bob := h.roomOf(bobToken, view.ID); bob.MySessionID != mine["bob"].SessionID {
		t.Fatalf("bob's own page = %s", bob.MySessionID)
	}
	// The conversations are the room's: in the same workspace, reachable by
	// the members only.
	if h.session(sid).cwd != h.session(mine["bob"].SessionID).cwd {
		t.Fatal("bob's own Agent works outside the room's workspace")
	}
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+sid, "", http.StatusOK)
	h.expect(carolToken, http.MethodGet, "/api/sessions/"+mine["bob"].SessionID, "", http.StatusNotFound)
	// A member reaches another member's own Agent's page in the room; anyone
	// else gets nothing by its id.
	h.expect(bobToken, http.MethodGet, "/api/apps/"+mine["alice"].AgentID, "", http.StatusOK)
	h.expect(carolToken, http.MethodGet, "/api/apps/"+mine["alice"].AgentID, "", http.StatusNotFound)
	h.expect(bobToken, http.MethodPost, "/api/apps/"+mine["alice"].AgentID+"/sessions", "", http.StatusForbidden)
	// Nobody adds or removes a member's own Agent by hand.
	h.expect(aliceToken, http.MethodPost, "/api/rooms/"+view.ID+"/agents", studioBody(map[string]any{"agent_id": mine["bob"].AgentID}), http.StatusBadRequest)
	h.expect(aliceToken, http.MethodDelete, "/api/rooms/"+view.ID+"/agents/"+mine["bob"].AgentID, "", http.StatusBadRequest)
	h.expect(aliceToken, http.MethodDelete, "/api/sessions/"+mine["bob"].SessionID, "", http.StatusBadRequest)

	// A new member brings theirs; one who leaves takes it along.
	h.expect(aliceToken, http.MethodPost, "/api/rooms/"+view.ID+"/members", `{"username":"carol"}`, http.StatusOK)
	carols := memberAgentsOf(h.roomOf(aliceToken, view.ID))["carol"]
	if carols.Name != "carol的Agent" {
		t.Fatalf("carol's own Agent = %+v", carols)
	}
	h.expect(aliceToken, http.MethodDelete, "/api/rooms/"+view.ID+"/members/carol", "", http.StatusOK)
	if _, still := memberAgentsOf(h.roomOf(aliceToken, view.ID))["carol"]; still {
		t.Fatal("carol's own Agent stayed after she left")
	}
	if _, err := h.mgr.Get(carols.SessionID); err == nil {
		t.Fatal("carol's own Agent's conversation stayed after she left")
	}
}

// A room from before gets its members' own Agents the first time it is
// opened, beside the Agent it was made with.
func TestRoomFromBeforeGetsMembersAgents(t *testing.T) {
	h, agentID := newRoomHarness(t, scriptedTurns(textTurn("ok")))
	rid, sid := h.createRoom(aliceToken, agentID, "周报", "bob")
	rec, _ := h.psrv.rooms.get(rid)
	// As a room made before this change would be stored: no own Agents.
	for _, a := range rec.MemberAgents {
		_ = h.mgr.Delete(a.SessionID)
	}
	if _, err := h.psrv.rooms.update(rid, func(x *roomRecord) error { x.MemberAgents = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	view := h.roomOf(bobToken, rid)
	mine := memberAgentsOf(view)
	if len(mine) != 2 || mine["alice"].First || mine["bob"].Name != "bob的Agent" || view.Agents[0].AgentID != agentID || view.Agents[0].SessionID != sid {
		t.Fatalf("agents = %+v", view.Agents)
	}
}

// Only its member can have their own Agent hand work to their Agents; the
// work runs privately in the member's space and reports back to the room.
func TestRoomMemberAgentWorksOnlyForItsMember(t *testing.T) {
	ttl := assistantCatalogTTL
	assistantCatalogTTL = 0
	t.Cleanup(func() { assistantCatalogTTL = ttl })
	h, log := newMemberAgentHarness(t)
	writerDef := studioAgentBody("写作", "writes reports", "ready")
	writerDef["tools"] = []string{"read", "write"}
	var writer struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPost, "/api/manage/agents", studioBody(writerDef), http.StatusCreated), &writer); err != nil {
		t.Fatal(err)
	}
	view, sid := h.createMyRoom(aliceToken, "周报", "bob")
	alice := identity.LocalScope("alice")

	// bob asks alice's own Agent to use her Agents: refused at the tool.
	h.askAgent(bobToken, sid, "@alice的Agent 交给写作写周报")
	waitIdleRun(t, h.session(sid))
	_, seen := log.get("roomsuper")
	if len(seen) < 2 || !strings.Contains(seen[1], "refused: this run was started by bob") {
		t.Fatalf("bob's request: %q", seen)
	}
	superLedgerMu.Lock()
	l, _ := h.mgr.loadSuperLedgerLocked(&alice)
	superLedgerMu.Unlock()
	if len(l.Items) != 0 {
		t.Fatalf("work started for bob: %+v", l.Items)
	}

	// alice asks: the work runs in her own conversation with 写作, and the
	// room's conversation hears the result.
	h.askAgent(aliceToken, sid, "@alice的Agent 交给写作写周报")
	var it superItem
	waitFor(t, 10*time.Second, func() bool {
		superLedgerMu.Lock()
		defer superLedgerMu.Unlock()
		l, err := h.mgr.loadSuperLedgerLocked(&alice)
		if err != nil || len(l.Items) != 1 || l.Items[0].State != "done" {
			return false
		}
		it = l.Items[0]
		return true
	})
	if it.Router != sid || it.AgentID != writer.ID {
		t.Fatalf("item = %+v", it)
	}
	if b, ok := h.mgr.studio.binding(it.WorkerSessionID); !ok || b.Owner == nil || *b.Owner != alice {
		t.Fatalf("the work ran outside alice's own space: %+v", b.Owner)
	}
	h.expect(bobToken, http.MethodGet, "/api/sessions/"+it.WorkerSessionID, "", http.StatusNotFound)
	waitFor(t, 10*time.Second, func() bool {
		_, seen = log.get("roomsuper")
		return slices.ContainsFunc(seen, func(s string) bool { return strings.Contains(s, "Work item: "+it.ID) })
	})

	// In the room it runs nothing; it may change the room's files and, for its
	// member, read the member's conversations (§15, option A). Their
	// preferences and memory notes stay out.
	schemas, _ := log.get("roomsuper")
	for _, want := range []string{"work_item", "read", "write", "edit", "room", "sessions_list", "session_read", "session_recall"} {
		if !slices.Contains(schemas[0], want) {
			t.Errorf("a member's own Agent in a room lacks %s: %v", want, schemas[0])
		}
	}
	for _, banned := range []string{"preference", "memory_note", "bash", "browser", "subagent"} {
		if slices.Contains(schemas[0], banned) {
			t.Errorf("a member's own Agent in a room has %s: %v", banned, schemas[0])
		}
	}
	_ = view
}

// A member's own Agent knows its member's own Agents, as theirs and not the
// group's, only in the runs the member starts.
func TestRoomMemberAgentNamesItsMembersAgentsOnlyToThem(t *testing.T) {
	h, log := newMemberAgentHarness(t)
	h.expect(aliceToken, http.MethodPost, "/api/manage/agents", studioBody(studioAgentBody("写作", "writes reports", "ready")), http.StatusCreated)
	_, sid := h.createMyRoom(aliceToken, "周报", "bob")

	h.askAgent(bobToken, sid, "@alice的Agent alice 有哪些 Agent？")
	waitIdleRun(t, h.session(sid))
	if system := log.lastSystem("roomsuper"); system == "" || strings.Contains(system, "# alice's own Agents") || strings.Contains(system, "写作 (id") {
		t.Fatalf("bob's run is told alice's Agents: %q", system)
	}

	h.askAgent(aliceToken, sid, "@alice的Agent 我有哪些 Agent？")
	waitIdleRun(t, h.session(sid))
	system := log.lastSystem("roomsuper")
	for _, want := range []string{"# alice's own Agents", "not the group's Agents", "写作 (id ", "sessions_list"} {
		if !strings.Contains(system, want) {
			t.Errorf("alice's run lacks %q: %q", want, system)
		}
	}
}

// A member's own Agent reads its member's conversations with their Agents
// for the member's own requests, and for nobody else's (§15, option A).
func TestRoomMemberAgentReadsItsMembersConversationsOnlyForThem(t *testing.T) {
	ttl := assistantCatalogTTL
	assistantCatalogTTL = 0
	t.Cleanup(func() { assistantCatalogTTL = ttl })
	h, log := newMemberAgentHarness(t)
	writerDef := studioAgentBody("写作", "writes reports", "ready")
	writerDef["tools"] = []string{"read", "write"}
	h.expect(aliceToken, http.MethodPost, "/api/manage/agents", studioBody(writerDef), http.StatusCreated)
	_, sid := h.createMyRoom(aliceToken, "周报", "bob")
	alice := identity.LocalScope("alice")

	// alice has a conversation with 写作: the work she hands it runs there.
	h.askAgent(aliceToken, sid, "@alice的Agent 交给写作写周报")
	waitFor(t, 10*time.Second, func() bool {
		superLedgerMu.Lock()
		defer superLedgerMu.Unlock()
		l, err := h.mgr.loadSuperLedgerLocked(&alice)
		return err == nil && len(l.Items) == 1 && l.Items[0].State == "done"
	})
	// The room hears the work is done in a run of its own; let it finish.
	waitFor(t, 10*time.Second, func() bool {
		_, seen := log.get("roomsuper")
		return slices.ContainsFunc(seen, func(s string) bool { return strings.Contains(s, "Work item: ") })
	})
	waitIdleRun(t, h.session(sid))

	// What sessions_list answered a request: the text the model read back
	// after its call, the first one after the request itself.
	ask := func(bearer string) string {
		_, before := log.get("roomsuper")
		h.askAgent(bearer, sid, "@alice的Agent 看看我的会话")
		waitIdleRun(t, h.session(sid))
		_, seen := log.get("roomsuper")
		for _, s := range seen[len(before):] {
			if !strings.Contains(s, "看看我的会话") {
				return s
			}
		}
		return ""
	}

	if got := ask(bobToken); !strings.Contains(got, "refused: this run was started by bob, not your member. Only your member can have you read their conversations") {
		t.Fatalf("bob's request read alice's conversations: %q", got)
	}
	if got := ask(aliceToken); strings.Contains(got, "refused:") || !strings.Contains(got, "写作") {
		t.Fatalf("alice's own request did not list her conversations: %q", got)
	}
}

// Every Agent in a room can look at the room it is in; a new room works in
// its shared folder.
func TestRoomToolTellsAgentsAboutTheGroup(t *testing.T) {
	h, _ := newMemberAgentHarness(t)
	view, sid := h.createMyRoom(aliceToken, "周报", "bob")
	if cwd := h.session(sid).cwd; filepath.Base(cwd) != roomSharedDir {
		t.Fatalf("a new room works in %s, not its shared folder", cwd)
	}
	if bob := memberAgentsOf(view)["bob"]; filepath.Base(h.session(bob.SessionID).cwd) != roomSharedDir {
		t.Fatal("bob's own Agent works outside the shared folder")
	}
	backend := h.psrv.roomToolBackend(sid)
	info, err := backend.Room(context.Background(), tools.RoomRequest{Action: "info"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`Group chat "周报"`, "- alice — owner", "- bob — member", "- alice的Agent — alice's own Agent (this is you)", "- bob的Agent — bob's own Agent", "shared folder"} {
		if !strings.Contains(info, want) {
			t.Errorf("info lacks %q:\n%s", want, info)
		}
	}
	h.postChat(bobToken, sid, "第一句")
	h.postChat(aliceToken, sid, "第二句")
	page, err := backend.Room(context.Background(), tools.RoomRequest{Action: "history", Limit: 1})
	if err != nil || !strings.Contains(page, "alice: 第二句") || strings.Contains(page, "第一句") || !strings.Contains(page, "history with before ") {
		t.Fatalf("history page = %q (%v)", page, err)
	}
	var before int64
	if _, err := fmt.Sscanf(page[strings.Index(page, "history with before ")+len("history with before "):], "%d", &before); err != nil {
		t.Fatal(err)
	}
	older, _ := backend.Room(context.Background(), tools.RoomRequest{Action: "history", Before: before, Limit: 30})
	if !strings.Contains(older, "bob: 第一句") || strings.Contains(older, "第二句") {
		t.Fatalf("older page = %q", older)
	}
}
