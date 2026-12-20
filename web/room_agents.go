package web

// Several Agents in one group conversation.
//
// A room starts with one Agent; its owner can add up to roomMaxAgents in
// all. Each Agent has a conversation of its own in the room, made under the
// room's scope, so the members, the chat, the workspace, the ledger and the
// budget are the room's for every one of them; only the transcript (the
// model's message chain) is separate. The chat is one log, shared by every
// loaded conversation of the room (roomShare in room_log.go), so a line said
// on any Agent's page is in all of them.
//
// Who handles a request is who it @s: a member's page sends a message that
// names another of the room's Agents to that Agent's conversation, one Agent
// per message. A message that names none goes to the Agent of the page it is
// written on. Agents never set each other to work: when one answers, the
// start of its answer goes into the room's log (an answer line naming it),
// and the others meet it, as <agent>, in the room events of their next run,
// as background. The Agent that speaks up unasked in an "auto" room is the
// first one (room_auto.go).
//
// Removing an Agent deletes its conversation in the room; what it wrote into
// the workspace stays, as does every upload, since the room's chat may point
// at them. The first Agent cannot be removed; deleting the room deletes every
// conversation in it.
//
// The plan, with the defaults taken and their alternatives, is item six of
// docs/group-chat-phase4.md.

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// roomAnswerRunes is how much of an answer the room's other Agents and its
// members are shown.
const roomAnswerRunes = 1500

var (
	errRoomAgentPresent = errors.New("这个 Agent 已经在群里了")
	errRoomAgentsFull   = fmt.Errorf("一个群最多 %d 个 Agent", roomMaxAgents)
)

// roomAnswerLine is the log line that marks a run's end in a group
// conversation: which Agent answered and how its answer began. Author, whom
// it answered, is filled in by the caller.
func (s *Session) roomAnswerLine(runID string) RoomLogEntry {
	e := RoomLogEntry{Kind: roomKindAnswer, RunID: runID}
	if s.room == nil || s.studioID == "" {
		return e
	}
	name := ""
	if s.mgr != nil {
		if b, ok := s.mgr.studio.binding(s.ID); ok {
			name = b.Agent.Name
		}
		// A member's own Agent goes by its member's name (room_member_agents.go).
		if s.mgr.roomAgentLabel != nil {
			if label := s.mgr.roomAgentLabel(s.ID); label != "" {
				name = label
			}
		}
	}
	e.Agent = &RoomAgentRef{ID: s.studioID, Name: name}
	e.Text, e.ModelOutput = roomAnswerSummary(s.agent.Messages(), runID)
	return e
}

// roomAnswerSummary returns the start of the latest visible answer and its
// measured output when it belongs to the run being recorded.
func roomAnswerSummary(msgs []llm.Message, runID string) (string, *RoomModelOutput) {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != llm.RoleAssistant {
			continue
		}
		var parts []string
		for _, b := range msgs[i].Content {
			if b.Type == llm.BlockText && strings.TrimSpace(b.Text) != "" {
				parts = append(parts, strings.TrimSpace(b.Text))
			}
		}
		if len(parts) == 0 {
			continue
		}
		summary := clipRunes(strings.Join(parts, "\n\n"), roomAnswerRunes)
		for j := i - 1; j >= 0; j-- {
			if msgs[j].Role != llm.RoleUser || msgs[j].RunID == "" {
				continue
			}
			if msgs[j].RunID == runID {
				return summary, roomModelOutput(msgs[i].Call)
			}
			break
		}
		return summary, nil
	}
	return "", nil
}

func roomModelOutput(call *llm.CallStats) *RoomModelOutput {
	if call == nil || call.Usage.Output <= 0 || call.TTFTMS <= 0 || call.LastContentMS <= call.TTFTMS {
		return nil
	}
	return &RoomModelOutput{OutputTokens: call.Usage.Output, GenerationMS: call.LastContentMS - call.TTFTMS}
}

// roomAgentView is one of a room's Agents as its members see it.
type roomAgentView struct {
	AgentID   string `json:"agent_id"`
	Name      string `json:"name"`
	SessionID string `json:"session_id"`
	// First marks the Agent the room was created with: it cannot be removed,
	// and it is the one that speaks up unasked.
	First   bool   `json:"first,omitempty"`
	AddedBy string `json:"added_by,omitempty"`
	AddedAt int64  `json:"added_at,omitempty"`
	Busy    bool   `json:"busy,omitempty"`
	// Member is whose own Agent this is ("<name>的Agent",
	// room_member_agents.go); empty for an Agent the owner chose.
	Member string `json:"member,omitempty"`
	// Lendable are the servers this Agent uses that the caller has an own
	// token for: what they could lend it for a request (room_lend.go).
	Lendable []string `json:"lendable,omitempty"`
	// NoMention says the caller may not hand this Agent work: its member
	// keeps it to themself or to others (room_mention.go).
	NoMention bool `json:"no_mention,omitempty"`
}

func (s *Server) roomAgentViewsFor(rec roomRecord, me string) []roomAgentView {
	out := s.roomAgentViews(rec)
	if rec.role(me) == roomRoleOwner || rec.role(me) == roomRoleMember {
		for i := range out {
			out[i].Lendable = s.roomLendable(me, out[i].AgentID)
			out[i].NoMention = !rec.mayAsk(me, out[i].SessionID)
		}
	}
	return out
}

func (s *Server) roomAgentViews(rec roomRecord) []roomAgentView {
	busy := s.mgr.BusyIDs()
	name := func(id string) string {
		if a, ok := s.mgr.studio.get(id); ok {
			return a.Name
		}
		return id
	}
	first := roomAgentView{AgentID: rec.AgentID, Name: name(rec.AgentID), SessionID: rec.SessionID, First: true, AddedBy: rec.CreatedBy, AddedAt: rec.CreatedAt, Busy: busy[rec.SessionID]}
	if rec.FirstMember != "" {
		first.Name, first.Member = memberAgentName(rec.FirstMember), rec.FirstMember
	}
	out := []roomAgentView{first}
	for _, a := range rec.Agents {
		out = append(out, roomAgentView{AgentID: a.AgentID, Name: name(a.AgentID), SessionID: a.SessionID, AddedBy: a.AddedBy, AddedAt: a.AddedAt, Busy: busy[a.SessionID]})
	}
	// The members' own Agents, in the order the members joined.
	for _, m := range rec.Members {
		for _, a := range rec.MemberAgents {
			if a.Member == m.Username {
				out = append(out, roomAgentView{AgentID: a.AgentID, Name: memberAgentName(a.Member), SessionID: a.SessionID, AddedAt: a.AddedAt, Busy: busy[a.SessionID], Member: a.Member})
			}
		}
	}
	return out
}

// handleRoomAddAgent is POST /api/rooms/{rid}/agents: the owner adds an
// Agent, which gets a conversation of its own in the room.
func (s *Server) handleRoomAddAgent(w http.ResponseWriter, r *http.Request) {
	rec, me, ok := s.roomForCaller(w, r)
	if !ok {
		return
	}
	if rec.role(me) != roomRoleOwner {
		writeErr(w, http.StatusForbidden, errors.New("只有群主可以添加 Agent"))
		return
	}
	var body struct {
		AgentID string `json:"agent_id"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// An Agent the owner reaches (reachableAgent): another account's assistant
	// is answered as an id that is no Agent, unless they are in a room with
	// it, where what follows is no news to them.
	a, found := s.reachableAgent(r, strings.TrimSpace(body.AgentID))
	if !found {
		writeErr(w, http.StatusNotFound, errAgentUnreached)
		return
	}
	if s.mgr.studio.isSuper(a.ID) {
		writeErr(w, http.StatusBadRequest, errors.New("每个成员自己的 Agent 会跟着成员进群，不用单独添加"))
		return
	}
	if _, in := rec.sessionOf(a.ID); in {
		writeErr(w, http.StatusConflict, errRoomAgentPresent)
		return
	}
	if len(rec.Agents)+1 >= roomMaxAgents {
		writeErr(w, http.StatusBadRequest, errRoomAgentsFull)
		return
	}
	// The room's workspace is its first conversation's directory: the chat's
	// files are named relative to it, so every Agent must work in it too.
	first, err := s.mgr.Get(rec.SessionID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	scope := rec.scope()
	workspace, err := filepath.Rel(s.mgr.UserRoot(scope), first.cwd)
	if err != nil || !filepath.IsLocal(workspace) && workspace != "." {
		writeErr(w, http.StatusInternalServerError, errors.New("群的工作区不在群的根目录下"))
		return
	}
	sess, err := s.mgr.createStudioConversation(a, &scope, filepath.ToSlash(workspace))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// As for the room's first conversation (handleRoomCreate): every change
	// reviewed, and marked a room's before anyone writes in it.
	sess.SetPolicy(ModeStrict, 0)
	if err := sess.markRoom(rec.ID); err != nil {
		_ = s.mgr.Delete(sess.ID)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	next, err := s.rooms.update(rec.ID, func(x *roomRecord) error {
		if _, in := x.sessionOf(a.ID); in {
			return errRoomAgentPresent
		}
		if len(x.Agents)+1 >= roomMaxAgents {
			return errRoomAgentsFull
		}
		x.Agents = append(x.Agents, roomAgent{AgentID: a.ID, SessionID: sess.ID, AddedBy: me, AddedAt: time.Now().UnixMilli()})
		return nil
	})
	if err != nil {
		_ = s.mgr.Delete(sess.ID)
		switch {
		case errors.Is(err, errRoomAgentPresent):
			writeErr(w, http.StatusConflict, err)
		case errors.Is(err, errRoomAgentsFull):
			writeErr(w, http.StatusBadRequest, err)
		default:
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	title := next.Title
	_ = s.mgr.UpdateInfo(sess.ID, &title, nil)
	// Built before the room named it, the conversation opened a log of its
	// own; now it can find the room's.
	if err := sess.rejoinRoomLog(); err != nil {
		sess.Hub().Publish(Event{Type: EvError, Error: "无法读取群消息：" + err.Error()})
	}
	s.publishRoomChange(next, me, "agent_added", a.Name)
	writeJSON(w, http.StatusCreated, map[string]any{"room": s.roomViewFor(next, me), "session_id": sess.ID})
}

// handleRoomRemoveAgent is DELETE /api/rooms/{rid}/agents/{aid}.
func (s *Server) handleRoomRemoveAgent(w http.ResponseWriter, r *http.Request) {
	rec, me, ok := s.roomForCaller(w, r)
	if !ok {
		return
	}
	if rec.role(me) != roomRoleOwner {
		writeErr(w, http.StatusForbidden, errors.New("只有群主可以移除 Agent"))
		return
	}
	next, status, err := s.removeRoomAgent(rec, r.PathValue("aid"), me)
	if err != nil {
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"room": s.roomViewFor(next, me)})
}

// removeRoomAgent takes one of a room's further Agents out: its conversation
// goes, the files stay.
func (s *Server) removeRoomAgent(rec roomRecord, agentID, me string) (roomRecord, int, error) {
	if agentID == rec.AgentID {
		return rec, http.StatusBadRequest, errors.New("建群时的 Agent 不能移除；不需要这个群了可以删除群聊")
	}
	sid, in := rec.sessionOf(agentID)
	if !in {
		return rec, http.StatusNotFound, errors.New("这个 Agent 不在群里")
	}
	if member := rec.memberOfConversation(sid); member != "" {
		return rec, http.StatusBadRequest, fmt.Errorf("%s 跟着 %s，成员离开群聊时它才离开", memberAgentName(member), member)
	}
	if sess := s.mgr.loadedSession(sid); sess != nil && sess.Active() {
		return rec, http.StatusConflict, errors.New("这个 Agent 还在工作，等它做完再移除")
	}
	name := agentID
	// By its name also when it goes because it is being deleted.
	if a, ok := s.mgr.studio.agentRecord(agentID); ok && a.Name != "" {
		name = a.Name
	}
	if err := s.mgr.DeleteRetainingFiles(sid); err != nil && !errors.Is(err, ErrNotFound) {
		if errors.Is(err, ErrRunActive) {
			return rec, http.StatusConflict, errors.New("这个 Agent 还在工作，等它做完再移除")
		}
		return rec, http.StatusInternalServerError, err
	}
	next, err := s.rooms.update(rec.ID, func(x *roomRecord) error {
		kept := x.Agents[:0:0]
		for _, a := range x.Agents {
			if a.AgentID != agentID {
				kept = append(kept, a)
			}
		}
		x.Agents = kept
		return nil
	})
	if err != nil {
		return rec, http.StatusInternalServerError, err
	}
	s.publishRoomChange(next, me, "agent_removed", name)
	return next, 0, nil
}
