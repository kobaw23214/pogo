package web

// Notices to the Router (docs/assistant-mode-p0.md, "审批模式、完成通知与实时性"
// §4). Every run that ends a work item's turn — done, blocked, or asking the
// user to decide — records a notice with its report (NoticePending), and
// delivery sends all of an Agent's pending notices as one message.
//
// It sends only while the Router is free. While it runs, or while messages of
// the user's wait in its inbox to start, notices are held and the end of its
// run sends them. P0 woke the Router once per report and those runs queued up
// in front of the user's messages (a recall waited 54 seconds, first replies
// went from 4 to 31 seconds at p50); held and merged, notices cost at most one
// run per stretch of the Router's work, and after the user's.

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yosukeno/pogo/identity"
)

// assistantNoticeRetry is how soon held notices are looked at again when no
// run end of the Router sends them first (a compaction, a lost race).
var assistantNoticeRetry = 10 * time.Second

// assistantDeliverNotices sends the Router the notices its work items hold.
// grace leaves a notice younger than assistantNoticeGrace to the delivery
// that recorded it (a status read while that may still be under way).
func (m *Manager) assistantDeliverNotices(owner *identity.Scope, agentID string, grace bool) {
	// A status read when the ledger is known to hold no waiting notice reads
	// nothing (it runs on every poll).
	if v, ok := m.assistant.notices.Load(assistantKey(owner, agentID)); grace && ok && !v.(bool) {
		return
	}
	m.assistant.mu.Lock()
	l, err := m.loadLedgerLocked(owner, agentID)
	var due []workItem
	router := ""
	if err == nil {
		router = l.RouterSessionID
		cutoff := time.Now().Add(-assistantNoticeGrace).UnixMilli()
		for _, it := range l.Items {
			if it.NoticePending == "" || it.LastReport == nil || (grace && it.NoticeAt > cutoff) {
				continue
			}
			due = append(due, it)
		}
	}
	m.assistant.mu.Unlock()
	if len(due) == 0 || router == "" {
		return
	}
	fail := func(err error) {
		for _, it := range due {
			m.assistantEvent(owner, agentID, "notify_failed", map[string]any{"work_id": it.ID, "error": err.Error()})
		}
	}
	rs, err := m.Get(router)
	if err != nil {
		fail(err) // still pending: a later read or run end sends it
		return
	}
	if rs.inFlight() {
		m.assistantHoldNotices(owner, agentID)
		return
	}
	id, text := combinedWorkNotice(due)
	if _, err := rs.ReceiveInput(id, text, "queued", ""); err != nil && !errors.Is(err, errInboxConflict) {
		fail(err)
		return
	}
	m.clearPendingNotices(owner, agentID, due)
	for _, it := range due {
		m.assistantEvent(owner, agentID, "notify", map[string]any{"work_id": it.ID, "notice_id": id, "status": it.LastReport.Status,
			"end_reason": it.LastReport.EndReason, "together": len(due)})
	}
}

// inFlight reports a conversation that runs, or whose inbox holds messages
// about to start (the ones startNextQueuedInput would). For the Router, a
// notice now would be a run of its own queued behind them; for a work item's
// conversation, the user's work there is not over (assistant_handback.go).
func (s *Session) inFlight() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil || s.compacting || s.inboxStarting != "" {
		return true
	}
	for _, item := range s.inbox {
		if (item.Status == "queued" && item.Mode == "queued") || item.Status == "steering" {
			return true
		}
	}
	return false
}

// assistantHoldNotices looks again later, once per Agent at a time, in case
// no run end of the Router comes to send them.
func (m *Manager) assistantHoldNotices(owner *identity.Scope, agentID string) {
	key := assistantKey(owner, agentID)
	if _, waiting := m.assistant.noticeRetry.LoadOrStore(key, struct{}{}); waiting {
		return
	}
	owner = copyScope(owner)
	time.AfterFunc(assistantNoticeRetry, func() {
		m.assistant.noticeRetry.Delete(key)
		m.assistantGo(func() { m.assistantDeliverNotices(owner, agentID, false) })
	})
}

// clearPendingNotices marks the notices delivered, each only if it is still
// the one that was sent (a later run may have recorded a new one).
func (m *Manager) clearPendingNotices(owner *identity.Scope, agentID string, sent []workItem) {
	m.assistant.mu.Lock()
	defer m.assistant.mu.Unlock()
	l, err := m.loadLedgerLocked(owner, agentID)
	if err != nil {
		return
	}
	changed := false
	for _, s := range sent {
		if it := l.item(s.ID); it != nil && it.NoticePending == s.NoticePending {
			it.NoticePending, it.NoticeAt = "", 0
			changed = true
		}
	}
	if changed {
		_ = m.saveLedgerLocked(owner, l)
	}
}

// combinedWorkNotice is one message for the notices: a lone notice keeps its
// own id, so a repeated delivery is absorbed by the inbox; several go under
// one id of their own.
func combinedWorkNotice(due []workItem) (id, text string) {
	if len(due) == 1 {
		return due[0].NoticePending, workNotificationText(due[0], due[0].LastReport, "")
	}
	parts := make([]string, 0, len(due))
	for _, it := range due {
		parts = append(parts, workNotificationText(it, it.LastReport, ""))
	}
	return fmt.Sprintf("work-n%s-%d", strconv.FormatInt(time.Now().UnixMilli(), 36), len(due)), strings.Join(parts, "\n")
}
