package web

import (
	"encoding/json"
	"os"
	"strings"
	"sync"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/session"
)

type assistantWorkflowAction struct {
	Kind       string `json:"kind"`
	WorkflowID string `json:"workflow_id"`
	RunID      string `json:"run_id"`
	TurnID     string `json:"turn_id"`
	Name       string `json:"name"`
	StepID     string `json:"step_id,omitempty"`
}

type workflowReceiptOwner struct{ work, turn, workflow string }
type workflowReceiptIndex struct {
	mu    sync.Mutex
	file  os.FileInfo
	byRun map[string]workflowReceiptOwner
}

func workflowReceiptOwners(store *session.Store, agentID string) map[string]workflowReceiptOwner {
	result := map[string]workflowReceiptOwner{}
	for _, entry := range store.ToolReceipts("agent_workflow_run") {
		var receipt struct {
			Type, Group, Action string
			Result              struct {
				OK      bool
				Reused  bool
				AgentID string `json:"agent_id"`
				Run     struct {
					ID         string
					WorkflowID string `json:"workflow_id"`
				}
			}
		}
		if json.Unmarshal(entry.Details, &receipt) != nil || receipt.Type != "agent_workflow" || receipt.Group != "run" ||
			!receipt.Result.OK || receipt.Result.Reused || receipt.Result.AgentID != agentID || receipt.Result.Run.ID == "" || receipt.Result.Run.WorkflowID == "" {
			continue
		}
		switch receipt.Action {
		case "start", "trial", "run_saved", "retry":
		default:
			continue
		}
		id := receipt.Result.Run.ID
		if _, exists := result[id]; exists {
			continue
		}
		// A directly issued admission is also final: an idempotent replay
		// made later by a delegation cannot acquire it.
		owner := workflowReceiptOwner{}
		work, ok := strings.CutPrefix(entry.InboxID, "brief-")
		if followup, found := strings.CutPrefix(entry.InboxID, "followup-"); found {
			work, _, ok = strings.Cut(followup, "-")
		}
		if ok && workIDPattern.MatchString(work) && entry.RunID != "" {
			owner = workflowReceiptOwner{work, entry.RunID, receipt.Result.Run.WorkflowID}
		}
		result[id] = owner
	}
	return result
}

// Once an admission is found, further appends to the same transcript cannot
// change its origin. New run IDs trigger a rescan only if the file changed.
// The small cache retains neither chat content nor the tool's response.
func (m *Manager) assistantWorkflowReceipt(agentID, sid, runID string) workflowReceiptOwner {
	if !validID(sid) || runID == "" {
		return workflowReceiptOwner{}
	}
	type scope struct{ agent, session string }
	key := scope{agentID, sid}
	value, _ := m.assistant.workflowReceipts.LoadOrStore(key, new(workflowReceiptIndex))
	index := value.(*workflowReceiptIndex)
	index.mu.Lock()
	defer index.mu.Unlock()
	path := m.transcriptPath(sid)
	info, err := os.Stat(path)
	if err != nil {
		m.assistant.workflowReceipts.CompareAndDelete(key, index)
		return workflowReceiptOwner{}
	}
	if index.file != nil && os.SameFile(index.file, info) {
		owner, known := index.byRun[runID]
		if (index.file.Size() == info.Size() && index.file.ModTime().Equal(info.ModTime())) ||
			(known && info.Size() > index.file.Size()) {
			return owner
		}
	}
	store, err := session.Open(path)
	if err != nil {
		return workflowReceiptOwner{}
	}
	index.byRun = workflowReceiptOwners(store, agentID)
	index.file = info
	return index.byRun[runID]
}

// Project workflow actions onto a page of delegations. An active confirmation
// stays visible on the main status/attention endpoints even if its originating
// conversation's completed report has already moved to the history archive.
func (m *Manager) assistantWorkflowActions(owner *identity.Scope, agent studioAgent, items []workStatus, includeTrials, archivedWaits bool) ([]workStatus, error) {
	if m.taskRuns == nil || (len(items) == 0 && !archivedWaits) {
		return items, nil
	}
	db, err := m.taskRuns.database(false)
	if err != nil || db == nil {
		return items, err
	}
	rows, err := db.AWReviewRuns(sessionResultOwnerKey(owner), agent.ID, includeTrials)
	if err != nil || len(rows) == 0 {
		return items, err
	}
	agent.Tools = m.studioNativeSelection(agent)
	caps := awCaps(agent, agent.Status == "ready")
	type link struct{ session, work string }
	index := make(map[link]int, len(items))
	sessions := map[string]bool{}
	for i, item := range items {
		index[link{item.WorkerSessionID, item.ID}] = i
		sessions[item.WorkerSessionID] = true
	}
	var archived map[link]workItem
	for _, row := range rows {
		action := assistantWorkflowAction{WorkflowID: row.WorkflowID, RunID: row.ID, Name: row.Name}
		waiting := row.Status == af.WaitingConfirmation
		if waiting {
			if !caps.Confirm || row.StepID == "" {
				continue
			}
			action.Kind, action.StepID = "confirm_step", row.StepID
		} else {
			if !caps.Enable {
				continue
			}
			action.Kind = "review_trial"
		}
		if !sessions[row.SourceSessionID] && !(waiting && archivedWaits) {
			continue
		}
		ref := m.assistantWorkflowReceipt(agent.ID, row.SourceSessionID, row.ID)
		if ref.work == "" || ref.workflow != row.WorkflowID {
			continue
		}
		key := link{row.SourceSessionID, ref.work}
		i, found := index[key]
		if !found {
			if !waiting || !archivedWaits {
				continue
			}
			if archived == nil {
				old, err := m.assistantArchived(owner, agent.ID)
				if err != nil {
					return nil, err
				}
				archived = make(map[link]workItem, len(old))
				for _, it := range old {
					archived[link{it.WorkerSessionID, it.ID}] = it
				}
			}
			it, ok := archived[key]
			if !ok || it.State == "dropped" {
				continue
			}
			i = len(items)
			index[key] = i
			items = append(items, m.workStatus(it, includeTrials))
		}
		if items[i].State != "dropped" {
			action.TurnID = ref.turn
			items[i].WorkflowActions = append(items[i].WorkflowActions, action)
		}
	}
	return items, nil
}
