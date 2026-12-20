package web

import (
	"fmt"
	"os"

	"github.com/yosukeno/pogo/session"
)

type coldDriverEntry struct {
	version string
	driver  string
}

// coldDriver tells who follows a conversation that is not loaded — the
// server restarted and nobody has opened it since — from its transcript on
// disk, by the same rule as for a loaded one (a Hub seeded from the
// transcript gives the same messages and ids). Status reads ask every few
// seconds, so the answer is kept per transcript version.
func (m *Manager) coldDriver(sid, workID, handBackAfter string) string {
	path := m.transcriptPath(sid)
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	version := fmt.Sprintf("%s\x00%s\x00%d\x00%d", workID, handBackAfter, st.ModTime().UnixNano(), st.Size())
	if v, ok := m.assistant.drivers.Load(sid); ok && v.(coldDriverEntry).version == version {
		return v.(coldDriverEntry).driver
	}
	store, err := session.Open(path)
	if err != nil {
		return ""
	}
	hub := NewHub()
	hub.Seed(store.TimedMessages(""))
	driver := conversationDriver(hub.Snapshot().Messages, workID, handBackAfter)
	m.assistant.drivers.Store(sid, coldDriverEntry{version: version, driver: driver})
	return driver
}
