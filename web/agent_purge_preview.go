package web

// What deleting an Agent would delete, for the delete dialog to list before
// anything is touched (GET /api/manage/agents/{aid}/delete-preview). Counts
// of other accounts' things only: their names are theirs.

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
)

type agentDeletePreview struct {
	// Sessions: the caller's own conversations with the Agent and other
	// accounts', each with an existing transcript; room conversations are
	// counted with the rooms.
	SessionsMine   int `json:"sessions_mine"`
	SessionsOthers int `json:"sessions_others"`
	// AccountsOthers is how many other accounts those are.
	AccountsOthers int `json:"accounts_others"`
	Workflows      int `json:"workflows"`
	Schedules      int `json:"schedules"`
	Sentinels      int `json:"sentinels"`
	// WebServices are the caller's own standing services on the Agent, by
	// name; WebServicesOthers counts other accounts'.
	WebServices       []agentDeleteService `json:"web_services"`
	WebServicesOthers int                  `json:"web_services_others"`
	// Rooms: those the Agent was created with are dissolved, those it was
	// added to lose it. Titles of the rooms the caller is in only.
	RoomsDissolved int                `json:"rooms_dissolved"`
	RoomsLeft      int                `json:"rooms_left"`
	Rooms          []agentDeleteRoom  `json:"rooms"`
	FolderBytes    int64              `json:"folder_bytes"`
	FolderFiles    int                `json:"folder_files"`
	FolderPartial  bool               `json:"folder_partial,omitempty"`
	Blocked        string             `json:"blocked,omitempty"` // web_service_busy, web_service_unreachable
	Deleting       *agentDeletingView `json:"deleting,omitempty"`
}

type agentDeleteService struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Busy bool   `json:"busy,omitempty"`
}

type agentDeleteRoom struct {
	Title    string `json:"title"`
	Dissolve bool   `json:"dissolve"`
}

// agentFolderWalkLimit bounds how many entries the preview counts; past it
// the size is given as at least that much.
const agentFolderWalkLimit = 200000

func (s *Server) handleStudioDeletePreview(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("aid")
	if !s.authorsStudioAgent(r, id) {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	a, ok := s.mgr.studio.agentRecord(id)
	if !ok || a.isShell() {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	m := s.mgr
	out := agentDeletePreview{WebServices: []agentDeleteService{}, Rooms: []agentDeleteRoom{}}
	me := sessionResultOwnerKey(s.agentAuthorScope(r))
	others := map[string]bool{}
	for sid := range m.studio.conversationsOf(id, nil) {
		b, ok := m.studio.binding(sid)
		if !ok || !validID(sid) || b.Owner != nil && b.Owner.IsRoom() {
			continue
		}
		if _, err := os.Stat(m.transcriptPath(sid)); err != nil {
			continue
		}
		if key := sessionResultOwnerKey(b.Owner); key == me {
			out.SessionsMine++
		} else {
			out.SessionsOthers++
			others[key] = true
		}
	}
	out.AccountsOthers = len(others)
	if db, err := m.taskRuns.database(false); err == nil && db != nil {
		if c, err := db.CountAgent(id); err == nil {
			out.Workflows = c.Workflows
		}
	}
	if jobs, err := s.scheduleStore().AgentJobs(id); err == nil {
		out.Schedules = len(jobs)
	}
	if db, err := m.sentinelDatabase(); err == nil && db != nil {
		if watches, err := db.AgentWatches(id); err == nil {
			for _, w := range watches {
				if !w.Removed {
					out.Sentinels++
				}
			}
		}
	}
	if host, unreachable := m.webServicesHost(); unreachable {
		// The store of its services cannot be reached: they cannot be
		// counted, and deleting would stop at them (purgeWebServices).
		out.Blocked = "web_service_unreachable"
	} else if host != nil {
		units, err := host.OnAgent(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		for _, u := range units {
			if u.Busy() && out.Blocked == "" {
				out.Blocked = "web_service_busy"
			}
			if u.Owner == me {
				out.WebServices = append(out.WebServices, agentDeleteService{ID: u.View.ID, Name: u.View.Name, Busy: u.Busy()})
			} else {
				out.WebServicesOthers++
			}
		}
	}
	caller := callerName(r)
	for _, room := range s.rooms.withAgent(id) {
		dissolve := room.AgentID == id
		if dissolve {
			out.RoomsDissolved++
		} else {
			out.RoomsLeft++
		}
		if room.role(caller) != "" {
			out.Rooms = append(out.Rooms, agentDeleteRoom{Title: room.Title, Dissolve: dissolve})
		}
	}
	walked := 0
	for _, root := range m.memoryAccountRoots() {
		parent := filepath.Join(root, "agents")
		if st, err := os.Lstat(parent); err != nil || !st.IsDir() {
			continue
		}
		dir := filepath.Join(parent, id)
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			continue
		}
		_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			walked++
			if walked > agentFolderWalkLimit {
				out.FolderPartial = true
				return fs.SkipAll
			}
			if d.Type().IsRegular() {
				if info, err := d.Info(); err == nil {
					out.FolderBytes += info.Size()
					out.FolderFiles++
				}
			}
			return nil
		})
		if out.FolderPartial {
			break
		}
	}
	for _, v := range s.deletingAgentsFor(r) {
		if v.ID == id {
			v := v
			out.Deleting = &v
		}
	}
	writeJSON(w, http.StatusOK, out)
}
