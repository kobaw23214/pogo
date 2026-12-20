package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/review"
)

// codeReviewClient writes a file in a run, and answers the reviewer with a
// list. hold, when set, keeps the reviewer (or a run's first call, runHold)
// waiting until it is closed.
type codeReviewClient struct {
	model   string
	hold    chan struct{}
	runHold chan struct{}
	mu      sync.Mutex
	asked   []string // the reviewer's tasks
}

const codeReviewAnswer = `{"summary": "一处问题。", "findings": [{"file": "notes/a.md", "line": 2, "severity": "high", "title": "第二行写错了", "evidence": "读了 notes/a.md"}, {"file": "notes/a.md", "line": 1, "severity": "low", "title": "标题可以更清楚"}]}`

func (c *codeReviewClient) Model() string { return c.model }

// holds reads and sets the two holds under the client's lock: the test
// swaps them while runs and reviews call in.
func (c *codeReviewClient) holds() (review, run chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hold, c.runHold
}

func (c *codeReviewClient) setHolds(review, run chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hold, c.runHold = review, run
}

func (c *codeReviewClient) Stream(ctx context.Context, system string, history []llm.Message, _ []llm.ToolSchema, _ func(llm.Delta)) (llm.Response, error) {
	wait := func(ch chan struct{}) bool {
		if ch == nil {
			return true
		}
		select {
		case <-ch:
			return true
		case <-ctx.Done():
			return false
		}
	}
	reviewHold, runHold := c.holds()
	if strings.HasPrefix(system, "You are a code reviewer the user called on.") {
		if !wait(reviewHold) {
			return llm.Response{StopReason: llm.StopAborted}, nil
		}
		c.mu.Lock()
		c.asked = append(c.asked, history[len(history)-1].Text())
		c.mu.Unlock()
		return spending(textTurn(codeReviewAnswer), 700, 50), nil
	}
	if len(history) == 0 {
		return textTurn("?"), nil
	}
	last := history[len(history)-1]
	for _, b := range last.Content {
		if b.Type == llm.BlockToolResult {
			return spending(textTurn("写好了。"), 100, 20), nil
		}
	}
	if strings.Contains(last.Text(), "只说话") {
		return spending(textTurn("好的。"), 100, 20), nil
	}
	if !wait(runHold) {
		return llm.Response{StopReason: llm.StopAborted}, nil
	}
	return spending(toolTurn("write", `{"path":"notes/a.md","content":"# 标题\n写错的第二行\n"}`), 100, 20), nil
}

// waitChanges waits for the conversation to be idle with n changes recorded.
func waitChanges(t *testing.T, s *Session, n int) {
	t.Helper()
	waitFor(t, 10*time.Second, func() bool {
		return !s.Hub().Snapshot().Run.Active && len(s.conversationFacts().Changes) >= n
	})
}

func waitCodeReview(t *testing.T, s *Session, state string) *CodeReview {
	t.Helper()
	var got *CodeReview
	waitFor(t, 10*time.Second, func() bool {
		got = s.hub.codeReviewNow()
		return got != nil && got.State == state
	})
	return got
}

func codeReviewOf(t *testing.T, body []byte) *CodeReview {
	t.Helper()
	var out struct {
		CodeReview *CodeReview `json:"code_review"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return out.CodeReview
}

// A review asked for by hand: nothing to review before a file changes; then
// a list with ids, kept beside the transcript, counted in the ledger as
// "review" against the owner; a finding dismissed stays dismissed; another
// account, and a group conversation, are told what a missing conversation is
// told; one at a time.
func TestCodeReviewOnDemand(t *testing.T) {
	client := &codeReviewClient{}
	h, agentID := newRoomHarness(t, nil, func(c *Config) {
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			client.model = cfg.Model
			return client
		}
	})
	alice := identity.LocalSubject("alice")
	sid := h.studioConversationAs(aliceToken, agentID)
	s := h.session(sid)
	base := "/api/sessions/" + sid + "/code-review"

	h.expect(aliceToken, http.MethodPost, base, "", http.StatusUnprocessableEntity)
	if got := codeReviewOf(t, h.expect(aliceToken, http.MethodGet, base, "", http.StatusOK)); got != nil {
		t.Fatalf("a review before any was asked for: %+v", got)
	}

	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "写一份笔记 notes/a.md"}), http.StatusAccepted)
	waitChanges(t, s, 1)

	// Not anyone else's to ask for.
	h.expect(bobToken, http.MethodPost, base, "", http.StatusNotFound)
	h.expect(bobToken, http.MethodGet, base, "", http.StatusNotFound)

	started := codeReviewOf(t, h.expect(aliceToken, http.MethodPost, base, "", http.StatusAccepted))
	if started == nil || started.State != CodeReviewRunning || started.Files != 1 {
		t.Fatalf("started: %+v", started)
	}
	done := waitCodeReview(t, s, CodeReviewDone)
	if done.Summary != "一处问题。" || len(done.Findings) != 2 || done.Findings[0].ID != done.ID+"-f1" || done.Findings[0].Severity != review.SeverityHigh ||
		done.Findings[0].File != "notes/a.md" || done.Findings[0].Line != 2 || done.Usage.Input != 700 || done.Stale {
		t.Fatalf("done: %+v", done)
	}
	// It was shown the change and what was asked, not the conversation.
	client.mu.Lock()
	task := client.asked[0]
	client.mu.Unlock()
	if !strings.Contains(task, "写一份笔记 notes/a.md") || !strings.Contains(task, "--- notes/a.md") || strings.Contains(task, "写好了。") {
		t.Errorf("the reviewer's task:\n%s", task)
	}

	// Kept beside the transcript.
	var kept CodeReview
	if raw, err := os.ReadFile(codeReviewPath(s.store.Path())); err != nil || json.Unmarshal(raw, &kept) != nil || kept.ID != done.ID || kept.State != CodeReviewDone {
		t.Fatalf("the kept review: %v %+v", err, kept)
	}

	// In the ledger, as a review, against alice and her Agent.
	raw, err := os.ReadFile(filepath.Join(h.mgr.cfg.SessionDir, ".usage", "calls-"+h.mgr.usage.todayDay()+".ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	reviews := 0
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var r usageRecord
		if json.Unmarshal(line, &r) == nil && r.Kind == string(asideReview) {
			reviews++
			if r.Account != alice || r.Agent != agentID || r.Session != sid || r.Input != 700 {
				t.Errorf("a review call written against someone else: %s", line)
			}
		}
	}
	if reviews != 1 {
		t.Errorf("%d review calls in the ledger, want 1", reviews)
	}

	// A finding dismissed, and kept so.
	dismissed := codeReviewOf(t, h.expect(aliceToken, http.MethodPost, base+"/findings/"+done.Findings[1].ID, `{"state":"dismissed"}`, http.StatusOK))
	if dismissed.Findings[1].State != codeFindingDismissed || dismissed.Findings[0].State != "" {
		t.Errorf("after dismissing f2: %+v", dismissed.Findings)
	}
	h.expect(aliceToken, http.MethodPost, base+"/findings/f9", `{"state":"dismissed"}`, http.StatusNotFound)
	h.expect(aliceToken, http.MethodPost, base+"/findings/"+done.Findings[0].ID, `{"state":"done"}`, http.StatusBadRequest)
	h.expect(bobToken, http.MethodPost, base+"/findings/"+done.Findings[0].ID, `{"state":"sent"}`, http.StatusNotFound)
	if raw, _ := os.ReadFile(codeReviewPath(s.store.Path())); !strings.Contains(string(raw), `"dismissed"`) {
		t.Errorf("the dismissal is not kept: %s", raw)
	}
	if got := s.hub.Snapshot().CodeReview; got == nil || got.Findings[1].State != codeFindingDismissed {
		t.Errorf("the snapshot's review: %+v", got)
	}

	// One at a time: a second while the first is under way is refused.
	hold := make(chan struct{})
	client.setHolds(hold, nil)
	h.expect(aliceToken, http.MethodPost, base, "", http.StatusAccepted)
	h.expect(aliceToken, http.MethodPost, base, "", http.StatusConflict)
	// Stopped while it runs.
	stopped := codeReviewOf(t, h.expect(aliceToken, http.MethodDelete, base, "", http.StatusOK))
	if stopped == nil {
		t.Fatal("no review to stop")
	}
	if got := waitCodeReview(t, s, CodeReviewCancelled); got.Code != "cancelled" {
		t.Errorf("stopped: %+v", got)
	}
	h.expect(aliceToken, http.MethodDelete, base, "", http.StatusNotFound)
	close(hold)
	client.setHolds(nil, nil)

	// A group conversation's is nobody's to ask for.
	_, roomSID := h.createRoom(aliceToken, agentID, "周报小组", "bob")
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+roomSID+"/code-review", "", http.StatusNotFound)
}

// Asked for while a run goes, it waits for that run's end and starts then.
func TestCodeReviewWaitsForTheRunInFlight(t *testing.T) {
	client := &codeReviewClient{}
	h, agentID := newRoomHarness(t, nil, func(c *Config) {
		c.NewClient = func(cfg config.Resolved, _ func(llm.RetryInfo)) llm.Client {
			client.model = cfg.Model
			return client
		}
	})
	sid := h.studioConversationAs(aliceToken, agentID)
	s := h.session(sid)
	base := "/api/sessions/" + sid + "/code-review"
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "写一份笔记 notes/a.md"}), http.StatusAccepted)
	waitChanges(t, s, 1)

	runHold := make(chan struct{})
	client.setHolds(nil, runHold)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "再改一下"}), http.StatusAccepted)
	waitFor(t, 5*time.Second, func() bool { return s.hub.Snapshot().Run.Active })
	queued := codeReviewOf(t, h.expect(aliceToken, http.MethodPost, base, "", http.StatusAccepted))
	if queued.State != CodeReviewQueued {
		t.Fatalf("asked for during a run: %+v", queued)
	}
	if got := s.hub.codeReviewNow(); got == nil || got.State != CodeReviewQueued {
		t.Fatalf("the pages are not told it waits: %+v", got)
	}
	close(runHold)
	client.setHolds(nil, nil)
	waitChanges(t, s, 2)
	if got := waitCodeReview(t, s, CodeReviewDone); got.StartedAt < got.RequestedAt || len(got.Findings) != 2 {
		t.Errorf("after the run: %+v", got)
	}

	// Stopped while it waits: it never runs.
	runHold = make(chan struct{})
	client.setHolds(nil, runHold)
	h.expect(aliceToken, http.MethodPost, "/api/sessions/"+sid+"/messages", studioBody(map[string]any{"prompt": "第三次"}), http.StatusAccepted)
	waitFor(t, 5*time.Second, func() bool { return s.hub.Snapshot().Run.Active })
	h.expect(aliceToken, http.MethodPost, base, "", http.StatusAccepted)
	h.expect(aliceToken, http.MethodDelete, base, "", http.StatusOK)
	if got := s.hub.codeReviewNow(); got.State != CodeReviewCancelled || got.StartedAt != 0 {
		t.Errorf("stopped while it waited: %+v", got)
	}
	close(runHold)
	client.setHolds(nil, nil)
	waitChanges(t, s, 3)
	client.mu.Lock()
	n := len(client.asked)
	client.mu.Unlock()
	if n != 1 || s.hub.codeReviewNow().State != CodeReviewCancelled {
		t.Errorf("a stopped review ran: %d reviews asked, state %s", n, s.hub.codeReviewNow().State)
	}
}

// A review the server stopped under comes back failed, not running.
func TestCodeReviewInterruptedByARestart(t *testing.T) {
	h := newHarness(t, scriptedTurns(textTurn("unused")))
	s := h.session(h.createSession())
	running := &CodeReview{ID: "cr1", State: CodeReviewRunning, RequestedAt: 1, StartedAt: 2, Files: 1}
	raw, _ := json.Marshal(running)
	if err := os.WriteFile(codeReviewPath(s.store.Path()), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s.restoreCodeReview()
	got := s.hub.codeReviewNow()
	if got == nil || got.State != CodeReviewFailed || got.Code != "interrupted" || got.FinishedAt == 0 {
		t.Fatalf("restored: %+v", got)
	}
	var kept CodeReview
	if raw, err := os.ReadFile(codeReviewPath(s.store.Path())); err != nil || json.Unmarshal(raw, &kept) != nil || kept.State != CodeReviewFailed {
		t.Errorf("the file still says it runs: %s", raw)
	}
}
