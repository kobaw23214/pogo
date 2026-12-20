package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// Taking back a request to one of a room's Agents. A chat line is taken back
// in the room log (recallRoomMessage); a request lives in the Agent's own
// conversation, with the work and the answer that followed it, so taking it
// back takes all of that back: the run answering it stops, the conversation
// forgets the request and everything after it (Rewind, the conversation only:
// files the run wrote stay where they are), the room gets the usual "<name>
// took a message back" line, and the answer mark that run left in the room log
// is emptied the way a recalled line is.
//
// Only the request's author, within the recall window, and only while nothing
// has been asked of that Agent since: a rewind takes everything after the
// request with it, and another member's later request is not the author's to
// take back.

var (
	errRoomRequestNotNewest = errors.New("这条请求之后已经有人继续问了这个 Agent，不能再撤回")
	errRoomRequestBusy      = errors.New("这个 Agent 还停不下来，稍后再试")
)

// roomRequestStopWait bounds the wait for a stopped run to wind down.
const roomRequestStopWait = 15 * time.Second

// requestForRecall returns the user message with this id and whether it is the
// conversation's newest user message.
func (h *Hub) requestForRecall(id string) (msg Message, newest, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	at := -1
	for i, m := range h.msgs {
		if m.ID == id && m.Role == string(llm.RoleUser) {
			at = i
		}
	}
	if at < 0 {
		return Message{}, false, false
	}
	newest = true
	for _, m := range h.msgs[at+1:] {
		if m.Role == string(llm.RoleUser) {
			newest = false
			break
		}
	}
	return h.msgs[at], newest, true
}

// recallRoomRequest takes back by's own request messageID, as of now. It
// reports the run the request started, empty when none had.
func (s *Session) recallRoomRequest(messageID, by string, now time.Time) (string, error) {
	if s.room == nil {
		return "", ErrNotFound
	}
	msg, newest, ok := s.hub.requestForRecall(messageID)
	if !ok {
		return "", ErrNotFound
	}
	if msg.Author == nil || msg.Author.Name != by || msg.TS == 0 || now.Sub(time.UnixMilli(msg.TS)) > roomRecallWindow {
		return "", errRoomRecallRefused
	}
	if !newest {
		return "", errRoomRequestNotNewest
	}
	// The run answering it, if still going, stops first: a rewind waits for
	// no run.
	if s.Active() {
		s.Cancel()
		deadline := time.Now().Add(roomRequestStopWait)
		for s.Active() {
			if time.Now().After(deadline) {
				return "", errRoomRequestBusy
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if err := s.Rewind(messageID, RewindChat, nil); err != nil {
		if errors.Is(err, ErrRunActive) {
			return "", errRoomRequestBusy
		}
		return "", err
	}
	return msg.RunID, s.recordRequestRecall(msg.Author, msg.RunID)
}

// recordRequestRecall tells the room a request was taken back: the run's
// answer mark is emptied, and the author's recalled line is added.
func (s *Session) recordRequestRecall(author *llm.Author, runID string) error {
	if runID != "" {
		l := s.room
		l.mu.Lock()
		next := append([]RoomLogEntry(nil), l.entries...)
		var emptied []RoomLogEntry
		for i, e := range next {
			if e.Kind == roomKindAnswer && e.RunID == runID && !e.Recalled {
				e.Text, e.ModelOutput, e.Recalled = "", nil, true
				next[i] = e
				emptied = append(emptied, e)
			}
		}
		if len(emptied) > 0 {
			if l.retired {
				l.mu.Unlock()
				return ErrNotFound
			}
			if err := rewriteRoomLog(l.path, next); err != nil {
				l.mu.Unlock()
				return err
			}
			l.entries = next
		}
		hubs := s.roomHubsLocked()
		l.mu.Unlock()
		for i := range emptied {
			for _, h := range hubs {
				h.Publish(Event{Type: EvRoomMessage, RoomEntry: &emptied[i]})
			}
		}
	}
	_, err := s.appendRoomEntry(RoomLogEntry{Kind: roomKindChat, Author: author.Clone(), Recalled: true})
	return err
}

// handleRoomRequestRecall takes back the caller's own request to the Agent
// whose conversation this is (see the top of this file).
func (s *Server) handleRoomRequestRecall(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(w, r)
	if !ok {
		return
	}
	if _, role := s.roomRole(r, sess.ID); role == "" {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	var body struct {
		MessageID string `json:"message_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || body.MessageID == "" {
		writeErr(w, http.StatusBadRequest, errors.New("message_id is required"))
		return
	}
	_, err := sess.recallRoomRequest(body.MessageID, callerName(r), time.Now())
	switch {
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, err)
	case errors.Is(err, errRoomRecallRefused):
		writeErr(w, http.StatusForbidden, err)
	case errors.Is(err, errRoomRequestNotNewest), errors.Is(err, errRoomRequestBusy):
		writeErr(w, http.StatusConflict, err)
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err)
	default:
		sess.audit(RoomAuditEntry{Kind: roomAuditRecall, Actor: callerName(r), Detail: "request"})
		writeJSON(w, http.StatusOK, map[string]any{"recalled": true})
	}
}
