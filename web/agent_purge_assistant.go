package web

// What every account's assistant folder keeps of an Agent in files that are
// not named after it, for the Agent's deletion (agent_purge.go): the account
// assistant's work items delegated to it (super.ledger.json), the task
// inbox's note of when its runs were last looked at and which of them were
// opened (task-inbox.json), and the approval mode and view the account chose
// for it (approval-modes.json). The files step takes it out of all three;
// the workflows step takes it out of the task inboxes before, while the
// executions of its workflows can still be told apart (agentRunIDs). The
// files named after the Agent go in removeAgentAssistantFiles.
//
// A file that is there and cannot be read as what it is (not JSON, or a
// ledger of another version) is left as it is when its bytes name neither
// the Agent nor any of the runs being taken out: it keeps nothing of the
// Agent, and one account's broken file does not stop every deletion. One
// that names them, or whose bytes cannot be read at all, fails the step, to
// be asked again once someone has mended it.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/taskqueue"
)

// purgeAgentFromAssistantFiles takes the Agent out of the shared assistant
// files of every account that may have kept something of it. A file that is
// not there is fine and is not made; a file is written back only when
// something of the Agent was in it, so a second run changes nothing. A file
// that cannot be read as what it is but names neither the Agent nor any of
// its runs is left as it is, with a warning (unreadableAssistantFile); any
// other failure fails the step, so that the deletion stops and is asked
// again.
func (s *Server) purgeAgentFromAssistantFiles(aid string) error {
	if !validAgentDirName(aid) {
		return errors.New("invalid Agent id")
	}
	runs, err := s.agentRunIDs(aid)
	if err != nil {
		return fmt.Errorf("任务中心的执行记录: %w", err)
	}
	m := s.mgr
	for _, owner := range s.purgeOwners(aid) {
		if err := m.purgeAgentFromSuperLedger(owner, aid, runs); err != nil {
			return fmt.Errorf("总助理的工作记录: %w", err)
		}
		if err := m.purgeAgentFromTaskInbox(owner, aid, runs); err != nil {
			return fmt.Errorf("任务中心的已读记录: %w", err)
		}
		if err := m.purgeAgentFromApprovals(owner, aid, runs); err != nil {
			return fmt.Errorf("审批方式的记录: %w", err)
		}
	}
	return nil
}

// purgeAgentFromTaskInboxes is the task inbox part alone, for the workflows
// step: before any of the Agent's workflows goes, the executions of them are
// among its runs.
func (s *Server) purgeAgentFromTaskInboxes(aid string) error {
	runs, err := s.agentRunIDs(aid)
	if err != nil {
		return fmt.Errorf("任务中心的执行记录: %w", err)
	}
	for _, owner := range s.purgeOwners(aid) {
		if err := s.mgr.purgeAgentFromTaskInbox(owner, aid, runs); err != nil {
			return fmt.Errorf("任务中心的已读记录: %w", err)
		}
	}
	return nil
}

// agentRunIDs is the ids of the Agent's executions still in the task center,
// whatever made them: a workflow's executions carry their Agent's id as the
// schedules' and sentinels' do (taskqueue awRequest). At the workflows step,
// before any of its workflows goes, that is every one of them; at the files
// step, those of its schedules and sentinels, whose rows go later, in the
// ledger step. They are opaque ids that name nothing, capped at
// taskInboxOpened and pushed out by newer ones.
func (s *Server) agentRunIDs(aid string) (map[string]bool, error) {
	db, err := s.mgr.taskRuns.database(false)
	if err != nil || db == nil {
		return nil, err
	}
	runs, err := db.List(taskqueue.Filter{AgentID: aid})
	if err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(runs))
	for _, r := range runs {
		ids[r.ID] = true
	}
	return ids, nil
}

// unreadableAssistantFile decides about an assistant file that is there and
// cannot be read as what it is, for why: when its bytes name neither the
// Agent nor any of runs it is left as it is, with a warning that names its
// path and not what it holds (nil); when they do, the step fails with why.
func unreadableAssistantFile(path string, raw []byte, aid string, runs map[string]bool, why error) error {
	if bytes.Contains(raw, []byte(aid)) {
		return why
	}
	for id := range runs {
		if bytes.Contains(raw, []byte(id)) {
			return why
		}
	}
	slog.Warn("agent purge: left an assistant file that cannot be read and does not name the Agent", "agent", aid, "path", path)
	return nil
}

// purgeAgentFromSuperLedger removes every work item the account assistant
// delegated to the Agent, whatever its state: an item carries the task's
// text, the Agent's name and its conversation, and a closed item is kept
// for the record only, which the Agent no longer has. The rest of the
// ledger, its next item number included, stays as it was.
func (m *Manager) purgeAgentFromSuperLedger(owner *identity.Scope, aid string, runs map[string]bool) error {
	// superLedgerMu alone: nothing here takes Manager.mu or a Session lock.
	superLedgerMu.Lock()
	defer superLedgerMu.Unlock()
	// Not loadSuperLedgerLocked: it hands back an empty ledger for one that
	// is not there, and saving it would make one.
	path := m.superLedgerPath(owner)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	l, err := decodeSuperLedger(raw)
	if err != nil {
		return unreadableAssistantFile(path, raw, aid, runs, err)
	}
	kept := slices.DeleteFunc(slices.Clone(l.Items), func(it superItem) bool { return it.AgentID == aid })
	if len(kept) == len(l.Items) {
		return nil
	}
	l.Items = kept
	return m.saveSuperLedgerLocked(owner, l)
}

// purgeAgentFromTaskInbox removes when the account last looked at the
// Agent's runs as a whole, and the runs of it the account opened one by one
// that runs names.
func (m *Manager) purgeAgentFromTaskInbox(owner *identity.Scope, aid string, runs map[string]bool) error {
	taskInboxMu.Lock()
	defer taskInboxMu.Unlock()
	// Not loadTaskInboxLocked: it makes an inbox that is not there, and an
	// account that never had one would then take everything before as read.
	path := m.taskInboxPath(owner)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var in taskInbox
	if err := json.Unmarshal(raw, &in); err != nil {
		return unreadableAssistantFile(path, raw, aid, runs, fmt.Errorf("task inbox: %w", err))
	}
	_, seen := in.Seen[aid]
	delete(in.Seen, aid)
	opened := slices.DeleteFunc(slices.Clone(in.Opened), func(id string) bool { return runs[id] })
	if !seen && len(opened) == len(in.Opened) {
		return nil
	}
	in.Opened = opened
	if in.Seen == nil {
		in.Seen = map[string]int64{}
	}
	if in.Opened == nil {
		in.Opened = []string{}
	}
	return m.saveTaskInboxLocked(owner, in)
}

// purgeAgentFromApprovals removes the account's standing choices for the
// Agent: its approval mode and where it works with it (approval.go). They
// are in the file and, once anything has read it since the server started,
// in the copy of it kept then (loadApprovalLocked), which every reader goes
// by and the next choice writes back whole. The entry goes from each of the
// two that has it, and the file is read whether or not a copy is kept: the
// copy kept of a file that could not be read is empty and says nothing of
// what the file holds. A file that cannot be read as choices is decided on
// as the other assistant files are (unreadableAssistantFile) and is never
// written; one that can is written back from what it holds, as
// loadApprovalLocked reads it, and only when the Agent is in it. Nothing
// read here is kept in place of the copy.
func (m *Manager) purgeAgentFromApprovals(owner *identity.Scope, aid string, runs map[string]bool) error {
	m.assistant.approvalMu.Lock()
	defer m.assistant.approvalMu.Unlock()
	path := m.approvalPath(owner)
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Not made: a copy that names the Agent loses it below all the same.
	case err != nil:
		return err
	default:
		var read approvalFile
		if err := json.Unmarshal(raw, &read); err != nil {
			// Left as it is when it does not name the Agent. The copy still
			// can, kept of what was written before the file broke.
			if err := unreadableAssistantFile(path, raw, aid, runs, fmt.Errorf("approval modes: %w", err)); err != nil {
				return err
			}
		} else if _, ok := read.Agents[aid]; ok {
			// As loadApprovalLocked has it.
			if err := m.saveApprovalLocked(owner, approvalsWithout(&approvalFile{Version: 1, Agents: read.Agents}, aid)); err != nil {
				return err
			}
		}
	}
	// The copy is changed after the file, on a clone: a write that fails
	// leaves the entry in the copy too, so asking again tries again.
	if v, kept := m.assistant.approval.Load(path); kept {
		f := v.(*approvalFile)
		if _, ok := f.Agents[aid]; ok {
			m.assistant.approval.Store(path, approvalsWithout(f, aid))
		}
	}
	return nil
}

// approvalsWithout is a copy of f without the Agent's entry.
func approvalsWithout(f *approvalFile, aid string) *approvalFile {
	next := &approvalFile{Version: f.Version, Agents: maps.Clone(f.Agents)}
	delete(next.Agents, aid)
	return next
}
