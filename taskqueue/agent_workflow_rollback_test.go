package taskqueue

import (
	"encoding/json"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
)

// r75's list decodes every current definition, ignores unknown start_mode,
// and rejects the entire list when even one supported-content hash disagrees.
func TestWorkflowRollbackMixedList(t *testing.T) {
	s, _ := testStore(t)
	for _, mode := range []string{af.StartManual, af.StartDataflow} {
		d, _, err := s.AWEdit("alice", "research", af.EditRequest{Action: "create", RequestID: mode, Name: mode, StartMode: mode, Steps: []af.Step{{ID: "review", Kind: "confirm", Prompt: "review"}}})
		if err != nil {
			t.Fatal(err)
		}
		checkR75WorkflowProjection(t, s, d)
		trial := awRunFixture(d, "trial-"+mode)
		trial.Inputs = nil
		if _, _, _, err = s.AWAdmit(trial, trial.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = s.db.Exec(`UPDATE agent_workflow_runs SET record=CAST(json_set(CAST(record AS TEXT),'$.status','completed') AS BLOB) WHERE id=?`, trial.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = s.AWEnable(d.OwnerID, d.AgentID, d.ID, d.Revision, d.DefinitionHash, true, trial.ID); err != nil {
			t.Fatalf("the completed %s trial could not enable its reviewed native hash: %v", mode, err)
		}
	}
}
func checkR75WorkflowProjection(t *testing.T, s *Store, d af.Definition) {
	t.Helper()
	var raw []byte
	if err := s.db.QueryRow("SELECT definition FROM agent_workflow_definitions WHERE id=?", d.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var r75 af.Definition
	if err := json.Unmarshal(raw, &r75); err != nil {
		t.Fatal(err)
	}
	if r75.StartMode == af.StartManual {
		t.Errorf("current manual definition persisted start_mode: %s", raw)
	}
	r75.StartMode = ""
	if r75.DefinitionHash != af.Hash(r75) {
		t.Errorf("r75 rejects %s list row: stored %s, r75 computes %s", d.EffectiveStartMode(), r75.DefinitionHash, af.Hash(r75))
	}
	native, err := s.AWGet(d.OwnerID, d.AgentID, d.ID)
	if err != nil || native.DefinitionHash != d.DefinitionHash || native.EffectiveStartMode() != d.EffectiveStartMode() {
		t.Fatalf("new reader changed identity or mode: %+v %v", native, err)
	}
}

func TestWorkflowRollbackMigratesAlreadyIssuedExplicitModes(t *testing.T) {
	s, path := testStore(t)
	// Recreate the on-disk format of the first release that wrote start_mode.
	// The immutable history, activation and run must all keep their old keys.
	if _, err := s.db.Exec(`DROP TRIGGER agent_workflow_reject_projection_start; DROP TABLE agent_workflow_start_projections;
 ALTER TABLE agent_workflow_legacy_dataflows DROP COLUMN through_revision`); err != nil {
		t.Fatal(err)
	}
	seeds := make(map[string]af.Definition)
	for _, mode := range []string{af.StartManual, af.StartDataflow} {
		d := af.Definition{ID: mode, OwnerID: "alice", AgentID: "research", Name: mode, Revision: 1, Steps: []af.Step{{ID: "review", Kind: "confirm", Prompt: "review"}}, StartMode: mode}
		d.DefinitionHash = af.Hash(d)
		frozen, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		d.EnabledVersion = d.DefinitionHash
		body, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.db.Exec(`INSERT INTO agent_workflow_definitions(id,owner_id,agent_id,definition) VALUES(?,?,?,?)`, d.ID, d.OwnerID, d.AgentID, body); err != nil {
			t.Fatal(err)
		}
		if _, err = s.db.Exec(`INSERT INTO agent_workflow_versions(workflow_id,version_id,definition) VALUES(?,?,?)`, d.ID, d.DefinitionHash, frozen); err != nil {
			t.Fatal(err)
		}
		if _, err = s.db.Exec(`INSERT INTO agent_workflow_edits(owner_id,agent_id,request_key,fingerprint,response) VALUES(?,?,?,?,?)`, d.OwnerID, d.AgentID, d.ID, "recorded", frozen); err != nil {
			t.Fatal(err)
		}
		run := eventRun(d, "run-"+mode)
		runBody, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.db.Exec(`INSERT INTO agent_workflow_runs(id,owner_id,agent_id,workflow_id,created_at,record) VALUES(?,?,?,?,?,?)`, run.ID, d.OwnerID, d.AgentID, d.ID, 1, runBody); err != nil {
			t.Fatal(err)
		}
		seeds[mode] = d
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for mode, old := range seeds {
		checkR75WorkflowProjection(t, s, old)
		history, _, err := s.AWDefinitionVersion(old.OwnerID, old.AgentID, old.ID, old.DefinitionHash, old.Revision)
		if err != nil || history.StartMode != mode || history.DefinitionHash != old.DefinitionHash {
			t.Fatalf("changed retained %s definition: %+v %v", mode, history, err)
		}
		run, err := s.AWRun(old.OwnerID, old.AgentID, old.ID, "run-"+mode)
		if err != nil || run.VersionID != old.DefinitionHash || run.Definition.StartMode != mode {
			t.Fatalf("changed retained %s run: %+v %v", mode, run, err)
		}
		restored, _, err := s.AWEdit(old.OwnerID, old.AgentID, af.EditRequest{Action: "restore", WorkflowID: old.ID, ExpectedRevision: old.Revision, VersionID: old.DefinitionHash, TargetRevision: old.Revision, RequestID: "restore-" + mode})
		if err != nil || restored.EffectiveStartMode() != mode || restored.EnabledVersion != old.DefinitionHash {
			t.Fatalf("restore changed native reference: %+v %v", restored, err)
		}
		checkR75WorkflowProjection(t, s, restored)
		if mode == af.StartManual {
			if restored.StartMode != "" {
				t.Fatalf("restoring an old manual version wrote explicit %s", restored.StartMode)
			}
			_, err = s.AWEnable(old.OwnerID, old.AgentID, old.ID, restored.Revision, restored.DefinitionHash, true)
			if err != nil {
				t.Fatal(err)
			}
			r := awRunFixture(restored, "restored-manual")
			// The historical fixture has no input fields.
			r.Inputs = nil
			if _, _, _, err = s.AWAdmit(r, "restored-manual"); err != nil {
				t.Fatal(err)
			}
			var clean bool
			if err = s.db.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM agent_workflow_versions WHERE version_id=? AND json_type(CAST(definition AS TEXT),'$.start_mode') IS NOT NULL)
 AND NOT EXISTS(SELECT 1 FROM agent_workflow_edits WHERE request_key='restore-manual' AND json_type(CAST(response AS TEXT),'$.start_mode') IS NOT NULL)
 AND NOT EXISTS(SELECT 1 FROM agent_workflow_runs WHERE id='restored-manual' AND json_type(CAST(record AS TEXT),'$.definition.start_mode') IS NOT NULL)`, restored.DefinitionHash).Scan(&clean); err != nil || !clean {
				t.Fatalf("restored manual snapshot included start_mode: %v", err)
			}
		}
	}
}

func TestWorkflowRollbackRejectsProjectionOnlyStarts(t *testing.T) {
	s, _ := testStore(t)
	for _, mode := range []string{af.StartDataflow, af.StartManual} {
		d, _, err := s.AWEdit("alice", "research", af.EditRequest{Action: "create", RequestID: mode, Name: mode, StartMode: mode, Steps: []af.Step{{ID: "review", Kind: "confirm", Prompt: "review"}}})
		if err != nil {
			t.Fatal(err)
		}
		var projected af.Definition
		raw := awVersionRaw(t, s, "agent_workflow_definitions", "definition", "id", d.ID)
		if err = json.Unmarshal(raw, &projected); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name             string
			def              af.Definition
			trial, fromSaved bool
			retry            string
			blocked          bool
		}{
			{"saved", projected, false, true, "", mode == af.StartDataflow},
			{"activated", projected, false, false, "", mode == af.StartDataflow},
			{"trial", projected, true, false, "", false},
			{"retry", projected, false, true, "prior", false},
			{"native", d, false, false, "", false},
		} {
			// This INSERT is where the r75 store records its validated run,
			// before enqueue or idempotency receipt in the same transaction.
			r := eventRun(tc.def, mode+"-"+tc.name)
			r.Trial, r.FromSaved, r.RetryOf = tc.trial, tc.fromSaved, tc.retry
			r.Inputs = nil
			r, err = normalizeAWRun(r)
			if err != nil {
				t.Fatal(err)
			}
			if tc.trial {
				r.Status = af.Cancelled
			}
			body, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.db.Exec(`INSERT INTO agent_workflow_runs(id,owner_id,agent_id,workflow_id,created_at,record) VALUES(?,?,?,?,?,?)`, r.ID, d.OwnerID, d.AgentID, d.ID, 1, body)
			if (err != nil) != tc.blocked {
				t.Errorf("%s %s projection run: blocked=%t err=%v", mode, tc.name, tc.blocked, err)
			}
		}
		history, err := s.AWVersions(d.OwnerID, d.AgentID, d.ID, 0)
		if err != nil || len(history.Versions) != 1 || history.Versions[0].StartMode != mode {
			t.Errorf("r75 trial broke the native %s version history: %+v %v", mode, history, err)
		}
		rename := "edited"
		if _, _, err = s.AWEdit(d.OwnerID, d.AgentID, af.EditRequest{Action: "patch", WorkflowID: d.ID, RequestID: "rename-" + mode, ExpectedRevision: d.Revision, Operations: []af.Operation{{Op: "set_metadata", Name: &rename}}}); err != nil {
			t.Fatal(err)
		}
		version, _, err := s.AWDefinitionVersion(d.OwnerID, d.AgentID, d.ID, projected.DefinitionHash, d.Revision)
		if err != nil || version.DefinitionHash != d.DefinitionHash || version.EffectiveStartMode() != mode {
			t.Fatalf("r75 Run's historical version was lost on edit: %+v %v", version, err)
		}
		oldTrial, err := s.AWRun(d.OwnerID, d.AgentID, d.ID, mode+"-trial")
		if err != nil || oldTrial.Definition.EffectiveStartMode() != mode || oldTrial.VersionID != projected.DefinitionHash {
			t.Fatalf("lost identity or mode of old-version trial: %+v %v", oldTrial, err)
		}
		retry := oldTrial
		retry.ID, retry.RetryOf = mode+"-real-retry", oldTrial.ID
		if _, _, _, err = s.AWAdmit(retry, retry.ID); err != nil {
			t.Fatalf("r75 trial retry rejected: %v", err)
		}

	}
}
