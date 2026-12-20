package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/skills"
	"github.com/yosukeno/pogo/tools"
)

func TestProjectGitToolLocalCommit(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	sid := h.createSession()
	sess := h.session(sid)
	tool, ok := sess.agent.Tool(tools.ProjectGitName)
	if !ok {
		t.Fatal("host tool not registered")
	}
	ctx := sess.withProjectGitRun(context.Background(), mcpobserve.Metadata{}, nil)
	project := filepath.Join(sess.cwd, "demo")
	if err := os.Mkdir(project, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"chosen.txt", "other.txt"} {
		if err := os.WriteFile(filepath.Join(project, name), []byte("first\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	status := json.RawMessage(`{"action":"status","dir":"demo"}`)
	statusView := func() projectGitView {
		t.Helper()
		reply, err := tool.Execute(ctx, status)
		if err != nil {
			t.Fatal(err)
		}
		var v projectGitView
		if err = json.Unmarshal([]byte(reply.Text), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	off, err := tool.Execute(ctx, status)
	if err != nil || !strings.Contains(off.Text, "enable Git management") {
		t.Fatalf("disabled: %+v %v", off, err)
	}
	if _, err = os.Stat(filepath.Join(project, ".git")); !os.IsNotExist(err) {
		t.Fatal("status enabled Git")
	}
	if resp := h.do(http.MethodPut, "/api/sessions/"+sid+"/project-git?dir=demo", `{"enabled":true}`); resp.StatusCode != 200 {
		resp.Body.Close()
		t.Fatal(resp.Status)
	} else {
		resp.Body.Close()
	}
	initial := statusView()
	if initial.State == nil || len(initial.Changes) != 2 || initial.Revision == "" {
		t.Fatalf("initial state %+v", initial)
	}
	input := tools.ProjectGitRequest{Action: "commit", Dir: "demo", Paths: []string{"chosen.txt"}, Message: "Add chosen file", Revision: initial.Revision}
	if err := os.WriteFile(filepath.Join(project, "chosen.txt"), []byte("second\n"), 0644); err != nil {
		t.Fatal(err)
	}
	call := func() (tools.Result, error) {
		b, e := json.Marshal(input)
		if e != nil {
			t.Fatal(e)
		}
		return tool.Execute(ctx, b)
	}
	if r, e := call(); e == nil || !strings.Contains(e.Error(), "conflict") || r.Text != "" {
		t.Fatalf("stale selection accepted: %+v %v", r, e)
	}
	input.Revision = statusView().Revision
	// Two frontends can submit the same approved revision. Only one can
	// publish; the loser must refresh even if the old selection looks valid.
	type outcome struct {
		reply tools.Result
		err   error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() { r, e := call(); results <- outcome{r, e} }()
	}
	var committed string
	conflicts := 0
	for range 2 {
		out := <-results
		if out.err != nil {
			if !strings.Contains(out.err.Error(), "conflict") {
				t.Fatal(out.err)
			}
			conflicts++
			continue
		}
		var receipt struct{ Action, CommittedHash string }
		d, e := json.Marshal(out.reply.Details)
		if e != nil || json.Unmarshal(d, &receipt) != nil || receipt.Action != "commit" || receipt.CommittedHash == "" || !strings.Contains(out.reply.Text, receipt.CommittedHash) {
			t.Fatalf("missing receipt: %+v", out.reply)
		}
		committed = receipt.CommittedHash
	}
	after := statusView()
	if conflicts != 1 || committed == "" || after.Head != committed || len(after.Changes) != 1 || after.Changes[0].Path != "other.txt" {
		t.Fatalf("conflicts %d, hash %s, state %+v", conflicts, committed, after)
	}
	for _, ctx := range []context.Context{
		context.Background(), h.session(h.createSession()).withProjectGitRun(context.Background(), mcpobserve.Metadata{}, nil),
		sess.withProjectGitRun(context.Background(), mcpobserve.Metadata{Entrypoint: "mcp"}, nil),
		sess.withProjectGitRun(context.Background(), mcpobserve.Metadata{TaskID: "scheduled-continuation"}, nil),
	} {
		if r, e := tool.Execute(ctx, status); e == nil || r.Text != "" {
			t.Fatalf("foreign run accessed Git: %+v %v", r, e)
		}
	}
	for _, invalid := range []string{`{"action":"status","dir":"../other"}`, `{"action":"status","session_id":"foreign"}`, `{"action":"commit","dir":"demo","message":"blanket"}`} {
		if _, err := tool.Execute(ctx, json.RawMessage(invalid)); err == nil {
			t.Fatal("accepted", invalid)
		}
	}
}

func TestProjectGitToolPolicy(t *testing.T) {
	p := NewPolicy()
	status := agent.GateRequest{ToolName: tools.ProjectGitName, Args: json.RawMessage(`{"action":"status"}`)}
	commit := agent.GateRequest{ToolName: tools.ProjectGitName, Args: json.RawMessage(`{"action":"commit","revision":"previous","paths":["x"],"message":"Add x"}`)}
	for _, mode := range []Mode{ModeStandard, ModeStrict, ModeAuto, ModePlan} {
		p.Set(mode, 0)
		if _, yes, why := p.Check(status); !yes || why != "" {
			t.Fatalf("%s status denied: %s", mode, why)
		}
		if _, yes, why := p.Check(commit); yes || (mode == ModePlan) != (why == PlanRefusal) {
			t.Fatalf("%s commit auto=%v refusal=%s", mode, yes, why)
		}
	}
	p.Set(ModeAuto, 0)
	p.SetAutoChecks(func() []AutoApprovalCheck { return []AutoApprovalCheck{{ID: "git_write", Enabled: false}} })
	if _, yes, why := p.Check(commit); !yes || why != "" {
		t.Fatalf("auto override ignored: %v %s", yes, why)
	}
	for _, verb := range []string{"add", "commit", "status", ""} {
		prefix := []string{"git"}
		if verb != "" {
			prefix = append(prefix, verb)
		}
		req := commit
		if verb == "status" {
			req = status
		}
		for _, effect := range []string{EffectAsk, EffectDeny} {
			p.SetRules(func() []SavedRule {
				return []SavedRule{{RuleSpec: RuleSpec{Effect: effect, Kind: RulePrefix, Prefix: prefix}}}
			})
			if _, yes, why := p.Check(req); yes || (effect == EffectDeny) != (why != "") {
				t.Fatalf("%s %v: auto %t refusal %q", effect, prefix, yes, why)
			}
		}
	}
}

func TestProjectGitToolAssistantWorker(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Git Assistant", "be helpful", "ready")
	router := ensureRouter(t, h, a.ID)
	dir := filepath.Join(h.session(router).cwd, "demo")
	if err := os.MkdirAll(filepath.Join(dir, ".pogo", "uploads"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"page.md", ".pogo/uploads/private.md"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	route := "/api/sessions/" + router + "/project-git?dir=demo"
	var state projectGitView
	if err := decodeJSONBody(h.do(http.MethodPut, route, `{"enabled":true}`), &state); err != nil || !state.Enabled {
		t.Fatal("failed to enable fixture project", err)
	}
	studioAsk(t, h, router, "提交项目版本")
	items := waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && len(items[0].Gates) == 1 })
	gate := items[0].Gates[0]
	if gate.Tool != tools.ProjectGitName || !strings.Contains(string(gate.Args), `"page.md"`) {
		t.Fatalf("unexpected approval %+v", gate)
	}
	worker := h.session(items[0].WorkerSessionID)
	h.post("/api/sessions/"+worker.ID+"/control", fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":true}`, gate.GateID), http.StatusOK)
	waitAssistant(t, h, a.ID, func(items []workStatus) bool { return len(items) == 1 && items[0].State == "done" })
	if err := decodeJSONBody(h.do(http.MethodGet, route, ""), &state); err != nil || state.Head == "" || len(state.Changes) != 0 {
		t.Fatalf("unexpected project state: %+v %v", state, err)
	}
	for _, msg := range worker.agent.Messages() {
		for _, block := range msg.Content {
			if block.Type == llm.BlockToolResult && !block.IsError && strings.Contains(block.Text, `"committedHash":"`+state.Head+`"`) {
				return
			}
		}
	}
	t.Fatal("assistant worker did not receive the local commit hash")
}

func TestProjectGitToolTracksLiveBashSelection(t *testing.T) {
	h, _ := newStudioHarness(t, []llm.Response{textTurn("unused")})
	a := postStudioAgent(t, h, studioAgentCapsBody("Git", "ready", map[string]any{"tools": []string{"read"}}), 201)
	sid := startStudioConversation(t, h, a.ID)
	s := h.session(sid)
	assert := func(want bool) {
		t.Helper()
		if _, got := s.agent.Tool(tools.ProjectGitName); got != want {
			t.Fatalf("project Git available=%t; want %t", got, want)
		}
	}
	assert(false)
	a = patchStudioPolicy(t, h, a, map[string]any{"tools": []string{"bash"}})
	assert(true)
	s.policy.AllowTool(tools.ProjectGitName)
	patchStudioPolicy(t, h, a, map[string]any{"tools": []string{"read"}})
	assert(false)
	s.policy.mu.Lock()
	defer s.policy.mu.Unlock()
	if s.policy.allowTool[tools.ProjectGitName] {
		t.Fatal("revoking bash retained remembered Git approval")
	}
}

func TestProjectGitToolRoomAuth(t *testing.T) {
	h, aid := newRoomHarness(t, scriptedTurns(textTurn("unused")))
	rid, sid := h.createRoom(aliceToken, aid, "Git room", "bob")
	s := h.session(sid)
	run := func(username string) context.Context {
		return s.withProjectGitRun(context.Background(), mcpobserve.Metadata{}, authorFor(username))
	}
	s.mu.Lock()
	s.active, s.driver = &activeRun{id: "room-run"}, authorFor("alice")
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.active, s.driver = nil, nil; s.mu.Unlock() }()
	if ok, err := h.psrv.projectGitAccess(run("bob"), s); !ok || err != nil {
		t.Fatalf("member refused: %v", err)
	}
	for _, user := range []string{"", "carol"} {
		if _, err := h.psrv.projectGitAccess(run(user), s); err == nil {
			t.Fatal("room accepted", user)
		}
	}
	ctx := run("bob")
	if _, e := h.psrv.rooms.update(rid, func(r *roomRecord) error {
		for i, m := range r.Members {
			if m.Username == "bob" {
				r.Members[i].Role = roomRoleViewer
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	if ok, err := h.psrv.projectGitAccess(ctx, s); ok || err != nil {
		t.Fatalf("viewer permissions: write %t err %v", ok, err)
	}
	// Steering transfers control while the original caller remains a member.
	ctx = run("alice")
	s.mu.Lock()
	s.driver = authorFor("bob")
	s.mu.Unlock()
	if ok, err := h.psrv.projectGitAccess(ctx, s); ok || err != nil {
		t.Fatalf("viewer steering inherited write rights: %v", err)
	}
	s.mu.Lock()
	s.driver = &llm.Author{ID: "other", Name: "alice"}
	s.mu.Unlock()
	if _, err := h.psrv.projectGitAccess(ctx, s); err == nil {
		t.Fatal("accepted invalid room driver")
	}
}

func TestProjectGitToolReviewChecksRevisionAtExecution(t *testing.T) {
	var request string
	h := newHarness(t, func(turn int) (llm.Response, error) {
		if turn == 1 {
			return toolTurn(tools.ProjectGitName, request), nil
		}
		return textTurn("done"), nil
	})
	sid := h.createSession()
	sess := h.session(sid)
	filename := filepath.Join(sess.cwd, "task.txt")
	if err := os.WriteFile(filename, []byte("reviewed"), 0644); err != nil {
		t.Fatal(err)
	}
	var view projectGitView
	if err := decodeJSONBody(h.do(http.MethodPut, "/api/sessions/"+sid+"/project-git", `{"enabled":true}`), &view); err != nil || view.Revision == "" {
		t.Fatal(err, view.State)
	}
	body, _ := json.Marshal(tools.ProjectGitRequest{Action: "commit", Paths: []string{"task.txt"}, Revision: view.Revision, Message: "Save file"})
	request = string(body)
	st := h.start(sid, "commit my file")
	defer st.close()
	gate := st.wait(t, EvGateRequest)
	if err := os.WriteFile(filename, []byte("modified while waiting"), 0644); err != nil {
		t.Fatal(err)
	}
	h.post("/api/sessions/"+sid+"/control", fmt.Sprintf(`{"action":"gate_decide","gate_id":%q,"allow":true}`, gate.GateID), http.StatusOK)
	result := st.wait(t, EvToolEnd)
	if !result.IsError || !strings.Contains(result.Text, "conflict") {
		t.Fatalf("approval committed different content: %+v", result)
	}
	st.wait(t, EvRunEnd)
	if err := decodeJSONBody(h.do(http.MethodGet, "/api/sessions/"+sid+"/project-git", ""), &view); err != nil || view.Head != "" {
		t.Fatalf("head %s, err %v", view.Head, err)
	}
}

func TestProjectGitToolScheduledSkillContinuationHasNoHostGrant(t *testing.T) {
	sk := writeTestSkill(t, t.TempDir(), "input-skill", "test", "test instructions")
	h := newHarness(t, scriptedTurns(toolTurn(tools.ProjectGitName, `{"action":"status"}`), textTurn("done")), func(c *Config) { c.Skills = []skills.Skill{sk} })
	sid := h.createSession()
	s := h.session(sid)
	queue := h.stream(sid, "")
	defer queue.close()
	queue.next(t)
	_, err := s.startOrderedInput("", nil, []MessageInputPart{{Type: "skill", Name: sk.Name}}, "inline", "", mcpobserve.Metadata{TaskID: "job"}, "")
	if err != nil {
		t.Fatal(err)
	}
	event := queue.wait(t, EvToolEnd)
	if !event.IsError || !strings.Contains(event.Text, "forbidden") {
		t.Fatalf("scheduled skill obtained interactive access: %+v", event)
	}
	queue.wait(t, EvRunEnd)
}

func TestProjectGitToolRechecksOwnerAfterMutationQueue(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")))
	sid := h.createAs(aliceToken)
	s := h.session(sid)
	dir := filepath.Join(s.cwd, "demo")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note"), []byte("demo"), 0644); err != nil {
		t.Fatal(err)
	}
	route := "/api/sessions/" + sid + "/project-git?dir=demo"
	var before projectGitView
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodPut, route, `{"enabled":true}`, 200), &before); err != nil {
		t.Fatal(err)
	}
	mutate := h.psrv.projectGitBackend(s)
	req := tools.ProjectGitRequest{Action: "commit", Dir: "demo", Revision: before.Revision, Paths: []string{"note"}, Message: "Save note"}
	ctx := s.withProjectGitRun(context.Background(), mcpobserve.Metadata{}, nil)
	res := make(chan error, 1)
	lockID := sha256.Sum256([]byte(s.trunk()))
	gitLock := &h.psrv.projectGitLocks[int(lockID[0])%len(h.psrv.projectGitLocks)]
	err := tools.WithFileMutationLock(dir, func() error {
		go func() { _, err := mutate(ctx, req); res <- err }()
		// Once the Git lock is held, the call is waiting for our file lock.
		waitFor(t, 5*time.Second, func() bool {
			if !gitLock.TryRLock() {
				return true
			}
			gitLock.RUnlock()
			return false
		})
		h.armUsers(map[string]userRecord{"bob": {Username: "bob", Token: bobToken}})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = <-res; err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("account revocation while queued: %v", err)
	}
	h.armUsers(map[string]userRecord{"alice": {Username: "alice", Token: aliceToken}})
	var after projectGitView
	if err := json.Unmarshal(h.expect(aliceToken, http.MethodGet, route, "", 200), &after); err != nil || after.Head != before.Head {
		t.Fatal("revoked commit changed HEAD", err)
	}
}

func TestProjectGitToolPrivateExecutionRegistries(t *testing.T) {
	h, _ := newAssistantHarness(t)
	a := createStudioAgent(t, h, "Git", "test", "ready")
	for name, makeSession := range map[string]func() (*Session, error){
		"export": func() (*Session, error) { return h.mgr.createStudioBoundConversation(a, nil, true) },
		"schedule": func() (*Session, error) {
			return h.mgr.createScheduleConversation(a, nil, session.BackgroundTaskIdentity{Source: "schedule", TaskID: "schedule:job", SourceID: "job", OwnerID: sessionResultOwnerKey(nil), AgentID: a.ID}, "")
		},
		"sentinel": func() (*Session, error) {
			return h.mgr.createStudioBoundConversationKind(a, nil, false, &session.SentinelIdentity{WatchID: "watch", AgentID: a.ID})
		},
		"workflow": func() (*Session, error) {
			return h.mgr.createStudioExecutionConversationWithWorkflow(a, nil, false, nil, nil, &session.AgentWorkflowIdentity{WorkflowID: "flow", RunID: "flow-run", AgentID: a.ID, OwnerID: sessionResultOwnerKey(nil)})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := makeSession()
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := s.agent.Tool(tools.ProjectGitName); ok {
				t.Fatal("restricted execution got host Git")
			}
		})
	}
}
