package web

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/yosukeno/pogo/llm"
)

// A conversation stopped by a provider's usage limit that goes on by itself
// at a time: the owner's other pages hear of the plan at once, as they hear
// of a run starting, so a sidebar that says "15:45 自动继续" does not wait for
// its thirty-second poll — and hear again when the plan goes away. Nobody
// else hears, and the poll answers with the time.
func TestAPlanToGoOnIsToldToTheOwnersPages(t *testing.T) {
	resetAt := time.Now().Add(time.Hour)
	h, agentID := newRoomHarness(t, func(int) (llm.Response, error) {
		return llm.Response{}, &llm.LimitError{Kind: llm.LimitUsage, ResumeAt: resetAt, Err: &llm.APIError{Status: http.StatusTooManyRequests}}
	})
	sid := h.studioConversationAs(aliceToken, agentID)
	alice, bob := h.nudgesFor(aliceToken), h.nudgesFor(bobToken)

	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", `{"prompt":"把报告写完"}`, http.StatusAccepted)
	waitIdleRun(t, h.session(sid))
	deadline := time.Now().Add(5 * time.Second)
	for h.mgr.resumeAt(sid) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the run that stopped at the usage limit left no plan to go on")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The poll says when, and on what the plan waits, so the sidebar can say
	// what the conversation's card says ("额度用完，15:45 自动继续"); the
	// run's own start and end nudged already.
	var activity struct {
		Resuming    map[string]int64  `json:"resuming"`
		ResumeKinds map[string]string `json:"resume_kinds"`
	}
	resp := h.doAs(aliceToken, http.MethodGet, "/api/sessions/activity", "")
	if err := json.NewDecoder(resp.Body).Decode(&activity); err != nil || activity.Resuming[sid] != resetAt.UnixMilli() || activity.ResumeKinds[sid] != string(llm.LimitUsage) {
		t.Fatalf("activity = %+v, %v; want %s resuming at %d on a used-up allowance", activity, err, sid, resetAt.UnixMilli())
	}
	resp.Body.Close()
	// So does the Agent's list of conversations, which the sidebar draws first.
	var list struct {
		Sessions []struct {
			ID         string `json:"id"`
			ResumeAt   int64  `json:"resume_at"`
			ResumeKind string `json:"resume_kind"`
		} `json:"sessions"`
	}
	resp = h.doAs(aliceToken, http.MethodGet, "/api/apps/"+agentID+"/sessions", "")
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	listed := false
	for _, row := range list.Sessions {
		if row.ID == sid {
			listed = row.ResumeAt == resetAt.UnixMilli() && row.ResumeKind == string(llm.LimitUsage)
		}
	}
	if !listed {
		t.Fatalf("the Agent's list = %+v; want %s with its plan and the limit it waits on", list.Sessions, sid)
	}
	expectNudge(t, alice, sid, nudgeRun)
	drainNudges(alice)

	// The plan going away is no run starting or ending: only its own nudge
	// tells the other pages to stop saying when.
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/control", `{"action":"cancel_resume"}`, http.StatusOK)
	expectNudge(t, alice, sid, nudgeRun)
	expectQuiet(t, bob, sid)
}

// drainNudges throws away what has arrived so far, waiting a moment for
// stragglers, so the next expectNudge sees only what comes after.
func drainNudges(ch <-chan activityNudge) {
	for {
		select {
		case <-ch:
		case <-time.After(300 * time.Millisecond):
			return
		}
	}
}
