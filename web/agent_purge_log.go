package web

// The progress of deleting Agents, in agent-purges.json beside the registry.
// It is a file of its own for the reason agent-owners.json is: the registry
// is decoded strictly, and a field an older version does not know would stop
// it from starting after a rollback. An entry is written when a deletion
// starts and removed when it is done; one that is still there is an Agent
// that is "删除中" — shown so in its author's list, finished by asking again
// or by the next start of the server.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const agentPurgeLogVersion = 1

// agentPurgeEntry is one Agent being deleted.
type agentPurgeEntry struct {
	Name string `json:"name"`
	// Color and Icon keep the list's tile looking like the Agent it was
	// while it is being deleted; the definition is cleared at the end only.
	Color     string `json:"color,omitempty"`
	Icon      string `json:"icon,omitempty"`
	By        string `json:"by,omitempty"`
	StartedAt string `json:"started_at"`
	UpdatedAt string `json:"updated_at"`
	// Step is the step it is at or stopped at (agentPurgeSteps' keys), Done
	// the steps behind it.
	Step  string   `json:"step,omitempty"`
	Done  []string `json:"done,omitempty"`
	Error string   `json:"error,omitempty"`
}

type agentPurgeFile struct {
	Version int                        `json:"version"`
	Agents  map[string]agentPurgeEntry `json:"agents"`
}

type agentPurgeLog struct {
	mu   sync.Mutex
	path string
}

func newAgentPurgeLog(dir string) *agentPurgeLog {
	return &agentPurgeLog{path: filepath.Join(dir, "agent-purges.json")}
}

func (l *agentPurgeLog) readLocked() (agentPurgeFile, error) {
	f := agentPurgeFile{Version: agentPurgeLogVersion, Agents: map[string]agentPurgeEntry{}}
	raw, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err = json.Unmarshal(raw, &f); err != nil {
		return f, fmt.Errorf("agent purges: %w", err)
	}
	if f.Version != agentPurgeLogVersion {
		return f, errors.New("agent purges: unsupported version")
	}
	if f.Agents == nil {
		f.Agents = map[string]agentPurgeEntry{}
	}
	for id := range f.Agents {
		if !validAgentDirName(id) {
			return f, errors.New("agent purges: invalid entry")
		}
	}
	return f, nil
}

func (l *agentPurgeLog) writeLocked(f agentPurgeFile) error {
	if len(f.Agents) == 0 {
		if err := os.Remove(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.path), ".agent-purges-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err = tmp.Write(raw); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, l.path)
}

func (l *agentPurgeLog) update(id string, fn func(e *agentPurgeEntry, exists bool) bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := l.readLocked()
	if err != nil {
		return err
	}
	e, exists := f.Agents[id]
	if !fn(&e, exists) {
		return nil
	}
	e.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	f.Agents[id] = e
	return l.writeLocked(f)
}

// begin records that an Agent is being deleted; asked again, it keeps the
// first record and clears the last error.
func (l *agentPurgeLog) begin(id string, a studioAgent, by string) error {
	return l.update(id, func(e *agentPurgeEntry, exists bool) bool {
		if !exists {
			*e = agentPurgeEntry{Name: a.Name, Color: a.Color, Icon: a.Icon, By: by, StartedAt: time.Now().UTC().Format(time.RFC3339Nano)}
		}
		e.Error = ""
		return true
	})
}

func (l *agentPurgeLog) at(id, step string) error {
	return l.update(id, func(e *agentPurgeEntry, exists bool) bool {
		if !exists {
			return false
		}
		e.Step, e.Error = step, ""
		return true
	})
}

func (l *agentPurgeLog) done(id, step string) error {
	return l.update(id, func(e *agentPurgeEntry, exists bool) bool {
		if !exists {
			return false
		}
		for _, d := range e.Done {
			if d == step {
				return true
			}
		}
		e.Done = append(e.Done, step)
		return true
	})
}

func (l *agentPurgeLog) failed(id, step string, cause error) error {
	return l.update(id, func(e *agentPurgeEntry, exists bool) bool {
		if !exists {
			return false
		}
		e.Step, e.Error = step, cause.Error()
		return true
	})
}

// finish removes the Agent's entry: it is deleted.
func (l *agentPurgeLog) finish(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := l.readLocked()
	if err != nil {
		return err
	}
	if _, ok := f.Agents[id]; !ok {
		return nil
	}
	delete(f.Agents, id)
	return l.writeLocked(f)
}

func (l *agentPurgeLog) get(id string) (agentPurgeEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := l.readLocked()
	if err != nil {
		return agentPurgeEntry{}, false
	}
	e, ok := f.Agents[id]
	return e, ok
}

// pending lists the Agents still being deleted, by id.
func (l *agentPurgeLog) pending() ([]string, map[string]agentPurgeEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := l.readLocked()
	if err != nil {
		return nil, nil, err
	}
	ids := make([]string, 0, len(f.Agents))
	for id := range f.Agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, f.Agents, nil
}
