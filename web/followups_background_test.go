package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/yosukeno/pogo/agent"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/identity"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/session"
)

func TestBackgroundSessionsSkipFollowupRequests(t *testing.T) {
	for _, kind := range []string{"workflow", "schedule", "sentinel", "conversation", "room"} {
		t.Run(kind, func(t *testing.T) {
			var answers, followups atomic.Int32
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
					http.NotFound(w, r)
					return
				}
				var req struct {
					Messages []struct {
						Role    string
						Content json.RawMessage
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, "invalid model request", http.StatusBadRequest)
					return
				}
				var system string
				for _, m := range req.Messages {
					if m.Role == "system" {
						_ = json.Unmarshal(m.Content, &system)
						break
					}
				}
				reply := "The scheduled report is ready."
				if system == followupSystemPrompt {
					followups.Add(1)
					reply = `{"follow_ups":[{"title":"Report","prompt":"Show the report"}]}`
				} else {
					answers.Add(1)
				}
				content, _ := json.Marshal(reply)
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Connection", "close")
				fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", content)
			}))
			defer model.Close()
			h, aid := newRoomHarness(t, nil, func(c *Config) {
				c.Followups = true
				c.NewClient = func(rc config.Resolved, _ func(llm.RetryInfo)) llm.Client {
					return llm.New(llm.Options{BaseURL: model.URL, Model: rc.Model, MaxRetries: -1})
				}
			})
			a, ok := h.mgr.studio.get(aid)
			if !ok {
				t.Fatal("room harness agent missing")
			}
			scope := identity.LocalScope("alice")
			owner := sessionResultOwnerKey(&scope)
			var sess *Session
			var err error
			switch kind {
			case "workflow":
				sess, err = h.mgr.createStudioExecutionConversationWithWorkflow(a, &scope, false, nil, nil, &session.AgentWorkflowIdentity{WorkflowID: "flow", RunID: "flow-run", AgentID: a.ID, OwnerID: owner})
			case "schedule":
				sess, err = h.mgr.createScheduleConversation(a, &scope, session.BackgroundTaskIdentity{Source: "schedule", TaskID: "schedule:job", SourceID: "job", AgentID: a.ID, OwnerID: owner}, "")
			case "sentinel":
				sess, err = h.mgr.createStudioBoundConversationKind(a, &scope, false, &session.SentinelIdentity{WatchID: "watch", AgentID: a.ID})
			case "conversation":
				sess, err = h.mgr.createStudioBoundConversation(a, &scope, false)
			case "room":
				_, sid := h.createRoom(aliceToken, aid, "Report room", "bob")
				sess, err = h.mgr.Get(sid)
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, phase := range []string{"created", "reopened"} {
				if phase == "reopened" {
					h.mgr.evictAll()
					old := sess
					sess, err = h.mgr.Get(old.ID)
					if err != nil || sess == old {
						t.Fatalf("reopen: %v", err)
					}
				}
				answers.Store(0)
				followups.Store(0)
				finishFollowupTestRun(t, sess, llm.UserText("Summarize this report."), &activeRun{id: "fixture"})
				want := int32(0)
				if kind == "conversation" || kind == "room" {
					want = 1
				}
				if got := followups.Load(); got != want || answers.Load() != 1 {
					t.Errorf("%s: model HTTP calls answers=%d, followups=%d; want 1 and %d", phase, answers.Load(), got, want)
				}
				if has := sess.Hub().Snapshot().Followups != nil; has != (want > 0) {
					t.Errorf("%s: follow-up chips published=%t, want %t", phase, has, want > 0)
				}
			}
		})
	}
}

// Drive the same Agent loop and end-of-run hooks used by Session.Start.
// Wait for all post-run goroutines before checking that none called the model.
func finishFollowupTestRun(t *testing.T, sess *Session, first llm.Message, run *activeRun) {
	t.Helper()
	persist := agent.NewTurnPersister(func(msgs []llm.Message) error {
		sess.mu.Lock()
		defer sess.mu.Unlock()
		if err := sess.store.AppendAll(msgs); err != nil {
			return err
		}
		sess.persisted += len(msgs)
		return nil
	}, func(err error) { t.Error(err) })
	persist.Add(first)
	end := sess.consume(sess.agent.RunMessageWithPending(context.Background(), first, nil), persist, run)
	if end.Error != "" || end.StopReason != string(llm.StopEndTurn) {
		t.Fatalf("primary run failed: %+v", end)
	}
	// The session outlives the post-run goroutines under test. Its
	// cancellation channel must belong to that outer lifetime.
	_ = sess.sessCtx.Done()
	synctest.Test(t, func(t *testing.T) {
		sess.publishAgentEnd(run, end)
		synctest.Wait()
	})
}
