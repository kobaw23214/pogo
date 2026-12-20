package web

// Shared answers: the "share this answer" action on an exchange.
//
// A share is a snapshot, not a window. Creating one copies the question and
// the whole exchange — every turn's text, the tool calls and their results —
// out of the transcript into a small store; the link then serves that copy
// forever after, independent of the session — the conversation can continue,
// be renamed, even be deleted, and the page the recipient opened still says
// what it said when it was sent. Sharing a live view would instead mean the
// recipient's page silently changing, and the sharer having no real notion of
// what they had published.
//
// Access: the page is /share/{id} — a non-/api path, so it is public the way
// the SPA shell is (content, not operations). The data endpoint
// GET /api/share/{id} is the one API path exempted from the token gate for GET
// only — withToken holds that exemption. Creation stays token-gated:
// publishing is the owner's act.
//
// Taking a share back is the owner's act too. GET /api/sessions/{sid}/shares
// lists the conversation's shares and DELETE /api/sessions/{sid}/shares/{id}
// removes one, for whoever may create them there (the conversation's owner;
// a group conversation's owner, not its members). A share taken back answers
// exactly as an id that never existed. Deleting the conversation takes its
// shares (Manager.afterSessionDelete), and deleting an account takes the
// shares it made (removeAccountShares).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
)

// shareLimits bound the store. The text cap mirrors what a transcript can
// honestly hold (answers are already tail-truncated at the tool layer; this
// catches a pathological one before it lands in a file read on every view).
// The snap cap bounds the whole timeline projection — messages plus tool
// results — that a share carries so the public page can render the work
// behind the answer. The count cap keeps shares.json from growing without
// bound on a server whose operator never looks at it — oldest out, the way a
// ring does it.
const (
	shareMaxText  = 2 << 20 // 2 MiB per question or answer
	shareMaxSnap  = 8 << 20 // 8 MiB for the exchange's messages + results
	shareMaxCount = 1000
)

// shareEntry is one published answer, in shares.json and on the wire. The
// same shape serves both so the dialog that creates a share and the page that
// renders it cannot disagree about fields.
type shareEntry struct {
	ID        string `json:"id"`
	Title     string `json:"title,omitempty"`
	Model     string `json:"model,omitempty"`
	CreatedAt int64  `json:"created_at"`
	// SessionID is provenance for the owner ("which session was this from"),
	// kept in shares.json and not sent (handleShareView); the snapshot itself
	// never reads the session again.
	SessionID string `json:"session_id,omitempty"`
	Question  string `json:"question,omitempty"`
	Answer    string `json:"answer"`
	// Messages and Results are the exchange's timeline projection — the same
	// shape the session view and the subagent sheet render from — so the
	// public page shows the exchange exactly as the owner saw it: the work
	// log folded behind the conclusion, not just the answer's bare text.
	// Absent on shares created before the snapshot carried them; the page
	// falls back to the question/answer layout for those.
	Messages []Message             `json:"messages,omitempty"`
	Results  map[string]ToolResult `json:"results,omitempty"`
	// CreatedBy is the account that made the share, so that deleting the
	// account takes it. Kept in shares.json, never sent: handleShareView
	// blanks it. Empty outside multi-user mode and on older shares.
	CreatedBy string `json:"created_by,omitempty"`
}

// shareStore is the shares.json persistence: a mutex, a path, the entries.
// Empty path means in-memory only (tests), same contract as the panel store.
type shareStore struct {
	mu      sync.RWMutex
	path    string
	entries map[string]shareEntry
	order   []string // creation order, for the size cap's eviction
}

func newShareStore(path string) (*shareStore, error) {
	s := &shareStore{path: path, entries: map[string]shareEntry{}}
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, err
	}
	if err := json.Unmarshal(raw, &s.entries); err != nil {
		return nil, err
	}
	for id, e := range s.entries {
		if e.ID == "" {
			e.ID = id
			s.entries[id] = e
		}
		s.order = append(s.order, id)
	}
	// File order is map iteration order, not creation order; sort by timestamp
	// so the eviction below removes the oldest share, not a random one.
	sort.SliceStable(s.order, func(i, j int) bool {
		return s.entries[s.order[i]].CreatedAt < s.entries[s.order[j]].CreatedAt
	})
	return s, nil
}

// save writes the store atomically (tmp + rename), the users.json pattern.
func (s *shareStore) save() error {
	if s.path == "" {
		return nil
	}
	b, err := json.MarshalIndent(s.entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *shareStore) get(id string) (shareEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entries[id]
	return e, ok
}

func (s *shareStore) removeSessions(ids []string) error {
	remove := make(map[string]bool, len(ids))
	for _, id := range ids {
		remove[id] = true
	}
	return s.removeWhere(func(e shareEntry) bool { return remove[e.SessionID] })
}

// removeWhere removes the entries drop picks. drop runs outside the lock
// (it may ask the catalog), on a copy of the entries.
func (s *shareStore) removeWhere(drop func(shareEntry) bool) error {
	s.mu.RLock()
	all := make([]shareEntry, 0, len(s.entries))
	for _, e := range s.entries {
		all = append(all, e)
	}
	s.mu.RUnlock()
	var gone []string
	for _, e := range all {
		if drop(e) {
			gone = append(gone, e.ID)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range gone {
		delete(s.entries, id)
	}
	s.compactOrderLocked()
	return s.save()
}

func (s *shareStore) compactOrderLocked() {
	order := s.order[:0]
	for _, id := range s.order {
		if _, ok := s.entries[id]; ok {
			order = append(order, id)
		}
	}
	s.order = order
}

// forSession lists sid's shares, newest first.
func (s *shareStore) forSession(sid string) []shareEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []shareEntry
	for i := len(s.order) - 1; i >= 0; i-- {
		if e, ok := s.entries[s.order[i]]; ok && e.SessionID == sid {
			out = append(out, e)
		}
	}
	return out
}

// revoke removes share id when it is one of sid's. A store that cannot be
// written keeps the share: the owner is told it was not taken back.
func (s *shareStore) revoke(sid, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok || e.SessionID != sid {
		return false, nil
	}
	delete(s.entries, id)
	if err := s.save(); err != nil {
		s.entries[id] = e
		return false, err
	}
	s.compactOrderLocked()
	return true, nil
}

// put stores an entry and persists, evicting past the count cap.
func (s *shareStore) put(e shareEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.entries[e.ID]; !exists {
		s.order = append(s.order, e.ID)
	}
	s.entries[e.ID] = e
	for len(s.order) > shareMaxCount {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.entries, oldest)
	}
	return s.save()
}

// handleShareCreate snapshots one exchange out of a session. The client sends
// the question's timeline id — the hub's u<N>, the same id a rewind targets —
// and the ordinal mapping locates the records: the hub counts visible user
// messages, the store counts them by the same rule (Store.ExchangeSpan), so
// what gets published is exactly the exchange the sharer saw, all its turns'
// texts included, without the server re-implementing the exchange fold.
func (s *Server) handleShareCreate(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	if s.rejectBackgroundTaskWrite(w, sess.ID) {
		return
	}
	// A group conversation's exchanges hold other members' words; publishing
	// them is the owner's call.
	if s.roomRefuses(w, r, sess.ID, "分享对话", roomRoleOwner) {
		return
	}
	var body struct {
		MessageID string `json:"message_id"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.MessageID == "" {
		writeErr(w, http.StatusBadRequest, errors.New("message_id is required"))
		return
	}

	k, ok := sess.hub.UserMessageOrdinal(body.MessageID)
	if !ok {
		writeErr(w, http.StatusNotFound, errors.New("message not found on the current branch"))
		return
	}
	sess.mu.Lock()
	question, answer, found := sess.store.ExchangeSpan(k)
	span, _ := sess.store.ExchangeMessages(k)
	sess.mu.Unlock()
	if !found {
		// The hub and the store count by the same rule, so a miss here is drift
		// between the two, not user error — but the answer is the same either
		// way: no snapshot.
		writeErr(w, http.StatusNotFound, errors.New("message not found on the current branch"))
		return
	}
	if answer == "" {
		writeErr(w, http.StatusBadRequest, errors.New("that exchange has no answer text to share"))
		return
	}
	// The nil-safe redactor still removes path capabilities when the optional
	// runtime is disabled; a public share must not depend on its current flag.
	question = s.redactSharedAddresses(question)
	answer = s.redactSharedAddresses(answer)
	if len(answer) > shareMaxText || len(question) > shareMaxText {
		writeErr(w, http.StatusRequestEntityTooLarge,
			errors.New("answer or question exceeds the share size cap"))
		return
	}

	// Attachments on the question are references into the owner's workspace,
	// which an anonymous reader can neither open nor make sense of — the text
	// is the question. Strip them before the projection, not after, so the
	// folded view never shows a card that goes nowhere. Fresh slice: the span
	// shares its block backing arrays with the store.
	q := span[0].Message
	var textOnly []llm.Block
	for _, b := range q.Content {
		if b.Type == llm.BlockText {
			textOnly = append(textOnly, b)
		}
	}
	span[0].Message.Content = textOnly

	// Run the span through a fresh hub so the snapshot speaks exactly the
	// session view's dialect: message ids, the results keyed by call id, the
	// works. The page then renders with the same components, and the two can
	// never drift apart over what a turn looks like.
	proj := NewHub()
	proj.Seed(span)
	snap := proj.Snapshot()
	// A share shows what was asked and answered. Which model answered, how
	// long each call took and what it was billed is the owner's bookkeeping.
	for i := range snap.Messages {
		snap.Messages[i].Call = nil
	}

	packed, err := json.Marshal(struct {
		M []Message             `json:"m"`
		R map[string]ToolResult `json:"r"`
	}{snap.Messages, snap.Results})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Keep the existing input bound before decoding the snapshot for redaction.
	if len(packed) > shareMaxSnap {
		writeErr(w, http.StatusRequestEntityTooLarge, errors.New("the exchange's timeline exceeds the share size cap"))
		return
	}
	{
		clean, err := redactSharedServiceSnapshot(packed, s.redactSharedAddresses)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if !bytes.Equal(clean, packed) {
			var restored struct {
				M []Message             `json:"m"`
				R map[string]ToolResult `json:"r"`
			}
			decoder := json.NewDecoder(bytes.NewReader(clean))
			decoder.UseNumber()
			if err := decoder.Decode(&restored); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			packed, snap.Messages, snap.Results = clean, restored.M, restored.R
		}
	}
	if len(packed) > shareMaxSnap {
		writeErr(w, http.StatusRequestEntityTooLarge,
			errors.New("the exchange's timeline exceeds the share size cap"))
		return
	}

	id := sess.ID
	var title, model string
	if list, err := s.mgr.List(); err == nil {
		for _, info := range list {
			if info.ID == id {
				title, model = info.Title, info.Model
				break
			}
		}
	}

	entry := shareEntry{
		ID:        randomID(16),
		Title:     title,
		Model:     model,
		CreatedAt: time.Now().UnixMilli(),
		SessionID: id,
		Question:  question,
		Answer:    answer,
		Messages:  snap.Messages,
		Results:   snap.Results,
	}
	entry.Title = s.redactSharedAddresses(entry.Title)
	entry.CreatedBy = callerName(r)
	if err := s.shares.put(entry); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         entry.ID,
		"url":        "/share/" + entry.ID,
		"created_at": entry.CreatedAt,
	})
}

// handleShareView serves one snapshot. Public: withToken exempts GETs under
// /api/share/ — this handler answers nothing else, so the exemption's reach
// is this page's data and nothing more.
func (s *Server) handleShareView(w http.ResponseWriter, r *http.Request) {
	e, ok := s.shares.get(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	// Who made it and which conversation it came from are the owner's
	// bookkeeping; the page renders neither.
	e.CreatedBy, e.SessionID = "", ""
	writeJSON(w, http.StatusOK, e)
}

// shareManager resolves the conversation whose shares the caller manages:
// the same door as creating one there.
func (s *Server) shareManager(w http.ResponseWriter, r *http.Request) (*Session, bool) {
	sess, ok := s.session(w, r)
	if !ok {
		return nil, false
	}
	if s.roomRefuses(w, r, sess.ID, "管理分享", roomRoleOwner) {
		return nil, false
	}
	return sess, true
}

// shareQuestionPreview is how much of a share's question the list carries:
// enough to tell the conversation's shares apart.
const shareQuestionPreview = 200

// handleShareList answers GET /api/sessions/{sid}/shares: the conversation's
// shares, newest first, as {shares: [{id, url, created_at, question}]}, the
// question cut to its first shareQuestionPreview characters.
func (s *Server) handleShareList(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.shareManager(w, r)
	if !ok {
		return
	}
	type listed struct {
		ID        string `json:"id"`
		URL       string `json:"url"`
		CreatedAt int64  `json:"created_at"`
		Question  string `json:"question,omitempty"`
	}
	out := []listed{}
	for _, e := range s.shares.forSession(sess.ID) {
		q := []rune(e.Question)
		if len(q) > shareQuestionPreview {
			q = q[:shareQuestionPreview]
		}
		out = append(out, listed{ID: e.ID, URL: "/share/" + e.ID, CreatedAt: e.CreatedAt, Question: string(q)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": out})
}

// handleShareRevoke answers DELETE /api/sessions/{sid}/shares/{id}: {ok: true}
// once the share is gone, 404 for an id that is not one of this
// conversation's shares (taken back already, another conversation's, or
// none at all).
func (s *Server) handleShareRevoke(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.shareManager(w, r)
	if !ok {
		return
	}
	gone, err := s.shares.revoke(sess.ID, r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if !gone {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// removeAccountShares takes the shares an account made when the account is
// deleted. A share made before its maker was recorded goes when its
// conversation is the account's, or is a group conversation the account
// owns (asked before the room passes to another member).
func (s *Server) removeAccountShares(username string) {
	scope := identity.LocalScope(username)
	err := s.shares.removeWhere(func(e shareEntry) bool {
		if e.CreatedBy != "" {
			return e.CreatedBy == username
		}
		if s.mgr.cfg.Catalog != nil {
			if rec, err := s.mgr.cfg.Catalog.OwnerOf(context.Background(), e.SessionID); err == nil && rec.Scope == scope {
				return true
			}
		}
		room, ok := s.roomOf(e.SessionID)
		return ok && room.owner() == username
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "shares: remove deleted account %q's shares: %v\n", username, err)
	}
}
