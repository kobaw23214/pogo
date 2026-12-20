package session

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
)

// A run that was going when the process ended.
//
// A run lives in the server's memory. When the server stops — a release
// replacing it, a crash — the run ends with it, and after the restart the
// transcript simply stops at the last turn that was saved: nothing on disk
// says the run was cut off, and a page reads it as finished, or as stopped by
// the person. The web layer marks a conversation's run as going (MarkRunning)
// in a small file beside the transcript as it starts, and clears the mark
// (MarkRunning("")) as it ends — except when it ends because the server is
// stopping, which is the same as the process ending under it. On open, a
// conversation whose mark is still there had its run interrupted by the
// server stopping (InterruptedByRestart).
//
// The same file says whether tool calls were going (AddToolsRunning,
// ToolsLanded). The transcript cannot: a turn that asked for tools is written
// only with their results, so a process that ended in the middle of a batch
// left no trace of it there, and whatever those calls did outside is
// unknown. A run that is to go on by itself after a restart goes on only
// where none was (ToolsWereRunning).

type runningFile struct {
	// Run is the run that was going.
	Run string `json:"run"`
	// Tools are the ids of the tool calls that had begun and whose results
	// were not yet in the transcript.
	Tools []string `json:"tools,omitempty"`
}

func runningPath(transcript string) string { return transcript + ".running.json" }

// HasRunMarker reports a turn still in progress or interrupted by restart.
func HasRunMarker(transcript string) bool {
	_, err := os.Stat(runningPath(transcript))
	return err == nil
}

// MarkRunning records that a run of this conversation is going; "" says none
// is.
func (s *Store) MarkRunning(runID string) error {
	if s.path == "" {
		return nil
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	s.interrupted, s.toolsInterrupted = false, false
	s.running = runningFile{Run: runID}
	if runID == "" {
		if err := os.Remove(runningPath(s.path)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return s.writeRunningLocked()
}

// AddToolsRunning records that these tool calls of the run that is going
// have begun. Called from the loop's own goroutine before the calls start.
func (s *Store) AddToolsRunning(ids []string) error {
	if s.path == "" || len(ids) == 0 {
		return nil
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.running.Run == "" {
		return nil
	}
	added := false
	for _, id := range ids {
		if !slices.Contains(s.running.Tools, id) {
			s.running.Tools = append(s.running.Tools, id)
			added = true
		}
	}
	if !added {
		return nil
	}
	return s.writeRunningLocked()
}

// ToolsLanded records that these tool calls' results are in the transcript.
// Only these come off: the next batch may already have begun when the one
// before it is written down.
func (s *Store) ToolsLanded(ids []string) error {
	if s.path == "" || len(ids) == 0 {
		return nil
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.running.Run == "" {
		return nil
	}
	kept := s.running.Tools[:0:0]
	for _, id := range s.running.Tools {
		if !slices.Contains(ids, id) {
			kept = append(kept, id)
		}
	}
	if len(kept) == len(s.running.Tools) {
		return nil
	}
	s.running.Tools = kept
	return s.writeRunningLocked()
}

// writeRunningLocked replaces the file with s.running. runMu is held.
func (s *Store) writeRunningLocked() error {
	path := runningPath(s.path)
	raw, err := json.Marshal(s.running)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loadRunning is called on open: a run that was going when the last process
// ended.
func (s *Store) loadRunning() {
	if s.path == "" {
		return
	}
	raw, err := os.ReadFile(runningPath(s.path))
	if err != nil {
		return
	}
	var r runningFile
	if json.Unmarshal(raw, &r) == nil && r.Run != "" {
		s.interrupted = true
		s.toolsInterrupted = len(r.Tools) > 0
	}
}

// InterruptedByRestart reports a conversation whose run was going when the
// process ended, and that no run has gone on from since.
func (s *Store) InterruptedByRestart() bool { return s.interrupted }

// ToolsWereRunning reports, of a conversation interrupted by restart, that
// tool calls had begun whose results never reached the transcript: what they
// did is unknown, and the run must not go on by itself.
func (s *Store) ToolsWereRunning() bool {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.interrupted && s.toolsInterrupted
}

// RemoveRunState removes what MarkWaiting and MarkRunning keep beside a
// transcript, when the conversation itself is deleted.
func RemoveRunState(transcript string) {
	_ = os.Remove(waitingPath(transcript))
	_ = os.Remove(runningPath(transcript))
}
