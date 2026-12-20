package web

// What of the task center's results the account has not looked at yet
// (docs/work-report.md, phase six; research priority 6): a run of a
// scheduled task or watch that ended after the account last looked at its
// Agent's run records as a whole, and that it has not opened since. Kept per
// account on the server, so a phone and a desk see the same, and so the
// daily brief can count what was not read. The first time it is asked for,
// everything before is taken as looked at: an account that never had an
// inbox is not handed its whole history as news.
//
//	GET  /api/tasks/inbox          {created, seen: {<agent id>: ms}, opened: [<run id>]}
//	POST /api/tasks/inbox/opened   {"run_id": "…"}     a run was opened
//	POST /api/tasks/inbox/seen     {"agent_id": "…"}   all of an Agent's runs were looked at

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/taskqueue"
)

// taskInbox is one account's.
type taskInbox struct {
	// Created is when the account first had one: what ended before is not news.
	Created int64 `json:"created"`
	// Seen is, by Agent, when its run records were last looked at as a whole.
	Seen map[string]int64 `json:"seen"`
	// Opened is the runs opened one by one since, the newest last.
	Opened []string `json:"opened"`
}

// taskInboxOpened is how many opened runs are kept: older ones have long
// been covered by a look at the whole list, or are no longer listed.
const taskInboxOpened = 500

var (
	taskInboxMu    sync.Mutex
	taskInboxRunID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,159}$`)
)

func (m *Manager) taskInboxPath(owner *identity.Scope) string {
	return filepath.Join(m.assistantDir(owner), "task-inbox.json")
}

// loadTaskInboxLocked reads the account's inbox, making it now when there is
// none. Callers hold taskInboxMu.
func (m *Manager) loadTaskInboxLocked(owner *identity.Scope) (taskInbox, error) {
	in := taskInbox{Seen: map[string]int64{}, Opened: []string{}}
	raw, err := os.ReadFile(m.taskInboxPath(owner))
	if errors.Is(err, os.ErrNotExist) {
		in.Created = time.Now().UnixMilli()
		return in, m.saveTaskInboxLocked(owner, in)
	}
	if err != nil {
		return in, err
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, err
	}
	if in.Seen == nil {
		in.Seen = map[string]int64{}
	}
	if in.Opened == nil {
		in.Opened = []string{}
	}
	return in, nil
}

func (m *Manager) saveTaskInboxLocked(owner *identity.Scope, in taskInbox) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return writePrivateFileAtomic(m.taskInboxPath(owner), raw)
}

// taskRunEnded is a run that will not change any more: done, failed, cut
// off or stopped.
func taskRunEnded(status string) bool {
	return status == taskqueue.Completed || status == taskqueue.Failed || status == taskqueue.Interrupted || status == taskqueue.Cancelled
}

// unread reports whether a run is news to the account: it ended after its
// Agent's runs were last looked at (or after the inbox was made), and was
// not opened since. The page applies the same rule (agent/resultInbox.ts).
func (in taskInbox) unread(run taskqueue.Run) bool {
	if !taskRunEnded(run.Status) {
		return false
	}
	ended := run.FinishedAt
	if ended == 0 {
		ended = run.CreatedAt
	}
	since := in.Created
	if seen := in.Seen[run.AgentID]; seen > since {
		since = seen
	}
	return ended > since && !slices.Contains(in.Opened, run.ID)
}

func (s *Server) registerTaskInboxRoutes() {
	s.mux.HandleFunc("GET /api/tasks/inbox", s.handleTaskInbox)
	s.mux.HandleFunc("POST /api/tasks/inbox/opened", s.handleTaskInboxOpened)
	s.mux.HandleFunc("POST /api/tasks/inbox/seen", s.handleTaskInboxSeen)
}

// taskInboxCaller is whose inbox a request reads: the account's own, or the
// one of a server without accounts.
func (s *Server) taskInboxCaller(w http.ResponseWriter, r *http.Request) (*identity.Scope, bool) {
	owner, valid := s.taskCenterOwner(r)
	if !valid {
		writeErr(w, http.StatusForbidden, errors.New("无法确认是哪个账号"))
		return nil, false
	}
	return owner, true
}

func (s *Server) handleTaskInbox(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.taskInboxCaller(w, r)
	if !ok {
		return
	}
	taskInboxMu.Lock()
	in, err := s.mgr.loadTaskInboxLocked(owner)
	taskInboxMu.Unlock()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, in)
}

// updateTaskInbox reads the request's body into v, changes the caller's
// inbox with change, and answers with the inbox as it is then.
func (s *Server) updateTaskInbox(w http.ResponseWriter, r *http.Request, v any, change func(*taskInbox) error) {
	owner, ok := s.taskInboxCaller(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求体不对"))
		return
	}
	taskInboxMu.Lock()
	defer taskInboxMu.Unlock()
	in, err := s.mgr.loadTaskInboxLocked(owner)
	if err == nil {
		if err = change(&in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		err = s.mgr.saveTaskInboxLocked(owner, in)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, in)
}

// handleTaskInboxOpened is POST /api/tasks/inbox/opened: one run was opened.
// The id is only kept in the caller's own inbox, so one that is not theirs
// changes nothing of anyone's.
func (s *Server) handleTaskInboxOpened(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RunID string `json:"run_id"`
	}
	s.updateTaskInbox(w, r, &body, func(in *taskInbox) error {
		if !taskInboxRunID.MatchString(body.RunID) {
			return errors.New("run_id 不对")
		}
		if !slices.Contains(in.Opened, body.RunID) {
			in.Opened = append(in.Opened, body.RunID)
			if extra := len(in.Opened) - taskInboxOpened; extra > 0 {
				in.Opened = append([]string(nil), in.Opened[extra:]...)
			}
		}
		return nil
	})
}

// handleTaskInboxSeen is POST /api/tasks/inbox/seen: all of an Agent's runs
// were looked at, now.
func (s *Server) handleTaskInboxSeen(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AgentID string `json:"agent_id"`
	}
	s.updateTaskInbox(w, r, &body, func(in *taskInbox) error {
		if !taskCenterValidAgentFilter(body.AgentID) || body.AgentID == "" {
			return errors.New("agent_id 不对")
		}
		in.Seen[body.AgentID] = time.Now().UnixMilli()
		return nil
	})
}
