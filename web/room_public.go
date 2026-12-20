package web

// Public rooms: a room its owner made discoverable. An account that is not in
// it sees a card (name, description, Agent, owner, head count, last activity)
// and may ask to join; the owner lets them in as a member or a viewer, or
// declines. Nothing else of the room answers to an outsider, and a private
// room answers these routes the way a missing one does, so nobody can probe
// for rooms they were not told about.
//
// The plan, with the defaults taken and their alternatives, is item three of
// docs/group-chat-phase3.md.

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	roomVisibilityPublic = "public"

	roomMaxDescription = 200
	roomMaxRequestNote = 200
	// roomMaxRequests bounds what an owner is asked to go through; an account
	// may wait on roomMaxOwnRequests rooms at once.
	roomMaxRequests    = 50
	roomMaxOwnRequests = 20
	// After a decline the same account waits this long before asking the same
	// room again.
	roomDeclineCooldown = 24 * time.Hour
	roomPublicPage      = 50
)

// roomJoinRequest is one account asking to join a public room. Note is for
// the owner's eyes only: it never enters the room log or the Agent's context,
// so an outsider has no way to put words in front of the Agent.
type roomJoinRequest struct {
	Username string `json:"username"`
	Note     string `json:"note,omitempty"`
	At       int64  `json:"at"`
}

// roomDeclined remembers a decline for the length of the cooldown.
type roomDeclined struct {
	Username string `json:"username"`
	At       int64  `json:"at"`
}

// public reports whether the room is discoverable. Only the exact value
// counts: a record with a value this build does not know reads as private.
func (r roomRecord) public() bool { return r.Visibility == roomVisibilityPublic }

func (r roomRecord) request(username string) (roomJoinRequest, bool) {
	for _, q := range r.Requests {
		if q.Username == username {
			return q, true
		}
	}
	return roomJoinRequest{}, false
}

// declinedAt is when the account was last declined, 0 when that was longer
// ago than the cooldown or never.
func (r roomRecord) declinedAt(username string, now time.Time) int64 {
	for _, d := range r.Declined {
		if d.Username == username && now.Sub(time.UnixMilli(d.At)) < roomDeclineCooldown {
			return d.At
		}
	}
	return 0
}

// dropRequest takes the account's request and decline out of the record.
func (r *roomRecord) dropRequest(username string) {
	kept := r.Requests[:0:0]
	for _, q := range r.Requests {
		if q.Username != username {
			kept = append(kept, q)
		}
	}
	r.Requests = kept
	declined := r.Declined[:0:0]
	for _, d := range r.Declined {
		if d.Username != username {
			declined = append(declined, d)
		}
	}
	r.Declined = declined
}

// pruneDeclined forgets declines older than the cooldown.
func (r *roomRecord) pruneDeclined(now time.Time) {
	kept := r.Declined[:0:0]
	for _, d := range r.Declined {
		if now.Sub(time.UnixMilli(d.At)) < roomDeclineCooldown {
			kept = append(kept, d)
		}
	}
	r.Declined = kept
}

// public lists the discoverable rooms.
func (s *roomStore) public() []roomRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []roomRecord
	for _, rec := range s.rooms {
		if rec.public() {
			out = append(out, rec.clone())
		}
	}
	return out
}

// pendingFor counts the rooms the account is waiting to hear from.
func (s *roomStore) pendingFor(username string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, rec := range s.rooms {
		if _, ok := rec.request(username); ok {
			n++
		}
	}
	return n
}

// cleanRoomLine tidies one line of free text a person wrote about a room: a
// description or the note on a request. Line breaks become spaces; other
// control characters are refused.
func cleanRoomLine(text, what string, max int) (string, error) {
	text = strings.Join(strings.Fields(strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(text)), " ")
	if utf8.RuneCountInString(text) > max {
		return "", fmt.Errorf("%s不能超过 %d 个字", what, max)
	}
	for _, c := range text {
		if c < 0x20 || c == 0x7f {
			return "", fmt.Errorf("%s不能包含控制字符", what)
		}
	}
	return text, nil
}

// roomPublicView is the card an account sees of a public room: what the room
// is, and what the caller is to it. It never carries the conversation, the
// member list or anything else from inside. AgentID and SessionID are filled
// in for those already in the room, who need them to open the conversation,
// and so is AgentName: what the room is made around is the members' to see.
type roomPublicView struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	AgentID     string `json:"agent_id,omitempty"`
	AgentName   string `json:"agent_name,omitempty"`
	Owner       string `json:"owner"`
	Members     int    `json:"members"`
	Max         int    `json:"max"`
	Updated     int64  `json:"updated,omitempty"`
	MyRole      string `json:"my_role,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	// Request is "pending" while the caller's request waits and "declined"
	// through the cooldown after a decline; RetryAt is when it ends.
	Request     string `json:"request,omitempty"`
	RequestedAt int64  `json:"requested_at,omitempty"`
	RetryAt     int64  `json:"retry_at,omitempty"`
}

// roomRequestView is a waiting request as the owner sees it.
type roomRequestView struct {
	Username string `json:"username"`
	Note     string `json:"note,omitempty"`
	At       int64  `json:"at"`
}

// roomDiscoverable reports whether outsiders may see the room: it is public
// and its Agent can still be used. A room whose Agent was taken down has
// nothing to offer a newcomer.
func (s *Server) roomDiscoverable(rec roomRecord) (string, bool) {
	if !rec.public() {
		return "", false
	}
	a, ok := s.mgr.studio.get(rec.AgentID)
	if !ok || a.Status != "ready" {
		return "", false
	}
	return a.Name, true
}

func (s *Server) roomPublicViewFor(rec roomRecord, agentName, me string, now time.Time) roomPublicView {
	v := roomPublicView{
		ID: rec.ID, Title: rec.Title, Description: rec.Description,
		Owner: rec.owner(), Members: len(rec.Members), Max: roomMaxMembers,
	}
	if role := rec.role(me); role != "" {
		// A member opens the room on its first conversation's page, by that
		// conversation's Agent. Nobody else is given its id: for a room made
		// around its owner's own Agent it is the owner's assistant, which only
		// its account and the room reach (reachableAgent), and an Agent id is
		// what every route that takes one answers by. The card does not need
		// it for a room the viewer is not in.
		v.MyRole = role
		v.AgentID, v.SessionID, v.AgentName = rec.AgentID, rec.SessionID, agentName
		return v
	}
	if q, ok := rec.request(me); ok {
		v.Request, v.RequestedAt = "pending", q.At
	} else if at := rec.declinedAt(me, now); at != 0 {
		v.Request, v.RetryAt = "declined", time.UnixMilli(at).Add(roomDeclineCooldown).UnixMilli()
	}
	return v
}

func (s *Server) roomPublicRoutes() {
	s.mux.HandleFunc("GET /api/rooms/public", s.handleRoomPublicList)
	s.mux.HandleFunc("POST /api/rooms/{rid}/requests", s.handleRoomRequest)
	s.mux.HandleFunc("DELETE /api/rooms/{rid}/requests/{username}", s.handleRoomRequestRemove)
	s.mux.HandleFunc("POST /api/rooms/{rid}/requests/{username}/approve", s.handleRoomRequestApprove)
}

// handleRoomPublicList is the discover page: public rooms, most recently
// active first, optionally narrowed by ?q= over what a card shows. ?after=
// continues a listing from the position a previous page returned as next.
func (s *Server) handleRoomPublicList(w http.ResponseWriter, r *http.Request) {
	me, ok := s.roomsEnabled(w, r)
	if !ok {
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	start := 0
	if raw := r.URL.Query().Get("after"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, errors.New("after must be the next value of a previous page"))
			return
		}
		start = n
	}
	updated := map[string]int64{}
	recs := s.rooms.public()
	if len(recs) > 0 {
		if infos, err := s.mgr.List(); err == nil {
			for _, info := range infos {
				updated[info.ID] = info.Updated
			}
		}
	}
	now := time.Now()
	out := make([]roomPublicView, 0, len(recs))
	for _, rec := range recs {
		agentName, ok := s.roomDiscoverable(rec)
		if !ok {
			continue
		}
		// What a card shows: the Agent's name only on a member's card.
		shown := rec.Title + "\n" + rec.Description + "\n" + rec.owner()
		if rec.role(me) != "" {
			shown += "\n" + agentName
		}
		if q != "" && !strings.Contains(strings.ToLower(shown), q) {
			continue
		}
		v := s.roomPublicViewFor(rec, agentName, me, now)
		v.Updated = updated[rec.SessionID]
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Updated != out[j].Updated {
			return out[i].Updated > out[j].Updated
		}
		return out[i].ID < out[j].ID
	})
	reply := map[string]any{}
	if start > len(out) {
		start = len(out)
	}
	page := out[start:]
	if len(page) > roomPublicPage {
		page = page[:roomPublicPage]
		reply["next"] = strconv.Itoa(start + roomPublicPage)
	}
	reply["rooms"] = page
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, reply)
}

// handleRoomRequest files the caller's request to join a public room. A
// private room and a missing one answer alike.
func (s *Server) handleRoomRequest(w http.ResponseWriter, r *http.Request) {
	me, ok := s.roomsEnabled(w, r)
	if !ok {
		return
	}
	rid := r.PathValue("rid")
	rec, found := s.rooms.get(rid)
	if found && rec.role(me) != "" {
		writeErr(w, http.StatusConflict, errors.New("你已经在这个群里"))
		return
	}
	agentName, visible := "", false
	if found {
		agentName, visible = s.roomDiscoverable(rec)
	}
	if !visible {
		writeErr(w, http.StatusNotFound, errRoomNotFound)
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	note, err := cleanRoomLine(body.Note, "申请附言", roomMaxRequestNote)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.rooms.pendingFor(me) >= roomMaxOwnRequests {
		writeErr(w, http.StatusConflict, fmt.Errorf("你同时最多有 %d 个待处理的加入申请，请先等群主处理或撤回一些", roomMaxOwnRequests))
		return
	}
	now := time.Now()
	refused := http.StatusConflict
	next, err := s.rooms.update(rid, func(x *roomRecord) error {
		// Read again under the store's lock: the room may have gone private,
		// filled up, or let this account in since the check above.
		switch {
		case !x.public():
			refused = http.StatusNotFound
			return errRoomNotFound
		case x.role(me) != "":
			return errors.New("你已经在这个群里")
		case len(x.Members) >= roomMaxMembers:
			return fmt.Errorf("这个群已满（最多 %d 人）", roomMaxMembers)
		}
		if _, waiting := x.request(me); waiting {
			return errors.New("你已经申请过了，等群主处理")
		}
		if at := x.declinedAt(me, now); at != 0 {
			retry := time.UnixMilli(at).Add(roomDeclineCooldown)
			return fmt.Errorf("群主没有通过你上一次的申请，%s 之后可以再申请", retry.Format("1 月 2 日 15:04"))
		}
		if len(x.Requests) >= roomMaxRequests {
			return errors.New("这个群待处理的申请太多，请晚些再试")
		}
		x.pruneDeclined(now)
		x.Requests = append(x.Requests, roomJoinRequest{Username: me, Note: note, At: now.UnixMilli()})
		return nil
	})
	if err != nil {
		writeErr(w, refused, err)
		return
	}
	// No event goes to the room's stream: who asks to join is the owner's to
	// know, and the owner's page learns it from the activity poll. The ledger
	// keeps that they asked, not the note.
	s.auditRoom(next, RoomAuditEntry{Kind: roomAuditJoinRequested, Actor: me})
	s.nudgeUser(next.owner(), next, nudgeRequest)
	writeJSON(w, http.StatusCreated, map[string]any{"room": s.roomPublicViewFor(next, agentName, me, now)})
}

// handleRoomRequestRemove takes a request away: the person who made it
// withdraws it, or the owner declines it. Only a decline starts the cooldown.
func (s *Server) handleRoomRequestRemove(w http.ResponseWriter, r *http.Request) {
	me, ok := s.roomsEnabled(w, r)
	if !ok {
		return
	}
	rid, target := r.PathValue("rid"), r.PathValue("username")
	rec, found := s.rooms.get(rid)
	if target == me {
		// Withdrawing: the room is known to the caller only through their own
		// request, so without one it does not exist for them.
		if _, waiting := rec.request(me); !found || !waiting {
			writeErr(w, http.StatusNotFound, errRoomNotFound)
			return
		}
		if _, err := s.rooms.update(rid, func(x *roomRecord) error {
			x.dropRequest(me)
			return nil
		}); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		s.auditRoom(rec, RoomAuditEntry{Kind: roomAuditJoinWithdrawn, Actor: me})
		s.nudgeUser(rec.owner(), rec, nudgeRequest)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !found || rec.role(me) == "" {
		writeErr(w, http.StatusNotFound, errRoomNotFound)
		return
	}
	if rec.role(me) != roomRoleOwner {
		writeErr(w, http.StatusForbidden, errors.New("只有群主可以处理加入申请"))
		return
	}
	now := time.Now()
	next, err := s.rooms.update(rid, func(x *roomRecord) error {
		if x.role(me) != roomRoleOwner {
			return errors.New("只有群主可以处理加入申请")
		}
		if _, waiting := x.request(target); !waiting {
			return errRoomRequestGone
		}
		x.dropRequest(target)
		x.pruneDeclined(now)
		x.Declined = append(x.Declined, roomDeclined{Username: target, At: now.UnixMilli()})
		return nil
	})
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errRoomRequestGone) {
			status = http.StatusNotFound
		}
		writeErr(w, status, err)
		return
	}
	s.auditRoom(next, RoomAuditEntry{Kind: roomAuditJoinDeclined, Actor: me, Subject: target})
	s.nudgeUser(target, next, nudgeAnswer)
	writeJSON(w, http.StatusOK, map[string]any{"room": s.roomViewFor(next, me)})
}

var errRoomRequestGone = errors.New("这条申请已经不在了，可能已被撤回")

// handleRoomRequestApprove lets the requester in, as a member or a viewer.
// From then on they read the whole conversation, like anyone the owner adds.
func (s *Server) handleRoomRequestApprove(w http.ResponseWriter, r *http.Request) {
	rec, me, ok := s.roomForCaller(w, r)
	if !ok {
		return
	}
	if rec.role(me) != roomRoleOwner {
		writeErr(w, http.StatusForbidden, errors.New("只有群主可以处理加入申请"))
		return
	}
	target := r.PathValue("username")
	var body struct {
		Role string `json:"role"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// Everyone in a room is a member: an older page approving as a viewer
	// gets a member.
	role := roomRoleMember
	if body.Role != "" && body.Role != roomRoleMember && body.Role != roomRoleViewer {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("不能以 %q 的身份加入", body.Role))
		return
	}
	known := s.auth.hasUser(target)
	next, err := s.rooms.update(rec.ID, func(x *roomRecord) error {
		if x.role(me) != roomRoleOwner {
			return errors.New("只有群主可以处理加入申请")
		}
		if _, waiting := x.request(target); !waiting {
			return errRoomRequestGone
		}
		if !known || x.role(target) != "" {
			// The account is gone, or got in another way: nothing to approve.
			x.dropRequest(target)
			return nil
		}
		if len(x.Members) >= roomMaxMembers {
			return fmt.Errorf("一个群聊最多 %d 人", roomMaxMembers)
		}
		x.dropRequest(target)
		x.Members = append(x.Members, roomMember{Username: target, Role: role, AddedBy: me, AddedAt: time.Now().UnixMilli()})
		return nil
	})
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errRoomRequestGone) {
			status = http.StatusNotFound
		}
		writeErr(w, status, err)
		return
	}
	if !known {
		writeErr(w, http.StatusNotFound, fmt.Errorf("账号 %q 已不存在，申请已清除", target))
		return
	}
	if next.role(target) == role && rec.role(target) == "" {
		s.publishRoomChange(next, me, "join_approved", target)
		// They bring their own Agent (room_member_agents.go).
		next = s.ensureMemberAgents(next)
	}
	writeJSON(w, http.StatusOK, map[string]any{"room": s.roomViewFor(next, me)})
}
