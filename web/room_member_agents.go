package web

// Every member brings their own Agent into a room (docs/super-agent-design.md,
// phase two as the user set it on 2026-11-11: "应该叫 ${用户}的Agent，不同用户
// 可以@对方的Agent").
//
// A member's own Agent is their account assistant ("我的助理",
// super_assistant.go) with a conversation of its own in the room, shown to
// everyone as "<name>的Agent". Anyone in the room can @ anyone's. It joins
// when its member does (the creator's when the room is made, or the first
// time someone opens a room from before), and leaves with them.
//
// What it can do there follows from the room being shared: every step it
// takes is visible to the whole room, so it never reads its member's private
// conversations, memory or files from the room. It works in the room's
// workspace like any room Agent (file changes reviewed by whoever asked), and
// only its member can have it hand work to one of their own Agents, which then
// runs privately in the member's space and reports back here. The host
// enforces that at the tool, by who started the run (superWorkBackend.room),
// not by the prompt.
//
// The conversations are listed in the record's MemberAgents, a field older
// binaries ignore: after a rollback those conversations are simply unreachable
// (the room's other conversations are untouched), never wrongly granted.

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/identity"
)

// memberAgentsMu serializes adding and removing members' Agents, so two
// pages opening a room at once do not each make one.
var memberAgentsMu sync.Mutex

// memberAgentName is how a member's own Agent is called in a room.
func memberAgentName(username string) string { return username + "的Agent" }

// memberAgentOf is the member's own Agent in the room and its conversation.
func (r roomRecord) memberAgentOf(username string) (agentID, sid string, ok bool) {
	if username == "" {
		return "", "", false
	}
	if r.FirstMember == username {
		return r.AgentID, r.SessionID, true
	}
	for _, a := range r.MemberAgents {
		if a.Member == username {
			return a.AgentID, a.SessionID, true
		}
	}
	return "", "", false
}

// memberOfConversation is whose own Agent's conversation sid is, "" when it
// is none of the members'.
func (r roomRecord) memberOfConversation(sid string) string {
	if sid == r.SessionID {
		return r.FirstMember
	}
	for _, a := range r.MemberAgents {
		if a.SessionID == sid {
			return a.Member
		}
	}
	return ""
}

// roomAgentLabel names the Agent of a room conversation as the room shows it:
// "<name>的Agent" for a member's own, "" otherwise (the Agent's own name
// applies). Installed on the Manager as its roomAgentLabel hook.
func (s *Server) roomAgentLabel(sid string) string {
	if s.rooms == nil {
		return ""
	}
	rec, ok := s.rooms.bySessionID(sid)
	if !ok {
		return ""
	}
	if member := rec.memberOfConversation(sid); member != "" {
		return memberAgentName(member)
	}
	return ""
}

// ensureMemberAgents gives every member of the room who has no Agent in it
// their own, and takes out the Agents of those no longer in it. Best effort:
// a member whose Agent cannot be made now gets it the next time the room is
// opened; the room is returned as stored.
func (s *Server) ensureMemberAgents(rec roomRecord) roomRecord {
	if s.rooms == nil || !s.multiuser() {
		return rec
	}
	memberAgentsMu.Lock()
	defer memberAgentsMu.Unlock()
	if fresh, ok := s.rooms.get(rec.ID); ok {
		rec = fresh
	}
	for _, a := range rec.MemberAgents {
		if rec.role(a.Member) == "" {
			rec = s.dropMemberAgentLocked(rec, a)
		}
	}
	for _, m := range rec.Members {
		if _, _, has := rec.memberAgentOf(m.Username); has {
			continue
		}
		next, err := s.addMemberAgentLocked(rec, m.Username)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rooms: %s: %s's own Agent: %v\n", rec.ID, m.Username, err)
			continue
		}
		rec = next
	}
	return rec
}

// addMemberAgentLocked makes the member's own Agent a conversation in the
// room, in the room's workspace, like a further Agent the owner adds.
func (s *Server) addMemberAgentLocked(rec roomRecord, username string) (roomRecord, error) {
	owner := identity.LocalScope(username)
	a, err := s.mgr.ensureSuperAgent(&owner)
	if err != nil {
		return rec, err
	}
	if _, in := rec.sessionOf(a.ID); in {
		return rec, nil
	}
	// The room's workspace is its first conversation's directory: the chat's
	// files are named relative to it (handleRoomAddAgent).
	first, err := s.mgr.Get(rec.SessionID)
	if err != nil {
		return rec, err
	}
	scope := rec.scope()
	workspace, err := filepath.Rel(s.mgr.UserRoot(scope), first.cwd)
	if err != nil || !filepath.IsLocal(workspace) && workspace != "." {
		return rec, errors.New("群的工作区不在群的根目录下")
	}
	sess, err := s.mgr.createStudioConversationCore(a, &scope, false, nil, nil, nil, &studioAssistantRole{Role: assistantRoleSuper}, filepath.ToSlash(workspace))
	if err != nil {
		return rec, err
	}
	sess.SetPolicy(ModeStrict, 0)
	if err := sess.markRoom(rec.ID); err != nil {
		_ = s.mgr.Delete(sess.ID)
		return rec, err
	}
	next, err := s.rooms.update(rec.ID, func(x *roomRecord) error {
		if x.role(username) == "" {
			return errors.New("no longer a member")
		}
		if _, _, has := x.memberAgentOf(username); has {
			return errors.New("already has an Agent")
		}
		x.MemberAgents = append(x.MemberAgents, roomAgent{AgentID: a.ID, SessionID: sess.ID, Member: username, AddedAt: time.Now().UnixMilli()})
		return nil
	})
	if err != nil {
		_ = s.mgr.Delete(sess.ID)
		return rec, err
	}
	title := next.Title
	_ = s.mgr.UpdateInfo(sess.ID, &title, nil)
	if err := sess.rejoinRoomLog(); err != nil {
		sess.Hub().Publish(Event{Type: EvError, Error: "无法读取群消息：" + err.Error()})
	}
	return next, nil
}

// removeMemberAgent takes a former member's own Agent out of the room: its
// conversation goes, the files it wrote in the workspace stay. Called once the
// member is out.
func (s *Server) removeMemberAgent(rec roomRecord, username string) roomRecord {
	memberAgentsMu.Lock()
	defer memberAgentsMu.Unlock()
	if fresh, ok := s.rooms.get(rec.ID); ok {
		rec = fresh
	}
	for _, a := range rec.MemberAgents {
		if a.Member == username {
			rec = s.dropMemberAgentLocked(rec, a)
		}
	}
	return rec
}

func (s *Server) dropMemberAgentLocked(rec roomRecord, a roomAgent) roomRecord {
	if err := s.mgr.DeleteRetainingFiles(a.SessionID); err != nil && !errors.Is(err, ErrNotFound) {
		// Still working: it goes the next time the room is opened.
		fmt.Fprintf(os.Stderr, "rooms: %s: remove %s's own Agent: %v\n", rec.ID, a.Member, err)
		return rec
	}
	next, err := s.rooms.update(rec.ID, func(x *roomRecord) error {
		kept := x.MemberAgents[:0:0]
		for _, b := range x.MemberAgents {
			if b.SessionID != a.SessionID {
				kept = append(kept, b)
			}
		}
		x.MemberAgents = kept
		return nil
	})
	if err != nil {
		return rec
	}
	return next
}

// handleRoomCreateMine is POST /api/rooms: a room around the caller's own
// Agent, which every member then joins with theirs. The body is
// handleRoomCreate's.
func (s *Server) handleRoomCreateMine(w http.ResponseWriter, r *http.Request) {
	me, ok := s.roomsEnabled(w, r)
	if !ok {
		return
	}
	owner := identity.LocalScope(me)
	a, err := s.mgr.ensureSuperAgent(&owner)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.createRoom(w, r, me, a)
}

// sharesRoomWithAgent reports whether the account is in a room where Agent id
// has a conversation: there it may read that Agent's public face.
func (s *Server) sharesRoomWithAgent(username, id string) bool {
	if s.rooms == nil || username == "" {
		return false
	}
	for _, rec := range s.rooms.forUser(username) {
		if _, in := rec.sessionOf(id); in {
			return true
		}
	}
	return false
}

// memberAgentAuthorID is the author handle of a member's messages
// (authorFor): the runs a member starts carry it as their driver.
func memberAgentAuthorID(owner identity.Scope) string {
	if len(owner.SubjectID) < 8 {
		return ""
	}
	return "u_" + owner.SubjectID[:8]
}

// memberNameOf reads the member's name back from an author stamp for the
// owner: "" when the stamp is someone else's.
func memberNameOf(driverID, driverName string, owner identity.Scope) string {
	if driverID == "" || driverID != memberAgentAuthorID(owner) || strings.TrimSpace(driverName) == "" {
		return ""
	}
	return driverName
}
