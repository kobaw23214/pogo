package web

import (
	"errors"

	"github.com/yosukeno/pogo/session"
)

// RewindTurn restores the verified files listed in the turn's frozen review.
// Undo and redo compare each working file with the expected version first.
// The undo record on the transcript branch points to the original result
// snapshot so the same action remains available after a reload.
const RewindTurn RewindMode = "turn"

// RewindRedo puts back what the latest turn rewind of that message took
// back, while nothing has been written since.
const RewindRedo RewindMode = "redo"

// errTurnPaths: a turn rewind names no files.
var errTurnPaths = errors.New("a turn rewind needs the files the turn changed")

// errRedoUnavailable: there is nothing to put back for that message — its
// changes were not the latest taken back, a turn has started since, or the
// snapshot has expired. Answered as 422, like a rewind
// with no checkpoint for its point.
var errRedoUnavailable = errors.New("nothing to put back for that turn")

// Record the successful restore on the conversation branch before releasing
// its file mutation lock. A persistence failure rolls the files back.
func (s *Session) recordTurnFilesLocked(k int, u session.TurnUndo) error {
	id, ok := s.store.UserRecordID(k)
	if !ok {
		return errMessageUnknown
	}
	u.Message = id
	return s.store.AppendUndo(u)
}
func (s *Session) undoTurnLocked(k int, message string, paths []string) (bool, error) {
	review := s.store.TurnReviews()[s.hub.reviewRun(message)]
	if review == nil {
		return false, errFilesUnavailable
	}
	err := s.restoreTurnReviewLocked(message, paths, false, false, func() error {
		return s.recordTurnFilesLocked(k, session.TurnUndo{Checkpoint: review.After, Paths: paths})
	})
	return err == nil, err
}

// redoTurnFilesLocked puts back the files the latest undo of the kth user
// message's turn took back — those files, from the checkpoint kept before it.
// Called with s.mu held, the run checks passed.
func (s *Session) redoTurnFilesLocked(k int, message string) error {
	_, restorable, last := s.store.TurnUndos("")
	if s.shadow == nil || restorable != k || last.Checkpoint == "" || len(last.Paths) == 0 {
		return errRedoUnavailable
	}
	// The record's files were checked when the undo was made; they are
	// checked again, in case the folder or a link in it moved since.
	if _, err := s.folderPaths(last.Paths); err != nil {
		return err
	}
	return s.restoreTurnReviewLocked(message, last.Paths, true, false, func() error {
		return s.recordTurnFilesLocked(k, session.TurnUndo{Restored: true})
	})
}

// seedTurnFiles tells a hub built from a transcript which turns' changes were
// taken back, and which can still be put back.
func seedTurnFiles(hub *Hub, store *session.Store) {
	undone, restorable, _ := store.TurnUndos("")
	hub.SetTurnFiles(undone, restorable)
	hub.seedTurnReviews(store.TurnReviews())
}

// SetTurnFiles seeds the turns whose file changes were taken back, by user
// message ordinal (session.Store.TurnUndos), and the one that can still be put
// back, 0 for none. The ordinals become this hub's ids here: the two count
// user messages by the same rule (UserMessageOrdinal).
func (h *Hub) SetTurnFiles(undone []int, restorable int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.undone, h.restorable = nil, ""
	if len(undone) == 0 {
		return
	}
	want := make(map[int]bool, len(undone))
	for _, k := range undone {
		want[k] = true
	}
	h.undone = make(map[string]bool, len(undone))
	n := 0
	for _, m := range h.msgs {
		if m.Role != "user" {
			continue
		}
		n++
		if want[n] {
			h.undone[m.ID] = true
			if n == restorable {
				h.restorable = m.ID
			}
		}
	}
}
