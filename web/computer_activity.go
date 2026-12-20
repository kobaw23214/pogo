package web

import (
	"slices"
	"sync"
	"time"

	cu "github.com/yosukeno/pogo/computeruse"
)

type computerEvent struct {
	At     int64  `json:"at"`
	State  string `json:"state"`
	Action string `json:"action,omitempty"`
	Status string `json:"status,omitempty"`
}
type activityKey struct{ principal, device string }
type computerActivityLog struct {
	mu       sync.Mutex
	byDevice map[activityKey][]computerEvent
}

// Keep a short process-local journal of receipts, never text, references,
// screenshots, tickets or remote window titles.
func (t *computerTask) recordComputer(state, action, status string) {
	if t.device == "" || t.lease == nil {
		return
	}
	l := &t.server.computerLog
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byDevice == nil {
		l.byDevice = make(map[activityKey][]computerEvent)
	}
	k := activityKey{t.owner.AccountID, t.device}
	events := append([]computerEvent{{time.Now().UnixMilli(), state, action, status}}, l.byDevice[k]...)
	l.byDevice[k] = events[:min(20, len(events))]
}
func (l *computerActivityLog) forget(owner, id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.byDevice, activityKey{owner, id})
}

type computerActive struct {
	State      string `json:"state"`
	Agent      string `json:"agent"`
	Session    string `json:"session"`
	Run        string `json:"run"`
	LastAction string `json:"last_action,omitempty"`
}
type computerRow struct {
	PreviewCapable bool `json:"preview_capable"`
	FullDesktop    bool `json:"full_desktop,omitempty"`
	cu.Item
	DesktopFusion   bool            `json:"desktop_fusion,omitempty"`
	DesktopOverview bool            `json:"desktop_overview,omitempty"`
	Active          *computerActive `json:"active,omitempty"`
	History         []computerEvent `json:"history,omitempty"`
}

func (s *Server) computerRows(owner string, devices []cu.Item) []computerRow {
	rows := make([]computerRow, len(devices))
	index := make(map[string]int)
	for i, d := range devices {
		rows[i].Item = d
		rows[i].DesktopFusion = d.Managed && d.LiveControl && cu.SupportsDesktopFusion(d.Version) &&
			slices.Contains(d.Capabilities, "tree") && slices.Contains(d.Capabilities, "image")
		rows[i].DesktopOverview = rows[i].DesktopFusion && cu.ConnectedDesktop(d.Version)
		rows[i].FullDesktop = desktopCapable(d)
		rows[i].PreviewCapable = rows[i].FullDesktop && cu.SupportsPreview(d.Version)
		index[d.ID] = i
	}
	s.computerTasks.Range(func(_, val any) bool {
		t := val.(*computerTask)
		i, ok := index[t.device]
		if !ok || t.owner.AccountID != owner {
			return true
		}
		t.mu.Lock()
		if t.ctx.Err() == nil && (t.acquiring || t.lease != nil) {
			rows[i].Active = &computerActive{t.stateLocked().State, t.agentName, t.sess.ID, t.run, t.live.lastAction}
		}
		t.mu.Unlock()
		return true
	})
	s.computerLog.mu.Lock()
	defer s.computerLog.mu.Unlock()
	for i := range rows {
		rows[i].History = slices.Clone(s.computerLog.byDevice[activityKey{owner, rows[i].ID}])
	}
	return rows
}
