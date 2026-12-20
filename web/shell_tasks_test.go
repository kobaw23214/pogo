package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
	"github.com/yosukeno/pogo/tools"
)

func TestDelayedBashAppearsInSessionPanelAndReportsBack(t *testing.T) {
	const delaySeconds = 1
	const dateFormat = "2006-01-02T15:04:05-0700"
	command := fmt.Sprintf("sleep %d && TZ=Asia/Shanghai date '+%%Y-%%m-%%dT%%H:%%M:%%S%%z'", delaySeconds)
	args, _ := json.Marshal(map[string]any{"command": command, "description": "Shanghai time", "run_in_background": true})
	h := newHarness(t, scriptedTurns(toolTurn("bash", string(args)), textTurn("Started"), textTurn("Reported")))
	sid := h.createSession()
	h.setPolicy(sid, ModeAuto, 0)
	stream := h.start(sid, "Check Shanghai time later in the background")
	defer stream.close()
	task := stream.wait(t, EvShellTaskStart).ShellTask
	if task == nil || !task.Active() || !task.Background {
		t.Fatalf("background task did not appear at launch: %+v", task)
	}
	panelTask := func() tools.ShellJobRecord {
		t.Helper()
		res := h.do(http.MethodGet, "/api/sessions/"+sid+"/shell-tasks", "")
		defer res.Body.Close()
		var list struct{ Tasks []tools.ShellJobRecord }
		if err := json.NewDecoder(res.Body).Decode(&list); err != nil || res.StatusCode != 200 || len(list.Tasks) != 1 || list.Tasks[0].TaskID != task.TaskID {
			t.Fatalf("unexpected panel response: %d %+v %v", res.StatusCode, list, err)
		}
		return list.Tasks[0]
	}
	if got := panelTask(); got.Command != command || got.Description != "Shanghai time" {
		t.Fatalf("panel showed the wrong command: %+v", got)
	}
	deadline := time.After(time.Duration(delaySeconds)*time.Second + 10*time.Second)
	for {
		select {
		case e, ok := <-stream.frames:
			if !ok {
				t.Fatal("session stream closed while waiting for the command")
			}
			if e.Type != EvShellTaskEnd {
				continue
			}
		case <-deadline:
			t.Fatal("background command never completed")
		}
		break
	}
	ended := panelTask()
	when := strings.TrimSpace(ended.OutputTail)
	at, err := time.Parse(dateFormat, when)
	if ended.Status != "completed" || ended.ExitCode == nil || *ended.ExitCode != 0 || err != nil || !strings.HasSuffix(when, "+0800") ||
		at.Unix() < ended.StartedAt/1000+delaySeconds || at.Unix() > ended.EndedAt/1000 {
		t.Fatalf("expected Shanghai time sampled after the delay: %+v", ended)
	}
	s := h.session(sid)
	waitFor(t, 5*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		received := false
		for _, msg := range s.store.Messages("") {
			if msg.InboxID == shellNotificationID(ended) && strings.Contains(msg.Text(), when) {
				received = true
			}
			if received && msg.Role == llm.RoleAssistant && msg.Text() == "Reported" {
				return true
			}
		}
		return false
	})
}

func TestHostedExecutionMetadataKeepsShellSynchronous(t *testing.T) {
	t.Setenv("POGO_BACKGROUND_BASH_MAX_TIMEOUT", "24h")
	for _, kind := range []string{"agent_workflow", "schedule", "sentinel"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			var store *session.Store
			var err error
			switch kind {
			case "agent_workflow":
				store, err = session.CreateAgentWorkflowWebConversation(dir, dir, "k3", session.AgentWorkflowIdentity{RunID: "fixture-run"})
			case "schedule":
				store, err = session.CreateBackgroundTaskWebConversation(dir, dir, "k3", session.BackgroundTaskIdentity{Source: "schedule"})
			case "sentinel":
				store, err = session.CreateSentinelWebConversation(dir, dir, "k3", session.SentinelIdentity{WatchID: "fixture-watch"})
			}
			if err != nil {
				t.Fatal(err)
			}
			sess := &Session{ID: "fixture", mgr: &Manager{cfg: Config{SessionDir: dir}}, store: store, hub: NewHub()}
			sess.initShellJobs(context.Background())
			if sess.shellJobs != nil {
				sess.shellJobs.Close()
				t.Fatal("hosted execution was granted detached command execution")
			}
		})
	}
}

func TestShellTaskStateSurvivesRunEndAndRejectsLateOutput(t *testing.T) {
	h := NewHub()
	record := tools.ShellJobRecord{TaskID: "shell_fixture", Status: "queued", StartedAt: 1000, Revision: 1, Background: true}
	h.Publish(Event{Type: EvRunStart, RunID: "run-1"})
	h.Publish(Event{Type: EvShellTaskStart, ShellTask: shellJobRecordPtr(record)})
	record.Status, record.Revision, record.OutputTail = "running", 2, "still running\n"
	h.Publish(Event{Type: EvShellTaskOutput, ShellTask: shellJobRecordPtr(record)})
	h.Publish(Event{Type: EvRunEnd})
	if tasks := h.Snapshot().ShellTasks; len(tasks) != 1 || tasks[0].OutputTail != "still running\n" {
		t.Fatalf("run end lost the command state: %+v", tasks)
	}
	code := 0
	record.Status, record.Revision, record.ExitCode, record.OutputTail = "completed", 3, &code, "finished\n"
	h.Publish(Event{Type: EvShellTaskEnd, ShellTask: shellJobRecordPtr(record)})
	late := record
	late.Status, late.Revision, late.OutputTail = "running", 2, "stale\n"
	h.Publish(Event{Type: EvShellTaskOutput, ShellTask: shellJobRecordPtr(late)})
	snapshot := h.Snapshot()
	if got := snapshot.ShellTasks[0]; got.Status != "completed" || got.OutputTail != "finished\n" {
		t.Fatalf("late output replaced the terminal record: %+v", got)
	}
	late.Status, late.Revision = "queued", 4
	h.Publish(Event{Type: EvShellTaskStart, ShellTask: shellJobRecordPtr(late)})
	if got := h.Snapshot().ShellTasks[0]; got.Status != "completed" {
		t.Fatalf("terminal state reverted to queued: %+v", got)
	}
	*snapshot.ShellTasks[0].ExitCode = 99
	if got := *h.Snapshot().ShellTasks[0].ExitCode; got != 0 {
		t.Fatalf("snapshot retained a shared exit-code pointer: %d", got)
	}
	for _, event := range h.log {
		if event.Type == EvShellTaskOutput {
			t.Fatal("incremental command output entered the replay log")
		}
	}
	h.Reset(nil, llm.Usage{})
	if got := h.Snapshot().ShellTasks; len(got) != 1 || got[0].Status != "completed" {
		t.Fatalf("conversation reset lost session-owned command state: %+v", got)
	}
}

func installShellTaskFixture(t *testing.T, m *Manager, sess *Session, background bool) string {
	t.Helper()
	if sess.shellJobs == nil {
		t.Fatal("session did not receive a shell runner")
	}
	sess.shellJobs.Close()
	id := "shell_" + strings.Repeat("a", 32)
	if !background {
		id = "shell_" + strings.Repeat("b", 32)
	}
	dir := m.shellJobStoreDir(sess.ID, sess.owner)
	disk := map[string]any{
		"version": 1, "task_id": id, "command": "private fixture command", "workdir": sess.cwd,
		"status": "completed", "started_at": time.Now().Add(-time.Second).UnixMilli(), "ended_at": time.Now().UnixMilli(), "revision": 3,
		"background": background, "exit_code": 0, "output_tail": "PRIVATE_SHELL_OUTPUT\n", "output_bytes": 21,
	}
	data, err := json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".log"), []byte("PRIVATE_SHELL_OUTPUT\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runner, err := tools.NewShellJobRunner(sess.sessCtx, dir, tools.ShellJobHooks{})
	if err != nil {
		t.Fatal(err)
	}
	sess.shellJobs = runner
	sess.hub.seedShellJobs(runner.List(false))
	return id
}

// Records are synthetic and already terminal. The API must not start either a
// process or a model merely to inspect output, and a task ID grants no scope.
func TestShellTaskAPIUsesSessionOwnershipAndTaskScope(t *testing.T) {
	h := newMultiuserHarness(t, func(int) (llm.Response, error) {
		t.Error("reading a shell record contacted a model")
		return llm.Response{}, nil
	})
	parentID, siblingID, bobID := h.createAs(aliceToken), h.createAs(aliceToken), h.createAs(bobToken)
	id := installShellTaskFixture(t, h.mgr, h.session(parentID), true)
	foregroundID := installShellTaskFixture(t, h.mgr, h.session(bobID), false)
	for _, tc := range []struct {
		token, sid, method, suffix string
		status                     int
	}{
		{aliceToken, parentID, http.MethodGet, "", 200},
		{aliceToken, parentID, http.MethodPost, "", 404},
		{bobToken, parentID, http.MethodGet, "", 404},
		{aliceToken, parentID, http.MethodGet, "/" + id + "/output?offset=0&limit=65536", 200},
		{bobToken, parentID, http.MethodGet, "/" + id + "/output", 404},
		{aliceToken, siblingID, http.MethodGet, "/" + id + "/output", 404},
		{bobToken, bobID, http.MethodGet, "/" + id + "/output", 404},
		{bobToken, bobID, http.MethodGet, "/" + foregroundID + "/output", 404},
		{bobToken, bobID, http.MethodPost, "/" + foregroundID + "/stop", 404},
		{aliceToken, parentID, http.MethodGet, "/" + id + "/output?offset=-1", 400},
		{aliceToken, parentID, http.MethodPost, "/" + id + "/stop", 200},
		{bobToken, parentID, http.MethodPost, "/" + id + "/stop", 404},
		{aliceToken, siblingID, http.MethodPost, "/" + id + "/stop", 404},
	} {
		response := h.doAs(tc.token, tc.method, "/api/sessions/"+tc.sid+"/shell-tasks"+tc.suffix, "")
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != tc.status {
			t.Fatalf("%+v returned %d: %s", tc, response.StatusCode, body)
		}
		if tc.status == 404 && (strings.Contains(string(body), "PRIVATE_SHELL_OUTPUT") || strings.Contains(string(body), "private fixture command")) {
			t.Fatal("foreign task response leaked command data")
		}
	}
	var list struct {
		Tasks []tools.ShellJobRecord `json:"tasks"`
	}
	data := h.expect(bobToken, http.MethodGet, "/api/sessions/"+bobID+"/shell-tasks", "", http.StatusOK)
	if err := json.Unmarshal(data, &list); err != nil || len(list.Tasks) != 0 {
		t.Fatalf("background task list included a foreground command: %s", data)
	}
}
