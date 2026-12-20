package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
)

func awSecurityConfirmFlow(t *testing.T, h *muHarness, aid string) af.Definition {
	t.Helper()
	return awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, aid, "edit", map[string]any{
		"action": "create", "request_id": "security-flow", "name": "独立资料边界测试",
		"steps": []af.Step{{ID: "review", Kind: "confirm", Prompt: "请本人检查冻结资料"}},
	}, 200), "workflow")
}

func TestAgentWorkflowRejectsAncestorSymlinksAcrossUsers(t *testing.T) {
	for _, container := range []string{"agent-directory", "run-container"} {
		t.Run(container, func(t *testing.T) {
			h := newMultiuserHarness(t, func(int) (llm.Response, error) {
				t.Fatal("rejected input called model")
				return textTurn("unused"), nil
			})
			a := awTestAgent(t, h, "文件边界助手")
			d := awSecurityConfirmFlow(t, h, a.ID)
			aliceRoot := h.mgr.UserRoot(identity.LocalScope("alice"))
			bobRoot := h.mgr.UserRoot(identity.LocalScope("bob"))
			foreign := filepath.Join(bobRoot, "private-materials")
			if e := os.MkdirAll(foreign, 0700); e != nil {
				t.Fatal(e)
			}
			secret := filepath.Join(foreign, "secret.md")
			if e := os.WriteFile(secret, []byte("BOB-PRIVATE-MATERIAL"), 0600); e != nil {
				t.Fatal(e)
			}
			agentDir := filepath.Join(aliceRoot, "agents", a.ID)
			link := agentDir
			if container == "run-container" {
				link = filepath.Join(agentDir, awRunDirectory)
			}
			// Saving now creates the real directory. Replace that directory
			// after the save to exercise the run's own ownership checks.
			if e := os.Rename(link, link+".original"); e != nil {
				t.Fatal(e)
			}
			if e := os.Symlink(foreign, link); e != nil {
				t.Fatal(e)
			}
			body := map[string]any{"action": "trial", "workflow_id": d.ID, "request_id": "reject-symlink", "expected_revision": d.Revision, "expected_hash": d.DefinitionHash}
			if container == "agent-directory" {
				body["files"] = []string{"secret.md"}
			}
			awTestCall(t, h, aliceToken, a.ID, "run", body, 400)
			rows, e := os.ReadDir(foreign)
			if e != nil || len(rows) != 1 || rows[0].Name() != "secret.md" {
				t.Fatalf("foreign data was written/deleted: %v %v", rows, e)
			}
			b, e := os.ReadFile(secret)
			if e != nil || string(b) != "BOB-PRIVATE-MATERIAL" {
				t.Fatal("foreign source changed", e)
			}
			runs := awTestValue[[]af.Run](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "runs", "workflow_id": d.ID}, 200), "runs")
			if len(runs) != 0 {
				t.Fatal("escaped workspace was admitted")
			}
		})
	}
}

func TestAgentWorkflowInputsFreezeAndTamperedRetryRejected(t *testing.T) {
	h := newMultiuserHarness(t, func(int) (llm.Response, error) {
		t.Fatal("confirmation-only flow called model")
		return textTurn("unused"), nil
	})
	a := awTestAgent(t, h, "冻结资料助手")
	source := h.studioConversationAs(aliceToken, a.ID)
	d := awSecurityConfirmFlow(t, h, a.ID)
	data := []byte("QA-FROZEN-INPUT original material")
	path := filepath.Join(h.session(source).cwd, "source.md")
	if e := os.WriteFile(path, data, 0600); e != nil {
		t.Fatal(e)
	}
	accepted := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "trial", "workflow_id": d.ID, "request_id": "freeze", "expected_revision": d.Revision, "expected_hash": d.DefinitionHash, "source_session_id": source, "files": []string{"source.md"}}, 200), "run")
	awTestRun(t, h, aliceToken, a.ID, d.ID, accepted.ID, af.WaitingConfirmation)
	owner := identity.LocalScope("alice")
	private, e := taskRunsDB(t, h.mgr).AWRun(sessionResultOwnerKey(&owner), a.ID, d.ID, accepted.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(private.Files) != 1 {
		t.Fatal("input snapshot missing")
	}
	if e = os.WriteFile(path, []byte("NEW LIVE SOURCE"), 0600); e != nil {
		t.Fatal(e)
	}
	frozen, e := h.mgr.awReadOwned(&owner, filepath.Join(private.Workspace, private.Files[0].Path), 4<<20)
	sum := sha256.Sum256(frozen)
	if e != nil || string(frozen) != string(data) || hex.EncodeToString(sum[:]) != private.Files[0].SHA256 {
		t.Fatal("accepted input changed with live file", e)
	}
	awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "cancel", "workflow_id": d.ID, "run_id": private.ID, "request_id": "stop"}, 200)
	if e = os.WriteFile(filepath.Join(private.Workspace, private.Files[0].Path), []byte("TAMPERED SNAPSHOT"), 0600); e != nil {
		t.Fatal(e)
	}
	awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "retry", "workflow_id": d.ID, "run_id": private.ID, "request_id": "tampered-retry"}, 400)
	runs := awTestValue[[]af.Run](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]any{"action": "runs", "workflow_id": d.ID}, 200), "runs")
	if len(runs) != 1 {
		t.Fatal("tampered input minted a retry")
	}
}

func TestAgentWorkflowArtifactSnapshotIndependentOfEditableWorkspace(t *testing.T) {
	model := &awReportClient{}
	h := newMultiuserHarness(t, nil, func(c *Config) { c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model } })
	a := awTestAgent(t, h, "产物历史助手", "write")
	source := h.studioConversationAs(aliceToken, a.ID)
	if e := os.WriteFile(filepath.Join(h.session(source).cwd, "source.md"), []byte("QA-SOURCE-731：合成资料预算1000元。"), 0600); e != nil {
		t.Fatal(e)
	}
	d := awTestValue[af.Definition](t, awTestCall(t, h, aliceToken, a.ID, "edit", map[string]any{"action": "create", "request_id": "artifact-flow", "name": "产物快照测试", "steps": []af.Step{{ID: "collect", Kind: "agent", Task: "阅读所选材料，保存要点和来源。", OutputFile: "notes.md"}, {ID: "review", Kind: "confirm", Prompt: "确认 {{ steps.collect.summary }}"}}}, 200), "workflow")
	accepted := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "trial", "workflow_id": d.ID, "request_id": "artifact-trial", "expected_revision": d.Revision, "expected_hash": d.DefinitionHash, "source_session_id": source, "files": []string{"source.md"}}, 200), "run")
	waiting := awTestRun(t, h, aliceToken, a.ID, d.ID, accepted.ID, af.WaitingConfirmation)
	if !af.ValidHash(waiting.Steps[0].ArtifactSHA256) {
		t.Fatal("artifact did not retain digest")
	}
	owner := identity.LocalScope("alice")
	private, e := taskRunsDB(t, h.mgr).AWRun(sessionResultOwnerKey(&owner), a.ID, d.ID, accepted.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(private.Workspace, "notes.md"), []byte("EDITED WORKING FILE"), 0600); e != nil {
		t.Fatal(e)
	}
	query := map[string]any{"action": "artifact", "workflow_id": d.ID, "run_id": private.ID, "step_id": "collect"}
	artifact := awTestCall(t, h, aliceToken, a.ID, "read", query, 200)
	text := awTestValue[string](t, artifact, "text")
	if !strings.Contains(text, "QA-SOURCE-731") || strings.Contains(text, "EDITED WORKING FILE") {
		t.Fatal("historical output follows mutable workspace", text)
	}
	if e = os.WriteFile(filepath.Join(h.mgr.cfg.SessionDir, h.mgr.awArtifactPath(private.ID, "collect")), []byte("CORRUPTED PRIVATE SNAPSHOT"), 0600); e != nil {
		t.Fatal(e)
	}
	awTestCall(t, h, aliceToken, a.ID, "read", query, 400)
}

func TestAgentWorkflowLegacyWorkspaceRetryAndFolderVisibility(t *testing.T) {
	h := newMultiuserHarness(t, func(int) (llm.Response, error) {
		t.Error("confirmation workflow called a model")
		return textTurn("unused"), nil
	})
	a := awTestAgent(t, h, "旧版运行目录")
	d := awSecurityConfirmFlow(t, h, a.ID)
	owner := identity.LocalScope("alice")
	agentDir := filepath.Join(h.mgr.UserRoot(owner), "agents", a.ID)
	writeFixture(t, agentDir, "source.md", "original")
	db := taskRunsDB(t, h.mgr)
	d, err := db.AWGet(sessionResultOwnerKey(&owner), a.ID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	run, err := h.psrv.prepareAgentWorkflowRun(t.Context(), &owner, a, d, "", nil, []string{"source.md"}, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(agentDir, ".pogo-workflows", run.ID); run.Workspace != want {
		t.Fatalf("new workspace %q, want %q", run.Workspace, want)
	}

	// Admit a record with the old on-disk layout, as a prior release did.
	legacy := filepath.Join(agentDir, "workflow-runs", run.ID, "workspace")
	if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(run.Workspace, legacy); err != nil {
		t.Fatal(err)
	}
	run.Workspace = legacy
	if _, _, _, err := db.AWAdmit(run, "legacy-fixture"); err != nil {
		t.Fatal(err)
	}
	awTestRun(t, h, aliceToken, a.ID, d.ID, run.ID, af.WaitingConfirmation)
	awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "cancel", "workflow_id": d.ID, "run_id": run.ID, "request_id": "stop-legacy"}, 200)
	writeFixture(t, agentDir, "source.md", "edited")
	retry := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "retry", "workflow_id": d.ID, "run_id": run.ID, "request_id": "retry-legacy"}, 200), "run")
	awTestRun(t, h, aliceToken, a.ID, d.ID, retry.ID, af.WaitingConfirmation)
	data, err := os.ReadFile(filepath.Join(agentDir, ".pogo-workflows", retry.ID, retry.Files[0].Path))
	if err != nil || string(data) != "original" {
		t.Fatalf("retry did not read the historical snapshot: %q, %v", data, err)
	}

	legacyHidden := func() bool {
		r := h.doAs(aliceToken, http.MethodGet, "/api/files?path=agents/"+a.ID, "")
		defer r.Body.Close()
		var list struct{ Entries []fileEntry }
		if err := json.NewDecoder(r.Body).Decode(&list); err != nil {
			t.Fatal(err)
		}
		for _, e := range list.Entries {
			if e.Name == "workflow-runs" {
				return e.Hidden
			}
		}
		t.Fatal("historical folder missing from listing")
		return false
	}
	if !legacyHidden() {
		t.Fatal("historical run folder should follow the Show hidden setting")
	}
	writeFixture(t, agentDir, "workflow-runs/afr_user/workspace/notes.md", "user project")
	if legacyHidden() {
		t.Fatal("directory containing an unregistered project was hidden")
	}
}
