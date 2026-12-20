package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/catalog"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/mcpobserve"
	"github.com/yosukeno/pogo/schedule"
	"github.com/yosukeno/pogo/session"
)

// The same scripted client, model catalog and account fixture as the HTTP
// harness, driven through the handler so these tests need no listening socket.
type continueHarness struct {
	t      *testing.T
	mgr    *Manager
	server *Server
	dir    string
	calls  atomic.Int32
}

func newContinueHarness(t *testing.T, respond func(int) (llm.Response, error)) *continueHarness {
	t.Helper()
	dir := scheduleEnv(t)
	t.Setenv("KIMI_API_KEY", "test-key")
	installTestCatalog(t)
	cat, err := catalog.Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cat.Close() })
	h := &continueHarness{t: t, dir: dir}
	h.mgr, err = NewManager(Config{
		Cwd: t.TempDir(), SessionDir: t.TempDir(), Catalog: cat, Model: "k3",
		MaxTurns: 5, GateTimeout: time.Second, RunTimeout: time.Minute, IdleTimeout: time.Hour,
		NewClient: func(c config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			return &scriptedClient{model: c.Model, respond: func() (llm.Response, error) {
				return respond(int(h.calls.Add(1)))
			}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.mgr.Close)
	h.server, err = NewServer(h.mgr, ServerOptions{Token: "test-server-token"})
	if err != nil {
		t.Fatal(err)
	}
	(&muHarness{t: t, psrv: h.server}).armUsers(map[string]userRecord{
		"alice": {Username: "alice", Token: aliceToken}, "bob": {Username: "bob", Token: bobToken},
	})
	return h
}

func (h *continueHarness) request(token, method, path string, body any, want int) map[string]any {
	h.t.Helper()
	raw := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		raw = string(b)
	}
	r := httptest.NewRequest(method, path, strings.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(w, r)
	if w.Code != want {
		h.t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	result := map[string]any{}
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			h.t.Fatal(err)
		}
	}
	return result
}

func (h *continueHarness) agent(name string) studioAgent {
	h.t.Helper()
	return scheduleSafetyAgent(h.t, &muHarness{mgr: h.mgr}, name)
}

func (h *continueHarness) source(token, agentID string) string {
	h.t.Helper()
	return h.request(token, "POST", "/api/apps/"+agentID+"/sessions", nil, 201)["id"].(string)
}

func (h *continueHarness) create(agentID, source, name string) schedule.Job {
	h.t.Helper()
	body := scheduleSafetyBody(agentID, source, name)
	body["continue_session"] = true
	h.request(aliceToken, "POST", "/api/schedule/jobs", body, 201)
	job, err := schedule.NewStore(h.dir).Find(name)
	if err != nil {
		h.t.Fatal(err)
	}
	return job
}

func (h *continueHarness) sessions() []session.Info {
	h.t.Helper()
	infos, err := session.List(h.mgr.cfg.SessionDir)
	if err != nil {
		h.t.Fatal(err)
	}
	return infos
}

func (h *continueHarness) run(ctx context.Context, id string) schedule.Job {
	h.t.Helper()
	store := schedule.NewStore(h.dir)
	if _, err := store.RunOnce(ctx, id, schedule.TriggerManual, nil, h.mgr.scheduleJobRunner); err != nil {
		h.t.Fatal(err)
	}
	job, err := store.Find(id)
	if err != nil {
		h.t.Fatal(err)
	}
	return job
}

func TestScheduleContinueCreateListAndPartialUpdate(t *testing.T) {
	h := newContinueHarness(t, scriptedTurns(textTurn("unused")))
	a := h.agent("Continue")
	source := h.source(aliceToken, a.ID)
	job := h.create(a.ID, source, "continue-edit")
	if job.ContinueSessionID != source || job.DefHash != schedule.DefinitionHash(job) {
		t.Fatalf("unsealed continuation: %+v", job)
	}
	listed := h.request(aliceToken, "GET", "/api/schedule/jobs", nil, 200)["jobs"].([]any)
	if len(listed) != 1 || listed[0].(map[string]any)["continue_session_id"] != source {
		t.Fatalf("list lost continuation: %v", listed)
	}
	if own := h.request(aliceToken, "GET", "/api/schedule/jobs/"+job.ID, nil, 200)["job"].(map[string]any); own["continue_session_id"] != source {
		t.Fatal("get lost continuation")
	}
	body := scheduleSafetyBody(a.ID, "", job.ID)
	body["revision"] = job.Revision
	body["continue_session"] = true
	h.request(aliceToken, "PATCH", "/api/schedule/jobs/"+job.ID, body, 400)
	delete(body, "continue_session")
	updated := h.request(aliceToken, "PATCH", "/api/schedule/jobs/"+job.ID, body, 200)["job"].(map[string]any)
	if updated["continue_session_id"] != source {
		t.Fatal("omitted PATCH flag lost continuation")
	}
	body["revision"], body["continue_session"] = updated["revision"], false
	updated = h.request(aliceToken, "PATCH", "/api/schedule/jobs/"+job.ID, body, 200)["job"].(map[string]any)
	if _, found := updated["continue_session_id"]; found {
		t.Fatal("explicit false did not clear continuation")
	}
	body["revision"], body["continue_session"], body["source_session_id"] = updated["revision"], true, source
	updated = h.request(aliceToken, "PATCH", "/api/schedule/jobs/"+job.ID, body, 200)["job"].(map[string]any)
	if updated["continue_session_id"] != source {
		t.Fatal("could not restore continuation")
	}
}

func TestScheduleContinueRejectsInvalidSources(t *testing.T) {
	h := newContinueHarness(t, scriptedTurns(textTurn("unused")))
	a, other := h.agent("One"), h.agent("Two")
	own := h.source(aliceToken, a.ID)
	bob := h.source(bobToken, a.ID)
	wrongAgent := h.source(aliceToken, other.ID)
	owner := h.mgr.loadedSession(own).owner
	background, err := h.mgr.createScheduleConversation(a, owner, session.BackgroundTaskIdentity{Source: "schedule", TaskID: "schedule:background", SourceID: "background", AgentID: a.ID, OwnerID: sessionResultOwnerKey(owner)}, "")
	if err != nil {
		t.Fatal(err)
	}
	room := h.request(aliceToken, "POST", "/api/apps/"+a.ID+"/rooms", map[string]any{"title": "Group", "members": []string{"bob"}}, 201)["session_id"].(string)
	for _, tc := range []struct {
		name, source string
		status       int
	}{{"foreign-owner", bob, 404}, {"foreign-agent", wrongAgent, 404}, {"background", background.ID, 409}, {"room", room, 400}, {"missing-source", "", 400}, {"deleted-source", "missing-session", 404}} {
		t.Run(tc.name, func(t *testing.T) {
			body := scheduleSafetyBody(a.ID, tc.source, tc.name)
			body["continue_session"] = true
			h.request(aliceToken, "POST", "/api/schedule/jobs", body, tc.status)
		})
	}
	jobs, err := schedule.NewStore(h.dir).Load()
	if err != nil || len(jobs) != 0 || h.calls.Load() != 0 {
		t.Fatalf("rejected source created work: %v, %v", jobs, err)
	}
}

func TestScheduleContinueRunsInSourceAndKeepsItsSettings(t *testing.T) {
	h := newContinueHarness(t, scriptedTurns(textTurn("earlier answer"), toolTurn("not-selected", `{}`), textTurn("continued answer"), toolTurn("not-selected", `{}`), textTurn("later user answer")))
	a := h.agent("Same conversation")
	source := h.source(aliceToken, a.ID)
	sess, _ := h.mgr.Get(source)
	runContinueUser(t, sess, "earlier context")
	title := "Keep this title"
	if err := sess.SetInfo(&title, nil); err != nil {
		t.Fatal(err)
	}
	sess.SetPolicy(ModeStrict, 0)
	sess.agent.SetTurnLimitOverride(2)
	policy := sess.Policy().State()
	before := h.sessions()
	beforeMessages := len(sess.Hub().Snapshot().Messages)
	body := scheduleSafetyBody(a.ID, source, "continue-run")
	body["continue_session"], body["prompt"] = true, "continue the earlier context"
	// A different task policy/cap must not be applied to the conversation.
	body["turn_limit_mode"], body["max_turns"], body["approval_mode"] = "limited", 1, "auto"
	h.request(aliceToken, "POST", "/api/schedule/jobs", body, 201)
	// Editing the task with the hidden options omitted keeps its saved cap.
	delete(body, "turn_limit_mode")
	delete(body, "max_turns")
	delete(body, "approval_mode")
	body["revision"] = 1
	h.request(aliceToken, "PATCH", "/api/schedule/jobs/continue-run", body, 200)
	h.request(aliceToken, "POST", "/api/schedule/jobs/continue-run/run-now", nil, 202)
	done := waitAgentSchedule(t, "continue-run", h.dir)
	if done.LastRunStatus != schedule.StatusOK || done.SessionID != source || done.LastSummary != "continued answer" {
		t.Fatalf("bad run: %+v", done)
	}
	after := h.sessions()
	if len(after) != len(before) || after[0].Title != title || !reflect.DeepEqual(policy, sess.Policy().State()) {
		t.Fatalf("conversation count/title/policy changed: before=%+v after=%+v policy=%+v", before, after, sess.Policy().State())
	}
	snapshot := sess.Hub().Snapshot()
	users, runs, foundPrompt := 0, 0, false
	for _, message := range snapshot.Messages[beforeMessages:] {
		if message.Role == "user" {
			users++
			for _, block := range message.Content {
				foundPrompt = foundPrompt || strings.Contains(block.Text, "continue the earlier context")
			}
		}
	}
	sess.hub.mu.Lock()
	events := append([]Event(nil), sess.hub.log...)
	sess.hub.mu.Unlock()
	for _, event := range events {
		if event.Type == EvRunStart {
			runs++
		}
	}
	if users != 1 || !foundPrompt || runs != 2 || h.calls.Load() != 3 {
		t.Fatalf("continuation did not add exactly one user message/run: users=%d runs=%d calls=%d", users, runs, h.calls.Load())
	}
	history := h.request(aliceToken, "GET", "/api/schedule/jobs/continue-run/runs", nil, 200)["runs"].([]any)
	if len(history) != 1 || history[0].(map[string]any)["session_id"] != source {
		t.Fatalf("wrong run link: %v", history)
	}
	if err := h.mgr.rejectBackgroundConversation(source); err != nil {
		t.Fatalf("retained run hid the original conversation: %v", err)
	}
	runContinueUser(t, sess, "later user message")
	if h.calls.Load() != 5 || sess.Hub().Snapshot().Run.EndReason != "completed" {
		t.Fatal("source's two-turn limit did not survive continuation")
	}
	// Persisted host provenance survives both definition deletion and reload.
	h.request(aliceToken, "DELETE", "/api/schedule/jobs/continue-run", nil, 200)
	if err := h.mgr.rejectBackgroundConversation(source); err != nil {
		t.Fatal("deleting the task hid the original conversation", err)
	}
	h.mgr.evictAll()
	if err := h.mgr.rejectBackgroundConversation(source); err != nil {
		t.Fatal("reload hid the original conversation", err)
	}
}

func runContinueUser(t *testing.T, sess *Session, prompt string) {
	t.Helper()
	var run *activeRun
	if _, err := sess.startOrderedInput(prompt, nil, nil, "", "", mcpobserve.Metadata{}, "", func(r *activeRun) { run = r }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-run.done:
	case <-time.After(5 * time.Second):
		run.cancel()
		t.Fatal("user run did not finish")
	}
}

func TestScheduleContinueKeepsFiniteAndUnlimitedTurnLimits(t *testing.T) {
	for _, unlimited := range []bool{false, true} {
		t.Run(map[bool]string{false: "finite", true: "unlimited"}[unlimited], func(t *testing.T) {
			h := newContinueHarness(t, func(n int) (llm.Response, error) {
				if n%3 != 0 {
					return toolTurn("not-selected", `{}`), nil
				}
				return textTurn("finished"), nil
			})
			h.mgr.SetMaxTurnsOverride(1)
			a := h.agent("Conversation turn limit")
			source := h.source(aliceToken, a.ID)
			sess, _ := h.mgr.Get(source)
			body := scheduleSafetyBody(a.ID, source, "continue-turns")
			body["continue_session"] = true
			wantCalls, wantStatus := int32(1), schedule.StatusError
			if unlimited {
				sess.agent.SetUnlimitedTurns()
				body["turn_limit_mode"], body["max_turns"] = "limited", 1
				wantCalls, wantStatus = 3, schedule.StatusOK
			} else {
				sess.agent.SetTurnLimitOverride(1)
				body["turn_limit_mode"] = "unlimited"
			}
			h.request(aliceToken, "POST", "/api/schedule/jobs", body, 201)
			done := h.run(context.Background(), "continue-turns")
			if done.LastRunStatus != wantStatus || h.calls.Load() != wantCalls {
				t.Fatalf("task changed the conversation's turn limit: %+v calls=%d", done, h.calls.Load())
			}
			runContinueUser(t, sess, "user checks the same limit")
			if h.calls.Load() != 2*wantCalls {
				t.Fatalf("conversation's turn limit changed afterwards: calls=%d", h.calls.Load())
			}
		})
	}
}

func TestScheduleContinueDeletedOrArchivedSourceFailsWithoutNewConversation(t *testing.T) {
	for _, archived := range []bool{false, true} {
		t.Run(map[bool]string{false: "deleted", true: "archived"}[archived], func(t *testing.T) {
			h := newContinueHarness(t, scriptedTurns(textTurn("must not run")))
			a := h.agent("Unavailable source")
			source := h.source(aliceToken, a.ID)
			job := h.create(a.ID, source, "continue-missing")
			want := scheduleContinueDeletedError
			if archived {
				h.request(aliceToken, "PATCH", "/api/sessions/"+source, map[string]any{"archived": true}, 204)
				want = "原来的对话已归档，这次没有运行"
			} else {
				h.request(aliceToken, "DELETE", "/api/sessions/"+source, nil, 204)
			}
			before := len(h.sessions())
			done := h.run(context.Background(), job.ID)
			if done.LastRunStatus != schedule.StatusError || done.LastError != want || len(h.sessions()) != before || h.calls.Load() != 0 {
				t.Fatalf("unavailable source ran: %+v", done)
			}
			if archived {
				h.request(aliceToken, "PATCH", "/api/sessions/"+source, map[string]any{"archived": false}, 204)
				done = h.run(context.Background(), job.ID)
				if done.LastRunStatus != schedule.StatusOK || done.SessionID != source || len(h.sessions()) != before {
					t.Fatalf("unarchived source did not resume: %+v", done)
				}
			}
		})
	}
}

func TestScheduleContinueRevalidatesOwnerAgentAndBackgroundAtRuntime(t *testing.T) {
	h := newContinueHarness(t, scriptedTurns(textTurn("must not run")))
	a, other := h.agent("Runtime source"), h.agent("Other Agent")
	source := h.source(aliceToken, a.ID)
	job := h.create(a.ID, source, "runtime-validation")
	foreign := h.source(bobToken, a.ID)
	wrongAgent := h.source(aliceToken, other.ID)
	owner := job.Owner
	background, err := h.mgr.createScheduleConversation(a, owner, session.BackgroundTaskIdentity{Source: "schedule", TaskID: "schedule:bg", SourceID: "bg", AgentID: a.ID, OwnerID: sessionResultOwnerKey(owner)}, "")
	if err != nil {
		t.Fatal(err)
	}
	room := h.request(aliceToken, "POST", "/api/apps/"+a.ID+"/rooms", map[string]any{"title": "Group", "members": []string{"bob"}}, 201)["session_id"].(string)
	for _, tc := range []struct{ source, reason string }{
		{foreign, "原来的对话不属于这个任务的账号，这次没有运行"},
		{wrongAgent, "原来的对话不在这个 Agent 下了，这次没有运行"},
		{background.ID, "原来的对话是后台任务会话，这次没有运行"},
		{room, "原来的对话是群聊会话，这次没有运行"},
	} {
		candidate := job
		candidate.ContinueSessionID = tc.source
		before := len(h.sessions())
		out := h.mgr.runAgentSchedule(context.Background(), candidate, schedule.LogPaths{}, io.Discard)
		if out.ExitCode == 0 || !strings.Contains(out.Err, tc.reason) || len(h.sessions()) != before || h.calls.Load() != 0 {
			t.Fatalf("runtime target %q ran: %+v", tc.source, out)
		}
	}
	// A cached session whose transcript disappeared must not be resurrected.
	if err := os.Remove(h.mgr.loadedSession(source).Path()); err != nil {
		t.Fatal(err)
	}
	out := h.mgr.runAgentSchedule(context.Background(), job, schedule.LogPaths{}, io.Discard)
	if out.Err != scheduleContinueDeletedError || h.calls.Load() != 0 {
		t.Fatalf("deleted loaded transcript ran: %+v", out)
	}
}

func TestScheduleContinueWaitsForUserRunWithoutInterrupting(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	h := newContinueHarness(t, func(n int) (llm.Response, error) {
		if n == 1 {
			close(entered)
			<-release
			return textTurn("user finished"), nil
		}
		return textTurn("task finished"), nil
	})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	a := h.agent("Busy source")
	source := h.source(aliceToken, a.ID)
	job := h.create(a.ID, source, "continue-wait")
	sess, _ := h.mgr.Get(source)
	var user *activeRun
	_, err := sess.startOrderedInput("user's work", nil, nil, "", "", mcpobserve.Metadata{}, "", func(r *activeRun) { user = r })
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	before := len(h.sessions())
	finished := make(chan schedule.Job, 1)
	go func() { finished <- h.run(context.Background(), job.ID) }()
	waitContinueBound(t, h, job.ID)
	select {
	case <-finished:
		t.Fatal("task did not wait for the user")
	case <-user.done:
		t.Fatal("task cancelled the user")
	default:
	}
	close(release)
	select {
	case done := <-finished:
		if done.LastRunStatus != schedule.StatusOK || done.SessionID != source || done.LastSummary != "task finished" || len(h.sessions()) != before || h.calls.Load() != 2 {
			t.Fatalf("waiting task did not resume: %+v", done)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("task did not resume after the user finished")
	}
}

func waitContinueBound(t *testing.T, h *continueHarness, jobID string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		h.mgr.schedMu.Lock()
		bound := h.mgr.schedSessions[jobID] != ""
		h.mgr.schedMu.Unlock()
		if bound {
			return
		}
		select {
		case <-deadline:
			t.Fatal("task did not reach admission")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestScheduleContinueBusyTimeoutAndCancellationLeaveUserRunning(t *testing.T) {
	for _, cancelTask := range []bool{false, true} {
		t.Run(map[bool]string{false: "busy-timeout", true: "task-cancelled"}[cancelTask], func(t *testing.T) {
			oldTimeout := scheduleContinueWaitTimeout
			scheduleContinueWaitTimeout = 100 * time.Millisecond
			t.Cleanup(func() { scheduleContinueWaitTimeout = oldTimeout })
			entered, release := make(chan struct{}), make(chan struct{})
			h := newContinueHarness(t, func(int) (llm.Response, error) {
				close(entered)
				<-release
				return textTurn("user finished"), nil
			})
			releaseUser := sync.OnceFunc(func() { close(release) })
			defer releaseUser()
			a := h.agent("Do not interrupt")
			source := h.source(aliceToken, a.ID)
			job := h.create(a.ID, source, "continue-timeout")
			sess, _ := h.mgr.Get(source)
			receipt := &scheduleRunReceipt{}
			var user *activeRun
			_, err := sess.startOrderedInput("long user work", nil, nil, "", "", mcpobserve.Metadata{}, "", func(r *activeRun) { user = r; r.observe = receipt.observe })
			if err != nil {
				t.Fatal(err)
			}
			<-entered
			before := len(h.sessions())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			finished := make(chan schedule.Job, 1)
			go func() { finished <- h.run(ctx, job.ID) }()
			waitContinueBound(t, h, job.ID)
			if cancelTask {
				cancel()
			}
			select {
			case done := <-finished:
				if done.LastRunStatus != schedule.StatusError || (!cancelTask && done.LastError != scheduleContinueBusyError) || (cancelTask && !strings.Contains(done.LastError, "取消或超时")) {
					t.Fatalf("bad waiting outcome: %+v", done)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("task did not stop waiting")
			}
			select {
			case <-user.done:
				t.Fatal("waiting task cancelled user's execution")
			default:
			}
			if len(h.sessions()) != before || h.calls.Load() != 1 {
				t.Fatal("waiting task created a conversation or started a model call")
			}
			// The user still finishes normally once its fake model is released.
			releaseUser()
			<-user.done
			if receipt.endReason != "completed" || receipt.summary != "user finished" {
				t.Fatalf("user run was interrupted: %+v", receipt)
			}
		})
	}
}
