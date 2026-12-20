package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/tools"
)

// Overrides are separate from saved command rules so older releases retain
// their defaults without reinterpreting a disabled check as an allow rule.
type autoChecksFile struct {
	mu sync.Mutex
}

type autoChecksData struct {
	Version          int      `json:"version"`
	Disabled         []string `json:"disabled"`
	AllowAllCommands bool     `json:"allow_all_commands,omitempty"`
}

var autoChecksFiles sync.Map

func autoChecksFileAt(path string) *autoChecksFile {
	f, _ := autoChecksFiles.LoadOrStore(path, &autoChecksFile{})
	return f.(*autoChecksFile)
}

func (m *Manager) autoChecksPath(owner *identity.Scope, agentID string) (string, error) {
	path, err := m.rulesPath(owner, agentID)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(path, ".rules.json") + ".rules-auto.json", nil
}

func readAutoChecks(path string) (autoChecksData, error) {
	data := autoChecksData{Version: 1}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return data, nil
	}
	if err != nil {
		return data, err
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return data, err
	}
	if data.Version != 1 {
		return data, errors.New("unsupported automatic approval rules version")
	}
	return data, nil
}

// Read the master switch and the individual checks together. Missing or
// unreadable settings never opt an account into automatic command approval.
type autoApprovalSettings struct {
	checks           []AutoApprovalCheck
	allowAllCommands bool
}

func (m *Manager) autoApprovalSettings(owner *identity.Scope, agentID string) (autoApprovalSettings, error) {
	path, err := m.autoChecksPath(owner, agentID)
	if err != nil {
		return autoApprovalSettings{}, err
	}
	f := autoChecksFileAt(path)
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := readAutoChecks(path)
	if err != nil {
		return autoApprovalSettings{}, err
	}
	checks := defaultAutoApprovalChecks()
	for i := range checks {
		checks[i].Enabled = !slices.Contains(data.Disabled, checks[i].ID)
	}
	return autoApprovalSettings{checks: checks, allowAllCommands: data.AllowAllCommands}, nil
}

func (m *Manager) setAutoApprovalCheck(owner *identity.Scope, agentID, id string, enabled bool) (AutoApprovalCheck, error) {
	checks := defaultAutoApprovalChecks()
	i := slices.IndexFunc(checks, func(check AutoApprovalCheck) bool { return check.ID == id })
	if i < 0 {
		return AutoApprovalCheck{}, errRuleNotFound
	}
	err := m.editAutoChecks(owner, agentID, func(data *autoChecksData) {
		data.Disabled = slices.DeleteFunc(data.Disabled, func(value string) bool { return value == id })
		if !enabled {
			data.Disabled = append(data.Disabled, id)
		}
		sort.Strings(data.Disabled)
	})
	if err != nil {
		return AutoApprovalCheck{}, err
	}
	checks[i].Enabled = enabled
	return checks[i], nil
}

// Serialize both kinds of updates so changing a preset in a second tab
// cannot lose the master switch, or vice versa.
func (m *Manager) editAutoChecks(owner *identity.Scope, agentID string, update func(*autoChecksData)) error {
	path, err := m.autoChecksPath(owner, agentID)
	if err != nil {
		return err
	}
	f := autoChecksFileAt(path)
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := readAutoChecks(path)
	if err != nil {
		return err
	}
	update(&data)
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFileAtomic(path, raw)
}

func (s *Session) sessionAutoSettings() autoApprovalSettings {
	if s == nil || s.mgr == nil || s.studioID == "" || (s.owner != nil && s.owner.IsRoom()) {
		return autoApprovalSettings{}
	}
	settings, _ := s.mgr.autoApprovalSettings(s.owner, s.studioID)
	return settings
}

func (m *Manager) reconsiderAutoChecks(owner *identity.Scope, agentID string) {
	key := sessionResultOwnerKey(owner)
	m.mu.Lock()
	var targets []*Session
	for _, session := range m.sessions {
		if session.studioID == agentID && sessionResultOwnerKey(session.owner) == key {
			targets = append(targets, session)
		}
	}
	m.mu.Unlock()
	for _, session := range targets {
		if session.gate != nil {
			session.gate.ApproveAll()
		}
	}
}

// Both PUT routes accept {enabled}. Only the preset route has a checkID.
func (s *Server) handleAutoApprovalCheck(w http.ResponseWriter, r *http.Request) {
	agentID, owner, ok := s.rulesOwner(w, r)
	if !ok {
		return
	}
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeBody(r, &input); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if input.Enabled == nil {
		writeErr(w, http.StatusBadRequest, errors.New("enabled is required"))
		return
	}
	var result any
	var err error
	if id := r.PathValue("checkID"); id != "" {
		result, err = s.mgr.setAutoApprovalCheck(owner, agentID, id, *input.Enabled)
	} else {
		err = s.mgr.editAutoChecks(owner, agentID, func(data *autoChecksData) {
			data.AllowAllCommands = *input.Enabled
		})
		result = input
	}
	if errors.Is(err, errRuleNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.mgr.reconsiderAutoChecks(owner, agentID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

// presetHits names the preset groups, among those switched on, one of whose
// rules matches a bash call, read as an ask rule reads it (restrictMatch).
// With no settings (a conversation not bound to an Agent) every group is on,
// as autoCheckEnabled has it.
func presetHits(req agent.GateRequest, checks []AutoApprovalCheck) map[string]bool {
	if _, ok := bashCallOf(req); !ok {
		return nil
	}
	if checks == nil {
		checks = defaultAutoApprovalChecks()
	}
	var hits map[string]bool
	var pieces []tools.RulePiece
	var readings [][]string
	for _, check := range checks {
		if !check.Enabled || len(check.Rules) == 0 {
			continue
		}
		if readings == nil {
			pieces, _ = restrictPieces(req)
			readings = readingsOf(pieces)
		}
		for _, rule := range check.Rules {
			if _, ok := matchPieces(compiledPattern(rule.Pattern), pieces, readings); ok {
				if hits == nil {
					hits = map[string]bool{}
				}
				hits[check.ID] = true
				break
			}
		}
	}
	return hits
}
