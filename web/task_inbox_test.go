package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yosukeno/pogo/taskqueue"
)

// News is a run that ended after the inbox was made and after its Agent's
// runs were last looked at, and that was not opened since; one still going
// is not news yet.
func TestTaskInboxSaysWhatIsNews(t *testing.T) {
	in := taskInbox{Created: 1000, Seen: map[string]int64{"ag_b": 3000}, Opened: []string{"opened"}}
	run := func(id, agent, status string, created, finished int64) taskqueue.Run {
		return taskqueue.Run{ID: id, Request: taskqueue.Request{AgentID: agent}, Status: status, CreatedAt: created, FinishedAt: finished}
	}
	for _, c := range []struct {
		run  taskqueue.Run
		news bool
	}{
		{run("old", "ag_a", taskqueue.Completed, 500, 900), false},
		{run("new", "ag_a", taskqueue.Completed, 1500, 2000), true},
		{run("failed", "ag_a", taskqueue.Failed, 1500, 2000), true},
		{run("going", "ag_a", taskqueue.Running, 1500, 0), false},
		{run("no-finish-time", "ag_a", taskqueue.Interrupted, 2500, 0), true},
		{run("looked-at", "ag_b", taskqueue.Completed, 1500, 2000), false},
		{run("after-the-look", "ag_b", taskqueue.Completed, 3500, 4000), true},
		{run("opened", "ag_a", taskqueue.Completed, 1500, 2000), false},
	} {
		if got := in.unread(c.run); got != c.news {
			t.Errorf("%s: news %v, want %v", c.run.ID, got, c.news)
		}
	}
}

// Each account's inbox is its own; a run opened and an Agent looked at are
// kept; what the request names is checked.
func TestTaskInboxIsTheAccountsOwn(t *testing.T) {
	h := newMultiuserHarness(t, scriptedTurns(textTurn("unused")))
	read := func(bearer string) taskInbox {
		t.Helper()
		var in taskInbox
		if err := json.Unmarshal(h.expect(bearer, http.MethodGet, "/api/tasks/inbox", "", http.StatusOK), &in); err != nil {
			t.Fatal(err)
		}
		return in
	}
	first := read(aliceToken)
	if first.Created == 0 || first.Created > time.Now().UnixMilli() || len(first.Opened) != 0 {
		t.Fatalf("a new inbox: %+v", first)
	}
	if again := read(aliceToken); again.Created != first.Created {
		t.Errorf("the inbox was made again: %+v then %+v", first, again)
	}
	h.expect(aliceToken, http.MethodPost, "/api/tasks/inbox/opened", `{"run_id":"run_1"}`, http.StatusOK)
	h.expect(aliceToken, http.MethodPost, "/api/tasks/inbox/opened", `{"run_id":"run_1"}`, http.StatusOK)
	h.expect(aliceToken, http.MethodPost, "/api/tasks/inbox/seen", `{"agent_id":"ag_writer"}`, http.StatusOK)
	mine := read(aliceToken)
	if len(mine.Opened) != 1 || mine.Opened[0] != "run_1" || mine.Seen["ag_writer"] < first.Created {
		t.Errorf("alice's inbox: %+v", mine)
	}
	if bobs := read(bobToken); len(bobs.Opened) != 0 || len(bobs.Seen) != 0 {
		t.Errorf("bob sees alice's: %+v", bobs)
	}
	for _, body := range []string{`{"run_id":"../x"}`, `{"run_id":""}`, `{"run_id":"r","more":1}`} {
		h.expect(aliceToken, http.MethodPost, "/api/tasks/inbox/opened", body, http.StatusBadRequest)
	}
	h.expect(aliceToken, http.MethodPost, "/api/tasks/inbox/seen", `{"agent_id":""}`, http.StatusBadRequest)
	// Only so many opened runs are kept, the newest.
	for i := range taskInboxOpened + 3 {
		h.expect(aliceToken, http.MethodPost, "/api/tasks/inbox/opened", fmt.Sprintf(`{"run_id":"r%d"}`, i), http.StatusOK)
	}
	if kept := read(aliceToken).Opened; len(kept) != taskInboxOpened || kept[len(kept)-1] != fmt.Sprintf("r%d", taskInboxOpened+2) {
		t.Errorf("kept %d, last %q", len(kept), kept[len(kept)-1])
	}
}

// A report that runs to today lists the results the account has not looked at, the
// newest first, and not once they are opened.
func TestReportNowListsTheResultsNotLookedAt(t *testing.T) {
	h, _ := newSuperHarness(t)
	writer := createStudioAgent(t, h, "写作", "write things", "ready")
	got := ensureSuper(t, h)
	b := &superReportBackend{m: h.mgr, router: got.SessionID}
	taskInboxMu.Lock()
	if _, err := h.mgr.loadTaskInboxLocked(nil); err != nil {
		t.Fatal(err)
	}
	taskInboxMu.Unlock()
	time.Sleep(2 * time.Millisecond)
	db := reportQueue(t)
	finish := func(sourceID string, out taskqueue.Outcome) taskqueue.Run {
		t.Helper()
		queued, _, err := db.Enqueue(taskqueue.Request{TaskID: "schedule:" + sourceID, Source: "schedule", SourceID: sourceID, Trigger: "time",
			TriggerID: sourceID, DefinitionHash: "definition-" + sourceID, OwnerID: sessionResultOwnerKey(nil), AgentID: writer.ID, Title: sourceID, DueAt: time.Now().UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := db.Claim(queued.ID, 100)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Finish(claimed.ID, claimed.Revision, out); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
		return claimed
	}
	first := finish("早报", taskqueue.Outcome{Status: taskqueue.Completed, SessionID: "s-morning"})
	finish("晚报", taskqueue.Outcome{Status: taskqueue.Failed, Error: "超时"})
	lines := b.unreadResults(b.ownerTaskRuns(db, ""))
	text := nowText(lines)
	if len(lines) != 2 || !strings.HasPrefix(text, `scheduled task "晚报" · 写作 · failed `) || !strings.Contains(text, `scheduled task "早报" · 写作 · completed `) {
		t.Fatalf("not looked at:\n%s", text)
	}
	taskInboxMu.Lock()
	in, _ := h.mgr.loadTaskInboxLocked(nil)
	in.Opened = append(in.Opened, first.ID)
	if err := h.mgr.saveTaskInboxLocked(nil, in); err != nil {
		t.Fatal(err)
	}
	taskInboxMu.Unlock()
	if text := nowText(b.unreadResults(b.ownerTaskRuns(db, ""))); strings.Contains(text, "早报") || !strings.Contains(text, "晚报") {
		t.Errorf("after opening one:\n%s", text)
	}
	var page strings.Builder
	writeStanding(&page, nowFacts{unread: lines})
	if text := page.String(); !strings.Contains(text, "## Results not looked at yet: 2\n- scheduled task \"晚报\"") {
		t.Errorf("what stands now:\n%s", text)
	}
}
