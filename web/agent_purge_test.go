package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/internal/testfs"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/memory"
	"github.com/yosukeno/pogo/sentinel"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/skillruntime"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/taskqueue"
	"github.com/yosukeno/pogo/tools"
	"github.com/yosukeno/pogo/webservice"
	"github.com/yosukeno/pogo/webunit"
)

// agentPurgeHarness is a multi-user server with everything an Agent can
// have switched on: standing Web services on a fixture runner, a Skill
// runtime, schedules in a test directory and a model that writes a file.
type agentPurgeHarness struct {
	*muHarness
	runner   *webUnitRunner
	managed  *webservice.Manager
	units    string
	skills   *skillruntime.Service
	schedule string
}

func newAgentPurgeHarness(t *testing.T) *agentPurgeHarness {
	t.Helper()
	p := &agentPurgeHarness{schedule: scheduleEnv(t)}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p.units = dir
	store, err := webunit.Open(webunit.Options{Dir: filepath.Join(dir, "units"), KeyFile: filepath.Join(dir, "private", "unit-secrets.key"), Limits: webunit.Limits{PackageBytes: 1 << 20}})
	if err != nil {
		t.Fatal(err)
	}
	p.runner = &webUnitRunner{webServiceHostRunner: &webServiceHostRunner{running: map[string]bool{}}}
	p.managed, err = webservice.NewManager(webservice.Options{Root: filepath.Join(dir, "private"), Installation: "unit-http", Runner: p.runner, Gateway: webUnitGateway{}, Secrets: store, PollInterval: 10 * time.Millisecond, HealthInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	host := webunit.Serve(p.managed, store)
	t.Cleanup(func() { _ = p.managed.Close(); _ = host.Close() })
	p.skills, err = skillruntime.NewManagementService(testfs.SealedTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	model := &awPurgeClient{}
	p.muHarness = newMultiuserHarness(t, nil, func(c *Config) {
		c.NewClient = func(config.Resolved, func(llm.RetryInfo)) llm.Client { return model }
		c.WebServices = p.managed
		c.SkillRuntime = p.skills
	})
	p.armUsers(map[string]userRecord{
		"alice": {Username: "alice", Token: aliceToken},
		"bob":   {Username: "bob", Token: bobToken},
		"carol": {Username: "carol", Token: carolToken},
	})
	return p
}

// purgeTestAgent is an Agent of bearer's (the author who may delete it),
// published, with the workflow tools and write.
func (p *agentPurgeHarness) agentOf(bearer, name string) studioAgent {
	p.t.Helper()
	t := p.t
	body := studioAgentBody(name, "Use actual tools for the specified step only; report real outputs and input sources.", "ready")
	loaded := p.mgr.Skills()
	if !slices.ContainsFunc(loaded, func(sk skills.Skill) bool { return sk.Name == "agent-workflows" && sk.Source == "embedded" }) {
		loaded = bindingTestSkills(t)
		p.mgr.SetSkills(loaded)
	}
	selectedSkills := []string{bindingSkillID(t, loaded, "agent-workflows")}
	if group := tools.SkillBindingForTool("write"); group != "" && !slices.Contains(selectedSkills, bindingSkillID(t, loaded, group)) {
		selectedSkills = append(selectedSkills, bindingSkillID(t, loaded, group))
	}
	body["tools"] = []string{tools.AgentWorkflowReadName, tools.AgentWorkflowEditName, tools.AgentWorkflowEnableName, tools.AgentWorkflowRunName, "write"}
	body["skills"], body["mcp_servers"] = selectedSkills, []string{}
	var a studioAgent
	if err := json.Unmarshal(p.expect(bearer, http.MethodPost, "/api/manage/agents", studioBody(body), http.StatusCreated), &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// unitOn imports a standing service on an Agent for bearer and waits until
// it runs.
func (p *agentPurgeHarness) unitOn(bearer, agent, name string) string {
	p.t.Helper()
	w := &webUnitHarness{muHarness: p.muHarness, runner: p.runner, managed: p.managed, dir: p.units, agent: agent}
	status, data, _ := w.send(bearer, http.MethodPost, "/api/web-units/import?agent="+agent, "application/zip", webUnitZip(p.t, webUnitProject()))
	var checked map[string]any
	if err := json.Unmarshal(data, &checked); err != nil || status != http.StatusOK {
		p.t.Fatalf("%d %s", status, data)
	}
	created := w.call(bearer, http.MethodPost, "/api/web-units/import/"+checked["token"].(string)+"/confirm", map[string]any{"mode": "new", "name": name, "start": true, "health": "/health"}, http.StatusCreated)
	id := created["id"].(string)
	w.ready(bearer, id)
	return id
}

// purgeFixture is everything an Agent had, every account's.
type purgeFixture struct {
	agent, other studioAgent
	// sessions are the Agent's conversations, every kind, both accounts;
	// kept are conversations that are not the Agent's.
	sessions, kept []string
	// files must be gone after the deletion, keptFiles still there.
	files, keptFiles []string
	room, keptRoom   string
	units            []string
	// services are the ids the webservice manager knows the units by
	// (ws_...), every account's.
	services []string
	// copy is the working copy of alice's service opened in her
	// conversation with the Agent.
	copy     string
	shares   []string
	workflow af.Definition
	run      af.Run
	job      string
	// scheduleRun is the schedule's run in the task center, keptRun one of
	// the other Agent's: alice opened both in her task inbox.
	scheduleRun, keptRun string
	watch                string
	records              map[string][]string // a conversation's transcript record ids
	roots                []string            // the workspace roots that had the Agent's folder
	// moved is alice's service that was on the Agent and was moved to the
	// other Agent before the deletion. movedRequest is the version of it one
	// of the Agent's conversations proposed, keptRequest the one a
	// conversation of the other Agent proposed; alice declined both.
	moved, movedRequest, keptRequest string
}

// purgeSourceMark is in the files of the versions alice stored of her
// service on the Agent, and in nothing else: what is left of their content
// is found by it.
const purgeSourceMark = "purge-source-of-the-deleted-agent"

func transcriptRecordIDs(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, line := range bytes.Split(raw, []byte("\n")) {
		var rec struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.ID != "" {
			ids = append(ids, rec.ID)
		}
	}
	return ids
}

// checkpointRefs lists a workspace root's restore points.
func checkpointRefs(t *testing.T, sessionDir, root string) []string {
	t.Helper()
	dir := CheckpointDir(sessionDir, root)
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err != nil {
		return nil
	}
	out, err := exec.Command("git", "--git-dir="+dir, "for-each-ref", "--format=%(refname:strip=2)", "refs/checkpoints/").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(out))
}

func writePurgeFixture(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// build makes the fixture: two accounts with conversations on the Agent
// carrying attachments, shares, structured answers, subagents, Skill
// package data and restore points; a workflow with a Run and an event
// binding; a schedule that ran; a sentinel with an event; a standing
// service of each account, alice's with what releases r99 and r100 keep of
// a service, and one of alice's that was on the Agent and was moved away; a
// room created with the Agent and one it was added to; shortcuts,
// bookmarks, a skill it wrote, its starters' files, assistant files (named
// after it, and the accounts' shared ones), memory and its folders.
func (p *agentPurgeHarness) build() *purgeFixture {
	t := p.t
	m := p.mgr
	f := &purgeFixture{records: map[string][]string{}}
	f.agent = p.agentOf(aliceToken, "要彻底删除的助手")
	f.other = p.agentOf(aliceToken, "留下的助手")
	alice, bob := identity.LocalScope("alice"), identity.LocalScope("bob")
	aliceRoot, bobRoot := m.UserRoot(alice), m.UserRoot(bob)
	aid := f.agent.ID

	// Conversations with an attachment and a shared answer, both accounts.
	for _, who := range []struct {
		token string
		scope identity.Scope
	}{{aliceToken, alice}, {bobToken, bob}} {
		sid := p.studioConversationAs(who.token, aid)
		up := p.uploadAs(who.token, sid, "资料-"+sid+".txt", []byte("附件内容 "+sid))
		qid := p.askedAndAnswered(who.token, sid, "请看附件 "+sid, map[string]any{"attachments": []string{up.Path}})
		f.shares = append(f.shares, p.publishAs(who.token, sid, qid))
		cwd := p.session(sid).cwd
		f.files = append(f.files, filepath.Join(cwd, filepath.FromSlash(up.Path)))
		f.sessions = append(f.sessions, sid)
		tp := m.transcriptPath(sid)
		f.records[sid] = transcriptRecordIDs(t, tp)
		// Structured questions' answers.
		f.files = append(f.files, writePurgeFixture(t, userInputStorePath(tp), `{"version":1,"records":[],"session":"`+sid+`"}`))
		// Skill package data.
		key := sha256.Sum256([]byte(sid))
		for _, base := range []string{"session-files", "session-artifacts"} {
			f.files = append(f.files, writePurgeFixture(t, filepath.Join(p.skills.Root, base, hex.EncodeToString(key[:]), "data.txt"), "skill data of "+sid))
		}
		// Sentinel wake receipts.
		f.files = append(f.files, writePurgeFixture(t, filepath.Join(m.cfg.SessionDir, "sentinels", "receipts", sid, "wake.json"), `{"session":"`+sid+`"}`))
		// A retained subagent and a delegated one, with their transcripts.
		owner := who.scope
		ownerKey := sessionResultOwnerKey(&owner)
		retained, err := session.CreateMultiOwner(filepath.Join(m.cfg.SessionDir, session.SubagentDirName), cwd, "k3")
		if err != nil {
			t.Fatal(err)
		}

		delegated, err := session.CreateMultiOwner(filepath.Join(m.cfg.SessionDir, session.SubagentDirName), cwd, "k3")
		if err != nil {
			t.Fatal(err)
		}

		registry := filepath.Join(m.cfg.SessionDir, subagentRegistryDir(&owner, sid))
		f.files = append(f.files, writePurgeFixture(t, filepath.Join(registry, "agent_00000000000000000000000000000001.json"),
			`{"agent_id":"agent_00000000000000000000000000000001","mode":"explore","status":"idle","session":"`+retained.Path()+`","version":1,"parent_session_id":"`+sid+`","owner_key":`+purgeJSON(ownerKey)+`,"cwd":"`+cwd+`","created_at":1,"updated_at":1}`))
		f.files = append(f.files, retained.Path(), delegated.Path())
		line := `{"id":"fixture0000000001","type":"message","time":1,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_sub","text":"done","details":{"id":"sub","mode":"explore","session":"` + delegated.Path() + `","turns":1,"input_tokens":1,"output_tokens":1,"exit_code":0}}]}}` + "\n"
		appendPurgeFixture(t, tp, line)
	}
	// A conversation on another Agent, and a plain file in the account's
	// workspace: neither is the Agent's.
	keptSid := p.studioConversationAs(aliceToken, f.other.ID)
	p.askedAndAnswered(aliceToken, keptSid, "另一个助手的问题", nil)
	f.kept = append(f.kept, keptSid)
	f.keptFiles = append(f.keptFiles, writePurgeFixture(t, filepath.Join(aliceRoot, "keep.txt"), "账号自己的文件"))

	// The Agent's folders, in both accounts' workspaces, with memory.
	f.files = append(f.files, writePurgeFixture(t, filepath.Join(aliceRoot, "agents", aid, "draft.md"), "Agent 文件夹里的草稿"))
	f.files = append(f.files, writePurgeFixture(t, filepath.Join(bobRoot, "agents", aid, "draft.md"), "bob 的 Agent 文件夹"))
	f.files = append(f.files, writePurgeFixture(t, filepath.Join(memory.ProjectDir(filepath.Join(aliceRoot, "agents", aid)), "notes", "fact.md"), "Agent 的记忆"))
	f.keptFiles = append(f.keptFiles, writePurgeFixture(t, filepath.Join(aliceRoot, "agents", f.other.ID, "draft.md"), "另一个 Agent 的文件夹"))
	f.roots = []string{aliceRoot, bobRoot}

	// A workflow with a Run, and an event binding to it.
	f.workflow = awPurgeAgentFlow(t, p.muHarness, aid, "purge-agent-flow", "Agent 的流程")
	f.run = awPurgeCompletedTrial(t, p.muHarness, aid, f.sessions[0], f.workflow)
	f.files = append(f.files, filepath.Join(aliceRoot, "agents", aid, awRunDirectory, f.run.ID, "notes.md"), filepath.Join(m.cfg.SessionDir, "agent-workflow-artifacts", f.run.ID))
	f.sessions = append(f.sessions, f.run.ExecutionSessionID)
	ledger, err := sql.Open("sqlite", filepath.Join(m.cfg.SessionDir, "task-runs", "runs.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	aliceKey := sessionResultOwnerKey(&alice)
	if _, err = ledger.Exec(`INSERT INTO mcp_event_grants(id,owner_id,account_id,owner,source_name,source_fingerprint,label,identity_mode,revoked) VALUES('meg_purge',?,'alice',NULL,'fixture-source','fp','','account',0)`, aliceKey); err != nil {
		t.Fatal(err)
	}
	if _, err = ledger.Exec(`INSERT INTO mcp_event_subscriptions(id,grant_id,event_name,arguments,agent_id,workflow_id,version_id,mapping,enabled,state,updated_at) VALUES('mes_purge','meg_purge','fixture.event','{}',?,?,'v1','{}',1,'active',?)`, aid, f.workflow.ID, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	ledger.Close()

	// A schedule that ran: a conversation, a task-center entry and records.
	created := agentScheduleResponse(t, p.doAs(aliceToken, "POST", "/api/schedule/jobs", studioBody(map[string]any{"agent_id": aid, "prompt": "每天整理", "timezone": "UTC", "kind": "every", "every_sec": 3600, "name": "purge-daily"})), 201)
	f.job = created["job"].(map[string]any)["id"].(string)
	agentScheduleResponse(t, p.doAs(aliceToken, "POST", "/api/schedule/jobs/"+f.job+"/run-now", ""), 202)
	done := waitAgentSchedule(t, f.job, p.schedule)
	if done.SessionID == "" {
		t.Fatalf("the schedule ran nowhere: %+v", done)
	}
	f.sessions = append(f.sessions, done.SessionID)
	runs, err := taskRunsDB(t, m).List(taskqueue.Filter{AgentID: aid})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.Source == "schedule" && r.SourceID == f.job {
			f.scheduleRun = r.ID
		}
	}
	if f.scheduleRun == "" {
		t.Fatalf("the schedule's run is not in the task center: %+v", runs)
	}

	// A sentinel with its copied script and one event.
	db, err := m.sentinels.database(true)
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(m.cfg.SessionDir, "sentinels", "scripts", "script-purgefixture")
	f.files = append(f.files, writePurgeFixture(t, filepath.Join(script, "main.py"), "print('watch')\n"))
	owner, _ := json.Marshal(alice)
	w, err := db.Create(sentinel.Spec{OwnerID: aliceKey, Owner: owner, AgentID: aid, Workspace: aliceRoot, ScriptDir: script, Command: []string{"python3", "main.py"}, Title: "盯着", Task: "看变化", Mode: "poll", IntervalSeconds: 60, TimeoutSeconds: 60, MaxTurns: 3})
	if err != nil {
		t.Fatal(err)
	}
	f.watch = w.Spec.ID
	events, err := sql.Open("sqlite", filepath.Join(m.cfg.SessionDir, "sentinels", "events.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = events.Exec(`INSERT INTO sentinel_events(id,watch_id,event_key,summary,created_at) VALUES('sev_purge',?,'k1','something changed',1)`, f.watch); err != nil {
		t.Fatal(err)
	}
	events.Close()

	// A standing service of each account on the Agent, and alice's on the
	// other Agent.
	f.units = append(f.units, p.unitOn(aliceToken, aid, "alice-站点"), p.unitOn(bobToken, aid, "bob-站点"))
	keptUnit := p.unitOn(aliceToken, f.other.ID, "留下的站点")
	// What the store keeps of the Agent beyond its own services: an ask it
	// made, an order and an undecided proposal of one of its conversations,
	// all on the service that stays.
	units, err := sql.Open("sqlite", filepath.Join(p.units, "units", "units.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO asks(id,owner,agent,unit,kind,ask,card,basis,state,reason,failure,session,workspace,place,created_at,decided_at,decided_by) VALUES('ask_purge',?,?,?,'restart','{}','{}','','pending','','',?,'','',1,0,'')`, []any{aliceKey, aid, keptUnit, f.sessions[0]}},
		{`INSERT INTO actions(owner,session,operation,digest,unit,ref,folder,version,at) VALUES(?,?,'op_purge','',?,'','',1,?)`, []any{aliceKey, f.sessions[0], keptUnit, time.Now().UnixMilli()}},
		{`INSERT INTO requests(id,unit,version,base,current,added,modified,deleted,changes,state,agent,session,message,tests,reason,run,created_at,created_by,decided_at,decided_by) VALUES('wr_purge',?,9,0,0,0,0,0,'[]','pending',?,?,'','','','',1,'',0,'')`, []any{keptUnit, aid, f.sessions[0]}},
		// The audit trail, as asks and proposals write it (asked.go, agent.go).
		{`INSERT INTO audit(at,owner,unit,actor,action,detail) VALUES(1,?,?,?,'ask-kept','restart ask_purge')`, []any{aliceKey, keptUnit, aid}},
		{`INSERT INTO audit(at,owner,unit,actor,action,detail) VALUES(1,?,?,'alice','propose',?)`, []any{aliceKey, keptUnit, "9 " + f.sessions[0]}},
	} {
		if _, err = units.Exec(q.query, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	units.Close()
	// What releases r99 and r100 keep of a service, on alice's; and her
	// service that was on the Agent and lives on, moved to the other one.
	f.copy = p.storedAndKept(f.units[0], f.sessions[0])
	f.files = append(f.files, f.copy)
	p.movedAway(f, aliceKey)
	for _, u := range p.servicesOn(webunit.Of(p.managed), aid) {
		f.services = append(f.services, u.View.ServiceID)
	}
	if len(f.services) != len(f.units) || slices.Contains(f.services, "") {
		t.Fatalf("services of the units %v: %v", f.units, f.services)
	}

	// A room created with the Agent (dissolved), and one it was added to
	// (it leaves; the room stays).
	var roomSid string
	f.room, roomSid = p.createRoom(aliceToken, aid, "要解散的群", "bob")
	f.sessions = append(f.sessions, roomSid)
	var keptRoomSid string
	f.keptRoom, keptRoomSid = p.createRoom(aliceToken, f.other.ID, "留下的群", "bob")
	f.kept = append(f.kept, keptRoomSid)
	_, added := p.addRoomAgent(aliceToken, f.keptRoom, aid, http.StatusCreated)
	f.sessions = append(f.sessions, added)

	// Shortcuts with a file, bookmarks, a skill it wrote and its starters'
	// files, for alice; bookmarks for bob.
	if _, err := m.replaceUserShortcuts(&alice, aid, 0, []userShortcut{{ID: "sc1", Title: "常用", Content: "常用的话", Icon: "spark"}}); err != nil {
		t.Fatal(err)
	}
	scope, _ := shortcutScopeID(&alice, aid)
	f.files = append(f.files, filepath.Join(m.cfg.SessionDir, "user-shortcuts", scope+".json"))
	f.files = append(f.files, writePurgeFixture(t, filepath.Join(m.cfg.SessionDir, ".shortcut-assets", scope, "a.txt"), "快捷区附件"))
	authored := sha256.Sum256([]byte("pogo-authored-skills-v1:" + scope))
	f.files = append(f.files, writePurgeFixture(t, filepath.Join(m.cfg.SessionDir, "authored-skills", hex.EncodeToString(authored[:])+".json"), `{"format":1}`))
	starters := sha256.Sum256([]byte("agent:" + aid))
	f.files = append(f.files, writePurgeFixture(t, filepath.Join(m.cfg.SessionDir, ".starter-assets", hex.EncodeToString(starters[:]), "s.txt"), "开场问题的附件"))
	for _, who := range []identity.Scope{alice, bob} {
		who := who
		if _, err := m.replaceBrowserBookmarks(&who, 0, []browserBookmark{{ID: "bm1", Title: "Example", URL: "https://example.com/"}}, aid); err != nil {
			t.Fatal(err)
		}
		path, _ := browserBookmarkPath(m.cfg.SessionDir, &who, aid)
		f.files = append(f.files, path)
	}
	// Assistant files named after the Agent, and a Skill binding document.
	for _, suffix := range []string{".rules.json", ".approvals.jsonl", ".json", ".archive.jsonl", ".rule-groups.json"} {
		f.files = append(f.files, writePurgeFixture(t, filepath.Join(m.assistantDir(&alice), aid+suffix), `{"agent":"`+aid+`"}`))
	}
	f.files = append(f.files, writePurgeFixture(t, filepath.Join(p.skills.Root, "bindings", "fixture-binding.json"), `{"apiVersion":"v1","kind":"AgentBinding","agentId":"`+aid+`","revision":1}`))
	f.keptFiles = append(f.keptFiles, writePurgeFixture(t, filepath.Join(p.skills.Root, "bindings", "kept-binding.json"), `{"apiVersion":"v1","kind":"AgentBinding","agentId":"`+f.other.ID+`","revision":1}`))
	p.sharedAssistantFiles(f)
	_ = keptUnit
	return f
}

// storedAndKept gives a service on the Agent what releases r99 and r100
// keep of one: three versions stored after its first, of which the middle
// two keep only their record (webunit/records.go), each with its label
// (label.go); a secret; a changed setting; and a working copy opened, as
// its panel opens one, in sid, a conversation of the Agent's. It returns
// the copy's folder.
//
// No preview of the copy is opened, and none is made by SQL: in this
// harness nothing wakes the preview watcher (webunit/workspace_preview_watch.go)
// after it starts, so such a row stays 'stopping' once its copy goes
// (retire_workspace_previews), waiting for a watcher to remove it with its
// containers.
func (p *agentPurgeHarness) storedAndKept(unit, sid string) string {
	p.t.Helper()
	t := p.t
	w := &webUnitHarness{muHarness: p.muHarness, runner: p.runner, managed: p.managed, dir: p.units}
	site := "/api/web-units/" + unit
	for n := 1; n <= 3; n++ {
		w.call(aliceToken, http.MethodPost, site+"/versions", map[string]any{"base": n, "note": fmt.Sprintf("第 %d 次改", n), "files": []any{map[string]any{"path": "app.py", "content": fmt.Sprintf("print('%s %d')\n", purgeSourceMark, n)}}}, http.StatusCreated)
	}
	var kept []string
	for _, row := range w.call(aliceToken, http.MethodGet, site+"/versions", nil, http.StatusOK)["versions"].([]any) {
		kept = append(kept, fmt.Sprintf("%v:%v", row.(map[string]any)["number"], row.(map[string]any)["keeps"]))
	}
	if got := strings.Join(kept, " "); got != "4:files 3:record 2:record 1:files" {
		t.Fatalf("versions of %s: %s", unit, got)
	}
	w.refused(aliceToken, http.MethodGet, site+"/versions/2/files", "", webunit.CodeVersionRecordOnly, http.StatusGone)
	w.call(aliceToken, http.MethodPut, site+"/secrets/API_TOKEN", map[string]any{"value": "a-value-of-the-agents-service"}, http.StatusOK)
	w.call(aliceToken, http.MethodPatch, site+"/config", map[string]any{"env": map[string]any{"APP_MODE": "purge"}, "agent_restart": true, "restart": false}, http.StatusOK)
	opened := w.call(aliceToken, http.MethodPost, site+"/workspace/open", map[string]any{"session_id": sid, "operation_id": "purge-open"}, http.StatusOK)
	if opened["found"] != true || opened["service_id"] != unit || opened["project_root"] == nil {
		t.Fatalf("working copy: %v", opened)
	}
	return filepath.Join(p.session(sid).cwd, filepath.FromSlash(opened["project_root"].(string)))
}

// movedAway is alice's service that was on the Agent and was moved to the
// other Agent before the deletion, so it lives on. A conversation of each
// Agent proposed a version of it while it was on that Agent, with nobody
// there to ask, as storeProposal keeps such a request (away, with the
// conversation's title as its place, and the proposal in the trail); alice
// declined both. Its trail has the move onto the Agent and the one away.
// Once it was away, she opened a working copy of it in her conversation with
// the Agent, as its panel there opens one: the copy's record names the
// Agent's folder.
func (p *agentPurgeHarness) movedAway(f *purgeFixture, owner string) {
	p.t.Helper()
	t := p.t
	f.moved = p.unitOn(aliceToken, f.other.ID, "移走的站点")
	units, err := sql.Open("sqlite", filepath.Join(p.units, "units", "units.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer units.Close()
	proposed := func(id string, version int, agent, sid, message, place string) {
		t.Helper()
		now := time.Now().UnixMilli()
		if _, err := units.Exec(`INSERT INTO requests(id,unit,version,base,current,added,modified,deleted,changes,state,agent,session,message,tests,reason,run,created_at,created_by,decided_at,decided_by,away,place)
			VALUES(?,?,?,1,1,0,1,0,'[]','pending',?,?,?,'','','',?,'alice',0,'',1,?)`, id, f.moved, version, agent, sid, message, now, place); err != nil {
			t.Fatal(err)
		}
		if _, err := units.Exec(`INSERT INTO audit(at,owner,unit,actor,action,detail) VALUES(?,?,?,'alice','propose',?)`, now, owner, f.moved, fmt.Sprintf("%d %s", version, sid)); err != nil {
			t.Fatal(err)
		}
		p.expect(aliceToken, http.MethodPost, "/api/web-units/"+f.moved+"/requests/"+id+"/decline", `{"reason":"先不换"}`, http.StatusOK)
	}
	f.keptRequest = "wr_purge_kept"
	proposed(f.keptRequest, 2, f.other.ID, f.kept[0], "另一个助手提的版本", "另一个助手的会话")
	p.expect(aliceToken, http.MethodPatch, "/api/web-units/"+f.moved, `{"agent":"`+f.agent.ID+`"}`, http.StatusOK)
	f.movedRequest = "wr_purge_moved"
	proposed(f.movedRequest, 3, f.agent.ID, f.sessions[0], "把首页换成新版", "整理首页的会话")
	p.expect(aliceToken, http.MethodPatch, "/api/web-units/"+f.moved, `{"agent":"`+f.other.ID+`"}`, http.StatusOK)
	w := &webUnitHarness{muHarness: p.muHarness, runner: p.runner, managed: p.managed, dir: p.units}
	opened := w.call(aliceToken, http.MethodPost, "/api/web-units/"+f.moved+"/workspace/open", map[string]any{"session_id": f.sessions[0], "operation_id": "purge-open-moved"}, http.StatusOK)
	if opened["found"] != true || opened["service_id"] != f.moved || opened["project_root"] == nil {
		t.Fatalf("working copy of the service moved away: %v", opened)
	}
}

// sharedAssistantFiles writes what the accounts' assistant files that are
// not named after an Agent keep of the Agent, beside what they keep of the
// other one: alice's assistant delegated work to both (super.ledger.json);
// she looked at both Agents' runs and opened one of each, the schedule's
// run among them (task-inbox.json); and she and bob chose how to work with
// both (approval-modes.json).
func (p *agentPurgeHarness) sharedAssistantFiles(f *purgeFixture) {
	p.t.Helper()
	t, m := p.t, p.mgr
	alice := identity.LocalScope("alice")
	aid := f.agent.ID
	item := func(id string, a studioAgent, sid, state, title string) superItem {
		return superItem{ID: id, AgentID: a.ID, AgentName: a.Name, Title: title, Brief: tools.WorkBrief{Objective: title, Context: title + "（背景）"}, WorkerSessionID: sid, Folder: "agents/" + a.ID, State: state, CreatedAt: "2026-12-01T00:00:00Z", UpdatedAt: "2026-12-01T00:00:00Z"}
	}
	ledger := &superLedger{Version: superLedgerVersion, NextSeq: 4, Items: []superItem{
		item("s1", f.agent, f.sessions[0], "open", "整理上周的工单"),
		item("s2", f.other, f.kept[0], "done", "核对上月报销"),
		item("s3", f.agent, f.sessions[0], "done", "汇总客户反馈"),
	}}
	ledger.Items[0].NoticePending, ledger.Items[0].NoticeAt = "<task-notification>整理上周的工单</task-notification>", 1
	superLedgerMu.Lock()
	err := m.saveSuperLedgerLocked(&alice, ledger)
	superLedgerMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	f.keptRun = finishedAgentRun(t, m, &alice, f.other.ID, "purge-kept")
	for _, agent := range []string{aid, f.other.ID} {
		p.expect(aliceToken, http.MethodPost, "/api/tasks/inbox/seen", `{"agent_id":"`+agent+`"}`, http.StatusOK)
	}
	for _, run := range []string{f.scheduleRun, f.keptRun} {
		p.expect(aliceToken, http.MethodPost, "/api/tasks/inbox/opened", `{"run_id":"`+run+`"}`, http.StatusOK)
	}
	for _, choice := range []struct{ token, agent, view, mode string }{
		{aliceToken, aid, agentViewSession, "auto"},
		{aliceToken, f.other.ID, agentViewAssistant, "strict"},
		{bobToken, aid, agentViewAssistant, "standard"},
		{bobToken, f.other.ID, agentViewSession, "auto"},
	} {
		p.expect(choice.token, http.MethodPut, "/api/apps/"+choice.agent+"/assistant/view", `{"view":"`+choice.view+`"}`, http.StatusOK)
		p.expect(choice.token, http.MethodPut, "/api/apps/"+choice.agent+"/assistant/approval-mode", `{"mode":"`+choice.mode+`"}`, http.StatusOK)
	}
}

// sharedAssistantFileNames are the files of an account's assistant folder
// that are not named after an Agent and keep something of one.
var sharedAssistantFileNames = []string{"super.ledger.json", "task-inbox.json", "approval-modes.json"}

// sharedAssistantFile is what one of them holds, as JSON values; nil when
// it is not there.
func sharedAssistantFile(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, raw)
	}
	return v
}

// withoutAgent is one of those files as it is to be once an Agent is
// deleted: without its work items, when its runs were last looked at, which
// of runs, its runs, were opened, and the choices made for it. Everything
// else is as it was.
func withoutAgent(name string, v map[string]any, aid string, runs []string) map[string]any {
	if v == nil {
		return nil
	}
	out := maps.Clone(v)
	switch name {
	case "super.ledger.json":
		items, _ := v["items"].([]any)
		out["items"] = slices.DeleteFunc(slices.Clone(items), func(it any) bool { return it.(map[string]any)["agent_id"] == aid })
	case "task-inbox.json":
		seen, _ := v["seen"].(map[string]any)
		seen = maps.Clone(seen)
		delete(seen, aid)
		out["seen"] = seen
		opened, _ := v["opened"].([]any)
		out["opened"] = slices.DeleteFunc(slices.Clone(opened), func(id any) bool { return slices.Contains(runs, id.(string)) })
	case "approval-modes.json":
		agents, _ := v["agents"].(map[string]any)
		agents = maps.Clone(agents)
		delete(agents, aid)
		out["agents"] = agents
	}
	return out
}

func appendPurgeFixture(t *testing.T, path, line string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err = file.WriteString(line); err != nil {
		t.Fatal(err)
	}
}

func purgeJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// purgeMentions walks dirs for any of ids: in a file's name, in its bytes,
// and in each row of each SQLite database. What may still name them is let
// through by keep: the usage ledger, the Agent's shell in the registry and
// the catalog's tombstones (an id stays taken, without its title).
func purgeMentions(t *testing.T, aid string, ids []string, dirs ...string) []string {
	t.Helper()
	return purgeLeftovers(t, aid, ids, nil, dirs...)
}

// purgeLeftovers is purgeMentions where services are the ids the
// webservice manager knew the Web services deleted with the Agent by
// (ws_...): what is kept of a deleted service by design may name them.
func purgeLeftovers(t *testing.T, aid string, ids, services []string, dirs ...string) []string {
	t.Helper()
	var found []string
	note := func(path, what string) { found = append(found, path+": "+what) }
	has := func(text string) string {
		for _, id := range ids {
			if id != "" && strings.Contains(text, id) {
				return id
			}
		}
		return ""
	}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			// Kept by design: the usage ledger, so that usage stays counted.
			if d.IsDir() && d.Name() == ".usage" {
				return fs.SkipDir
			}
			if id := has(d.Name()); id != "" {
				note(path, "name has "+id)
			}
			if !d.Type().IsRegular() {
				return nil
			}
			switch {
			case strings.HasSuffix(path, ".db"):
				for _, hit := range sqliteMentions(t, path, aid, has, services) {
					note(path, hit)
				}
				return nil
			case strings.HasSuffix(path, ".db-wal"), strings.HasSuffix(path, ".db-shm"), strings.HasSuffix(path, "-journal"):
				// Read through the database above.
				return nil
			}
			raw, err := os.ReadFile(path)
			if errors.Is(err, fs.ErrNotExist) {
				// Gone since its directory was read: a file written beside
				// its name and renamed to it (webservice writeFile, at every
				// health round).
				return nil
			}
			if err != nil {
				return err
			}
			text := string(raw)
			switch filepath.Base(path) {
			case "agent-studio.json":
				// Kept by design: the Agent's shell, so that its id is never given out again.
				text = registryWithoutAgentShell(t, raw, aid)
			case "registry.json":
				// Kept by design: a deleted service's operation receipts (service id, action, status, time).
				text = registryWithoutReceipts(t, raw, services, has)
			}
			if id := has(text); id != "" {
				note(path, "content has "+id)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(found)
	return found
}

// registryWithoutAgentShell is the registry without the Agent's own entry, which must be
// its shell by then.
func registryWithoutAgentShell(t *testing.T, raw []byte, aid string) string {
	t.Helper()
	var data studioData
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	if a, ok := data.Agents[aid]; ok {
		if !a.isShell() || a.Name == "" || a.ID != aid {
			return string(raw) // not a shell: report it as found
		}
		delete(data.Agents, aid)
	}
	b, _ := json.Marshal(data)
	return string(b)
}

// registryWithoutReceipts is the webservice manager's registry.json without
// the operation receipts of the deleted services that name nothing but the
// service (its id, in the receipt and in a key like "delete:ws_..."), what
// was done, how it went and when. Anything else in it is read as it is: a
// record, its history, a deletion fence (deleting_services), a receipt of a
// service that is not one of them.
func registryWithoutReceipts(t *testing.T, raw []byte, services []string, has func(string) string) string {
	t.Helper()
	var registry map[string]json.RawMessage
	if len(services) == 0 || json.Unmarshal(raw, &registry) != nil || registry["operations"] == nil {
		return string(raw)
	}
	var receipts map[string]map[string]any
	if err := json.Unmarshal(registry["operations"], &receipts); err != nil {
		t.Fatalf("operations of the webservice registry: %v", err)
	}
	for key, receipt := range receipts {
		service, _ := receipt["service_id"].(string)
		if !slices.Contains(services, service) {
			continue
		}
		rest := maps.Clone(receipt)
		delete(rest, "service_id")
		if has(strings.ReplaceAll(key, service, "")+"\x00"+purgeJSON(rest)) == "" {
			delete(receipts, key)
		}
	}
	registry["operations"] = json.RawMessage(purgeJSON(receipts))
	return purgeJSON(registry)
}

// withoutServices is text without the manager's ids of the deleted
// services.
func withoutServices(text string, services []string) string {
	for _, id := range services {
		if id != "" {
			text = strings.ReplaceAll(text, id, "")
		}
	}
	return text
}

func sqliteMentions(t *testing.T, path, aid string, has func(string) string, services []string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return []string{"unreadable: " + err.Error()}
	}
	var tables []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			tables = append(tables, name)
		}
	}
	rows.Close()
	var found []string
	for _, table := range tables {
		r, err := db.Query(`SELECT * FROM "` + table + `"`)
		if err != nil {
			continue
		}
		columns, _ := r.Columns()
		for r.Next() {
			values := make([]any, len(columns))
			targets := make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			if r.Scan(targets...) != nil {
				continue
			}
			row := map[string]string{}
			var line strings.Builder
			for i, v := range values {
				s := fmt.Sprint(v)
				if b, ok := v.([]byte); ok {
					s = string(b)
				}
				row[columns[i]] = s
				line.WriteString(s + "\x00")
			}
			id := has(line.String())
			if id == "" {
				continue
			}
			// The catalog keeps a deleted conversation's id taken, and only
			// that.
			if table == "sessions" && filepath.Base(path) == "catalog.db" && row["state"] == "deleted" && row["title"] == "" {
				continue
			}
			// The services' audit trail keeps what was done to a service
			// that is gone (webunit Store.remove): a row that names only a
			// service, by its unit id and name (or the manager's id for
			// it), and nothing else in who did it or what it says.
			if table == "audit" && filepath.Base(path) == "units.db" && has(withoutServices(row["actor"]+"\x00"+row["detail"], services)) == "" {
				continue
			}
			found = append(found, table+" row has "+id)
		}
		r.Close()
	}
	return found
}

// deleteAgentAs asks for the Agent's deletion and waits for it to end.
func (p *agentPurgeHarness) deleteAgentAs(bearer, aid string, want int) []byte {
	p.t.Helper()
	resp := p.doAs(bearer, http.MethodDelete, "/api/manage/agents/"+aid, studioDeleteCredentialBody(testAgentDeleteKey))
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		p.t.Fatalf("delete Agent: %d want %d: %s", resp.StatusCode, want, body)
	}
	return body
}

func TestDeletingAnAgentLeavesNothingOfIt(t *testing.T) {
	p := newAgentPurgeHarness(t)
	f := p.build()
	m := p.mgr
	aid := f.agent.ID
	usage := filepath.Join(m.cfg.SessionDir, ".usage")
	ledgerBefore := map[string]string{}
	if _, err := os.Stat(usage); err == nil {
		ledgerBefore = awPurgeTree(t, usage)
	}
	ids := append([]string{aid}, f.sessions...)
	// What it had has ids of its own: those are looked for too, so a row
	// that names only its sentinel, its Run, its schedule's run or its
	// service is found. Its services have two: the unit's, and the one the
	// webservice manager knows it by.
	owned := append([]string{f.watch, f.workflow.ID, f.run.ID, f.room, f.scheduleRun}, f.units...)
	owned = append(owned, f.shares...)
	owned = append(owned, f.services...)
	ids = append(ids, owned...)
	// And what alice's service on it held: its source, by the mark in it.
	ids = append(ids, purgeSourceMark)
	dirs := []string{m.cfg.SessionDir, m.cfg.Cwd, p.skills.Root, p.schedule, p.units}
	units := p.unitsDB()
	alice, bob := identity.LocalScope("alice"), identity.LocalScope("bob")

	// The check sees what it is to see: the Agent and each conversation are
	// named in the session dir, the workspaces and the stores beside them,
	// and every fixture file is there.
	before := purgeLeftovers(t, aid, ids, f.services, dirs...)
	for _, id := range append([]string{aid}, f.sessions...) {
		if !slices.ContainsFunc(before, func(hit string) bool { return strings.HasSuffix(hit, id) }) {
			t.Fatalf("the check does not see %s before the deletion:\n%s", id, strings.Join(before, "\n"))
		}
	}
	for _, want := range []string{"task-runs/runs.db", "sentinels/events.db", "agent-studio.json", "agent-owners.json", "rooms", "user-shortcuts", "assistant/", "jobs.json", "units", "index.db", "checkpoints/"} {
		if !slices.ContainsFunc(before, func(hit string) bool { return strings.Contains(hit, want) }) {
			t.Errorf("the check finds nothing in %s before the deletion", want)
		}
	}
	// It sees the services by the manager's ids too, and their source.
	seen := purgeMentions(t, aid, f.services, p.units)
	for _, id := range f.services {
		if !slices.ContainsFunc(seen, func(hit string) bool { return strings.HasSuffix(hit, id) }) {
			t.Fatalf("the check does not see service %s before the deletion:\n%s", id, strings.Join(seen, "\n"))
		}
	}
	for _, where := range []string{filepath.Join(p.units, "units", "objects"), f.copy} {
		if !slices.ContainsFunc(before, func(hit string) bool {
			return strings.HasPrefix(hit, where+string(filepath.Separator)) && strings.HasSuffix(hit, purgeSourceMark)
		}) {
			t.Fatalf("the check does not see the source of alice's service in %s before the deletion:\n%s", where, strings.Join(before, "\n"))
		}
	}
	for _, path := range append(slices.Clone(f.files), f.keptFiles...) {
		if !awExists(path) {
			t.Fatalf("fixture is missing %s", path)
		}
	}
	for _, sid := range f.sessions[:2] {
		refs := checkpointRefs(t, m.cfg.SessionDir, m.ownerRootPath(p.session(sid).owner))
		if !slices.ContainsFunc(refs, func(ref string) bool { return slices.Contains(f.records[sid], ref) }) {
			t.Fatalf("conversation %s has no restore point to delete: %v", sid, refs)
		}
	}
	for _, share := range f.shares {
		if status, _ := p.publicShare(share); status != http.StatusOK {
			t.Fatalf("share %s is not public before: %d", share, status)
		}
	}
	// The kept conversation's restore points, which must stay.
	keptRefs := []string{}
	for _, ref := range checkpointRefs(t, m.cfg.SessionDir, m.UserRoot(identity.LocalScope("alice"))) {
		if slices.Contains(transcriptRecordIDs(t, m.transcriptPath(f.kept[0])), ref) {
			keptRefs = append(keptRefs, ref)
		}
	}
	if len(keptRefs) == 0 {
		t.Fatal("the kept conversation has no restore point to keep")
	}
	// What the store keeps of its services: whole versions with the rows of
	// their files, versions of which only the record is kept, what each is
	// called, a secret and a working copy (storedAndKept).
	vids := intsOf(t, units, `SELECT vid FROM versions WHERE unit IN (SELECT value FROM json_each(?))`, purgeJSON(f.units))
	stored := rowsOfUnits(t, units, f.units, vids)
	for _, table := range []string{"versions", "version_files", "version_records", "version_labels", "secrets", "workspace_copies"} {
		if stored[table] == 0 {
			t.Fatalf("the Agent's services have no %s rows before the deletion: %v", table, stored)
		}
	}
	// What the accounts' shared assistant files keep, of it and of the other
	// Agent.
	shared := map[string]map[string]any{}
	for _, who := range []*identity.Scope{&alice, &bob} {
		for _, name := range sharedAssistantFileNames {
			path := filepath.Join(m.assistantDir(who), name)
			shared[path] = sharedAssistantFile(t, path)
		}
	}
	for _, path := range []string{m.superLedgerPath(&alice), m.taskInboxPath(&alice), m.approvalPath(&alice), m.approvalPath(&bob)} {
		if !slices.ContainsFunc(before, func(hit string) bool { return strings.HasPrefix(hit, path+": ") }) {
			t.Fatalf("the check does not see the Agent in %s before the deletion:\n%s", path, strings.Join(before, "\n"))
		}
	}
	if opened, _ := shared[m.taskInboxPath(&alice)]["opened"].([]any); !slices.Contains(opened, any(f.scheduleRun)) || !slices.Contains(opened, any(f.keptRun)) {
		t.Fatalf("the task inbox opened %v", opened)
	}
	// The service moved away: what a conversation of each Agent proposed of
	// it, and its trail.
	movedRequest := rowOf(t, units, `SELECT * FROM requests WHERE id=?`, f.movedRequest)
	if movedRequest["state"] != "declined" || movedRequest["decided_by"] != "alice" || movedRequest["agent"] != aid || movedRequest["session"] != f.sessions[0] || movedRequest["message"] == "" || movedRequest["place"] == "" {
		t.Fatalf("the Agent's request: %v", movedRequest)
	}
	keptRequest := rowOf(t, units, `SELECT * FROM requests WHERE id=?`, f.keptRequest)
	trail := `SELECT action||':'||detail FROM audit WHERE unit=? AND action IN ('agent','propose') ORDER BY id`
	if got, want := columnOf(t, units, trail, f.moved), []string{"propose:2 " + f.kept[0], "agent:" + aid, "propose:3 " + f.sessions[0], "agent:" + f.other.ID}; !slices.Equal(got, want) {
		t.Fatalf("the trail of the service moved away: %q, want %q", got, want)
	}
	// Its working copy, opened in alice's conversation with the Agent, is
	// recorded in the Agent's folder.
	copies := `SELECT workspace FROM workspace_copies WHERE unit=?`
	if got, want := columnOf(t, units, copies, f.moved), []string{p.session(f.sessions[0]).cwd}; !slices.Equal(got, want) || filepath.Base(want[0]) != aid {
		t.Fatalf("the copies of the service moved away are in %q, want %q", got, want)
	}

	// Only the author may delete it; bob reaches it and is told it is not there.
	p.deleteAgentAs(bobToken, aid, http.StatusNotFound)
	p.deleteAgentAs(aliceToken, aid, http.StatusNoContent)

	// The pool lets go of the source a moment after the services go (webunit
	// Store.collectSoon): it is waited for, and found below if it stays.
	pool := filepath.Join(p.units, "units", "objects")
	for deadline := time.Now().Add(10 * time.Second); poolHolds(pool, purgeSourceMark) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	after := purgeLeftovers(t, aid, ids, f.services, dirs...)
	if os.Getenv("PURGE_DEBUG") != "" {
		for _, hit := range after {
			path := strings.SplitN(hit, ": ", 2)[0]
			if filepath.Base(path) == "index" && strings.Contains(path, "checkpoints") {
				out, _ := exec.Command("git", "--git-dir="+filepath.Dir(path), "ls-files", "--stage").CombinedOutput()
				t.Logf("%s:\n%s", path, out)
			}
			if strings.HasSuffix(path, ".ndjson") {
				raw, _ := os.ReadFile(path)
				t.Logf("%s:\n%s", path, raw)
			}
		}
	}
	if len(after) != 0 {
		t.Errorf("deleting the Agent left:\n%s", strings.Join(after, "\n"))
	}
	for _, path := range f.files {
		if awExists(path) {
			t.Errorf("deleting the Agent left %s", path)
		}
	}
	for _, path := range f.keptFiles {
		if !awExists(path) {
			t.Errorf("deleting the Agent removed %s, which was not its", path)
		}
	}
	for _, root := range f.roots {
		if awExists(filepath.Join(root, "agents", aid)) {
			t.Errorf("the Agent's folder is still in %s", root)
		}
	}
	for _, sid := range f.sessions[:2] {
		refs := checkpointRefs(t, m.cfg.SessionDir, m.UserRoot(*p.sessionOwnerOf(sid)))
		for _, ref := range refs {
			if slices.Contains(f.records[sid], ref) {
				t.Errorf("restore point %s of %s is still there", ref, sid)
			}
		}
	}
	for _, share := range f.shares {
		if status, _ := p.publicShare(share); status == http.StatusOK {
			t.Errorf("share %s is still public", share)
		}
	}
	// What is not the Agent's stays: the other Agent's conversations and
	// room, alice's file, the restore points of the conversation on the
	// other Agent, and the usage ledger.
	for _, sid := range f.kept {
		if _, err := m.Get(sid); err != nil {
			t.Errorf("conversation %s, not the Agent's, went: %v", sid, err)
		}
	}
	if _, ok := p.psrv.rooms.get(f.keptRoom); !ok {
		t.Error("the room the Agent was added to went")
	}
	if _, ok := p.psrv.rooms.get(f.room); ok {
		t.Error("the room created with the Agent is still there")
	}
	left := checkpointRefs(t, m.cfg.SessionDir, m.UserRoot(identity.LocalScope("alice")))
	for _, ref := range keptRefs {
		if !slices.Contains(left, ref) {
			t.Errorf("restore point %s of a kept conversation went", ref)
		}
	}
	if len(ledgerBefore) > 0 {
		if afterLedger := awPurgeTree(t, usage); !maps.Equal(ledgerBefore, afterLedger) {
			t.Errorf("the usage ledger changed")
		}
	}
	// The registry keeps the shell, and the Agent is in nobody's list.
	shell, ok := m.studio.agentRecord(aid)
	if !ok || !shell.isShell() || shell.Name != f.agent.Name {
		t.Errorf("the registry has %+v, want the shell", shell)
	}
	if _, owned := m.studio.ownerOf(aid); owned {
		t.Error("the Agent still has an owner entry")
	}
	if _, pending := p.psrv.purges.log.get(aid); pending {
		t.Error("the deletion is still in progress")
	}
	// Nothing of its services' versions is left — whole, the rows of their
	// files, records, labels — nor anything else of theirs in a table with
	// a unit column, but their audit trail (kept by design: sqliteMentions).
	for table, n := range rowsOfUnits(t, units, f.units, vids) {
		if n != 0 && table != "audit" {
			t.Errorf("%d %s rows of the Agent's services are left", n, table)
		}
	}
	// The accounts' shared assistant files keep nothing of it, and what
	// they kept of the other Agent and the rest as it was; a file that was
	// not there was not made.
	for path, was := range shared {
		got, want := sharedAssistantFile(t, path), withoutAgent(filepath.Base(path), was, aid, []string{f.scheduleRun})
		if purgeJSON(got) != purgeJSON(want) {
			t.Errorf("%s is\n%s\nwant\n%s", path, purgeJSON(got), purgeJSON(want))
		}
	}
	for name, who := range map[string]*identity.Scope{"alice": &alice, "bob": &bob} {
		if got := m.agentApprovalOf(who, aid); got != (agentApproval{}) {
			t.Errorf("%s's choices for the Agent are still kept: %+v", name, got)
		}
	}
	// The service moved away lives on, on the other Agent. What the Agent's
	// conversation proposed of it keeps its decision, without who proposed
	// it, where, or what it wrote; what the other Agent's proposed is as it
	// was; its trail keeps the move onto the Agent without the Agent's id,
	// and the proposal without the conversation's.
	var moved map[string]any
	if err := json.Unmarshal(p.expect(aliceToken, http.MethodGet, "/api/web-units/"+f.moved, "", http.StatusOK), &moved); err != nil || moved["agent"] != f.other.ID {
		t.Errorf("the service moved away is on %v (%v)", moved["agent"], err)
	}
	scrubbed := maps.Clone(movedRequest)
	scrubbed["agent"], scrubbed["session"], scrubbed["message"], scrubbed["place"] = "", "", "", ""
	if got := rowOf(t, units, `SELECT * FROM requests WHERE id=?`, f.movedRequest); !maps.Equal(got, scrubbed) {
		t.Errorf("the Agent's request is\n%v\nwant\n%v", got, scrubbed)
	}
	if got := rowOf(t, units, `SELECT * FROM requests WHERE id=?`, f.keptRequest); !maps.Equal(got, keptRequest) {
		t.Errorf("the other Agent's request is\n%v\nwas\n%v", got, keptRequest)
	}
	if got, want := columnOf(t, units, trail, f.moved), []string{"propose:2 " + f.kept[0], "agent:", "propose:3 ", "agent:" + f.other.ID}; !slices.Equal(got, want) {
		t.Errorf("the trail of the service moved away: %q, want %q", got, want)
	}
	// Its copy in the Agent's folder went with the folder, and so did the
	// record of it.
	if got := columnOf(t, units, copies, f.moved); len(got) != 0 {
		t.Errorf("the service moved away still has copies recorded in %q", got)
	}
	// Asked again: there is nothing.
	p.deleteAgentAs(aliceToken, aid, http.StatusNotFound)
}

// unitsDB opens the services' store beside the server's own connection.
func (p *agentPurgeHarness) unitsDB() *sql.DB {
	p.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(p.units, "units", "units.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { db.Close() })
	return db
}

// rowOf is the one row a query answers, each column as text.
func rowOf(t *testing.T, db *sql.DB, query string, args ...any) map[string]string {
	t.Helper()
	rows, err := db.Query(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatalf("no row: %s %v", query, args)
	}
	values := make([]any, len(columns))
	targets := make([]any, len(columns))
	for i := range values {
		targets[i] = &values[i]
	}
	if err = rows.Scan(targets...); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for i, v := range values {
		if b, ok := v.([]byte); ok {
			v = string(b)
		}
		out[columns[i]] = fmt.Sprint(v)
	}
	if rows.Next() {
		t.Fatalf("more than one row: %s %v", query, args)
	}
	return out
}

// columnOf is the first column of every row a query answers, as text.
func columnOf(t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.Query(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err = rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// intsOf is the first column of every row a query answers, as integers.
func intsOf(t *testing.T, db *sql.DB, query string, args ...any) []int64 {
	t.Helper()
	out := []int64{}
	for _, v := range columnOf(t, db, query, args...) {
		var n int64
		if _, err := fmt.Sscan(v, &n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

// rowsOfUnits counts what units.db keeps of units, table by table: every
// table with a unit column, and version_files, whose rows name only the
// version they are of, by vids.
func rowsOfUnits(t *testing.T, db *sql.DB, units []string, vids []int64) map[string]int {
	t.Helper()
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	out := map[string]int{"version_files": count(`SELECT count(*) FROM version_files WHERE vid IN (SELECT value FROM json_each(?))`, purgeJSON(vids))}
	for _, table := range columnOf(t, db, `SELECT m.name FROM sqlite_schema m JOIN pragma_table_info(m.name) c WHERE m.type='table' AND c.name='unit' ORDER BY m.name`) {
		out[table] = count(`SELECT count(*) FROM "`+table+`" WHERE unit IN (SELECT value FROM json_each(?))`, purgeJSON(units))
	}
	return out
}

// poolHolds reports whether a file of the services' object pool has text
// in it.
func poolHolds(dir, text string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil // one let go of meanwhile
		}
		if raw, err := os.ReadFile(path); err == nil && strings.Contains(string(raw), text) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// sessionOwnerOf is a deleted conversation's owner, from the catalog.
func (p *agentPurgeHarness) sessionOwnerOf(sid string) *identity.Scope {
	p.t.Helper()
	for _, who := range []identity.Scope{identity.LocalScope("alice"), identity.LocalScope("bob")} {
		who := who
		if p.mgr.cfg.Catalog != nil {
			if rec, err := p.mgr.cfg.Catalog.OwnerOf(context.Background(), sid); err == nil && rec.Scope == who {
				return &who
			}
		}
	}
	p.t.Fatalf("no owner for %s", sid)
	return nil
}
