package session

import "github.com/yosukeno/pogo/llm"

// TurnUndo is a turn's file changes taken back from outside the run — the
// "撤销这一轮的改动" under an answer, or the changes panel's undo — or put
// back again (first-use list #19).
//
// It is a record of its own rather than a flag on the message because the file
// is append-only: the message was written long before anyone undid its turn.
// It hangs on the branch like any other record, so a rewind that forks before
// it drops it with the turns it was about, and a reload reads it back: the
// card still says the changes were taken back after a refresh.
type TurnUndo struct {
	// Message is the record id of the user message that opened the turn.
	Message string `json:"message"`
	// Checkpoint names the snapshot of the work tree taken just before the
	// changes were taken back; restoring it is what puts them back. Empty when
	// the snapshot could not be taken, and on a record that put them back.
	Checkpoint string `json:"checkpoint,omitempty"`
	// Paths are the files taken back, absolute: the turn's own, the ones its
	// card lists. Putting them back restores these and nothing else.
	Paths []string `json:"paths,omitempty"`
	// Restored marks the record that put the changes back.
	Restored bool `json:"restored,omitempty"`
}

// AppendUndo records a turn's changes taken back, or put back.
func (s *Store) AppendUndo(u TurnUndo) error {
	return s.append(Record{Type: "undo", Undo: &u})
}

// UserRecordID returns the record id of the kth visible user message
// (1-based), counted by RewindPoint's rule, which is the web Hub's too.
func (s *Store) UserRecordID(k int) (string, bool) {
	if k < 1 {
		return "", false
	}
	n := 0
	for _, r := range s.chain("") {
		if r.Type != "message" || r.Message == nil || r.Message.Role != llm.RoleUser || !visible(r.Message) {
			continue
		}
		n++
		if n == k {
			return r.ID, true
		}
	}
	return "", false
}

// TurnUndos reads the branch ending at leaf (an empty leaf means the head) for
// the turns whose changes were taken back. undone lists them by user message
// ordinal (1-based, RewindPoint's rule), oldest first: those whose latest undo
// record took the changes back rather than put them back.
//
// restorable is the ordinal whose changes can still be put back, and last
// the record that took them back (its snapshot and paths); 0 and a zero record
// when there is none. Only the
// latest undo can be: an earlier one's snapshot would also wipe out whatever
// the later undo did. And only until a message is written after it — the next
// turn starting, which works on the tree as the undo left it, so putting the
// old files back then would take that turn's work away with it.
func (s *Store) TurnUndos(leaf string) (undone []int, restorable int, last TurnUndo) {
	ordinal := map[string]int{}
	state := map[int]bool{}
	n := 0
	for _, r := range s.chain(leaf) {
		switch {
		case r.Type == "message" && r.Message != nil:
			restorable, last = 0, TurnUndo{}
			if r.Message.Role == llm.RoleUser && visible(r.Message) {
				n++
				ordinal[r.ID] = n
			}
		case r.Type == "undo" && r.Undo != nil:
			k, ok := ordinal[r.Undo.Message]
			if !ok {
				continue
			}
			state[k] = !r.Undo.Restored
			restorable, last = 0, TurnUndo{}
			if !r.Undo.Restored && r.Undo.Checkpoint != "" && len(r.Undo.Paths) > 0 {
				restorable, last = k, *r.Undo
			}
		}
	}
	for k := 1; k <= n; k++ {
		if state[k] {
			undone = append(undone, k)
		}
	}
	return undone, restorable, last
}
