package web

// Per-account activity nudges, pushed instead of polled.
//
// A page learned that something happened in a room it does not have open
// (a new line, a change of members, a request to join, a run starting) by
// polling GET /api/sessions/activity every four seconds. GET /api/me/events
// pushes a nudge the moment it happens: which room, which conversation, what
// kind of thing. It carries no content. A page that gets one asks the same
// endpoints as before, which check who may see what; so the stream adds no
// new way to learn anything, only a sooner reason to ask. Polling stays as
// the fallback, slowed down while the stream is connected.
//
// Nudges are idempotent ("go and look"), so a subscriber that falls behind
// loses some and is none the worse: its buffer is small and sends never
// block the code that published them.
//
// The plan, with the defaults taken and their alternatives, is item four of
// docs/group-chat-phase4.md.
//
// The same stream tells an account about its own conversations (2026-11-15):
// a run starting or ending, a confirmation or a question coming or going, in
// any tab or from a script. While the stream is connected a page polls every
// thirty seconds instead of every four, and the stream said nothing of
// ordinary conversations, so a run started in another tab showed as "正在运行"
// in the sidebar up to thirty seconds late. These nudges go to the owner's
// streams only (keyed by the owner's scope, which is how conversations know
// whose they are), carry the conversation's id and nothing else, and open no
// connection of their own.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/yosukeno/pogo/identity"
)

// What a nudge says happened.
const (
	nudgeLine    = "line"    // a line was added to or recalled from a room's log
	nudgeRun     = "run"     // a run started in a room; or one of the account's own conversations started or stopped running or waiting, or its plan to go on at a time changed
	nudgeRequest = "request" // someone asked to join a room the account owns, or withdrew
	nudgeAnswer  = "answer"  // the account's own request was answered
	nudgeRemoved = "removed" // the account is no longer in a room
	nudgeRenamed = "renamed" // a room's title changed, which no log line records
)

type activityNudge struct {
	Kind      string `json:"kind"`
	What      string `json:"what"`
	RoomID    string `json:"room_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	UnitID    string `json:"unit_id,omitempty"` // of a Web service of the account's
}

type activitySub struct {
	ch chan activityNudge
}

type activityBroker struct {
	mu   sync.Mutex
	subs map[string]map[*activitySub]struct{}
}

// subscribe opens one stream under every key it is to be found by: the
// account's name (rooms name their members) and its owner key (conversations
// know their owner's scope). An empty key is skipped.
func (b *activityBroker) subscribe(keys ...string) (*activitySub, func()) {
	sub := &activitySub{ch: make(chan activityNudge, 32)}
	b.mu.Lock()
	if b.subs == nil {
		b.subs = map[string]map[*activitySub]struct{}{}
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		if b.subs[key] == nil {
			b.subs[key] = map[*activitySub]struct{}{}
		}
		b.subs[key][sub] = struct{}{}
	}
	b.mu.Unlock()
	return sub, func() {
		b.mu.Lock()
		for _, key := range keys {
			delete(b.subs[key], sub)
			if len(b.subs[key]) == 0 {
				delete(b.subs, key)
			}
		}
		b.mu.Unlock()
	}
}

// has reports whether any stream is open under key.
func (b *activityBroker) has(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs[key]) > 0
}

// activityOwnerKey is the key an account's streams are found by from one of
// its conversations. No account name contains a NUL, so it meets none.
func activityOwnerKey(owner *identity.Scope) string {
	if owner == nil {
		return ""
	}
	return "owner\x00" + sessionResultOwnerKey(owner)
}

// nudgeOwner tells the account a conversation belongs to that it started or
// stopped running or waiting. The manager calls it from the conversation's
// observer (sessionNudgeObserver); with no accounts there is nobody to tell.
func (s *Server) nudgeOwner(owner *identity.Scope, sid, what string) {
	key := activityOwnerKey(owner)
	if key == "" {
		return
	}
	s.activity.publish([]string{key}, activityNudge{Kind: "session", What: what, SessionID: sid})
}

// publish hands n to every open stream of the given accounts, dropping it for
// a stream whose buffer is full.
func (b *activityBroker) publish(users []string, n activityNudge) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, user := range users {
		for sub := range b.subs[user] {
			select {
			case sub.ch <- n:
			default:
			}
		}
	}
}

// nudgeRoom tells everyone in the room holding sid that something of kind
// what happened there. The manager calls it from inside sessions, which know
// their conversation but not their room.
func (s *Server) nudgeRoom(sid, what string) {
	rec, ok := s.roomOf(sid)
	if !ok {
		return
	}
	s.nudgeRoomMembers(rec, what)
}

func (s *Server) nudgeRoomMembers(rec roomRecord, what string) {
	users := make([]string, 0, len(rec.Members))
	for _, m := range rec.Members {
		users = append(users, m.Username)
	}
	s.activity.publish(users, activityNudge{Kind: "room", What: what, RoomID: rec.ID, SessionID: rec.SessionID})
}

// nudgeUser tells one account about a room it may not be in.
func (s *Server) nudgeUser(user string, rec roomRecord, what string) {
	s.activity.publish([]string{user}, activityNudge{Kind: "room", What: what, RoomID: rec.ID, SessionID: rec.SessionID})
}

// handleActivityStream is GET /api/me/events: the caller's nudges, as
// server-sent events, until the client goes away.
func (s *Server) handleActivityStream(w http.ResponseWriter, r *http.Request) {
	me, ok := s.roomsEnabled(w, r)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}
	sub, cancel := s.activity.subscribe(me, activityOwnerKey(s.assistantOwner(r)))
	defer cancel()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// Said at once, so the page knows the stream is up and can slow its poll.
	if _, err := fmt.Fprint(w, "event: ready\ndata: {}\n\n"); err != nil {
		return
	}
	flusher.Flush()
	ping := time.NewTicker(keepalive)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, err := fmt.Fprint(w, ":\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case n := <-sub.ch:
			data, _ := json.Marshal(n)
			if _, err := fmt.Fprintf(w, "event: nudge\ndata: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
