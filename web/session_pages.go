package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// The account-wide list in pages (GET /api/sessions?limit=&cursor=).
//
// Who asks: the Agents page, for its "recent conversations" across Agents (a
// first page of a few dozen), and scripts and other programs. No
// conversation page does: each is an Agent's, whose own list (GET
// /api/apps/{aid}/sessions) gives all of the caller's conversations with
// that Agent at once and has no pages.
//
// A row of a page also says which Agent the conversation is with
// (sessionAgents), which a list across Agents needs to name the Agent and to
// open the conversation on that Agent's page.
//
// A request that names neither limit nor cursor is answered as it always was
// (handleListSessions), so nothing that asked before sees a change; with
// accounts that answer stops at the 200 conversations whose catalog rows are
// the newest. With either, the answer is one page of the caller's
// conversations, most recently active first, and "next" when older ones
// remain, down to the oldest:
//
//   - The first page (no cursor) carries every pinned conversation however
//     old, then the newest limit of the rest, then the group conversations of
//     the caller's rooms (there are few).
//   - A later page (cursor = the "next" of the page before) carries the next
//     limit of the rest and nothing else.
//
// Every page is ordered and cut among the caller's own conversations alone:
// whose they are is asked first (everyOwnedSet, one catalog query), then the
// order, then the cut. Cut first and filtered after, other accounts'
// conversations would take places in a page.
//
// The cursor is a place in that order, the last row's time of last activity
// and its id, signed for the caller it was given to. The place is not looked
// up: a conversation deleted between two pages does not break the next one,
// and one made after page one stays right when conversations are started
// meanwhile, since they are newer than the place it names, so the next page
// neither repeats a row nor skips one. The signature is what makes a cursor
// "one this list gave": changed anywhere, or given to another account, it is
// refused (400) like any text that is not a cursor. Nothing is lost if it
// were not, every page being cut from the caller's own conversations, but a
// place nobody was given is not a request this list has to make sense of.
// The key lives as long as the process: after a restart a cursor is refused,
// and whoever was paging starts again from the first page.

const (
	// defaultSessionPage is what a cursor without a limit gets.
	defaultSessionPage = 200
	// maxSessionPage bounds one answer.
	maxSessionPage = 1000
	// maxSessionCursor bounds what is decoded: a time and an id fit in far less.
	maxSessionCursor = 256
)

// sessionCursor is a place in the list's order: after the row last active at
// this time with this id.
type sessionCursor struct {
	at int64
	id string
}

// sessionCursorKey signs cursors for the life of the process.
var sessionCursorKey = sync.OnceValue(func() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // never fails; a zero key would only make cursors forgeable, which opens nothing
	return key
})

func (c sessionCursor) place() string { return strconv.FormatInt(c.at, 10) + "." + c.id }

// seal signs the place for one caller: owner is their scope's key, "" on a
// server without accounts.
func (c sessionCursor) seal(owner string) []byte {
	mac := hmac.New(sha256.New, sessionCursorKey())
	mac.Write([]byte(owner))
	mac.Write([]byte{0})
	mac.Write([]byte(c.place()))
	return mac.Sum(nil)[:12]
}

// encode is the cursor as the page carries it: the place and its seal, each
// in URL-safe base64.
func (c sessionCursor) encode(owner string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(c.place())) + "." + base64.RawURLEncoding.EncodeToString(c.seal(owner))
}

// parseSessionCursor reads a cursor this list gave to this caller. Anything
// else is refused: text of another form, a cursor changed anywhere, one given
// to another account, one from before the server restarted. The check never
// asks whether such a conversation exists or whose it is.
func parseSessionCursor(raw, owner string) (sessionCursor, bool) {
	if raw == "" || len(raw) > maxSessionCursor {
		return sessionCursor{}, false
	}
	placePart, sealPart, ok := strings.Cut(raw, ".")
	if !ok {
		return sessionCursor{}, false
	}
	place, err := base64.RawURLEncoding.DecodeString(placePart)
	if err != nil {
		return sessionCursor{}, false
	}
	seal, err := base64.RawURLEncoding.DecodeString(sealPart)
	if err != nil {
		return sessionCursor{}, false
	}
	at, id, ok := strings.Cut(string(place), ".")
	if !ok || !validID(id) {
		return sessionCursor{}, false
	}
	n, err := strconv.ParseInt(at, 10, 64)
	if err != nil || n < 0 {
		return sessionCursor{}, false
	}
	c := sessionCursor{at: n, id: id}
	if !hmac.Equal(seal, c.seal(owner)) {
		return sessionCursor{}, false
	}
	// One spelling per cursor: the seal covers the place as we write it, so
	// "+5" for a time or padded base64 is refused too.
	if c.encode(owner) != raw {
		return sessionCursor{}, false
	}
	return c, true
}

// cursorOwner is the caller a cursor is signed for: their scope, "" on a
// server without accounts.
func (s *Server) cursorOwner(r *http.Request) string {
	scope, ok := s.ownerScope(r)
	if !ok {
		return ""
	}
	return strings.Join([]string{scope.AppID, scope.TenantID, scope.SubjectID, scope.ProjectID}, "\x00")
}

// lastActiveAt is when a row was last active, as a conversation page's
// sidebar reads it: the transcript's last change, else its creation.
func lastActiveAt(row sessionSummary) int64 {
	if row.Updated != 0 {
		return row.Updated
	}
	return row.Created
}

// activeBefore is the list's order: most recently active first, the id
// breaking a tie so the order is total and a cursor names one place in it.
func activeBefore(a, b sessionSummary) bool {
	if x, y := lastActiveAt(a), lastActiveAt(b); x != y {
		return x > y
	}
	return a.ID > b.ID
}

// follows reports whether row comes after the cursor's place.
func (c sessionCursor) follows(row sessionSummary) bool {
	if at := lastActiveAt(row); at != c.at {
		return at < c.at
	}
	return row.ID < c.id
}

// sessionPageRow is a row of a page: the conversation, and which Agent it is
// with (sessionAgents).
type sessionPageRow struct {
	sessionSummary
	AgentID   string               `json:"agent_id,omitempty"`
	Assistant *studioAssistantRole `json:"assistant,omitempty"`
}

// sessionAgents answers, for one request, which Agent a conversation is with,
// for a reader that lists across Agents (the Agents page's recent
// conversations and its search): the Agent's id when the caller reaches that
// Agent (reachableAgent: its page would open for them), and the mark of that
// Agent's assistant window so readers can distinguish it from the Agent's
// sessions. It leaves out the Agent id for unbound conversations, unreachable
// Agents (draft or deleted), and the account assistant, which has its own
// entry point. Each Agent is asked about once.
func (s *Server) sessionAgents(r *http.Request) func(sid string) (string, *studioAssistantRole) {
	reached := map[string]bool{}
	return func(sid string) (string, *studioAssistantRole) {
		b, bound := s.mgr.studio.binding(sid)
		if !bound {
			return "", nil
		}
		id := b.Agent.ID
		ok, asked := reached[id]
		if !asked {
			_, ok = s.reachableAgent(r, id)
			ok = ok && !s.mgr.studio.isSuper(id)
			reached[id] = ok
		}
		if !ok {
			return "", nil
		}
		if b.Assistant != nil && b.Assistant.Role == assistantRoleRouter {
			return id, b.Assistant
		}
		return id, nil
	}
}

type sessionPage struct {
	rows []sessionSummary
	// next is the place the following page starts after, nil when this one
	// reached the oldest conversation.
	next *sessionCursor
}

// pageSessions cuts one page out of all, the caller's conversations and no
// one else's. See the top of this file for what a page carries.
func pageSessions(all []sessionSummary, limit int, after *sessionCursor) sessionPage {
	var pinned, rooms, rest []sessionSummary
	for _, row := range all {
		switch {
		case row.Room != nil:
			rooms = append(rooms, row)
		case row.Pinned:
			pinned = append(pinned, row)
		default:
			rest = append(rest, row)
		}
	}
	sort.SliceStable(rest, func(i, j int) bool { return activeBefore(rest[i], rest[j]) })
	start := 0
	if after != nil {
		start = sort.Search(len(rest), func(i int) bool { return after.follows(rest[i]) })
	}
	end := min(start+limit, len(rest))

	var page sessionPage
	if end < len(rest) && end > start {
		last := rest[end-1]
		page.next = &sessionCursor{at: lastActiveAt(last), id: last.ID}
	}
	if after != nil {
		page.rows = append(page.rows, rest[start:end]...)
		return page
	}
	sort.SliceStable(pinned, func(i, j int) bool { return activeBefore(pinned[i], pinned[j]) })
	sort.SliceStable(rooms, func(i, j int) bool {
		if rooms[i].Pinned != rooms[j].Pinned {
			return rooms[i].Pinned
		}
		return activeBefore(rooms[i], rooms[j])
	})
	page.rows = make([]sessionSummary, 0, len(pinned)+end+len(rooms))
	page.rows = append(page.rows, pinned...)
	page.rows = append(page.rows, rest[:end]...)
	page.rows = append(page.rows, rooms...)
	return page
}

// listSessionPage answers GET /api/sessions when it names a limit or a cursor.
func (s *Server) listSessionPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := defaultSessionPage
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > maxSessionPage {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("limit must be a number from 1 to %d", maxSessionPage))
			return
		}
		limit = n
	}
	owner := s.cursorOwner(r)
	var after *sessionCursor
	if q.Has("cursor") {
		c, ok := parseSessionCursor(q.Get("cursor"), owner)
		if !ok {
			writeErr(w, http.StatusBadRequest, errors.New("cursor is not one this list gave"))
			return
		}
		after = &c
	}
	// Whose conversations first; the order and the cut come after, among
	// those alone (nil without accounts: every conversation is the caller's).
	list, err := s.mgr.ListWithin(s.everyOwnedSet(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	rows := make([]sessionSummary, 0, len(list))
	for _, info := range list {
		row := s.mgr.resumeRow(info)
		// Before the cut: a group conversation's pin is the member's own.
		row.Room = s.roomRow(r, &row.Info)
		rows = append(rows, row)
	}
	page := pageSessions(rows, limit, after)
	if page.rows == nil {
		page.rows = []sessionSummary{}
	}
	busy := s.mgr.BusyIDs()
	liveTitles := s.mgr.LiveTitles()
	agentOf := s.sessionAgents(r)
	out := map[string]any{"cwd": s.mgr.Cwd()}
	listed := make([]sessionPageRow, len(page.rows))
	for i, row := range page.rows {
		// As in the unpaged list: a title still empty on disk takes the live one.
		if row.Title == "" {
			row.Title = liveTitles[row.ID]
		}
		s.withRunState(&row, busy)
		withoutServerPath(&row.Info)
		listed[i] = sessionPageRow{sessionSummary: row}
		listed[i].AgentID, listed[i].Assistant = agentOf(row.ID)
	}
	out["sessions"] = listed
	if page.next != nil {
		out["next"] = page.next.encode(owner)
	}
	writeJSON(w, http.StatusOK, out)
}
