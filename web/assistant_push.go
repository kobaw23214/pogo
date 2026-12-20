package web

// Pushing assistant work to its viewers (docs/assistant-mode-p0.md, "审批模式、
// 完成通知与实时性" §3). The assistant window learned about the conversations
// its work runs in by polling GET /api/apps/{aid}/assistant: every 2.5 s while
// work ran, 15 s when idle, so a finished run or a new approval card showed up
// a poll later, and each poll copied every running conversation whole. Now
// a change to work signals the subscribed Router and worker streams; their
// viewers fetch the same status. Polling backs up stream delivery.
//
// The changes pushed: a run of a conversation of the Agent starting or ending,
// a call starting or ending (the card names the step a session is on), an
// approval card or a question coming or going, a background job starting
// or ending (Hub.Observe on every Studio conversation that is not a Router or
// a background execution), and every save of the ledger. Bursts are merged:
// one push per assistantPushDelay per Agent and owner.

import (
	"time"

	"github.com/yosukeno/pogo/identity"
)

// assistantPushDelay merges the changes that come together into one push.
var assistantPushDelay = 150 * time.Millisecond

func assistantKey(owner *identity.Scope, agentID string) string {
	return sessionResultOwnerKey(owner) + "\x00" + agentID
}

func copyScope(owner *identity.Scope) *identity.Scope {
	if owner == nil {
		return nil
	}
	c := *owner
	return &c
}

// assistantGo runs f on a goroutine of its own unless the Manager is closing,
// and Close waits for it: what it does writes the Agent's records, which must
// not outlive the Manager (or a test's temporary directory).
func (m *Manager) assistantGo(f func()) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		f()
	}()
}

// assistantWorkerObserver is the observer of a conversation the assistant may
// hand work to: the events that change a work item's status push.
func (m *Manager) assistantWorkerObserver(owner *identity.Scope, agentID string) func(Event) {
	owner = copyScope(owner)
	return func(e Event) {
		switch e.Type {
		case EvRunStart, EvRunEnd, EvToolStart, EvToolEnd, EvGateRequest, EvGateResolved, EvGateAuto, EvUserInputRequest, EvUserInputResolved, EvShellTaskStart, EvShellTaskEnd, EvSubagentStart, EvSubagentEnd:
			m.assistantWorkChanged(owner, agentID)
		}
	}
}

// sessionNudgeObserver is the observer that tells the owning account's pages,
// wherever they are open, that this conversation started or stopped running
// or waiting for them (activity_stream.go). Not every event: a list shows
// "running" and "waiting", and when a conversation a provider's usage limit
// stopped goes on by itself (resume_later.go), so only what changes those. An
// approval the policy gave on its own changes none of them.
func (m *Manager) sessionNudgeObserver(owner *identity.Scope, sid string) func(Event) {
	owner = copyScope(owner)
	return func(e Event) {
		if owner == nil || m.sessionNudge == nil {
			return
		}
		switch e.Type {
		case EvRunStart, EvRunEnd, EvGateRequest, EvGateResolved, EvUserInputRequest, EvUserInputResolved, EvResumeChanged:
			m.sessionNudge(owner, sid, nudgeRun)
		}
	}
}

// Collect the source of each workflow in the same burst, even when its handoff
// was archived while the workflow was running. The push lock is independent of
// the ledger: saveLedgerLocked can signal a change while holding its own lock.
func (m *Manager) assistantWorkChanged(owner *identity.Scope, agentID string, workflowSources ...string) {
	key := assistantKey(owner, agentID)
	m.assistant.pushMu.Lock()
	if m.assistant.pushes == nil {
		m.assistant.pushes = make(map[string]map[string]struct{})
	}
	sources, pending := m.assistant.pushes[key]
	if !pending {
		sources = make(map[string]struct{})
		m.assistant.pushes[key] = sources
	}
	for _, source := range workflowSources {
		if source != "" {
			sources[source] = struct{}{}
		}
	}
	m.assistant.pushMu.Unlock()
	if pending {
		return
	}
	owner = copyScope(owner)
	time.AfterFunc(assistantPushDelay, func() {
		m.assistant.pushMu.Lock()
		delete(m.assistant.pushes, key)
		m.assistant.pushMu.Unlock()
		m.assistantGo(func() { m.assistantPush(owner, agentID, sources) })
	})
}

// A standalone worker tab has no Router stream. Signal both views of the
// ledger, limiting fan-out to open conversations with listeners. Archived
// transcripts are never loaded or enumerated for this.
func (m *Manager) assistantPush(owner *identity.Scope, agentID string, sources map[string]struct{}) {
	key := assistantKey(owner, agentID)
	targets, ok := m.assistant.pushSessions.Load(key)
	if !ok {
		m.assistant.mu.Lock()
		_, err := m.loadLedgerLocked(owner, agentID)
		m.assistant.mu.Unlock()
		if err != nil {
			return
		}
		targets, ok = m.assistant.pushSessions.Load(key)
	}
	if !ok {
		return
	}
	ids := targets.(map[string]struct{})
	if len(ids) == 0 && len(sources) == 0 {
		return
	}
	m.mu.Lock()
	var hubs []*Hub
	for id, sess := range m.sessions {
		_, linked := ids[id]
		_, source := sources[id]
		if (linked || source) && sess.studioID == agentID && sameOwner(sess.owner, owner) {
			hubs = append(hubs, sess.Hub())
		}
	}
	m.mu.Unlock()
	for _, hub := range hubs {
		if hub.Subscribers() > 0 {
			hub.Publish(Event{Type: EvAssistantWork, AssistantAgentID: agentID})
		}
	}
}

// liveDriverEntry caches who follows a loaded conversation for as long as its
// messages do not change: working it out reads them all.
type liveDriverEntry struct {
	messages int
	workID   string
	handBack string
	driver   string
}

func (m *Manager) liveDriver(s *Session, it workItem, messages int) string {
	if v, ok := m.assistant.liveDrivers.Load(s.ID); ok {
		if e := v.(liveDriverEntry); e.messages == messages && e.workID == it.ID && e.handBack == it.HandBackAfter {
			return e.driver
		}
	}
	snap := s.Hub().Snapshot()
	driver := conversationDriver(snap.Messages, it.ID, it.HandBackAfter)
	m.assistant.liveDrivers.Store(s.ID, liveDriverEntry{messages: len(snap.Messages), workID: it.ID, handBack: it.HandBackAfter, driver: driver})
	return driver
}
