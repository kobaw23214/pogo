package web

// The conversation goes back to the assistant by itself (docs/assistant-mode-
// p0.md, "跑完自动交还"). Writing in a work item's conversation makes the user
// its driver (conversationDriver): the assistant's follow-ups wait instead of
// cutting into their work. They used to wait until the user handed the
// conversation back by hand. Now it goes back once the user's run there is
// over — nothing of theirs runs, waits to start or works in the background,
// and the last run completed — and the follow-ups held for it go in. A run
// the user stopped, or one that failed, leaves it with them: they are still
// at it, until their next run completes or they hand it back.

import "github.com/yosukeno/pogo/identity"

// handBackDue reports a conversation the user's work no longer holds.
func (s *Session) handBackDue() bool {
	if s.inFlight() {
		return false
	}
	work := s.Hub().Work()
	// "" is no run since the conversation loaded: the user's last one ended
	// long ago.
	return work.BackgroundRunning == 0 && (work.EndReason == "completed" || work.EndReason == "")
}

// itemsIn lists the work items carried out in conversation sid that can still
// take a follow-up.
func (l *assistantLedger) itemsIn(sid string) []workItem {
	var out []workItem
	for _, it := range l.Items {
		if it.WorkerSessionID == sid && it.State != "dropped" {
			out = append(out, it)
		}
	}
	return out
}

// assistantHandBackDone gives conversation s back to the assistant for every
// item there the user drives, once their work is over (handBackDue).
func (m *Manager) assistantHandBackDone(s *Session, items []workItem) {
	if len(items) == 0 || !s.handBackDue() {
		return
	}
	msgs := s.Hub().Snapshot().Messages
	for _, it := range items {
		if conversationDriver(msgs, it.ID, it.HandBackAfter) == "user" {
			m.assistantHandBack(s.owner, s.studioID, it.ID)
		}
	}
}

// handBackOnRead hands back a conversation a status read finds driven by the
// user with their work over: one taken over before conversations went back
// by themselves, or one whose hand-back failed at the run end.
func (m *Manager) handBackOnRead(s *Session, it workItem, driver string) {
	if driver == "user" && s.handBackDue() {
		m.assistantGo(func() { m.assistantHandBackDone(s, []workItem{it}) })
	}
}

// assistantHandBack hands the conversation of item workID back the way the
// user's button does, delivering what waits there, once at a time per item.
func (m *Manager) assistantHandBack(owner *identity.Scope, agentID, workID string) error {
	key := assistantKey(owner, agentID) + "\x00" + workID
	if _, busy := m.assistant.handingBack.LoadOrStore(key, struct{}{}); busy {
		return nil
	}
	defer m.assistant.handingBack.Delete(key)
	err := m.assistantFollowupAction(owner, agentID, workID, "auto_hand_back", "")
	if err != nil {
		m.assistantEvent(owner, agentID, "work_followup_auto_hand_back_failed", map[string]any{"work_id": workID, "error": err.Error()})
	}
	return err
}
