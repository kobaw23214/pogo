package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/session"
)

// "到点继续" (docs/parity-20261115.md, item 1).
//
// A run that stops at a provider's usage limit used to leave the conversation
// stopped there: a run that reached the plan's five-hour limit at night was
// still stopped in the morning. Now, when the provider said when the limit
// resets (llm.LimitOf), the run still ends as it did, and the conversation
// gets a plan to go on at that time: the server sends "继续" in it, as the
// person's retry would. The page shows the time and can cancel the plan, and
// a run that starts before then — the person carried on, or retried with
// another model — supersedes it. Where the provider did not say when, nothing
// is planned and the page offers a retry with another model, as before; nor
// for a balance that has run out, which only paying lifts.
//
// Only a conversation a person is in gets a plan (WebGate.Attend). A
// scheduled task, a workflow or a sentinel runs again on its own schedule,
// and an unattended server is an evaluation, which must not go on by itself.
//
// The plans are kept in one file beside the transcripts
// (<SessionDir>/resume-later.json), so a restart keeps them: the Manager arms
// them again as it starts, and one whose time passed while the server was down
// goes on shortly after it is back (Config.ResumeGrace).

const resumeFile = "resume-later.json"

// defaultResumeGrace is how long after the Manager starts a plan whose time
// has passed goes on: the server finishes coming up first (Config.ResumeGrace).
const defaultResumeGrace = 10 * time.Second

// resumePrompt is what a plan sends: what the page's retry sends in Chinese,
// which a model reads as "carry on" whatever language the conversation is in.
const resumePrompt = "继续"

type resumeEntry struct {
	ResumePlan
	// Author is whose run it was: in a group, the member it answered to.
	Author *llm.Author `json:"author,omitempty"`
}

// resumeLater keeps the plans and their timers. Its lock is a leaf: nothing
// is called while it is held that could take another lock.
type resumeLater struct {
	m    *Manager
	path string

	mu     sync.Mutex
	plans  map[string]resumeEntry
	timers map[string]*time.Timer
	closed bool
}

func newResumeLater(m *Manager, dir string, grace time.Duration) *resumeLater {
	if grace <= 0 {
		grace = defaultResumeGrace
	}
	r := &resumeLater{m: m, plans: map[string]resumeEntry{}, timers: map[string]*time.Timer{}}
	if dir == "" {
		return r
	}
	r.path = filepath.Join(dir, resumeFile)
	raw, err := os.ReadFile(r.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "pogo: could not read the plans to go on at a time: %v\n", err)
		}
		return r
	}
	if err := json.Unmarshal(raw, &r.plans); err != nil {
		fmt.Fprintf(os.Stderr, "pogo: could not read the plans to go on at a time: %v\n", err)
		r.plans = map[string]resumeEntry{}
		return r
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for sid, e := range r.plans {
		if !validID(sid) {
			delete(r.plans, sid)
			continue
		}
		r.armLocked(sid, e, max(grace, time.UnixMilli(e.At).Sub(now)))
	}
	return r
}

func (r *resumeLater) armLocked(sid string, e resumeEntry, delay time.Duration) {
	if t := r.timers[sid]; t != nil {
		t.Stop()
	}
	at := e.At
	r.timers[sid] = time.AfterFunc(delay, func() { r.fire(sid, at) })
}

func (r *resumeLater) saveLocked() {
	if r.path == "" {
		return
	}
	err := func() error {
		if len(r.plans) == 0 {
			if err := os.Remove(r.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		raw, err := json.Marshal(r.plans)
		if err != nil {
			return err
		}
		tmp := r.path + ".tmp"
		if err := os.WriteFile(tmp, raw, 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, r.path)
	}()
	if err != nil {
		fmt.Fprintf(os.Stderr, "pogo: could not save the plans to go on at a time: %v\n", err)
	}
}

// schedule sets a conversation's plan, replacing any it had. It reports false
// once the Manager is closing.
func (r *resumeLater) schedule(sid string, e resumeEntry) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.plans[sid] = e
	r.saveLocked()
	r.armLocked(sid, e, max(0, time.Until(time.UnixMilli(e.At))))
	return true
}

// drop removes a conversation's plan, reporting whether it had one.
func (r *resumeLater) drop(sid string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.plans[sid]; !ok {
		return false
	}
	delete(r.plans, sid)
	if t := r.timers[sid]; t != nil {
		t.Stop()
		delete(r.timers, sid)
	}
	r.saveLocked()
	return true
}

func (r *resumeLater) get(sid string) (resumeEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.plans[sid]
	return e, ok
}

// fire is a plan's time come. The plan is used up here, whatever happens next:
// one that cannot start is said so, not tried again.
func (r *resumeLater) fire(sid string, at int64) {
	r.mu.Lock()
	e, ok := r.plans[sid]
	if !ok || e.At != at || r.closed {
		r.mu.Unlock()
		return
	}
	delete(r.plans, sid)
	delete(r.timers, sid)
	r.saveLocked()
	r.mu.Unlock()
	s, err := r.m.Get(sid)
	if err != nil {
		fmt.Fprintf(os.Stderr, "session %s: could not go on at its time: %v\n", sid, err)
		return
	}
	s.resumeAtPlan(e)
}

// close stops every timer; the plans stay on disk for the next start.
func (r *resumeLater) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	for sid, t := range r.timers {
		t.Stop()
		delete(r.timers, sid)
	}
}

// planResume is called as a run ends (consume): a run that stopped at a
// provider's usage limit, in a conversation a person is in, with the time the
// provider said it lifts, gets its plan.
func (s *Session) planResume(end Event, run *activeRun) {
	limit := end.Limit
	if limit == nil || limit.ResumeAt == 0 || limit.Kind == string(llm.LimitBalance) {
		return
	}
	if s.mgr == nil || s.mgr.resumes == nil || s.gate == nil || !s.gate.attended || (run != nil && run.wake != nil) {
		return
	}
	s.mu.Lock()
	author := s.driver.Clone()
	s.mu.Unlock()
	plan := ResumePlan{At: limit.ResumeAt, Kind: limit.Kind}
	if s.mgr.resumes.schedule(s.ID, resumeEntry{ResumePlan: plan, Author: author}) {
		s.hub.Publish(Event{Type: EvResumeChanged, Resume: &plan, ResumeReason: "scheduled"})
	}
}

// supersedeResumeLocked is called as a run starts: whatever plan the
// conversation had is behind it now. Called with s.mu held.
func (s *Session) supersedeResumeLocked() {
	if s.mgr == nil || s.mgr.resumes == nil {
		return
	}
	if s.mgr.resumes.drop(s.ID) {
		s.hub.Publish(Event{Type: EvResumeChanged, ResumeReason: "superseded"})
	}
}

// CancelResume cancels the conversation's plan, reporting whether it had one.
func (s *Session) CancelResume() bool {
	if s.mgr == nil || s.mgr.resumes == nil || !s.mgr.resumes.drop(s.ID) {
		return false
	}
	s.hub.Publish(Event{Type: EvResumeChanged, ResumeReason: "cancelled"})
	return true
}

// resumeAtPlan is a plan's time come: the conversation goes on, as the
// person's retry would, unless a run is already going.
func (s *Session) resumeAtPlan(e resumeEntry) {
	if s.Active() {
		s.hub.Publish(Event{Type: EvResumeChanged, ResumeReason: "superseded"})
		return
	}
	s.hub.Publish(Event{Type: EvResumeChanged, ResumeReason: "started"})
	if _, err := s.StartRetryAs(e.Author, resumePrompt, nil, nil, "", "", mcpobserve.Metadata{}); err != nil {
		fmt.Fprintf(os.Stderr, "session %s: could not go on at its time: %v\n", s.ID, err)
		s.hub.Publish(Event{Type: EvResumeChanged, ResumeReason: "failed", Error: "没能到点自动继续：" + err.Error()})
	}
}

// fallbackFor is the backup model a run that stopped at a provider's limit
// goes on with: the one the Agent's owner chose, in a conversation a person is
// in, when the conversation is not on it already. "" for none.
func (s *Session) fallbackFor(run *activeRun) string {
	if s.mgr == nil || s.mgr.studio == nil || s.studioID == "" || s.gate == nil || !s.gate.attended || (run != nil && run.wake != nil) {
		return ""
	}
	b, a, err := s.mgr.studio.modelPolicyState(s.ID)
	if err != nil {
		return ""
	}
	fallback := a.fallbackModel()
	s.mu.Lock()
	current := s.cfg.Model
	s.mu.Unlock()
	if fallback == "" || fallback == current || !slices.Contains(b.allowedModels(), fallback) {
		return ""
	}
	return fallback
}

// goOnWithFallback switches the conversation to its backup model and goes on,
// as the person's retry would (the run that stopped has finished).
func (s *Session) goOnWithFallback(model string) {
	s.mu.Lock()
	author := s.driver.Clone()
	s.mu.Unlock()
	if _, err := s.SetModel(model); err != nil {
		fmt.Fprintf(os.Stderr, "session %s: could not switch to the backup model %s: %v\n", s.ID, model, err)
		s.hub.Publish(Event{Type: EvError, Error: "没能换到备用模型 " + model + "：" + err.Error()})
		return
	}
	if _, err := s.StartRetryAs(author, resumePrompt, nil, nil, "", "", mcpobserve.Metadata{}); err != nil {
		fmt.Fprintf(os.Stderr, "session %s: could not go on with the backup model %s: %v\n", s.ID, model, err)
		s.hub.Publish(Event{Type: EvError, Error: "换到备用模型 " + model + " 后没能接着做：" + err.Error()})
	}
}

// resumeAt is when a conversation goes on by itself, Unix milliseconds; 0
// when it does not.
func (m *Manager) resumeAt(id string) int64 {
	return m.resumePlan(id).At
}

// resumePlan is a conversation's plan to go on by itself: when, and the limit
// it waits on; the zero plan when it has none.
func (m *Manager) resumePlan(id string) ResumePlan {
	if m.resumes == nil {
		return ResumePlan{}
	}
	if e, ok := m.resumes.get(id); ok {
		return e.ResumePlan
	}
	return ResumePlan{}
}

// resumePlans is every conversation that goes on by itself, by id.
func (m *Manager) resumePlans() map[string]ResumePlan {
	if m.resumes == nil {
		return nil
	}
	m.resumes.mu.Lock()
	defer m.resumes.mu.Unlock()
	out := make(map[string]ResumePlan, len(m.resumes.plans))
	for id, e := range m.resumes.plans {
		out[id] = e.ResumePlan
	}
	return out
}

// resumeRow is a sidebar row for a conversation, with its plan to go on by
// itself when it has one.
func (m *Manager) resumeRow(info session.Info) sessionSummary {
	plan := m.resumePlan(info.ID)
	return sessionSummary{Info: info, ResumeAt: plan.At, ResumeKind: plan.Kind}
}

// restoreResume shows a loaded conversation's plan on its run info.
func (m *Manager) restoreResume(store *session.Store, hub *Hub) {
	if m.resumes == nil {
		return
	}
	if e, ok := m.resumes.get(strings.TrimSuffix(filepath.Base(store.Path()), ".jsonl")); ok {
		hub.restoreResume(e.ResumePlan)
	}
}
