package web

// Searching what members said to each other in their rooms.
//
// Chat lines live in each room's log beside its transcript, not in the
// transcript the session index covers, so they need their own search. It is
// a plain scan of the logs of the rooms the caller is in: a room holds at most
// a few thousand lines, and a team has a handful of rooms. A full-text index
// is the next step if that stops being true.
//
// The plan, with the defaults taken and their alternatives, is item two of
// docs/group-chat-phase4.md.

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	roomSearchLimit    = 20
	roomSearchMaxTerms = 8
	roomSnippetRunes   = 120
)

// roomSearchHit is one chat line that matched, with where it was said.
type roomSearchHit struct {
	RoomID    string `json:"room_id"`
	SessionID string `json:"session_id"`
	AgentID   string `json:"agent_id"`
	Title     string `json:"title"`
	Seq       int64  `json:"seq"`
	TS        int64  `json:"ts"`
	Author    string `json:"author"`
	// Snippet is the part of the line around the first match.
	Snippet string `json:"snippet,omitempty"`
	// Files are the names of the files the line carries.
	Files []string `json:"files,omitempty"`
}

// handleRoomSearch answers GET /api/rooms/search?q=&agent_id=&limit=: chat
// lines in the caller's rooms holding every whitespace-separated term of q,
// in their text or their files' names, newest first. agent_id narrows it to
// the rooms of one Agent, the way that Agent's page lists conversations.
// Recalled lines, system lines and the Agent's answers are not searched.
func (s *Server) handleRoomSearch(w http.ResponseWriter, r *http.Request) {
	me, ok := s.roomsEnabled(w, r)
	if !ok {
		return
	}
	terms := strings.Fields(strings.ToLower(r.URL.Query().Get("q")))
	if len(terms) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("missing q"))
		return
	}
	if len(terms) > roomSearchMaxTerms {
		terms = terms[:roomSearchMaxTerms]
	}
	limit := roomSearchLimit
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 50 {
		limit = n
	}
	agent := r.URL.Query().Get("agent_id")
	hits := []roomSearchHit{}
	for _, rec := range s.rooms.forUser(me) {
		if agent != "" && rec.AgentID != agent {
			continue
		}
		for _, e := range s.roomEntries(rec.SessionID) {
			if e.Kind != roomKindChat || e.Recalled {
				continue
			}
			names := make([]string, 0, len(e.Files))
			for _, f := range e.Files {
				names = append(names, f.Name)
			}
			hay := strings.ToLower(e.Text + "\n" + strings.Join(names, "\n"))
			if !hasAllTerms(hay, terms) {
				continue
			}
			hit := roomSearchHit{
				RoomID: rec.ID, SessionID: rec.SessionID, AgentID: rec.AgentID, Title: rec.Title,
				Seq: e.Seq, TS: e.TS, Snippet: roomSnippet(e.Text, terms), Files: names,
			}
			if e.Author != nil {
				hit.Author = e.Author.Name
			}
			hits = append(hits, hit)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].TS > hits[j].TS })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"hits": hits, "q": r.URL.Query().Get("q")})
}

func hasAllTerms(hay string, terms []string) bool {
	for _, t := range terms {
		if !strings.Contains(hay, t) {
			return false
		}
	}
	return true
}

// roomSnippet is up to roomSnippetRunes of text around the first term found
// in it, on one line, marked with an ellipsis where it was cut.
func roomSnippet(text string, terms []string) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) <= roomSnippetRunes {
		return text
	}
	lower := strings.ToLower(text)
	at := -1
	for _, t := range terms {
		if i := strings.Index(lower, t); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	// A byte offset in the lowered text is close enough to the same place in
	// the original to centre the window on; ToLower keeps most widths.
	start := 0
	if at > 0 {
		start = utf8.RuneCountInString(lower[:at]) - roomSnippetRunes/3
	}
	if start < 0 {
		start = 0
	}
	if start > len(runes)-roomSnippetRunes {
		start = len(runes) - roomSnippetRunes
	}
	out := string(runes[start : start+roomSnippetRunes])
	if start > 0 {
		out = "…" + out
	}
	if start+roomSnippetRunes < len(runes) {
		out += "…"
	}
	return out
}
