package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yosukeno/pogo/config"
	"github.com/yosukeno/pogo/llm"
)

func retryNowRequest(t *testing.T, h *harness, sid string) bool {
	t.Helper()
	resp := h.do(http.MethodPost, "/api/sessions/"+sid+"/control", `{"action":"retry_now"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry_now: status %d", resp.StatusCode)
	}
	var out struct {
		Retried bool `json:"retried"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Retried
}

// "Retry now" from the page: the provider asked for a minute, the person asks
// for the next attempt at once. The request goes out now, the frame after the
// wait says who asked, and the run finishes on the attempt the wait was for.
// The real model client is used, against a provider that answers 429 with
// Retry-After once.
func TestRetryNowCutsAWaitShortAndSaysWhoAsked(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"message":"rate limited","type":"rate_limit_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"好了\"},\"finish_reason\":null}]}\n\n"+
			"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}\n\n"+
			"data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	h := newHarness(t, scriptedTurns(textTurn("unused")), func(c *Config) {
		c.NewClient = func(rc config.Resolved, onRetry func(llm.RetryInfo)) llm.Client {
			return llm.New(llm.Options{BaseURL: srv.URL, APIKey: "k", Model: rc.Model, MaxRetries: 3, OnRetry: onRetry})
		}
	})
	sid := h.createSession()
	if retryNowRequest(t, h, sid) {
		t.Error("retry_now reported a wait with no run going")
	}
	s := h.start(sid, "你好")
	defer s.close()

	wait := s.wait(t, EvRetry)
	if !wait.ServerDelay || wait.DelayMS < 10_000 || wait.SkippedBy != "" || wait.HTTPStatus != http.StatusTooManyRequests {
		t.Fatalf("the first retry frame = %+v", wait)
	}
	start := time.Now()
	if !retryNowRequest(t, h, sid) {
		t.Fatal("retry_now did not find the wait")
	}
	skip := s.wait(t, EvRetry)
	if skip.SkippedBy != "user" || skip.DelayMS != 0 || !skip.ServerDelay || skip.Attempt != wait.Attempt ||
		skip.Max != wait.Max || skip.RetryKind != wait.RetryKind || skip.HTTPStatus != wait.HTTPStatus {
		t.Errorf("the frame after the skip = %+v, after %+v", skip, wait)
	}
	if end := s.wait(t, EvRunEnd); end.EndReason != "completed" || end.Error != "" {
		t.Fatalf("run_end = %+v", end)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("the run took %s after the request", took)
	}
	if n := attempts.Load(); n != 2 {
		t.Errorf("requests to the provider = %d, want 2", n)
	}
}
