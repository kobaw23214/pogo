package web

// 彻底删除: the workflow panel deletes a workflow together with its history
// (the ledger side, and why it takes two steps, is in
// taskqueue/agent_workflow_purge.go). What its Runs left outside the ledger
// goes too: the conversations their steps ran in, their folders under
// agents/<id>/.pogo-workflows (or the older workflow-runs), and the artifacts
// saved under the session directory. The usage ledger (.usage) is the
// server's and stays, as it does when a conversation is deleted.
//
//	purge          workflow_id, expected_revision: one workflow, deleted or not
//	purge_removed  workflows: [{workflow_id, expected_revision}]: what the
//	               removed list showed, each deleted or archived; one that
//	               cannot go is reported and the others still go
//
// Only the panel asks for these. A conversation's agent_workflow_edit does
// not declare them, and the host refuses them from a conversation too, so a
// model cannot delete a person's history.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/taskqueue"
)

// awPurgeBatch is the most workflows one purge_removed takes.
const awPurgeBatch = 200

type awPurgeTarget struct {
	WorkflowID       string `json:"workflow_id"`
	ExpectedRevision int    `json:"expected_revision"`
}

type awPurgeFailure struct {
	WorkflowID string `json:"workflow_id"`
	Status     int    `json:"status"`
	Error      string `json:"error"`
}

func awPurgeAction(action string) bool { return action == "purge" || action == "purge_removed" }

func (s *Server) agentWorkflowPurge(owner *identity.Scope, aid, source string, q agentWorkflowRequest, fields map[string]json.RawMessage, out map[string]any) (map[string]any, error) {
	if source != "" {
		return nil, awDenied("彻底删除只能由本人在工作流面板里操作")
	}
	accepts := []string{"workflow_id", "expected_revision"}
	if q.Action == "purge_removed" {
		accepts = []string{"workflows"}
	}
	for name := range fields {
		if name != "action" && name != "request_id" && name != "source_session_id" && !slices.Contains(accepts, name) {
			return nil, fmt.Errorf("%s 不接受 %s", q.Action, name)
		}
	}
	// Bindings that went with a workflow stop listening at once.
	defer s.events.wake()
	if q.Action == "purge" {
		if q.WorkflowID == "" || q.ExpectedRevision < 1 {
			return nil, errors.New("彻底删除需要 workflow_id 和 expected_revision")
		}
		if err := s.awPurge(owner, aid, q.WorkflowID, q.ExpectedRevision, false); err != nil {
			return nil, err
		}
		out["purged"] = []string{q.WorkflowID}
		return out, nil
	}
	if len(q.Workflows) == 0 || len(q.Workflows) > awPurgeBatch {
		return nil, fmt.Errorf("清空「已移除」需要 1–%d 个工作流", awPurgeBatch)
	}
	seen := map[string]bool{}
	for _, target := range q.Workflows {
		if target.WorkflowID == "" || target.ExpectedRevision < 1 || seen[target.WorkflowID] {
			return nil, errors.New("清空「已移除」的每一项都要有不重复的 workflow_id 和 expected_revision")
		}
		seen[target.WorkflowID] = true
	}
	purged, failed := []string{}, []awPurgeFailure{}
	for _, target := range q.Workflows {
		if err := s.awPurge(owner, aid, target.WorkflowID, target.ExpectedRevision, true); err != nil {
			failed = append(failed, awPurgeFailure{target.WorkflowID, awErrorStatus(err), err.Error()})
			continue
		}
		purged = append(purged, target.WorkflowID)
	}
	out["purged"], out["failed"] = purged, failed
	return out, nil
}

// awPurge deletes one workflow of the account's on this Agent with its
// history. If the conversations and files cannot all be removed, it stops
// with the workflow deleted and its rows kept, and can be asked again.
func (s *Server) awPurge(owner *identity.Scope, aid, wid string, expected int, removedOnly bool) error {
	db, err := s.mgr.taskRuns.database(true)
	if err != nil {
		return err
	}
	plan, err := db.AWPreparePurge(sessionResultOwnerKey(owner), aid, wid, expected, removedOnly)
	if err != nil {
		return err
	}
	if err = s.mgr.awPurgeLeftovers(owner, plan); err != nil {
		// The page says it in the person's language; what failed is for the log.
		slog.Warn("workflow purge stopped before its rows", "agent", aid, "workflow", wid, "err", err)
		return &awHTTPError{http.StatusInternalServerError, "运行留下的会话或文件没有删完，工作流还在「已移除」里，可以稍后再试"}
	}
	return db.AWPurge(plan)
}

// awPurgeLeftovers removes what the plan's Runs left outside the ledger.
// Each step is safe to repeat: what is already gone is skipped.
func (m *Manager) awPurgeLeftovers(owner *identity.Scope, plan taskqueue.AWPurgePlan) error {
	key := sessionResultOwnerKey(owner)
	for _, run := range plan.Runs {
		for _, id := range run.Sessions {
			// Only a conversation that this Run's own steps ran in, as its
			// first record says; a Run record naming any other is not followed.
			marker := m.agentWorkflowMarker(id)
			if marker == nil || marker.OwnerID != key || marker.AgentID != plan.AgentID || marker.WorkflowID != plan.WorkflowID || marker.RunID != run.ID {
				continue
			}
			if err := m.Delete(id); err != nil && !errors.Is(err, ErrNotFound) {
				return fmt.Errorf("执行会话 %s: %w", id, err)
			}
		}
		if err := m.awRemoveRunFolder(owner, plan.AgentID, run); err != nil {
			return fmt.Errorf("运行目录 %s: %w", run.ID, err)
		}
		if validID(run.ID) {
			if err := m.awRemoveArtifacts(run.ID); err != nil {
				return fmt.Errorf("运行产物 %s: %w", run.ID, err)
			}
		}
	}
	return nil
}

// awRemoveRunFolder removes a Run's folder when it is where this server makes
// them: agents/<id>/.pogo-workflows/<run>, or agents/<id>/workflow-runs/<run>
// around an older Run's workspace. Anything else is left alone.
func (m *Manager) awRemoveRunFolder(owner *identity.Scope, aid string, run taskqueue.AWPurgeRun) error {
	if run.Workspace == "" || !validID(run.ID) || !validAgentDirName(aid) {
		return nil
	}
	rel, err := m.awRelative(owner, run.Workspace)
	if err != nil {
		return nil
	}
	target := ""
	switch rel {
	case path.Join("agents", aid, awRunDirectory, run.ID):
		target = rel
	case path.Join("agents", aid, awLegacyRunDirectory, run.ID, "workspace"):
		target = path.Dir(rel)
	default:
		return nil
	}
	root, err := m.awRoot(owner)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(filepath.FromSlash(target))
}

func (m *Manager) awRemoveArtifacts(rid string) error {
	root, err := os.OpenRoot(m.cfg.SessionDir)
	if err != nil {
		return err
	}
	defer root.Close()
	// Every step's and item's artifact of the Run is under this folder (awArtifactPath).
	return root.RemoveAll(filepath.Join("agent-workflow-artifacts", rid))
}
