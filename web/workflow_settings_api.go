package web

// The workflow page of the settings: GET /api/workflow-settings shows how long
// one execution of an Agent workflow may run, PUT /api/workflow-settings
// changes it without a restart. Same contract as the turn cap (prefsapi.go):
// the live value applies first, then prefs.json is rewritten by
// load-modify-save so nothing else in it moves, and a file that will not load
// is reported, never overwritten.

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/yosukeno/pogo/prefs"
)

// workflowSettingsView is what both endpoints answer.
type workflowSettingsView struct {
	// TimeLimitMinutes is the saved override; 0 means the default decides.
	TimeLimitMinutes int `json:"time_limit_minutes"`
	// DefaultMinutes is the built-in limit, awExecutionLimit.
	DefaultMinutes int `json:"default_minutes"`
	// EffectiveMinutes is the limit an execution starting now runs under.
	EffectiveMinutes int `json:"effective_minutes"`
	// MaxMinutes is the largest override accepted.
	MaxMinutes int `json:"max_minutes"`
}

func (s *Server) workflowSettingsSnapshot() workflowSettingsView {
	return workflowSettingsView{
		TimeLimitMinutes: s.mgr.workflowTimeLimitSetting(),
		DefaultMinutes:   int(awExecutionLimit / time.Minute),
		EffectiveMinutes: int(s.mgr.workflowTimeLimit() / time.Minute),
		MaxMinutes:       prefs.WorkflowTimeLimitBound,
	}
}

func (s *Server) handleGetWorkflowSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.workflowSettingsSnapshot())
}

// handlePutWorkflowSettings sets the limit: 1 to prefs.WorkflowTimeLimitBound
// minutes, or 0 for the default. The field is required, so an empty body
// cannot quietly put the default back.
func (s *Server) handlePutWorkflowSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TimeLimitMinutes *int `json:"time_limit_minutes"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.TimeLimitMinutes == nil {
		writeErr(w, http.StatusBadRequest, errors.New("time_limit_minutes is required"))
		return
	}
	minutes := *body.TimeLimitMinutes
	if minutes < 0 || minutes > prefs.WorkflowTimeLimitBound {
		writeErr(w, http.StatusBadRequest, fmt.Errorf(
			"time_limit_minutes must be 0 (the default) or 1..%d, got %d", prefs.WorkflowTimeLimitBound, minutes))
		return
	}
	s.prefsMu.Lock()
	defer s.prefsMu.Unlock()
	s.mgr.SetWorkflowTimeLimit(minutes)
	p, err := prefs.Load(s.prefsPath())
	if err != nil {
		// Applied for this process, not persisted — the turn cap's contract,
		// for its reason: the unreadable file is a human's half-finished edit.
		writeErr(w, http.StatusConflict, fmt.Errorf(
			"workflow time limit applied for this run but prefs.json would not load (%v); the change was not persisted", err))
		return
	}
	p.WorkflowTimeLimitMinutes = minutes
	if err := prefs.Save(s.prefsPath(), p); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	view := s.workflowSettingsSnapshot()
	if s.opts.Logger != nil {
		s.opts.Logger.Printf("workflow time limit changed via settings: %d minutes (effective: %d)", minutes, view.EffectiveMinutes)
	}
	writeJSON(w, http.StatusOK, view)
}
