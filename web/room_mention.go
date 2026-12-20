package web

// Who may hand a member's own Agent work in a room (docs/super-agent-design.md
// §16). Every member's own Agent ("<name>的Agent") takes requests from every
// member by default; its member can keep it to themself, or to themself and
// the members they name. The member sets it for themself in the room's
// settings, and the room is told.
//
// The host holds it where a message becomes work for an Agent
// (handleMessage), so a page that still offers the Agent, or an @ typed by
// hand, is refused all the same. The member's own requests always go through.

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
)

const (
	agentMentionAll  = "all"
	agentMentionSelf = "self"
	agentMentionSome = "some"

	// roomAgentMentionAllowMax bounds the names a member can allow.
	roomAgentMentionAllowMax = 200
)

// agentMention is the member's setting, "all" when unset.
func (m roomMember) agentMention() string {
	switch m.AgentMention {
	case agentMentionSelf, agentMentionSome:
		return m.AgentMention
	}
	return agentMentionAll
}

// mayAsk reports whether sender may hand work to the room's conversation sid:
// a member's own Agent takes it from whom its member allows; any other Agent
// of the room from every member.
func (r roomRecord) mayAsk(sender, sid string) bool {
	owner := r.memberOfConversation(sid)
	if owner == "" || owner == sender {
		return true
	}
	m, ok := r.member(owner)
	if !ok {
		return true
	}
	switch m.agentMention() {
	case agentMentionSelf:
		return false
	case agentMentionSome:
		return slices.Contains(m.AgentMentionAllow, sender)
	}
	return true
}

// errRoomAgentClosed is the refusal a member reads when the Agent they asked
// is not open to them.
func errRoomAgentClosed(owner string) error {
	return fmt.Errorf("%s 设置了只有部分成员能 @ %s，你不在其中", owner, memberAgentName(owner))
}

// handleRoomMyAgent is PATCH /api/rooms/{rid}/my-agent
// {"mention": "all"|"self"|"some", "allow": [names]}: a member sets who may
// hand their own Agent work in this room.
func (s *Server) handleRoomMyAgent(w http.ResponseWriter, r *http.Request) {
	rec, me, ok := s.roomForCaller(w, r)
	if !ok {
		return
	}
	if role := rec.role(me); role != roomRoleOwner && role != roomRoleMember {
		writeErr(w, http.StatusForbidden, errors.New("只有群成员可以设置自己的 Agent"))
		return
	}
	var body struct {
		Mention string   `json:"mention"`
		Allow   []string `json:"allow"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.Mention != agentMentionAll && body.Mention != agentMentionSelf && body.Mention != agentMentionSome {
		writeErr(w, http.StatusBadRequest, errors.New(`mention must be "all", "self" or "some"`))
		return
	}
	var allow []string
	if body.Mention == agentMentionSome {
		if len(body.Allow) > roomAgentMentionAllowMax {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("最多指定 %d 位成员", roomAgentMentionAllowMax))
			return
		}
		seen := map[string]bool{}
		for _, name := range body.Allow {
			if name == me || seen[name] {
				continue
			}
			if rec.role(name) == "" {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("%s 不是这个群的成员", name))
				return
			}
			seen[name] = true
			allow = append(allow, name)
		}
		sort.Strings(allow)
	}
	before, _ := rec.member(me)
	next, err := s.rooms.update(rec.ID, func(x *roomRecord) error {
		for i := range x.Members {
			if x.Members[i].Username == me {
				x.Members[i].AgentMention, x.Members[i].AgentMentionAllow = "", nil
				if body.Mention != agentMentionAll {
					x.Members[i].AgentMention, x.Members[i].AgentMentionAllow = body.Mention, allow
				}
				return nil
			}
		}
		return ErrNotFound
	})
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// The room is told when who may ask changes: the others' pages refresh
	// what they can @, and the line says why an @ stopped working.
	if body.Mention != before.agentMention() || !slices.Equal(allow, before.AgentMentionAllow) {
		s.publishRoomChange(next, me, "agent_mention_"+body.Mention, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"room": s.roomViewFor(next, me)})
}
