package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	af "github.com/yosukeno/pogo/agentworkflow"
	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
	"github.com/yosukeno/pogo/tools"
)

func TestWorkflowHTTP429WaitOutlastsExecutionBudgetAndSurvivesActivityReconnect(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"choices":[{"index":0,"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	h := newMultiuserHarness(t, nil, func(cfg *Config) {
		cfg.NewClient = func(model config.Resolved, onRetry func(llm.RetryInfo)) llm.Client {
			return llm.New(llm.Options{BaseURL: provider.URL, Model: model.Model, MaxRetries: 1, OnRetry: onRetry})
		}
	})
	h.mgr.setWorkflowLimitForTest(3 * time.Second)
	a := awTestAgent(t, h, "HTTP 限流倒计时")
	d := awCreateCodeDefinition(t, h, a, af.Definition{Name: "限流等待", Steps: []af.Step{
		{ID: "reply", Kind: "agent", Task: "Reply once"},
	}}, "create")
	source := h.studioConversationAs(aliceToken, a.ID)
	run := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{
		"action": "trial", "request_id": "trial", "workflow_id": d.ID, "source_session_id": source,
		"expected_revision": d.Revision, "expected_hash": d.DefinitionHash,
	}, http.StatusOK), "run")

	res, frames := awActivityOpen(t, h, a.ID, d.ID, run.ID)
	nextWait := func(frames <-chan awActivityFrame) awNodeActivity {
		t.Helper()
		for {
			snapshot := awActivitySnapshot(t, awActivityNext(t, frames))
			step := snapshot.Nodes[0]
			if step.Phase == "rate_limited" {
				return step
			}
			if awActivityTerminal(snapshot.Status) {
				t.Fatalf("run became %s before the countdown was observed", snapshot.Status)
			}
		}
	}
	first := nextWait(frames)
	if first.Status != af.Running || first.RetryInSeconds <= 1 || first.RetryInSeconds > 5 {
		t.Fatalf("unexpected 429 activity: %+v", first)
	}
	res.Body.Close()
	_, reopened := awActivityOpen(t, h, a.ID, d.ID, run.ID)
	for {
		step := nextWait(reopened)
		if step.SessionID != first.SessionID || step.ActiveRunID != first.ActiveRunID || step.RetryInSeconds <= 0 || step.RetryInSeconds > first.RetryInSeconds {
			t.Fatalf("reconnected countdown does not belong to the same wait: %+v -> %+v", first, step)
		}
		if step.RetryInSeconds < first.RetryInSeconds {
			break
		}
	}
	end := awGraphWaitTerminal(t, h, a, d, run.ID, af.Completed)
	if end.Steps[0].ActiveRunID != first.ActiveRunID || calls.Load() != 2 {
		t.Fatalf("workflow changed run or repeated the model call: %+v, calls=%d", end.Steps[0], calls.Load())
	}
	final := h.psrv.agentWorkflowActivity(end, nil, time.Now().UnixMilli())
	if final.Nodes[0].RetryInSeconds != 0 || final.Nodes[0].Phase != af.Completed {
		t.Fatalf("completed step retained wait state: %+v", final.Nodes[0])
	}
}

// Each phase is one request from the agent loop. The real HTTP client makes
// the retries inside that request.
type awRateLimitPhase struct {
	model            string
	status, attempts int
}

func awRateLimitProvider(t *testing.T, script []awRateLimitPhase, twoSteps bool) (string, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var models []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid request", 400)
			return
		}
		mu.Lock()
		models = append(models, body.Model)
		call := len(models)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if call == 1 {
			fmt.Fprint(w, "data: "+`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"read_once","type":"function","function":{"name":"read","arguments":"{\"path\":\"inputs/01-source.md\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		var users, receipts int
		for _, msg := range body.Messages {
			if msg.Role == "user" {
				users++
			}
			if msg.Role == "tool" && strings.Contains(string(msg.Content), "source-before-the-limit") {
				receipts++
			}
		}
		wantUsers := 1
		if twoSteps && call == len(script) {
			wantUsers++ // both steps share the execution session
		}
		if users != wantUsers || receipts != 1 {
			t.Errorf("request %d on %s: got %d user messages, %d completed reads", call, body.Model, users, receipts)
		}
		if call > len(script) || body.Model != script[call-1].model {
			t.Errorf("unexpected model request #%d to %s", call, body.Model)
			http.Error(w, "unexpected model", http.StatusBadRequest)
			return
		}
		if status := script[call-1].status; status != http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(status)
			fmt.Fprint(w, `{"error":{"message":"busy","type":"test"}}`)
			return
		}
		fmt.Fprint(w, "data: "+`{"choices":[{"index":0,"delta":{"content":"read and completed"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(provider.Close)

	return provider.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(models)
	}
}

// Run the ordinary HTTP client through its whole retry budget. A read tool
// finishes before the first 429, so even a successful retry would be wrong if
// it had replayed the step or lost the tool result when changing models.
func TestAgentWorkflowAgentRecoversAfterExhausted429(t *testing.T) {
	const attempts = llm.DefaultMaxRetries + 1
	const backup = "k3-backup"
	busy := awRateLimitPhase{"k3", 429, attempts}
	primaryOK := awRateLimitPhase{"k3", 200, 1}
	backupOK := awRateLimitPhase{backup, 200, 1}
	for _, tc := range []struct {
		name, shape string
		backup      bool
		phases      []awRateLimitPhase
		end         string
	}{
		{"primary recovers", "graph", true, []awRateLimitPhase{busy, primaryOK}, af.Completed},
		{"backup recovers", "sequence", true, []awRateLimitPhase{busy, busy, backupOK}, af.Completed},
		{"next step returns to primary", "two steps", true, []awRateLimitPhase{busy, busy, backupOK, primaryOK}, af.Completed},
		{"backup removed during wait", "remove backup", true, []awRateLimitPhase{busy, busy}, af.Failed},
		{"iteration item uses backup", "iteration", true, []awRateLimitPhase{busy, busy, backupOK}, af.Completed},
		{"no backup", "sequence", false, []awRateLimitPhase{busy, busy}, af.Failed},
		{"backup also limited", "sequence", true, []awRateLimitPhase{busy, busy, {backup, 429, attempts}}, af.Failed},
		{"other error", "sequence", true, []awRateLimitPhase{{"k3", 400, 1}}, af.Failed},
		{"frozen instructions changed in sequence", "sequence", true, []awRateLimitPhase{busy}, af.Interrupted},
		{"frozen instructions changed in graph", "graph", true, []awRateLimitPhase{busy}, af.Interrupted},
		{"iteration permission revoked despite continue", "iteration continue", true, []awRateLimitPhase{busy}, af.Interrupted},
		{"cancel during cooldown", "sequence", true, []awRateLimitPhase{busy}, af.Cancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := []awRateLimitPhase{primaryOK} // one call to request the read
			for _, p := range tc.phases {
				script = append(script, slices.Repeat([]awRateLimitPhase{p}, p.attempts)...)
			}
			providerURL, seen := awRateLimitProvider(t, script, tc.shape == "two steps")

			waiting := make(chan time.Duration, 1)
			release := make(chan struct{})
			h := newMultiuserHarness(t, nil, func(cfg *Config) {
				config.SetCatalogForTest([]config.Model{{ID: "k3", Provider: "kimi", ContextWindow: 200000}, {ID: backup, Provider: "kimi", ContextWindow: 200000}})
				config.SetProvidersForTest(map[string]config.Provider{"kimi": {Name: "kimi", BaseURL: providerURL, KeyEnv: "KIMI_API_KEY"}})
				cfg.NewClient = nil
				cfg.workflowRateLimitWait = func(ctx context.Context, delay time.Duration) error {
					select {
					case waiting <- delay:
					case <-ctx.Done():
						return ctx.Err()
					}
					select {
					case <-release:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}
			})
			a := awTestAgent(t, h, "429 流程测试", "read")
			setBackup := func(model string) {
				t.Helper()
				patch := studioAgentBody(a.Name, a.Instructions, a.Status)
				patch["revision"], patch["models"], patch["fallback_model"] = a.Revision, []string{"k3", backup}, model
				body := h.expect(h.token, http.MethodPatch, "/api/manage/agents/"+a.ID, studioBody(patch), http.StatusOK)
				if err := json.Unmarshal(body, &a); err != nil {
					t.Fatal(err)
				}
			}
			if tc.backup {
				setBackup(backup)
			}
			source := h.studioConversationAs(aliceToken, a.ID)
			if err := os.WriteFile(filepath.Join(h.session(source).cwd, "source.md"), []byte("source-before-the-limit"), 0600); err != nil {
				t.Fatal(err)
			}
			body := af.Step{ID: "review", Kind: "agent", Task: "Read the supplied file"}
			d := af.Definition{Name: "限流续跑", Steps: []af.Step{body}}
			switch tc.shape {
			case "two steps":
				d.Steps = append(d.Steps, af.Step{ID: "finish", Kind: "agent", Task: "Summarize the result"})
			case "graph":
				d.Graph = &af.Graph{Version: 1, Edges: []af.Edge{{Source: af.GraphInput, Target: body.ID}, {Source: body.ID, Target: af.GraphOutput}}}
			case "iteration", "iteration continue":
				spec := &af.IterationSpec{Items: af.CodeBinding{Type: "array", Value: json.RawMessage(`["item"]`)}, Body: &body, Concurrency: 1, OnItemError: "stop"}
				if tc.shape == "iteration continue" {
					spec.Items.Value, spec.OnItemError = json.RawMessage(`["item","next"]`), "continue"
				}
				d.Steps = []af.Step{{ID: "each", Kind: "iteration", Iteration: spec}}
			}
			d = awCreateCodeDefinition(t, h, a, d, "create")
			start := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "run", map[string]any{"action": "trial", "request_id": "trial", "workflow_id": d.ID, "source_session_id": source, "expected_revision": d.Revision, "expected_hash": d.DefinitionHash, "files": []string{"source.md"}}, http.StatusOK), "run")
			sessionAndTurn := func(run af.Run) (string, string) {
				step := run.Steps[0]
				if step.Repeat != nil && len(step.Repeat.Items) > 0 {
					return step.Repeat.Items[0].SessionID, step.Repeat.Items[0].ActiveRunID
				}
				return step.SessionID, step.ActiveRunID
			}
			var session, turn string
			if tc.phases[0].status == 429 {
				select {
				case delay := <-waiting:
					if delay < time.Minute || delay > 2*time.Minute {
						t.Fatalf("workflow cooldown %v outside 1–2 minutes", delay)
					}
				case <-time.After(5 * time.Second):
					last := awTestValue[af.Run](t, awTestCall(t, h, aliceToken, a.ID, "read", map[string]string{"action": "run", "workflow_id": d.ID, "run_id": start.ID}, http.StatusOK), "run")
					t.Fatalf("no workflow cooldown; run status %s, error %q", last.Status, last.Error)
				}
				running := awTestRun(t, h, aliceToken, a.ID, d.ID, start.ID, af.Running)
				session, turn = sessionAndTurn(running)
				if running.Steps[0].Status != af.Running || session == "" || turn == "" {
					t.Fatalf("lost running step during cooldown: %+v", running.Steps[0])
				}
				sample, ok := h.session(session).Hub().agentWorkflowActivity(turn)
				if !ok || sample.node.Phase != "rate_limited" || sample.node.RetryInSeconds <= 0 || sample.node.RetryInSeconds > 120 {
					t.Fatalf("missing cooldown on the active step: %+v", sample.node)
				}
				before := seen()
				if len(before) != 1+attempts || slices.Contains(before, backup) {
					t.Fatalf("requests when workflow began waiting: %v", before)
				}
				if tc.shape == "remove backup" {
					setBackup("")
				}
				if tc.end == af.Interrupted {
					patch := studioAgentBody(a.Name, a.Instructions, a.Status)
					patch["revision"] = a.Revision
					if tc.shape == "iteration continue" {
						patch["tools"], patch["skills"], patch["mcp_servers"] = []string{tools.AgentWorkflowReadName}, []string{}, []string{}
					} else {
						patch["instructions"] = "New instructions for future workflow runs"
					}
					h.expect(h.token, http.MethodPatch, "/api/manage/agents/"+a.ID, studioBody(patch), http.StatusOK)
				}
				if tc.end == af.Cancelled {
					awTestCall(t, h, aliceToken, a.ID, "run", map[string]string{"action": "cancel", "request_id": "cancel", "workflow_id": d.ID, "run_id": start.ID}, http.StatusOK)
				} else {
					close(release)
				}
			}
			end := awGraphWaitTerminal(t, h, a, d, start.ID, tc.end)
			if sid, tid := sessionAndTurn(end); session != "" && (session != sid || turn != tid) {
				t.Fatalf("workflow moved from %s/%s to %s/%s", session, turn, sid, tid)
			}
			if tc.end == af.Interrupted && end.Steps[0].Status != af.Interrupted {
				t.Fatalf("interrupted run has step status %s", end.Steps[0].Status)
			}
			if tc.shape == "iteration continue" {
				items := end.Steps[0].Repeat.Items
				if len(items) != 2 || items[0].Status != af.Interrupted || items[1].Status != af.Skipped || items[1].SessionID != "" {
					t.Fatalf("iteration continued after its execution grant was revoked: %+v", items)
				}
			}
			if tc.shape == "two steps" && (end.Steps[1].SessionID != session || end.Steps[1].ActiveRunID == turn) {
				t.Fatalf("second step did not run as its own turn in the original session: %+v", end.Steps)
			}
			if end.Status == af.Completed {
				var recorded, answered []string
				for _, msg := range h.session(session).Hub().Snapshot().Messages {
					if msg.Role == "assistant" && msg.Call != nil {
						recorded = append(recorded, msg.Call.Model)
					}
				}
				for _, call := range script {
					if call.status == http.StatusOK {
						answered = append(answered, call.model)
					}
				}
				if !slices.Equal(recorded, answered) {
					t.Fatalf("assistant call metadata records %v, providers that answered %v", recorded, answered)
				}
			}
			want := make([]string, 0, len(script))
			for _, call := range script {
				want = append(want, call.model)
			}
			got := seen()
			if !slices.Equal(got, want) {
				t.Fatalf("models %v, want %v", got, want)
			}
			select {
			case <-waiting:
				t.Fatal("unexpected extra cooldown")
			default:
			}
		})
	}
}
