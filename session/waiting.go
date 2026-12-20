package session

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
)

// Calls that were waiting for the user's confirmation.
//
// A conversation a person is in waits at a confirmation card for as long as
// they take (web.WebGate.Attend). The wait lives in the server's memory, so a
// restart ends it. The turn that asked is not on disk yet (agent.TurnPersister
// holds an assistant message until its tool results land), so after a restart
// the transcript simply ends before that step, and nothing would say why. The
// web layer records which calls wait at a card in the current run
// (MarkWaiting) in a small file beside the transcript; on open, a conversation
// whose record is not empty stopped at a step waiting for confirmation
// (StoppedAtConfirmation), and the page says so. A call that is on disk without
// a result, and was waiting, is recovered as not run rather than as of
// unknown outcome. A new run clears the record (MarkWaiting(nil)).

type waitingFile struct {
	// Waiting are the calls of the current run that wait at a card.
	Waiting []string `json:"waiting,omitempty"`
}

func waitingPath(transcript string) string { return transcript + ".waiting.json" }

func readWaiting(transcript string) waitingFile {
	var w waitingFile
	if transcript == "" {
		return w
	}
	if raw, err := os.ReadFile(waitingPath(transcript)); err == nil {
		_ = json.Unmarshal(raw, &w)
	}
	return w
}

// MarkWaiting records the calls of this conversation's run that wait at a
// confirmation card now; nil or empty says none does.
func (s *Store) MarkWaiting(callIDs []string) error {
	if s.path == "" {
		return nil
	}
	path := waitingPath(s.path)
	if len(callIDs) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := json.Marshal(waitingFile{Waiting: slices.Clone(callIDs)})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loadWaiting is called on open: calls that were waiting when the last
// process ended.
func (s *Store) loadWaiting() {
	w := readWaiting(s.path)
	if len(w.Waiting) == 0 {
		return
	}
	s.stoppedAtConfirmation = true
	s.unconfirmed = make(map[string]bool, len(w.Waiting))
	for _, id := range w.Waiting {
		s.unconfirmed[id] = true
	}
}

// StoppedAtConfirmation reports a conversation that stopped at a step waiting
// for the user's confirmation: the process ended while the card was open, and
// no run has started since.
func (s *Store) StoppedAtConfirmation() bool { return s.stoppedAtConfirmation }

// WaitingAtConfirmation reports, without opening the conversation, whether
// calls of the transcript at path are recorded as waiting at a confirmation
// card: while a run waits at one, and after the process ended there, until
// the next run starts. For a conversation that is not running — this process
// has not loaded it, or it is idle — that is what StoppedAtConfirmation says
// once it is opened, which is how the assistant's cards and the sidebar's
// rows read it.
func WaitingAtConfirmation(transcript string) bool { return len(readWaiting(transcript).Waiting) > 0 }
