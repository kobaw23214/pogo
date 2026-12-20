package schedule

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AgentJobs lists every job of one Agent, those bound to a workflow included
// (Load leaves those out of the panel).
func (s *Store) AgentJobs(agentID string) ([]Job, error) {
	if agentID == "" {
		return nil, errors.New("an Agent is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	out := []Job{}
	for _, j := range jobs {
		if j.AgentID == agentID {
			out = append(out, j)
		}
	}
	return out, nil
}

// PurgeJob deletes a job together with what it ran, for deleting its Agent:
// its OS trigger and definition, as RemoveJob does, then its run records and
// its logs, which RemoveJob keeps. The ID stays reserved by an empty history,
// as after RemoveJob, so it is never given to another account with someone
// else's past. A job whose definition is already gone only has its history
// cleared, so the call can be repeated.
func PurgeJob(st *Store, be Backend, job Job) (warn string, err error) {
	if !JobNameShape.MatchString(job.ID) {
		return "", errors.New("invalid scheduled job id")
	}
	if be == nil {
		warn = "cannot reach the OS scheduler; the trigger may be orphaned"
	} else if uerr := be.Unregister(job); uerr != nil {
		warn = fmt.Sprintf("unregistering %s: %v", job.ID, uerr)
	}
	if err = st.removeDefinition(job.ID, true, nil); err != nil && !strings.HasPrefix(err.Error(), "no scheduled job") {
		return warn, err
	}
	return warn, st.clearHistory(job.ID)
}

// clearHistory empties a job's run records and removes its logs. The empty
// records file is the reservation of the ID (reserveHistoryID).
func (s *Store) clearHistory(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.runsPath(id)), 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(s.runsPath(id), nil, 0o600); err != nil {
		return err
	}
	for _, p := range []string{s.OutLogPath(id), s.ErrLogPath(id)} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
