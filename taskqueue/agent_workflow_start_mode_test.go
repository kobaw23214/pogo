package taskqueue

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
)

func TestAgentWorkflowCreateStartModeIdempotency(t *testing.T) {
	s, _ := testStore(t)
	req := af.EditRequest{Action: "create", RequestID: "default-start", Name: "manual", Steps: []af.Step{{ID: "review", Kind: "confirm", Prompt: "review"}}}
	created, reused, err := s.AWEdit("alice", "research", req)
	if err != nil || reused || created.StartMode != "" || created.EffectiveStartMode() != af.StartManual {
		t.Fatalf("default create %+v, reused=%v, err=%v", created, reused, err)
	}
	req.StartMode = af.StartManual
	replay, reused, err := s.AWEdit("alice", "research", req)
	if err != nil || !reused || replay.ID != created.ID || replay.DefinitionHash != created.DefinitionHash {
		t.Fatalf("explicit manual did not replay the default %+v, err=%v", replay, err)
	}
	req.StartMode = af.StartDataflow
	if _, _, err = s.AWEdit("alice", "research", req); !errors.Is(err, ErrConflict) {
		t.Fatalf("reused a create request ID for a different start mode: %v", err)
	}
	req.RequestID, req.StartMode = "unknown-start", "unknown"
	if _, _, err = s.AWEdit("alice", "research", req); !errors.Is(err, af.ErrInvalid) {
		t.Fatalf("accepted an invalid start mode: %v", err)
	}
}

func TestAgentWorkflowLegacyStartModesAcrossUpgrade(t *testing.T) {
	s, path := testStore(t)
	// Install actual old-format stored documents. The event ledger references
	// their original version IDs; it cannot be repaired by recalculating hashes.
	seed := func(id, state string) af.Definition {
		t.Helper()
		d := af.Definition{ID: id, OwnerID: "alice", AgentID: "research", Name: id, Revision: 1, Inputs: []af.Input{{Key: "topic"}}, Steps: []af.Step{{ID: "review", Kind: "confirm", Prompt: "review"}}}
		d.DefinitionHash = af.Hash(d)
		version, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		d.EnabledVersion = d.DefinitionHash
		draft, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.db.Exec(`INSERT INTO agent_workflow_definitions(id,owner_id,agent_id,definition) VALUES(?,?,?,?)`, id, d.OwnerID, d.AgentID, draft); err != nil {
			t.Fatal(err)
		}
		if _, err = s.db.Exec(`INSERT INTO agent_workflow_versions(workflow_id,version_id,definition) VALUES(?,?,?)`, id, d.DefinitionHash, version); err != nil {
			t.Fatal(err)
		}
		if state != "" {
			g, err := s.MCPCreateEventGrant(MCPEventGrant{OwnerID: d.OwnerID, AccountID: "instance", SourceName: "src", SourceFingerprint: "identity", IdentityMode: "operator"}, "admin")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.Exec(`INSERT INTO mcp_event_subscriptions(id,grant_id,event_name,arguments,agent_id,workflow_id,version_id,mapping,enabled,state,cursor,checkpoint_revision,updated_at) VALUES(?,?,?,CAST('{}' AS BLOB),?,?,?,CAST('{}' AS BLOB),?,?,?,7,100)`, id+"-sub", g.ID, "ticket", d.AgentID, id, d.DefinitionHash, state == "active", state, "saved-position"); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	if _, err := s.MCPSetEventEnabled(true, "admin"); err != nil {
		t.Fatal(err)
	}
	old := seed("bound", "active")
	legacyCreate := af.EditRequest{Action: "create", Name: old.Name, RequestID: "legacy-create", Steps: old.Steps, Inputs: old.Inputs}
	requestBytes, _ := json.Marshal(legacyCreate)
	responseBytes, _ := json.Marshal(old)
	if _, err := s.db.Exec(`INSERT INTO agent_workflow_edits(owner_id,agent_id,request_key,fingerprint,response) VALUES(?,?,?,?,?)`, old.OwnerID, old.AgentID, legacyCreate.RequestID, digest(requestBytes, nil), responseBytes); err != nil {
		t.Fatal(err)
	}
	seed("paused", "paused")
	seed("retired", "archived")
	seed("plain", "")
	// Allow the fixture to admit once under the semantics of the pre-upgrade
	// server. Remove the new table before reopening the physical database.
	if _, err := s.db.Exec(`INSERT INTO agent_workflow_legacy_dataflows(workflow_id,through_revision) VALUES(?,?)`, old.ID, old.Revision); err != nil {
		t.Fatal(err)
	}
	sub, err := s.MCPEventSubscription(old.OwnerID, "instance", "bound-sub")
	if err != nil {
		t.Fatal(err)
	}
	run := eventRun(old, "legacy-event-run")
	sub, receipt, _, err := s.AWAdmitMCPEvent(sub, "before-upgrade", eventString("after-first"), &run)
	if err != nil {
		t.Fatal(err)
	}
	versionBefore := awVersionRaw(t, s, "agent_workflow_versions", "definition", "version_id", old.DefinitionHash)
	runBefore := awVersionRaw(t, s, "agent_workflow_runs", "record", "id", run.ID)
	if _, err = s.db.Exec(`DROP TABLE agent_workflow_legacy_dataflows`); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	list, err := s.AWList("alice", "research")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"bound": af.StartDataflow, "paused": af.StartDataflow, "retired": af.StartManual, "plain": af.StartManual}
	for _, d := range list {
		if d.StartMode != "" || d.EffectiveStartMode() != want[d.ID] {
			t.Fatalf("%s classified as %q", d.ID, d.EffectiveStartMode())
		}
		delete(want, d.ID)
	}
	if len(want) != 0 {
		t.Fatalf("missing old definitions %v", want)
	}
	replay, reused, err := s.AWEdit(old.OwnerID, old.AgentID, legacyCreate)
	if err != nil || !reused || replay.ID != old.ID || replay.EffectiveStartMode() != af.StartDataflow {
		t.Fatalf("old create receipt did not replay %+v %v", replay, err)
	}
	legacyCreate.StartMode = af.StartManual
	if _, _, err = s.AWEdit(old.OwnerID, old.AgentID, legacyCreate); !errors.Is(err, ErrConflict) {
		t.Fatalf("explicit manual request reused old dataflow create receipt: %v", err)
	}
	ver, err := s.AWVersion(old.OwnerID, old.AgentID, old.ID, old.DefinitionHash)
	if err != nil || ver.EffectiveStartMode() != af.StartDataflow || af.Hash(ver) != old.DefinitionHash {
		t.Fatalf("legacy activation %+v %v", ver, err)
	}
	got, err := s.AWRun(old.OwnerID, old.AgentID, old.ID, run.ID)
	if err != nil || got.Definition.EffectiveStartMode() != af.StartDataflow || af.Hash(got.Definition) != old.DefinitionHash {
		t.Fatalf("legacy run %+v %v", got, err)
	}
	if !bytes.Equal(versionBefore, awVersionRaw(t, s, "agent_workflow_versions", "definition", "version_id", old.DefinitionHash)) || !bytes.Equal(runBefore, awVersionRaw(t, s, "agent_workflow_runs", "record", "id", run.ID)) {
		t.Fatal("migration mutated a retained snapshot")
	}
	next, err := s.MCPBeginEventReader(sub.ID)
	if err != nil || next.Cursor == nil || *next.Cursor != "after-first" || next.CheckpointRevision != sub.CheckpointRevision {
		t.Fatalf("lost checkpoint %+v %v", next, err)
	}
	next, err = s.MCPEventCheckpoint(next, next.Cursor, "active", false)
	if err != nil {
		t.Fatal(err)
	}
	next, duplicate, reused, err := s.AWAdmitMCPEvent(next, "before-upgrade", next.Cursor, nil)
	if err != nil || !reused || duplicate.RunID != receipt.RunID {
		t.Fatalf("lost old receipt %+v %v", duplicate, err)
	}
	mode := af.StartManual
	fresh, _, err := s.AWEdit(old.OwnerID, old.AgentID, af.EditRequest{Action: "patch", WorkflowID: old.ID, ExpectedRevision: 1, RequestID: "manual-draft", Operations: []af.Operation{{Op: "set_metadata", StartMode: &mode}}})
	if err != nil || fresh.StartMode != "" || fresh.EffectiveStartMode() != af.StartManual || fresh.EnabledVersion != old.DefinitionHash {
		t.Fatalf("new draft disturbed old activation %+v %v", fresh, err)
	}
	persisted, err := s.AWGet(old.OwnerID, old.AgentID, old.ID)
	if err != nil || persisted.EffectiveStartMode() != af.StartManual {
		t.Fatalf("bound flow reverted to dataflow after manual edit: %+v %v", persisted, err)
	}
	manualHistory, _, err := s.AWDefinitionVersion(old.OwnerID, old.AgentID, old.ID, fresh.DefinitionHash, fresh.Revision)
	if err != nil || manualHistory.EffectiveStartMode() != af.StartManual {
		t.Fatalf("manual revision inherited the historical binding %+v %v", manualHistory, err)
	}
	if _, err = s.AWCancel(old.OwnerID, old.AgentID, old.ID, run.ID); err != nil {
		t.Fatal(err)
	}
	retry := eventRun(got.Definition, "legacy-retry")
	retry.RetryOf = run.ID
	child, _, reused, err := s.AWAdmit(retry, "retry-before-upgrade-run")
	if err != nil || reused || child.VersionID != old.DefinitionHash || child.Definition.EffectiveStartMode() != af.StartDataflow {
		t.Fatalf("old event run did not retry with its frozen version %+v %v", child, err)
	}
	origin, err := s.MCPEventRunOrigin(child.ID)
	if err != nil || origin.SubscriptionID != next.ID || origin.RootRunID != run.ID {
		t.Fatalf("legacy retry lost its bound event origin %+v %v", origin, err)
	}
	if _, err = s.MCPControlSubscription(old.OwnerID, "instance", next.ID, "archive", next.Revision); err != nil {
		t.Fatal(err)
	}
	if err = initAgentWorkflowStartModes(s.db); err != nil {
		t.Fatal(err)
	}
	history, summary, err := s.AWDefinitionVersion(old.OwnerID, old.AgentID, old.ID, old.DefinitionHash, 1)
	if err != nil || history.EffectiveStartMode() != af.StartDataflow || summary.StartMode != af.StartDataflow {
		t.Fatalf("archiving last binding reclassified old version %+v %v", summary, err)
	}
	restored, _, err := s.AWEdit(old.OwnerID, old.AgentID, af.EditRequest{Action: "restore", WorkflowID: old.ID, ExpectedRevision: fresh.Revision, RequestID: "restore", VersionID: old.DefinitionHash, TargetRevision: 1})
	if err != nil || restored.StartMode != af.StartDataflow {
		t.Fatalf("restore lost original start mode %+v %v", restored, err)
	}
}
